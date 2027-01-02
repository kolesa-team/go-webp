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

// Package decoder decodes WebP images (lossy, lossless, with alpha) with a
// pure Go implementation that produces the same pixels as libwebp. A
// Decoder decodes a still picture, or the poster of an animation; an
// AnimationDecoder decodes every frame of an animation.
package decoder

import (
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
	"math"
	"os"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/ctxio"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/resample"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/internal/vp8"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// Decoder stores information to decode picture
type Decoder struct {
	data []byte
	// options is a copy of the caller's Options, taken by newDecoder
	// (the zero Options for nil).
	options  Options
	config   *Config
	features container.Features
	limits   Limits // options.Limits.Effective(), taken with config
	// background is the ANIM colour of an animation (GetFeatures), zero
	// for a still picture.
	background color.NRGBA
}

// statusError formats like v1 ("<prefix>: VP8_STATUS_...") and unwraps to
// the underlying error, usually a *status.Error, which carries the libwebp
// status code and a more detailed message. Its own StatusCode is the code
// its text shows, so that StatusCode and the text always agree.
type statusError struct {
	prefix string
	err    error
}

func (e *statusError) Error() string {
	code := status.CodeOf(e.err)
	if code == utils.Vp8StatusUserAbort {
		// Cancelled through a context: say why.
		return e.prefix + ": " + code.String() + ": " + e.err.Error()
	}
	if le, ok := errors.AsType[*LimitError](e.err); ok {
		// A limit: name it, and the field that raises it.
		return e.prefix + ": " + code.String() + ": " + le.Error()
	}
	return e.prefix + ": " + code.String()
}

func (e *statusError) Unwrap() error { return e.err }

// StatusCode returns the code that Error shows: that of the wrapped error,
// or VP8_STATUS_BITSTREAM_ERROR when it carries none (status.CodeOf).
func (e *statusError) StatusCode() utils.VP8StatusCode { return status.CodeOf(e.err) }

// NewDecoder reads the picture from r and checks its headers like
// GetFeatures; the Decode methods decode the pixels. It reads r to EOF, so
// bound the size of untrusted inputs (http.MaxBytesReader, io.LimitReader).
//
// Only an input that is not a valid WebP file may be read in part: when r
// delivers it in pieces (a network body, a bufio.Reader), reading stops as
// soon as the bytes read so far show it (a JPEG or PNG after its first 12
// bytes, a broken header soon after it), with the error that reading all of
// r would give, unless r would have failed later on. A regular file is
// read whole unless its first 12 bytes show it; an input already in memory
// (bytes.Reader, bytes.Buffer) is copied whole, then checked. To decode a
// []byte without copying it, use NewDecoderBytes.
func NewDecoder(r io.Reader, options *Options) (d *Decoder, err error) {
	// webp.DecodeContext and DecodeIntoContext pass their context inside
	// the reader.
	var ctx context.Context
	if cr, ok := r.(*ctxio.Reader); ok {
		ctx, r = cr.Ctx, cr.R
	}
	data, invalid, err := readAll(ctx, r)
	if err == nil {
		d, err = newDecoder(data, invalid, options)
	}
	if err != nil {
		// The Read that ended the input (with io.EOF, another error of r,
		// or bytes that show it invalid) may have raced with ctx: once ctx
		// is done, its error is the one returned, as readAll would have
		// returned it before that Read.
		if cerr := canceled(ctx); cerr != nil {
			err = cerr
		}
		if _, ok := err.(*abortError); ok {
			// Cancelled while reading: report it like a decode cancelled
			// later on.
			return nil, &statusError{prefix: "cannot decode picture", err: err}
		}
		return nil, err
	}
	return d, nil
}

// NewDecoderBytes is NewDecoder for a picture already in memory. It checks
// data like NewDecoder checks the bytes it reads, with the same errors, but
// the Decoder then uses data itself instead of a copy: NewDecoder copies
// its whole input, which is most of what a DecodeInto into a large enough
// image still allocates.
//
// The Decoder never writes to data (nor past its length), but reads it
// again on every decode (Decode, DecodeInto, DecodeYCbCr and their
// variants, Metadata, Animation, and the Next and NextContext calls of the
// AnimationDecoders that Animation makes), so data must not be modified
// while the Decoder is in use, until the last of these calls has returned
// (for an AnimationDecoder, until Release has returned or Next or
// NextContext has returned io.EOF or another error that fails it, see
// Animation); a change during a call is also a data race. DecodeInto does
// not write to data either when its dst shares memory with it: only the
// bytes of dst.Pix before data are used, and a new buffer is allocated if
// they are too few. Several Decoders may read the same data at once, on any
// goroutines. Once they are done, data may be reused, for example for the
// next picture: decoded images and metadata never share memory with data,
// and nothing but the Decoders and their AnimationDecoders refer to it.
func NewDecoderBytes(data []byte, options *Options) (*Decoder, error) {
	// The full slice expression keeps the Decoder off the spare capacity
	// of data, which the caller may be using.
	return newDecoder(data[:len(data):len(data)], nil, options)
}

// newDecoder returns the Decoder of data, checking it like GetFeatures.
// invalid is nil, or the error of container.GetFeatures on the whole input
// when readAll stopped reading it early (data is then the part read).
func newDecoder(data []byte, invalid error, options *Options) (d *Decoder, err error) {
	if len(data) == 0 {
		return nil, ErrEmptyInput
	}

	d = &Decoder{data: data}
	if options != nil {
		d.options = *options
	}

	if d.config, err = d.options.GetConfig(); err != nil {
		return nil, err
	}
	d.limits = d.options.Limits.Effective()

	// получаем WebPBitstreamFeatures
	if invalid == nil {
		d.features, invalid = container.GetFeatures(d.data)
	}
	if invalid != nil {
		return nil, &statusError{prefix: "cannot fetch features", err: invalid}
	}
	if d.features.HasAnimation {
		d.background = animBackground(d.data)
	}

	return d, nil
}

// animBackground returns the colour of the first ANIM chunk of data, which
// comes after VP8X: a walk of the whole input, which neither fails nor
// allocates. container.GetFeatures stops at VP8X on an animation, and so
// does the prefix that NewDecoder may stop reading at, so the colour is not
// one of its features.
func animBackground(data []byte) color.NRGBA {
	bg, _ := container.AnimBackground(data)
	return color.NRGBA{R: uint8(bg >> 16), G: uint8(bg >> 8), B: uint8(bg), A: uint8(bg >> 24)}
}

// readAll reads r to EOF. When the size is known in advance (bytes.Reader,
// bytes.Buffer, strings.Reader, regular files) the buffer is allocated once.
// Otherwise (bufio.Reader as used by image.Decode, network bodies) the size
// declared in the RIFF header is used only as a growth target: the first
// allocation is at most initialReadSize and the buffer then grows by at most
// readGrowth times the bytes actually received, so a short input with a
// lying header costs at most a few times its own size.
//
// Reading stops before EOF once the bytes read so far are enough for
// container.GetFeaturesPrefix to reject the input. invalid is then its
// error, which is the error of container.GetFeatures on the whole input, so
// that a stream that is not WebP is neither read nor buffered whole. An
// input already in memory (a reader with a Len method) is copied whole;
// the first 12 bytes of a regular file are read and checked before the
// buffer for the whole file is allocated.
//
// ctx (nil if reading cannot be cancelled) is checked before each Read and
// each allocation: once it is done, readAll returns its abortError without
// reading or allocating anything more.
func readAll(ctx context.Context, r io.Reader) (data []byte, invalid, err error) {
	const maxHint = 1 << 30
	n, file := 0, false
	switch v := r.(type) {
	case interface{ Len() int }:
		n = v.Len()
	case *os.File:
		if fi, err := v.Stat(); err == nil && fi.Mode().IsRegular() && fi.Size() < maxHint {
			n, file = int(fi.Size()), true
		}
	}
	if err := canceled(ctx); err != nil {
		return nil, nil, err
	}
	if !file && n > 0 && n < maxHint {
		// Already in memory: NewDecoder checks the copy next.
		return readFull(ctx, r, make([]byte, 0, n+1), n, riffHeaderSize)
	}
	// A file or a stream: read the RIFF header first, like io.ReadFull.
	var hdr [riffHeaderSize]byte
	m := 0
	var rerr error
	for m < len(hdr) && rerr == nil {
		if rerr = canceled(ctx); rerr == nil {
			var k int
			k, rerr = r.Read(hdr[m:])
			m += k
		}
	}
	if m < len(hdr) {
		// A short header is the whole input, also when r reports it with
		// io.ErrUnexpectedEOF (a gzip.Reader of a cut stream), as it was
		// when io.ReadFull read it.
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			return hdr[:m:m], nil, nil
		}
		return nil, nil, rerr
	}
	if err := canceled(ctx); err != nil {
		return nil, nil, err
	}
	riff := string(hdr[0:4]) == "RIFF" && string(hdr[8:12]) == "WEBP"
	riffSize := binary.LittleEndian.Uint32(hdr[4:])
	hint, size := 0, 0
	switch {
	case file:
		hint, size = n, n+1
	case riff:
		hint = int(min(int64(riffSize)+8, maxHint))
		fallthrough
	default:
		size = min(max(hint, riffHeaderSize), initialReadSize) + 1
	}
	// In a RIFF file chunks follow: a RIFF header whose size is in range
	// shows nothing more, so the checks start after the next Read. A RIFF
	// size out of range is checked at once, like any other header, which
	// may show that the input is not WebP (a JPEG, a PNG): before the
	// buffer is allocated, unless it is the whole input (see readFull). A
	// RIFF size out of range fails GetFeatures whatever follows, also when
	// these 12 bytes are the whole input.
	check := 2 * riffHeaderSize
	if riff && !container.ValidRIFFSize(riffSize) || !riff && hint != riffHeaderSize {
		_, done, ferr := container.GetFeaturesPrefix(hdr[:])
		switch {
		case !done:
		case ferr != nil:
			return hdr[:], ferr, nil
		default:
			check = math.MaxInt
		}
	}
	b := make([]byte, 0, size)
	b = append(b, hdr[:]...)
	return readFull(ctx, r, b, hint, check)
}

const (
	// riffHeaderSize is the size of the RIFF header ("RIFF", size, "WEBP").
	riffHeaderSize = 12
	// initialReadSize bounds the first allocation for readers of unknown size.
	initialReadSize = 64 << 10
	// readGrowth bounds each buffer growth relative to the bytes read so far.
	readGrowth = 4
)

// readFull appends the rest of r to b. hint is the expected total length
// (0 if unknown): growth aims at hint+1 so that a truthful header needs only
// a few allocations, but never exceeds readGrowth times the data received.
// One spare byte of capacity lets the final read observe io.EOF without
// growing the buffer.
//
// From len(b) >= check on, the bytes read so far go through
// container.GetFeaturesPrefix each time their length has doubled, until its
// result is final: the checks cost at most about two parses of the headers.
// None is made at len(b) == hint, where the input is presumably complete
// and NewDecoder checks all of it next.
func readFull(ctx context.Context, r io.Reader, b []byte, hint, check int) (data []byte, invalid, err error) {
	for {
		if len(b) >= check && len(b) != hint {
			_, done, ferr := container.GetFeaturesPrefix(b)
			switch {
			case !done:
				check = 2 * len(b)
			case ferr != nil:
				return b, ferr, nil
			default:
				// Valid headers: the rest is the image payload.
				check = math.MaxInt
			}
		}
		if err := canceled(ctx); err != nil {
			return b, nil, err
		}
		if len(b) == cap(b) {
			want := 2 * cap(b)
			if hint >= len(b) {
				want = min(hint+1, readGrowth*len(b))
			}
			nb := make([]byte, len(b), max(want, len(b)+512))
			copy(nb, b)
			b = nb
			// The allocation may have taken a while.
			if err := canceled(ctx); err != nil {
				return b, nil, err
			}
		}
		m, err := r.Read(b[len(b):cap(b)])
		b = b[:len(b)+m]
		if err == io.EOF {
			return b, nil, nil
		}
		if err != nil {
			return b, nil, err
		}
	}
}

// Decode decodes the picture into a new *image.NRGBA. To decode many
// pictures, use DecodeInto with one image for all of them: the output is
// nearly all of a decode's memory (4 bytes per pixel), and reusing it
// removes most of the garbage collector's work.
//
// Decode fails with an error that wraps a *LimitError (see LimitError),
// before allocating pixels, when the area of the input (the frame of a
// still picture, the canvas of an animation) exceeds
// Options.Limits.MaxPixels; DecodeConfig still reports that size.
//
// For an animated file it returns the poster (since v2.3.0; up to v2.2.x it
// failed with VP8_STATUS_UNSUPPORTED_FEATURE): the first frame placed at its
// offset on a transparent black image of the canvas size, which is the first
// image of libwebp's WebPAnimDecoder (MODE_RGBA). The poster fails exactly
// when WebPAnimDecoderNew or the decoding of the first frame fails, or when
// the canvas exceeds Options.Limits.MaxPixels; MaxFrames and MaxTotalPixels
// do not apply to it, and its memory does not depend on the number of frames.
// Like libwebp, it checks the chunk layout, the bitstream headers and the
// bounds of every frame, and needs the whole file; the compressed data of
// later frames is not read, so damage there does not matter. With Crop,
// damage outside the cropped area may go unnoticed, as for still pictures.
// Crop, Scale and Flip apply to the canvas, the other options to the first
// frame. For an animated file HasAlpha is the VP8X flag only: the poster may
// have transparent pixels around the first frame even when it is false.
// GetFeatures().HasAnimation tells animated files apart. DecodeYCbCr and
// DecodeNYCbCrA refuse animated files with VP8_STATUS_UNSUPPORTED_FEATURE,
// since v2.3.0 also a truncated or damaged one, which they refused with the
// container's status code before.
func (d *Decoder) Decode() (image.Image, error) {
	img, err := d.decode(call{})
	if err != nil {
		return nil, &statusError{prefix: "cannot decode picture", err: err}
	}
	return img, nil
}

// call holds the per-call arguments of the Decode variants.
type call struct {
	// dst lends its pixel memory to the output image (DecodeInto); nil
	// allocates a new image.
	dst *image.NRGBA
	// ctx cancels the decode (DecodeContext); nil if it cannot be
	// cancelled.
	ctx context.Context
	// codecs, if not nil, is the working memory of the codecs, which an
	// AnimationDecoder keeps from frame to frame; nil to take it from
	// the pools.
	codecs *codecState
}

func (d *Decoder) decode(c call) (*image.NRGBA, error) {
	if err := canceled(c.ctx); err != nil {
		return nil, err
	}
	if d.features.HasAnimation {
		// The poster. The canvas of an animation is checked right after
		// VP8X, before the demuxer and any allocation. container.Parse is
		// not for animations: it walks the rest of the file and refuses
		// some that libwebp's demuxer accepts (bytes after the RIFF
		// chunk).
		if err := d.checkPixels(d.features.Width, d.features.Height); err != nil {
			return nil, err
		}
		return d.decodePoster(c)
	}
	parsed, err := container.Parse(d.data)
	if err != nil {
		return nil, err
	}
	// The frame of a still picture, once container.Parse has validated
	// its headers: before any pixel memory.
	if err := d.checkPixels(parsed.Width, parsed.Height); err != nil {
		return nil, err
	}
	if parsed.VP8L != nil {
		return d.decodeLossless(parsed, c)
	}
	return d.decodeLossy(parsed, c)
}

// GetFeatures returns the features of the picture: its size (the canvas of
// an animation), alpha, animation and format, and for an animation the
// background colour of its ANIM chunk.
func (d *Decoder) GetFeatures() utils.BitstreamFeatures {
	return utils.BitstreamFeatures{
		Width:        d.features.Width,
		Height:       d.features.Height,
		HasAlpha:     d.features.HasAlpha,
		HasAnimation: d.features.HasAnimation,
		Format:       d.features.Format,
		Background:   d.background,
	}
}

func (d *Decoder) decodeLossless(parsed *container.Image, cl call) (*image.NRGBA, error) {
	c := d.config
	p := pipeline.Params{
		SrcW:        parsed.Width,
		SrcH:        parsed.Height,
		Flip:        c.Flip,
		Premultiply: true,
		Dst:         cl.dst,
	}
	if c.UseCropping {
		p.Crop = image.Rect(c.CropLeft, c.CropTop, c.CropLeft+c.CropWidth, c.CropTop+c.CropHeight)
	}
	if c.UseScaling {
		p.ScaleW, p.ScaleH = c.ScaledWidth, c.ScaledHeight
	}
	sink, result, err := pipeline.NewSink(p)
	if err != nil {
		return nil, err
	}
	if err := decodeFrame(parsed, sink, c, cl); err != nil {
		return nil, err
	}
	return result(), nil
}

// lossyCrop returns the area of a lossy w x h still picture that the
// options of d decode: the whole picture without Crop, or the Crop with
// its corner rounded down to even coordinates, as libwebp rounds it,
// which fails with VP8_STATUS_INVALID_PARAM if it is not inside the
// picture.
func (d *Decoder) lossyCrop(w, h int) (image.Rectangle, error) {
	c := d.config
	if !c.UseCropping {
		return image.Rect(0, 0, w, h), nil
	}
	crop := pipeline.SnapCropForYUV(image.Rect(c.CropLeft, c.CropTop, c.CropLeft+c.CropWidth, c.CropTop+c.CropHeight))
	if crop.Empty() || crop.Min.X < 0 || crop.Min.Y < 0 || crop.Max.X > w || crop.Max.Y > h {
		return image.Rectangle{}, status.InvalidParam("crop rectangle outside of the frame")
	}
	return crop, nil
}

// scaledPlanes returns the pipeline.Params.YUVPlanes of a lossy picture
// that decodeLossy scales: the VP8 decoder hands it 3 planes, Y'CbCr, or
// 4 with an ALPH chunk.
func scaledPlanes(parsed *container.Image) int {
	if parsed.ALPH != nil {
		return 4
	}
	return 3
}

func (d *Decoder) decodeLossy(parsed *container.Image, cl call) (*image.NRGBA, error) {
	c := d.config
	w, h := parsed.Width, parsed.Height

	crop, err := d.lossyCrop(w, h)
	if err != nil {
		return nil, err
	}
	cw, ch := crop.Dx(), crop.Dy()

	var sw, sh int
	bypass := c.BypassFiltering
	if c.UseScaling {
		var ok bool
		if sw, sh, ok = resample.ScaledDimensions(cw, ch, c.ScaledWidth, c.ScaledHeight); !ok {
			return nil, status.InvalidParam("invalid scaled dimensions")
		}
		// libwebp (WebPIoInitFromOptions) skips the loop filter for large
		// downscaling ratios.
		if sw < w*3/4 && sh < h*3/4 {
			bypass = true
		}
	}
	p := pipeline.Params{SrcW: cw, SrcH: ch, ScaleW: sw, ScaleH: sh, Flip: c.Flip, Dst: cl.dst}
	if c.UseScaling {
		// The rows go to CommitYUV (below), so NewSink can refuse the
		// plane rescalers before it allocates anything.
		p.YUVPlanes = scaledPlanes(parsed)
	}
	sink, result, err := pipeline.NewSink(p)
	if err != nil {
		return nil, err
	}

	if !c.UseScaling && cw == w && ch == h {
		// The whole frame, as for the frames of an animation.
		if err := decodeFrame(parsed, sink, c, cl); err != nil {
			return nil, err
		}
		return result(), nil
	}

	// A crop or a scaled output: only the macroblocks of the crop are
	// decoded, and scaling resamples the Y'CbCr planes, like libwebp.
	opts := vp8.Options{
		BypassFiltering:   bypass,
		NoFancyUpsampling: c.NoFancyUpsampling,
		DitheringStrength: c.DitheringStrength,
		UseThreads:        c.UseThreads,
	}
	// The alpha plane is decoded incrementally, as in decodeFrame.
	var la *lazyAlpha
	if parsed.ALPH != nil {
		la = newLazyAlpha(parsed.ALPH, w, h, crop, c, nil)
		defer la.release()
		opts.Alpha = la.get
	}

	if c.UseScaling {
		ys, ok := sink.(pipeline.YUVSink)
		if !ok {
			return nil, status.InvalidParam("scaling sink does not accept YUV")
		}
		ad := &yuvAdapter{sink: ys, alpha: la, top: crop.Min.Y, left: crop.Min.X, alphaStride: w, ctx: cl.ctx}
		opts.Alpha = nil
		err = vp8.DecodeYUV(parsed.VP8, &opts, &crop, ad)
	} else {
		err = vp8.DecodeRegion(parsed.VP8, nil, &opts, crop, cl.wrap(sink))
	}
	if err != nil {
		return nil, err
	}
	return result(), nil
}

// yuvAdapter forwards the Y'CbCr rows of the VP8 decoder (and the matching
// alpha rows) to a scaling sink, which rescales the planes separately like
// libwebp.
type yuvAdapter struct {
	sink        pipeline.YUVSink
	alpha       *lazyAlpha // nil for opaque images
	top, left   int        // crop origin in the alpha plane
	alphaStride int
	ctx         context.Context // DecodeContext, may be nil
}

func (a *yuvAdapter) PutYUV(y, n int, ys []byte, yStride int, us, vs []byte, uvStride int) error {
	if err := canceled(a.ctx); err != nil {
		return err
	}
	var ap []byte
	if a.alpha != nil {
		plane, base, err := a.alpha.get(a.top+y, a.top+y+n)
		if err != nil {
			return err
		}
		ap = plane[(a.top+y-base)*a.alphaStride+a.left:]
	}
	return a.sink.CommitYUV(y, n, ys, yStride, us, vs, uvStride, ap, a.alphaStride)
}

func (a *yuvAdapter) NeedRows() int { return a.sink.NeedRows() }
