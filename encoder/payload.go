// The MIT License (MIT)
//
// Copyright (c) 2019 Amangeldy Kadyl
//
// Permission is hereby granted, free of charge, to any person obtaining a copy of
// this software and associated documentation files (the "Software"), to deal in
// the Software without restriction, including without limitation the rights to
// use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
// the Software, and to permit persons to whom the Software is furnished to do so,
// subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
// FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
// COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
// IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
// CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.

package encoder

import (
	"fmt"
	"image"
	"slices"

	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
	"github.com/kolesa-team/go-webp/v2/internal/vp8lenc"
)

// payloadSource is a picture for encodePayload, in one of the three forms
// that the Encoder has coded differently since v2.1.0. Exactly one of img,
// rows and pic is set.
type payloadSource struct {
	// img is a picture in non-premultiplied RGBA, coded lossy or
	// lossless: an Encoder's *image.NRGBA source (used in place), its
	// snapshot of a source of another type, or a sub-image of an
	// animation's canvas (encodeFrame).
	img *image.NRGBA
	// rows is the source of a one-shot lossless encode (see Encoder.src),
	// which is converted a row at a time straight into the lossless
	// encoder's working image.
	rows image.Image
	// pic is a Y'CbCr picture coded lossy from its planes (see
	// Encoder.pic), and alpha its alpha plane, Dx() bytes per row, or nil
	// if every sample is 0xff.
	pic   *vp8enc.Picture
	alpha []byte
	// bounds are those of the picture: img.Rect, or the bounds of rows or
	// of the source of pic when NewEncoder took them.
	bounds image.Rectangle
}

// payload is a coded picture: buf holds headroom bytes of room for the
// container headers, followed by the VP8L or VP8 chunk payload, and alph
// is the ALPH chunk payload of a lossy picture with alpha (nil without).
type payload struct {
	buf      []byte
	headroom int
	alph     []byte
}

// image returns the VP8L or VP8 chunk payload.
func (p *payload) image() []byte { return p.buf[p.headroom:] }

// encodePayload codes src with c and returns its chunk payloads. interrupt,
// if not nil, is polled by the encoders (see Encoder.EncodeContext).
//
// headroom is the room left before the image payload in payload.buf, so
// that a still picture is framed in place, without a copy of its payload
// (container.FrameLossless, container.FrameLossy): the lossless payload
// always gets it, the lossy one only without alpha, whose file is
// assembled from two chunks (the headroom of payload tells which). The
// Encoder passes container.LosslessHeaderSize or
// container.LossyHeaderSize, as it has since v2.0; an animation's frames
// pass 0 (see encodeFrame).
//
// When encodePayload returns, by an error or a panic too, it has joined
// every goroutine it started, and src is no longer read: the alpha plane
// coded on a helper alongside the VP8 frame (ThreadLevel) reads src from
// that helper.
func encodePayload(src *payloadSource, c *Config, interrupt func() bool, headroom int) (payload, error) {
	if c.Lossless {
		buf, err := encodeLosslessPayload(src, c, interrupt, headroom)
		return payload{buf: buf, headroom: headroom}, err
	}
	return encodeLossyPayload(src, c, interrupt, headroom)
}

// encodeLosslessPayload returns headroom bytes followed by the VP8L payload
// of src.img, or of src.rows if it is set.
func encodeLosslessPayload(src *payloadSource, c *Config, interrupt func() bool, headroom int) ([]byte, error) {
	cfg := &vp8lenc.Config{
		Quality:         c.Quality,
		Method:          c.Method,
		Exact:           c.Exact,
		NearLossless:    c.NearLossless,
		UseDeltaPalette: c.UseDeltaPalette,
		LowMemory:       c.LowMemory,
		ThreadLevel:     c.ThreadLevel,
		ImageHint:       int(c.ImageHint),
		Interrupt:       interrupt,
	}
	if src.rows == nil {
		return vp8lenc.EncodeWithHeadroom(src.img, cfg, headroom)
	}
	var rc rowConverter
	rc.init(src.rows, src.bounds)
	w := src.bounds.Dx()
	row := pixPool.Get(4 * w)
	defer putPix(row)
	return vp8lenc.EncodeRowsWithHeadroom(w, src.bounds.Dy(), func(y int) []byte {
		rc.convertRow(row[:4*w], y)
		return row
	}, cfg, headroom)
}

// encodeLossyPayload is encodePayload for a lossy c: the VP8 payload of
// src.pic or src.img, after headroom bytes if the picture has no alpha,
// and the ALPH payload of its alpha samples if any is below 0xff.
func encodeLossyPayload(src *payloadSource, c *Config, interrupt func() bool, headroom int) (payload, error) {
	cfg := vp8enc.Config{
		Quality:         c.Quality,
		Method:          c.Method,
		ImageHint:       int(c.ImageHint),
		TargetSize:      c.TargetSize,
		TargetPSNR:      c.TargetPSNR,
		Pass:            c.Pass,
		Segments:        c.Segments,
		SNSStrength:     c.SNSStrength,
		FilterStrength:  c.FilterStrength,
		FilterSharpness: c.FilterSharpness,
		FilterType:      c.FilterType,
		Autofilter:      c.Autofilter,
		Preprocessing:   c.Preprocessing,
		Partitions:      c.Partitions,
		PartitionLimit:  c.PartitionLimit,
		EmulateJPEGSize: c.EmulateJPEGSize,
		ThreadLevel:     c.ThreadLevel,
		LowMemory:       c.LowMemory,
		Interrupt:       interrupt,
	}

	var (
		buf  []byte
		alph []byte
		err  error
	)
	w, h := src.bounds.Dx(), src.bounds.Dy()
	var (
		as       alphaSource // the alpha samples, if any is below 0xff
		hasAlpha bool
	)
	if src.pic != nil {
		if a := src.alpha; a != nil {
			as, hasAlpha = alphaSource{plane: a, w: w, h: h}, true
		}
	} else if hasTransparency(src.img) {
		as, hasAlpha = nrgbaAlpha(src.img), true
	}
	var at *alphaTask
	if hasAlpha {
		// The file is assembled from the ALPH and VP8 chunks: no room to
		// frame the VP8 payload in place.
		headroom = 0
		if c.ThreadLevel {
			// Like libwebp's alpha worker (thread_level > 0), code the
			// alpha plane concurrently with the VP8 frame when a helper
			// goroutine is available, leaving the frame the helpers its
			// passes take on a picture of this size.
			at = startAlpha(as, c, interrupt, vp8enc.WavefrontHelpers(w, h, &cfg))
		}
		if at != nil {
			// Joins the helper, which reads src, on every return path,
			// panics included.
			defer at.cancel()
			cfg.PassHelpers = &at.passHelpers
		} else if alph, err = alphaEncode(as, c, interrupt, alphaGates{}); err != nil {
			return payload{}, err
		}
	}
	if src.pic != nil {
		buf, err = vp8Encode(src.pic, &cfg, headroom)
	} else {
		dithering := vp8enc.DitheringFor(&vp8enc.Config{Quality: c.Quality, Preprocessing: c.Preprocessing})
		pic := vp8enc.FromNRGBADithered(src.img, c.UseSharpYUV || c.Preprocessing&4 != 0, c.Exact, dithering)
		buf, err = vp8Encode(pic, &cfg, headroom)
		pic.Release()
	}
	if at != nil {
		if err == nil {
			// The frame's slots are free for the alpha plane.
			at.frameDone()
		}
		// The sequential order codes the alpha plane first, so its errors
		// take precedence, except an interruption caused by the failure of
		// the VP8 frame.
		var aerr error
		alph, aerr = at.wait(err != nil)
		if aerr != nil && (err == nil || !interrupted(aerr)) {
			return payload{}, aerr
		}
	}
	if err != nil {
		return payload{}, err
	}
	return payload{buf: buf, headroom: headroom, alph: alph}, nil
}

// encodeFrame codes img, the rectangle of an animation's canvas that a
// frame changes (a sub-image of it), as encodePayload does for the
// Encoder, but without headroom: payload.image() is the VP8L or VP8 chunk
// payload of an ANMF frame, alone in its buffer. img is read only until
// encodeFrame returns, by an error or a panic too.
//
// The payloads are kept until the animation is written, so they take no
// more memory than their length (plus the rounding of the allocation):
// the buffer of the lossless encoder, sized from an estimate, is copied
// (a reslice would keep it alive) unless its spare capacity is a single
// byte, room for a padding byte. The VP8 payload has that one byte too,
// and the ALPH payload none.
func encodeFrame(img *image.NRGBA, c *Config, interrupt func() bool) (payload, error) {
	if !validDimensions(img.Rect) {
		return payload{}, fmt.Errorf("bad dimension %dx%d", img.Rect.Dx(), img.Rect.Dy())
	}
	src := payloadSource{img: img, bounds: img.Rect}
	p, err := encodePayload(&src, c, interrupt, 0)
	if err != nil {
		return payload{}, err
	}
	if c.Lossless && cap(p.buf) > len(p.buf)+1 {
		p.buf = slices.Clone(p.buf)
	}
	return p, nil
}
