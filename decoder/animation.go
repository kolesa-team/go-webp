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

package decoder

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"math"
	"strconv"
	"time"

	"github.com/kolesa-team/go-webp/v2/internal/alpha"
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/resample"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/internal/vp8l"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// ErrReleased is returned by Next and NextContext of a released
// AnimationDecoder (since v2.3.0). It carries no status code.
var ErrReleased = errors.New("decoder: AnimationDecoder used after Release")

// AnimationInfo describes the file from its chunk headers alone (since
// v2.3.0). For a still picture: FrameCount 1, LoopCount 1 and Background
// zero whatever the file holds (libwebp reports an ANIM chunk placed after
// the image, and otherwise loop 1 and opaque white), and Duration 0.
type AnimationInfo struct {
	CanvasWidth, CanvasHeight int // as DecodeConfig reports
	Width, Height             int // of the images Next returns (after Crop, Scale)
	FrameCount                int
	// LoopCount is the number of plays, from the ANIM chunk; 0 means
	// forever. image/gif counts repetitions instead: LoopCount n > 1 is
	// gif.GIF.LoopCount n-1, 1 is -1, and 0 is 0.
	LoopCount int
	// Background is the ANIM colour, as in GetFeatures: a hint for viewers.
	// Frames are composited on transparent black, as libwebp does.
	Background color.NRGBA
	// Duration is the sum of the frame durations. It does not overflow
	// past 2^31-1 ms as the C int timestamps of libwebp do: it saturates
	// at the maximum time.Duration, reachable only with MaxFrames far
	// above its default or NoLimit.
	Duration time.Duration
}

// FrameInfo describes the image returned by Next (since v2.3.0). Fields
// may be added. For a still picture it is Index 0, Start 0, Duration 0 and
// the whole picture as Rect.
type FrameInfo struct {
	Index int // 0 for the first frame
	// Start is the sum of the durations of the earlier frames, saturated
	// like AnimationInfo.Duration. Start+Duration is the timestamp that
	// libwebp's WebPAnimDecoderGetNext returns with the frame (its end),
	// up to 2^31-1 ms (about 24.8 days, which 129 frames of the longest
	// duration pass): beyond, libwebp's C int timestamp overflows, while
	// Start keeps counting.
	Start time.Duration
	// Duration is the frame's duration from its ANMF chunk, in whole
	// milliseconds below 2^24, possibly 0.
	Duration time.Duration
	// Rect is the canvas area of the frame's bitstream: the ANMF offset and the
	// bitstream size (not the ANMF size fields), before Crop and Scale.
	Rect image.Rectangle
}

// AnimationDecoder decodes the frames of an animated WebP one at a time,
// composited on a single canvas (since v2.3.0). Its first image is the
// poster that Decode returns with the same options. Its pixel memory does
// not depend on the number of frames: one canvas (the size of Crop), and
// one more image with Scale or Flip. It is not safe for concurrent use.
// The webp package and image.Decode return the poster at most (see package
// webp).
//
// How its images compare with libwebp 1.6.0 depends on the options:
//
//   - Exact, against libwebp itself: with the default options, also with
//     UseThreads (which changes no pixel), the images of an animated file
//     within the Limits are those of WebPAnimDecoder in MODE_RGBA, byte
//     for byte, including the RGB of fully transparent pixels. With the
//     default options but NoLimit in every field of Limits, it refuses the
//     same animated files as WebPAnimDecoderNew and fails at the same frame
//     as WebPAnimDecoderGetNext (on 32-bit targets and wasm, see also
//     Animation). Still pictures follow Decode instead (see below).
//   - Composed of parts that are each exact: BypassFiltering,
//     NoFancyUpsampling, DitheringStrength and AlphaDitheringStrength apply
//     to the decode of each frame, which is then WebPDecode of the frame's
//     bitstream with that option, composited as by WebPAnimDecoder. The
//     dithering starts its random sequence again at every frame, as
//     separate WebPDecode calls do. WebPAnimDecoder, whose options lack
//     them, gives the same images when they are set in its decoder config.
//   - Defined by go-webp and checked against dwebp: Crop, Scale and Flip
//     apply to the composited canvas, never to a frame, and give what
//     dwebp -crop, -scale and -flip make of a lossless copy of the canvas
//     (cwebp -lossless -exact), byte for byte: Scale resamples
//     premultiplied RGBA with libwebp's portable C rescaler, also where
//     its 32-bit sums overflow (see Options). Crop is the exact rectangle
//     of the canvas, and lossy frames are decoded at their own size:
//     unlike a lossy still picture, the crop is not rounded to even
//     coordinates, Scale does not work on Y'CbCr, and the loop filter is
//     not skipped when scaling down. An animation of one lossy frame,
//     cropped or scaled, can thus differ from the same picture decoded as
//     a still. A frame that does not reach the Crop is not decoded (its
//     headers are still read), so with Crop the damaged data of such a
//     frame goes unnoticed where WebPAnimDecoder, and Next without Crop,
//     fail at that frame.
//
// Timestamps (FrameInfo.Start, AnimationInfo.Duration) count in int64 and
// do not overflow where libwebp's do, past 2^31-1 ms.
//
// A still picture is one frame, equal to the image of Decode with the same
// options (with Decode's rules for Crop and Scale of lossy pictures) and with
// the same verdict and limit checks (MaxPixels only): header and limit
// errors are returned by Animation and NewAnimationDecoder, bitstream errors
// by Next. libwebp's WebPAnimDecoder differs on still pictures: it drops the
// ALPH chunk when the VP8X alpha flag is unset and rejects a few files that
// WebPDecode accepts.
type AnimationDecoder struct {
	info AnimationInfo
	// meta holds the copies of the metadata chunks taken by Animation.
	meta utils.Metadata

	// still is the Decoder of a still picture, with the options of
	// Animation, until its frame is returned; nil for an animation.
	still *Decoder
	// comp composes the frames of an animation; nil for a still picture.
	comp *animCompositor
	// cfg holds the codec options of the frames.
	cfg *Config
	// render is the transformation of the canvas into the image returned
	// (Scale, Flip), with SrcW and SrcH the size of the canvas (the
	// crop); render.SrcW is 0 when the canvas itself is returned.
	render pipeline.Params
	// out is the last image of render, whose memory the next one reuses.
	out *image.NRGBA
	// codecs is the working memory of the codecs, kept from one frame to
	// the next.
	codecs codecState

	// err, once set, is returned by every Next: io.EOF after the last
	// frame, the error of a frame that failed, or ErrReleased.
	err error
}

// NewAnimationDecoder is NewDecoder(r, options) followed by Animation(nil)
// (since v2.3.0). It reads r like NewDecoder: to EOF, so bound the size of
// untrusted input (http.MaxBytesReader, io.LimitReader). An input that
// cannot be WebP is read only until that shows, with NewDecoder's error; a
// reader with a Len method is copied whole. An animated file whose headers
// are valid is read to EOF whatever its canvas size: the limits are checked
// after reading (NewDecoder applies none). Its errors are those of
// NewDecoder first (the reader's, an empty input, a negative field of
// Limits, the headers), then those of Animation (the options, then the frame
// headers and the limits).
//
// There is no NewAnimationDecoderBytes and no variant with a context. For
// data already in memory, or to bound the read by a context, read the input
// yourself, bounded in size and time, then use NewDecoderBytes, Animation
// and NextContext.
func NewAnimationDecoder(r io.Reader, options *Options) (*AnimationDecoder, error) {
	d, err := NewDecoder(r, options)
	if err != nil {
		return nil, err
	}
	return d.Animation(nil)
}

// Animation returns an AnimationDecoder for d's input without copying it
// (since v2.3.0). A nil options means the options d was created with, as
// NewDecoder or NewDecoderBytes copied them.
//
// An animated file is parsed like libwebp's WebPAnimDecoderNew: MaxPixels is
// checked against the canvas right after VP8X, then the frames are validated
// one by one, with MaxFrames and MaxTotalPixels checked as it goes. A still
// picture is accepted as one frame and gets exactly Decode's checks.
// Animation decodes no pixels and allocates no canvas. It fails with
// VP8_STATUS_INVALID_PARAM if exactly one Scale size or exactly one Crop size
// is set, a size is negative, or a field of Limits is negative other than
// NoLimit, for still pictures too, and if Crop is not inside the canvas of
// an animation; the Crop of a still picture gets Decode's check (after its
// headers and MaxPixels, the corner of a lossy picture rounded down to
// even). It fails with VP8_STATUS_OUT_OF_MEMORY, as Decode does, if the
// canvas or the output exceeds the allocation cap; on 32-bit targets and
// wasm also if the canvas, the output of Scale or Flip and the working
// memory of the frames exceed it together, which in their address space of
// 4 GiB could otherwise end Next in a fatal out of memory. That working
// memory is the buffers that grow with the size of the frames: the
// Huffman tables of a lossless frame grow with its compressed data instead
// (a crafted frame of 1 MB can need about 2 GB), are known only while it
// is decoded, and are not counted, as by Decode.
//
// The first ICCP, EXIF and XMP chunks are copied now, so the
// AnimationDecoder's Metadata never reads the input. Like the decode calls,
// Animation reads the input during the call. For a Decoder of
// NewDecoderBytes, the AnimationDecoder then reads data on every Next and
// NextContext call: data must not be modified until Release has returned,
// or until Next or NextContext has returned io.EOF or another error that
// fails the AnimationDecoder (a NextContext cancelled before any work on the
// frame does not, see NextContext). Its images never share memory with data.
// Animation may be called more than once: each AnimationDecoder starts at
// the first frame and is independent of d and of the others. Several
// Decoders and AnimationDecoders may read the same data at once, on any
// goroutines.
func (d *Decoder) Animation(options *Options) (*AnimationDecoder, error) {
	o := d.options
	if options != nil {
		o = *options
	}
	cfg, err := o.GetConfig()
	if err != nil {
		return nil, err
	}
	if err := checkAnimOptions(&o); err != nil {
		return nil, err
	}
	if d.features.HasAnimation {
		// A still picture gets Decode's check of Crop instead, in
		// initStill.
		if err := checkCanvasCrop(&o, d.features.Width, d.features.Height); err != nil {
			return nil, err
		}
	}
	// The Decoder of the options, over the same input: its decode is the
	// frame of a still picture, its limits those of Animation.
	sd := &Decoder{
		data:       d.data,
		options:    o,
		config:     cfg,
		features:   d.features,
		limits:     o.Limits.Effective(),
		background: d.background,
	}
	a := &AnimationDecoder{cfg: cfg}
	if d.features.HasAnimation {
		err = a.initAnimation(sd)
	} else {
		err = a.initStill(sd)
	}
	if err != nil {
		return nil, &statusError{prefix: "cannot decode picture", err: err}
	}
	iccp, exif, xmp := container.MetadataChunks(d.data)
	a.meta = utils.Metadata{ICCProfile: copyChunk(iccp), EXIF: copyChunk(exif), XMP: copyChunk(xmp)}
	return a, nil
}

// checkAnimOptions returns the VP8_STATUS_INVALID_PARAM error of Animation
// for the Crop and Scale of o, which Decode ignores: a Scale or a Crop
// with exactly one size set or a negative size.
func checkAnimOptions(o *Options) error {
	sw, sh := o.Scale.Max.X, o.Scale.Max.Y
	cw, ch := o.Crop.Max.X, o.Crop.Max.Y
	switch {
	case sw < 0 || sh < 0:
		return status.InvalidParam("negative Scale size " + strconv.Itoa(sw) + "x" + strconv.Itoa(sh))
	case (sw == 0) != (sh == 0):
		return status.InvalidParam("incomplete Scale " + strconv.Itoa(sw) + "x" + strconv.Itoa(sh) + " (set both sizes or neither)")
	case cw < 0 || ch < 0:
		return status.InvalidParam("negative Crop size " + strconv.Itoa(cw) + "x" + strconv.Itoa(ch))
	case (cw == 0) != (ch == 0):
		return status.InvalidParam("incomplete Crop size " + strconv.Itoa(cw) + "x" + strconv.Itoa(ch) + " (set both sizes or neither)")
	}
	return nil
}

// checkCanvasCrop returns the VP8_STATUS_INVALID_PARAM error of Animation
// for a Crop of o (checked by checkAnimOptions) that is not inside the
// w x h canvas of an animation. The corner of a Crop without sizes is
// ignored, as by Decode.
func checkCanvasCrop(o *Options, w, h int) error {
	cw, ch := o.Crop.Max.X, o.Crop.Max.Y
	if cw == 0 {
		return nil
	}
	if x, y := o.Crop.Min.X, o.Crop.Min.Y; x < 0 || y < 0 || x >= w || y >= h || cw > w-x || ch > h-y {
		return status.InvalidParam("crop rectangle outside of the canvas")
	}
	return nil
}

// outputParams returns the transformations of a w x h picture (the canvas
// of an animation) that the options of d ask for.
func (d *Decoder) outputParams(w, h int) pipeline.Params {
	c := d.config
	p := pipeline.Params{SrcW: w, SrcH: h, Flip: c.Flip, Premultiply: true}
	if c.UseCropping {
		p.Crop = image.Rect(c.CropLeft, c.CropTop, c.CropLeft+c.CropWidth, c.CropTop+c.CropHeight)
	}
	if c.UseScaling {
		p.ScaleW, p.ScaleH = c.ScaledWidth, c.ScaledHeight
	}
	return p
}

// initStill makes a the decoder of the still picture of sd: Decode's
// checks before any pixel (container.Parse, MaxPixels, Crop and Scale),
// in its order and with its errors, so that Animation and Decode give a
// still picture the same verdict.
func (a *AnimationDecoder) initStill(sd *Decoder) error {
	parsed, err := container.Parse(sd.data)
	if err != nil {
		return err
	}
	if err := sd.checkPixels(parsed.Width, parsed.Height); err != nil {
		return err
	}
	p := sd.outputParams(parsed.Width, parsed.Height)
	if parsed.VP8L == nil && sd.config.UseCropping {
		// Decode rounds the corner of the Crop of a lossy picture down
		// to even (decodeLossy).
		if p.Crop, err = sd.lossyCrop(parsed.Width, parsed.Height); err != nil {
			return err
		}
	}
	if parsed.VP8L == nil && sd.config.UseScaling {
		// Decode also counts the rescalers of the planes it scales.
		p.YUVPlanes = scaledPlanes(parsed)
	}
	_, w, h, err := p.Output()
	if err != nil {
		return err
	}
	a.still = sd
	a.info = AnimationInfo{
		CanvasWidth:  sd.features.Width,
		CanvasHeight: sd.features.Height,
		Width:        w,
		Height:       h,
		FrameCount:   1,
		LoopCount:    1,
	}
	return nil
}

// initAnimation makes a the decoder of the animation of sd: MaxPixels on
// the canvas, then the demuxer with MaxFrames and MaxTotalPixels, then the
// allocation cap on the canvas and on the output, each alone, then on
// 32-bit targets and wasm on all the memory planned (checkMemory).
func (a *AnimationDecoder) initAnimation(sd *Decoder) error {
	f := &sd.features
	if err := sd.checkPixels(f.Width, f.Height); err != nil {
		return err
	}
	p := sd.outputParams(f.Width, f.Height)
	lim := container.DemuxLimits{
		MaxFrames:      int64(sd.limits.MaxFrames),
		MaxTotalPixels: sd.limits.MaxTotalPixels,
		Exceeded: func(l container.Limit, value, max int64) error {
			return &LimitError{Limit: animLimit(l), Value: value, Max: max}
		},
	}
	if p.ScaleW > 0 {
		lim.OutputPixels = mulSat(int64(p.ScaleW), int64(p.ScaleH))
	}
	dm, err := container.Demux(sd.data, &lim)
	if err != nil {
		return err
	}
	if err := checkAnimCanvas(&dm, p.Crop); err != nil {
		return err
	}
	crop, w, h, err := p.Output()
	if err != nil {
		return err
	}
	if p.ScaleW > 0 || p.Flip {
		a.render = pipeline.Params{SrcW: crop.Dx(), SrcH: crop.Dy(), ScaleW: p.ScaleW, ScaleH: p.ScaleH, Flip: p.Flip, Premultiply: true}
	}
	if err := a.checkMemory(&dm, crop, w, h); err != nil {
		return err
	}
	a.comp = newAnimCompositor(&dm, p.Crop, nil)
	var total int64
	for i := range dm.Frames {
		total += int64(dm.Frames[i].Duration)
	}
	a.info = AnimationInfo{
		CanvasWidth:  dm.CanvasWidth,
		CanvasHeight: dm.CanvasHeight,
		Width:        w,
		Height:       h,
		FrameCount:   dm.FrameCount,
		LoopCount:    dm.LoopCount,
		Background:   sd.background,
		Duration:     milliseconds(total),
	}
	return nil
}

// checkMemory returns a VP8_STATUS_OUT_OF_MEMORY error when the memory
// that a plans to allocate exceeds pipeline.AddressSpaceCap (on 32-bit
// targets and wasm): the canvas (crop), the image of a.render (w x h)
// with the scratch rows that feed it and the rescaler, and the working
// memory of the codecs, which a keeps from frame to frame (codecState):
// that of the lossless decoder for the frame that needs the most, and
// the largest alpha plane (frameMemory). Each buffer alone passed the
// allocation cap already; together they could exhaust the address space
// during Next, which Go reports as a fatal error.
func (a *AnimationDecoder) checkMemory(dm *container.Demuxed, crop image.Rectangle, w, h int) error {
	limit := pipeline.AddressSpaceCap()
	if limit == 0 {
		return nil
	}
	sum := 4 * uint64(crop.Dx()) * uint64(crop.Dy())
	if a.render.SrcW > 0 {
		sum += 4*uint64(w)*uint64(h) + 4*posterBatch*uint64(crop.Dx())
		if a.render.ScaleW > 0 {
			sum += 4 * uint64(resample.BufferSize(w, 4))
		}
	}
	var lossless, plane uint64
	for i := range dm.Frames {
		l, p := frameMemory(&dm.Frames[i], a.cfg.AlphaDitheringStrength > 0)
		lossless, plane = max(lossless, l), max(plane, p)
	}
	if sum+lossless+plane > limit {
		return status.New(utils.Vp8StatusOutOfMemory, "canvas, output and working memory too large together")
	}
	return nil
}

// frameMemory returns upper bounds of the working memory of the decode
// of f that does not grow with the width alone: that of the lossless
// decoder for a VP8L frame or a lossless alpha plane
// (vp8l.MaxWorkingMemory), and the whole alpha plane that alpha
// dithering of a quantized plane keeps (dither: AlphaDitheringStrength is
// set). The rows of the lossy decoder, the ring of alpha rows and the
// scratch rows of the canvas, a few megabytes at most, are not counted,
// nor are the Huffman tables of the lossless decoder: they grow with the
// compressed data of the frame, up to 65536 groups of codes, not with its
// size, and are known only while the frame is decoded.
func frameMemory(f *container.Frame, dither bool) (lossless, plane uint64) {
	frag := f.Fragment
	if len(frag) < 9 {
		return 0, 0
	}
	w, h := int(f.Width), int(f.Height)
	switch string(frag[:4]) {
	case "VP8L":
		return vp8l.MaxWorkingMemory(w, h), 0
	case "ALPH":
		hdr, err := alpha.ParseHeader(frag[8])
		if err != nil {
			return 0, 0 // the frame fails before its alpha is decoded
		}
		if hdr.Compression == alpha.CompressionLossless {
			lossless = vp8l.MaxWorkingMemory(w, h)
		}
		if dither && hdr.PreProcessing == alpha.PreprocessingLevels {
			plane = uint64(w) * uint64(h)
		}
		return lossless, plane
	}
	return 0, 0
}

// animLimit returns the field of Limits that sets the bound l of the
// demuxer.
func animLimit(l container.Limit) Limit {
	switch l {
	case container.LimitFrames:
		return LimitFrames
	case container.LimitTotalPixels:
		return LimitTotalPixels
	}
	return LimitPixels
}

// mulSat returns a*b for a, b >= 0, or math.MaxInt64 if it overflows.
func mulSat(a, b int64) int64 {
	if a != 0 && b > math.MaxInt64/a {
		return math.MaxInt64
	}
	return a * b
}

// milliseconds returns ms milliseconds (ms >= 0) as a time.Duration,
// saturated at the largest one.
func milliseconds(ms int64) time.Duration {
	if ms > math.MaxInt64/int64(time.Millisecond) {
		return math.MaxInt64
	}
	return time.Duration(ms) * time.Millisecond
}

// Info returns the description of the file, from its chunk headers and the
// options of Animation. It keeps returning it after Release.
func (a *AnimationDecoder) Info() AnimationInfo { return a.info }

// Metadata returns the first ICCP, EXIF and XMP chunks, each only when its
// VP8X flag is set. Every call returns new copies, which belong to the
// caller, made from the copies that Animation or NewAnimationDecoder took
// when they made a: it never reads the input. It allocates only when called,
// at most three slices of the chunks' sizes.
func (a *AnimationDecoder) Metadata() utils.Metadata {
	return utils.Metadata{
		ICCProfile: copyChunk(a.meta.ICCProfile),
		EXIF:       copyChunk(a.meta.EXIF),
		XMP:        copyChunk(a.meta.XMP),
	}
}

// Next decodes the next frame, composites it and returns the result, with
// bounds (0,0)-(Width,Height). The image belongs to a: it is valid until the
// next Next, NextContext or Release call and must not be modified, because
// the next frame is composited onto it; copy it to keep it or to draw on it.
// It never shares memory with the input. encoder.NewEncoder uses an
// *image.NRGBA in place: call Encode before the next Next, or pass a copy.
//
// After the last frame Next returns io.EOF, and keeps returning it. Once
// Next has returned another error, it keeps returning it: the frames returned
// before were correct, but the animation is incomplete. The error of a frame
// (of frame 0 for a still picture) reads "decoder: frame N: " followed by
// the VP8_STATUS_ name of the code that StatusCode returns.
func (a *AnimationDecoder) Next() (*image.NRGBA, FrameInfo, error) {
	return a.NextContext(context.Background())
}

// NextContext is Next with cancellation, checked before the frame, after the
// canvas is first allocated, after each batch of decoded rows and every 64
// rows of canvas clearing and rescaling. The error then matches ctx.Err() and
// VP8_STATUS_USER_ABORT, as in Decoder.DecodeContext. If ctx is done before
// any work on the frame, a is unchanged and the call may be repeated;
// otherwise a is failed.
func (a *AnimationDecoder) NextContext(ctx context.Context) (*image.NRGBA, FrameInfo, error) {
	if a.err != nil {
		return nil, FrameInfo{}, a.err
	}
	if ctx != nil && ctx.Done() == nil {
		ctx = nil // cannot be cancelled: no checks
	}
	if a.still != nil {
		return a.nextStill(ctx)
	}
	return a.nextFrame(ctx)
}

// nextStill returns the frame of a still picture: Decode's image.
func (a *AnimationDecoder) nextStill(ctx context.Context) (*image.NRGBA, FrameInfo, error) {
	if err := canceled(ctx); err != nil {
		return nil, FrameInfo{}, frameError(0, err) // nothing was done
	}
	sd := a.still
	img, err := sd.decode(call{ctx: ctx})
	if err != nil {
		a.fail(frameError(0, err))
		return nil, FrameInfo{}, a.err
	}
	a.fail(io.EOF)
	return img, FrameInfo{Rect: image.Rect(0, 0, sd.features.Width, sd.features.Height)}, nil
}

// nextFrame composes the next frame of an animation.
func (a *AnimationDecoder) nextFrame(ctx context.Context) (*image.NRGBA, FrameInfo, error) {
	c := a.comp
	i := c.index
	f := &c.frames[i]
	info := FrameInfo{
		Index:    i,
		Start:    milliseconds(c.end),
		Duration: time.Duration(f.Duration) * time.Millisecond,
		Rect:     image.Rect(int(f.X), int(f.Y), int(f.X)+int(f.Width), int(f.Y)+int(f.Height)),
	}
	canvas, _, err := c.next(a.cfg, call{ctx: ctx, codecs: &a.codecs})
	if err != nil {
		if c.err == nil {
			// Cancelled before any work on the frame: a is unchanged.
			return nil, FrameInfo{}, frameError(i, err)
		}
		a.fail(frameError(i, err))
		return nil, FrameInfo{}, a.err
	}
	img := canvas
	if a.render.SrcW > 0 {
		if img, err = a.transform(canvas, ctx); err != nil {
			a.fail(frameError(i, err))
			return nil, FrameInfo{}, a.err
		}
	}
	if c.index == len(c.frames) {
		// The last frame: nothing more is read, and the canvas and the
		// buffers go now rather than with the next call.
		a.fail(io.EOF)
	}
	return img, info, nil
}

// transform returns the image of the canvas through a.render: the rows of
// the canvas are fed to the sink of NewSink, as the poster feeds its
// canvas, so the first frame equals the poster.
func (a *AnimationDecoder) transform(canvas *image.NRGBA, ctx context.Context) (*image.NRGBA, error) {
	p := a.render
	p.Dst = a.out
	sink, result, err := pipeline.NewSink(p)
	if err != nil {
		return nil, err
	}
	w4, h := 4*canvas.Rect.Dx(), min(sink.NeedRows(), canvas.Rect.Dy())
	for y := 0; y < h; y += posterBatch {
		n := min(posterBatch, h-y)
		buf, st := sink.Buffer(y, n), sink.Stride()
		for r := range n {
			copy(buf[r*st:r*st+w4], canvas.Pix[(y+r)*canvas.Stride:])
		}
		if err := sink.Commit(y, n); err != nil {
			return nil, err
		}
		if err := canceled(ctx); err != nil {
			return nil, err
		}
	}
	a.out = result()
	return a.out, nil
}

// frameError is the error of frame i.
func frameError(i int, err error) error {
	return &statusError{prefix: "decoder: frame " + strconv.Itoa(i), err: err}
}

// fail makes err the result of every later Next call and drops what a
// holds besides Info and Metadata: the canvas, the output, the working
// memory and the references to the input.
func (a *AnimationDecoder) fail(err error) {
	a.err = err
	if a.comp != nil {
		// Scratch rows of a frame that stopped early go back to the pool.
		a.comp.sink.Release()
		a.comp = nil
	}
	a.still = nil
	a.out = nil
	a.codecs.release()
}

// Release drops the canvas, the scaler buffers and the references to the
// input (the frame table and its fragments); Next and NextContext then
// return ErrReleased, while Info keeps returning what it returned before
// and Metadata keeps returning new copies of the same chunks. It is
// idempotent and safe on a nil *AnimationDecoder, but must not run
// concurrently with another method. Calling it is optional: no finalizer is
// registered.
func (a *AnimationDecoder) Release() {
	if a == nil {
		return
	}
	a.fail(ErrReleased)
}
