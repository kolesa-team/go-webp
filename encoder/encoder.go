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

// Package encoder encodes images to WebP, lossy (VP8) or lossless (VP8L),
// with a pure Go implementation of libwebp's encoders.
package encoder

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"sync"
	"sync/atomic"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/oneshot"
	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
	"github.com/kolesa-team/go-webp/v2/internal/vp8lenc"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// maxDimension is the largest width or height of a WebP image.
const maxDimension = 16383

// ErrReleased is returned by Encode and EncodeContext when they are called
// after Release.
var ErrReleased = errors.New("encoder: Encode called after Release")

// Encoder stores information to encode image
type Encoder struct {
	// options is the caller's: Encode reads none of it, and Options.Metadata
	// in particular only from the copy in snap.
	options *Options
	config  *Config
	// img is the picture to encode. Like v1 (which imported the source into
	// a WebPPicture in NewEncoder), it is a snapshot taken by NewEncoder,
	// except for an *image.NRGBA source, which is used in place (v1 shared
	// its pixels too): changes made to any other source after NewEncoder
	// do not affect Encode.
	img *image.NRGBA
	// pic is set instead of img for *image.YCbCr and *image.NYCbCrA
	// sources encoded lossy: they are converted in NewEncoder straight to
	// the encoder's YUV 4:2:0 (cheaper than going through NRGBA, which
	// Encode would convert to YUV every time; see importNYCbCrA). The
	// alpha plane of an *image.NYCbCrA, if any, is in snap.
	pic *vp8enc.Picture
	// src is set instead of img for the source of a lossless one-shot
	// encode (webp.Encode, webp.EncodeContext; see oneshot.Source) that is
	// not an *image.NRGBA: the encode converts it a row at a time straight
	// into the lossless encoder's working image, which a snapshot would
	// only be copied into. A 12 MP encode then holds one 48 MB copy of
	// the picture instead of two.
	src image.Image
	// bounds of the source image
	bounds image.Rectangle

	// mu is held for reading by every encode and for writing by Release,
	// which therefore waits for the encodes in progress.
	mu       sync.RWMutex
	released bool
	// snap is the pooled storage of the snapshot (img's pixels, or pic and
	// its alpha plane), if any, and the copy of Options.Metadata, if it
	// has a chunk: a picture that is not copied (an *image.NRGBA, or the
	// source of a one-shot lossless encode) has a snapshot only for that
	// copy. Release hands the storage back to the pools and drops the copy;
	// if Release is never called, it is ordinary garbage once the Encoder
	// is unreachable. Slices live here, behind a pointer, and not in the
	// Encoder itself, so that Encoder values stay comparable, as they were
	// up to v2.0.3.
	snap *snapshot
}

// snapshot is the pooled storage of an Encoder's copy of its source, and
// its copy of Options.Metadata.
//
// Up to v2.0.2 a runtime.AddCleanup cleanup on the Encoder also handed it
// back to the pools once the Encoder was unreachable, as a safety net for
// code that never calls Release. That net made such code's heap grow
// without bound: a cleanup's argument (the snapshot) is a GC root until the
// cleanup has run, so the collection that finds an Encoder unreachable
// still marks its snapshot. Every snapshot made in a cycle counted as live
// heap, on top of the pools' contents, and the heap goal rose by about the
// pools' contents at each collection (a finalizer on the snapshot does the
// same). NewEncoder without Release on a 256x256 picture reached about
// 8 GiB of heap within 8 s, against a few MiB without the net. Cleanups
// could also stay queued after a GOMAXPROCS decrease (golang/go#83361).
// Without the net, a snapshot that is not released is collected like any
// other memory, as v1's were.
type snapshot struct {
	pix []byte          // storage of Encoder.img, from pooledNRGBA
	pic *vp8enc.Picture // Encoder.pic, from vp8enc.FromYCbCr
	// alpha is the snapshot of an *image.NYCbCrA's alpha plane that goes
	// with pic, Dx() bytes per row, from planePool; nil if every sample is
	// 0xff.
	alpha []byte
	// meta is NewEncoder's copy of Options.Metadata, the bytes and not
	// only the slices, so that the caller may change or reuse them; nil if
	// Options.Metadata has no chunk. (A pointer keeps the snapshot of the
	// pictures without metadata at its size.)
	meta *utils.Metadata
}

func (s *snapshot) release() {
	putPix(s.pix)
	s.pix = nil
	s.pic.Release()
	s.pic = nil
	planePool.Put(s.alpha)
	s.alpha = nil
	s.meta = nil
	snapshotsReleased.Add(1)
}

// snapshotsReleased counts the snapshots handed back by Release, for the
// tests.
var snapshotsReleased atomic.Int64

// NewEncoder return new encoder instance
//
// NewEncoder copies the bytes of options.Metadata. Metadata that no WebP
// file can hold, whatever the picture (chunks over the 4 GiB RIFF size
// limit, or over math.MaxInt bytes on 32-bit platforms), makes NewEncoder
// fail before it copies anything; a file that is too large only with the
// picture is reported by Encode.
func NewEncoder(src image.Image, options *Options) (e *Encoder, err error) {
	var config *Config

	if options == nil {
		options, _ = NewLossyEncoderOptions(PresetDefault, 75)
	}
	if config, err = options.GetConfig(); err != nil {
		return nil, err
	}
	oneShot := false
	if s, ok := src.(oneshot.Source); ok {
		src, oneShot = s.Image, true
	}
	if src == nil {
		return nil, errors.New("cannot encode webppicture: nil image")
	}
	meta := options.Metadata
	if !hasChunk(meta) {
		meta = nil
	} else if err = container.CheckMetadata(meta); err != nil {
		// No file can hold these chunks: more than the RIFF size limit,
		// or, on 32-bit platforms, more than math.MaxInt bytes, which
		// could not even be copied. Encode would report the same error
		// for every picture; report it before copying anything.
		return nil, &encodeError{err}
	}

	e = &Encoder{options: options, config: config, bounds: src.Bounds()}
	if !validDimensions(e.bounds) {
		// Reported by Encode, as libwebp's WebPEncode does; skip converting
		// a picture that cannot be encoded.
		return e, nil
	}

	// The snapshot's storage comes from pools. Encode does not consume it
	// (Encode may be called several times); Release returns it.
	s := &snapshot{}
	if v, ok := src.(*image.NRGBA); ok {
		e.img = v
	} else if ycc, ok := src.(*image.YCbCr); ok && !config.Lossless {
		e.pic = vp8enc.FromYCbCr(ycc)
		s.pic = e.pic
	} else if nycca, ok := src.(*image.NYCbCrA); ok && !config.Lossless {
		e.pic, s.alpha = importNYCbCrA(nycca, config.Exact)
		s.pic = e.pic
	} else if oneShot && config.Lossless {
		e.src = src
	} else {
		e.img, s.pix = pooledNRGBA(e.bounds.Dx(), e.bounds.Dy())
		convertNRGBA(e.img, src)
	}
	if meta != nil {
		s.meta = copyMetadata(meta)
	}
	if s.pix != nil || s.pic != nil || s.meta != nil {
		e.snap = s
	}
	return e, nil
}

// hasChunk reports whether m has a metadata chunk to write: a non-empty
// slice. (The lengths are not added: on 32-bit platforms, slices that
// alias each other can add up to more than math.MaxInt.)
func hasChunk(m *utils.Metadata) bool {
	return m != nil && (len(m.ICCProfile) > 0 || len(m.EXIF) > 0 || len(m.XMP) > 0)
}

// copyMetadata returns a copy of m, whose bytes are copied into a single
// buffer. m must have passed container.CheckMetadata, so that the sum of
// its lengths fits in an int.
func copyMetadata(m *utils.Metadata) *utils.Metadata {
	buf := make([]byte, 0, len(m.ICCProfile)+len(m.EXIF)+len(m.XMP))
	part := func(p []byte) []byte {
		if len(p) == 0 {
			return nil
		}
		start := len(buf)
		buf = append(buf, p...)
		return buf[start:len(buf):len(buf)]
	}
	return &utils.Metadata{ICCProfile: part(m.ICCProfile), EXIF: part(m.EXIF), XMP: part(m.XMP)}
}

func validDimensions(r image.Rectangle) bool {
	w, h := r.Dx(), r.Dy()
	return w > 0 && h > 0 && w <= maxDimension && h <= maxDimension
}

// Encode picture and flush to io.Writer
func (e *Encoder) Encode(w io.Writer) error {
	out, err := e.encode(nil)
	if err != nil {
		return err
	}
	_, err = w.Write(out)
	return err
}

// EncodeContext is Encode, but gives up when ctx is done: the encoders
// check ctx about once per macroblock row (lossy) and between their passes
// and search rows (lossless), stop together with their helper goroutines,
// and EncodeContext returns ctx.Err() (not wrapped). Nothing is written to
// w unless ctx is still not done once the file is complete. Converting the
// source picture, which NewEncoder does, is not covered.
func (e *Encoder) EncodeContext(ctx context.Context, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var interrupt func() bool
	if ctx.Done() != nil { // nil for contexts that can never be canceled
		interrupt = func() bool { return ctx.Err() != nil }
	}
	out, err := e.encode(interrupt)
	if cerr := ctx.Err(); cerr != nil && (err == nil || interrupted(err)) {
		return cerr
	}
	if err != nil {
		return err
	}
	_, err = w.Write(out)
	return err
}

// Release hands the Encoder's copy of its source picture back to internal
// pools, so that later encodes can reuse the memory, and drops its copy of
// Options.Metadata. The pools keep the copy of the picture within the
// budget set by SetBufferLimit only (a copy that does not fit is left to
// the garbage collector at once), and ReleaseBuffers drops it. Encode and
// EncodeContext return ErrReleased afterwards. Release waits for the
// encodes in progress on other goroutines; calling it again does nothing.
//
// Calling Release is optional: otherwise the garbage collector reclaims the
// copy like any other memory once the Encoder is unreachable, as with v1,
// which had no Release; only Release lets later encodes reuse it.
func (e *Encoder) Release() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.released {
		return
	}
	e.released = true
	if e.snap != nil {
		e.snap.release()
		e.snap = nil
	}
	e.img, e.pic, e.src = nil, nil, nil
}

// encode returns the WebP file. interrupt, if not nil, is polled by the
// encoders (see EncodeContext).
func (e *Encoder) encode(interrupt func() bool) ([]byte, error) {
	// The read lock, held until the snapshot is no longer used, makes
	// Release wait for this encode before it hands the storage back.
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.released {
		return nil, ErrReleased
	}
	if !validDimensions(e.bounds) {
		return nil, &encodeError{fmt.Errorf("bad dimension %dx%d", e.bounds.Dx(), e.bounds.Dy())}
	}

	var (
		out []byte
		err error
	)
	if e.config.Lossless {
		out, err = e.encodeLossless(interrupt)
	} else {
		out, err = e.encodeLossy(interrupt)
	}
	if err != nil {
		return nil, &encodeError{err}
	}
	return out, nil
}

// interrupted reports whether err comes from an encoder that stopped
// because its interrupt hook asked it to.
func interrupted(err error) bool {
	return errors.Is(err, vp8enc.ErrInterrupted) || errors.Is(err, vp8lenc.ErrInterrupted) ||
		errors.Is(err, errAlphaInterrupted)
}

// encodeError reports an encoding failure with exactly v1's message,
// "cannot encode webppicture" (v1 returned it for every libwebp failure),
// and unwraps to the detailed cause.
type encodeError struct{ err error }

func (e *encodeError) Error() string { return "cannot encode webppicture" }

func (e *encodeError) Unwrap() error { return e.err }

// sliceWriter collects the container output in a single, pre-sized buffer,
// so that the destination io.Writer receives exactly one Write call.
type sliceWriter struct{ b []byte }

func (s *sliceWriter) Write(p []byte) (int, error) {
	s.b = append(s.b, p...)
	return len(p), nil
}

func (e *Encoder) encodeLossless(interrupt func() bool) ([]byte, error) {
	c := e.config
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
	var (
		buf []byte
		err error
	)
	if e.src != nil {
		var rc rowConverter
		rc.init(e.src, e.bounds)
		w := e.bounds.Dx()
		row := pixPool.Get(4 * w)
		defer putPix(row)
		buf, err = vp8lenc.EncodeRowsWithHeadroom(w, e.bounds.Dy(), func(y int) []byte {
			rc.convertRow(row[:4*w], y)
			return row
		}, cfg, container.LosslessHeaderSize)
	} else {
		buf, err = vp8lenc.EncodeWithHeadroom(e.img, cfg, container.LosslessHeaderSize)
	}
	if err != nil {
		return nil, err
	}
	return e.file(buf, container.LosslessHeaderSize, nil)
}

func (e *Encoder) encodeLossy(interrupt func() bool) ([]byte, error) {
	c := e.config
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
		payload []byte
		alph    []byte
		err     error
	)
	// Without alpha the file is a simple one: the VP8 payload is written
	// after room for the RIFF and chunk headers, which are then filled in
	// place instead of copying the payload into a new buffer.
	headroom := container.LossyHeaderSize
	var (
		src      alphaSource // the alpha samples, if any is below 0xff
		hasAlpha bool
	)
	if e.pic != nil {
		// e.snap holds e.pic, so it is set too.
		if a := e.snap.alpha; a != nil {
			src, hasAlpha = alphaSource{plane: a, w: e.bounds.Dx(), h: e.bounds.Dy()}, true
		}
	} else if hasTransparency(e.img) {
		src, hasAlpha = nrgbaAlpha(e.img), true
	}
	var at *alphaTask
	if hasAlpha {
		headroom = 0
		if c.ThreadLevel {
			// Like libwebp's alpha worker (thread_level > 0), code the
			// alpha plane concurrently with the VP8 frame when a helper
			// goroutine is available.
			at = startAlpha(src, c, interrupt, vp8enc.WavefrontHelpers(e.bounds.Dx(), e.bounds.Dy(), &cfg))
		}
		if at != nil {
			// Joins the helper on every return path, panics included.
			defer at.cancel()
			cfg.PassHelpers = &at.passHelpers
		} else if alph, err = alphaEncode(src, c, interrupt, alphaGates{}); err != nil {
			return nil, err
		}
	}
	if e.pic != nil {
		payload, err = vp8Encode(e.pic, &cfg, headroom)
	} else {
		dithering := vp8enc.DitheringFor(&vp8enc.Config{Quality: c.Quality, Preprocessing: c.Preprocessing})
		pic := vp8enc.FromNRGBADithered(e.img, c.UseSharpYUV || c.Preprocessing&4 != 0, c.Exact, dithering)
		payload, err = vp8Encode(pic, &cfg, headroom)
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
			return nil, aerr
		}
	}
	if err != nil {
		return nil, err
	}
	return e.file(payload, headroom, alph)
}

// file returns the WebP file of the coded picture: buf is headroom bytes
// of headroom followed by the VP8L or VP8 payload, and alph the ALPH
// payload of a lossy picture with alpha, whose buf has no headroom.
//
// Without metadata the file is written as up to v2.1.0, by one of three
// exits: VP8L and VP8 without alpha are framed in place, in the headroom,
// and VP8 with alpha is assembled into a new buffer. With metadata, the
// one branch taken before them, every file is assembled into a buffer of
// its exact size, which costs one copy of the payloads.
func (e *Encoder) file(buf []byte, headroom int, alph []byte) ([]byte, error) {
	lossless := e.config.Lossless
	if s := e.snap; s != nil && s.meta != nil {
		still := container.Still{
			Width:    e.bounds.Dx(),
			Height:   e.bounds.Dy(),
			Lossless: lossless,
			Image:    buf[headroom:],
			ALPH:     alph,
		}
		n, err := container.ExtendedSize(&still, s.meta)
		if err != nil {
			return nil, err
		}
		sw := sliceWriter{b: make([]byte, 0, n)}
		if err := container.WriteExtended(&sw, &still, s.meta); err != nil {
			return nil, err
		}
		return sw.b, nil
	}
	switch {
	case lossless:
		// The payload was written after LosslessHeaderSize bytes of
		// headroom: add the RIFF headers in place instead of copying it.
		return container.FrameLossless(buf)
	case headroom > 0:
		return container.FrameLossy(buf)
	}
	sw := sliceWriter{b: make([]byte, 0, len(buf)+len(alph)+64)}
	if err := container.WriteLossy(&sw, e.bounds.Dx(), e.bounds.Dy(), buf, alph); err != nil {
		return nil, err
	}
	return sw.b, nil
}
