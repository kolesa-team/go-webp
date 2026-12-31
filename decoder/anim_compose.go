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

// Algorithm adapted from libwebp (BSD-3-Clause): src/demux/anim_decode.c
// (IsKeyFrame, WebPAnimDecoderGetNext).

import (
	"image"
	"io"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
)

// animCompositor composes the frames of a demuxed animation, one after
// the other, onto a single canvas, and returns the canvas after each
// frame: the images that libwebp 1.6.0's WebPAnimDecoderGetNext returns
// in MODE_RGBA, for the whole canvas or for a crop of it.
//
// WebPAnimDecoder keeps two canvases: before each frame that is not a
// keyframe it copies the canvas of the last frame, disposed (its
// rectangle cleared if it was disposed to the background), into the one
// it returns, and decodes and blends the frame there. Since the copy
// equals the canvas returned last but for the disposed rectangle, one
// canvas does the same work: the dispose is applied to it in place at the
// start of the next frame, and the frame is blended straight into it.
// That makes two promises of the caller real: the canvas returned must
// not be modified, as the next frame is composed onto it, and an error is
// sticky, as a frame that fails leaves the canvas half composed (but for a
// cancellation before any work on the frame, see next).
//
// A frame that is not blended (a keyframe, WEBP_MUX_NO_BLEND, or a lossy
// frame without alpha, whose pixels are all opaque) and lies inside the
// canvas is decoded straight into it; any other goes through scratch rows
// (pipeline.CanvasSink). With a crop, the canvas is the size of the crop,
// frames and disposed rectangles are clipped to it, and a frame wholly
// outside it is not decoded (a bitstream error there, or below the crop,
// may then go unreported, as for a still image with Crop), while the
// keyframe and dispose logic still uses the full rectangles.
//
// Besides the canvas, made on the first frame, and the frame table of the
// demuxer, nothing it holds grows with the animation; the codecs still
// allocate per frame.
type animCompositor struct {
	frames []container.Frame
	// canvasW and canvasH are the size of the whole canvas, which the
	// keyframe test uses.
	canvasW, canvasH int
	// crop is the part of the canvas composed, the whole canvas without
	// Crop.
	crop image.Rectangle
	// reuse lends its memory to the canvas, nil to allocate it.
	reuse *image.NRGBA

	canvas *image.NRGBA
	// clean reports that the canvas is all transparent black: a new image
	// before its first frame.
	clean bool
	// index is the index of the next frame.
	index int
	// end is the end of the last frame composed, the timestamp libwebp
	// returns with it, in milliseconds.
	end int64
	// prev is the last frame composed: its full rectangle on the canvas,
	// whether it is disposed to the background, and whether it was a
	// keyframe.
	prev struct {
		rect    image.Rectangle
		dispose bool
		key     bool
	}
	err    error // sticky
	sink   pipeline.CanvasSink
	parsed container.Image

	// forceScratch makes every frame go through scratch rows, so that
	// tests can compare it with direct decoding.
	forceScratch bool
}

// newAnimCompositor returns the compositor of the frames of dm (from
// container.Demux), for the crop of its canvas (the whole canvas when crop
// is empty); checkAnimCanvas must have accepted both. The canvas is made
// by the first call of next, the size of the crop, in the memory of reuse
// when it is large enough (stale bytes in it never reach the output).
// reuse must not share memory with the input of the demuxer: the frames
// are slices of it, and the canvas is cleared and written before the
// last of them is read (a caller that lends a dst first applies the rule
// of decodeInto, see spare).
func newAnimCompositor(dm *container.Demuxed, crop image.Rectangle, reuse *image.NRGBA) *animCompositor {
	if crop.Empty() {
		crop = image.Rect(0, 0, dm.CanvasWidth, dm.CanvasHeight)
	}
	return &animCompositor{
		frames:  dm.Frames,
		canvasW: dm.CanvasWidth,
		canvasH: dm.CanvasHeight,
		crop:    crop,
		reuse:   reuse,
	}
}

// next composes the next frame and returns the canvas with it, and the
// end time of the frame in milliseconds (the sum of the durations so far,
// which libwebp returns as the frame's timestamp). It returns io.EOF after
// the last frame. The codec options of cfg apply to every frame (its crop
// and scale do not: see newAnimCompositor), and cl.dst is not used.
//
// cl.ctx, if it can be cancelled, is checked before the frame, after the
// canvas is first allocated, every animClearBatch rows of canvas clearing
// and after each batch of decoded rows. If it is done before any work on
// the frame, its error is returned and a is unchanged: the call may be
// repeated. Any other error is returned again by every later call, as
// the frame may have left the canvas half composed.
func (a *animCompositor) next(cfg *Config, cl call) (*image.NRGBA, int64, error) {
	if a.err != nil {
		return nil, 0, a.err
	}
	if a.index == len(a.frames) {
		return nil, 0, io.EOF
	}
	if err := canceled(cl.ctx); err != nil {
		return nil, 0, err // not sticky: nothing was done
	}
	if a.err = a.compose(cfg, cl); a.err != nil {
		return nil, 0, a.err
	}
	return a.canvas, a.end, nil
}

// animClearBatch is the number of canvas rows cleared between two checks
// of the context.
const animClearBatch = posterBatch

// compose composes frame a.index onto the canvas.
func (a *animCompositor) compose(cfg *Config, cl call) error {
	f := &a.frames[a.index]
	rect := image.Rect(int(f.X), int(f.Y), int(f.X)+int(f.Width), int(f.Y)+int(f.Height))
	key := a.isKeyFrame(f, rect)
	if a.canvas == nil {
		img, dirty, err := pipeline.NewCanvas(a.crop.Dx(), a.crop.Dy(), a.reuse)
		if err != nil {
			return err
		}
		a.canvas, a.clean = img, !dirty
		// Making a canvas of up to 1 GiB takes time, as the clearing does.
		if err := canceled(cl.ctx); err != nil {
			return err
		}
	}
	frame := rect.Sub(a.crop.Min)
	switch {
	case key && !a.clean:
		// libwebp clears the whole canvas; the frame then overwrites
		// every pixel of its rectangle.
		keep := frame.Intersect(a.canvas.Rect)
		if keep != a.canvas.Rect {
			h := a.canvas.Rect.Dy()
			for y := 0; y < h; y += animClearBatch {
				pipeline.ClearOutside(a.canvas, keep, y, min(y+animClearBatch, h))
				if err := canceled(cl.ctx); err != nil {
					return err
				}
			}
		}
	case !key && a.prev.dispose:
		// The rectangle of the last frame, which may cover all of the
		// canvas but a band of 2 pixels.
		r := a.prev.rect.Sub(a.crop.Min).Intersect(a.canvas.Rect)
		for y := r.Min.Y; y < r.Max.Y; y += animClearBatch {
			clearRect(a.canvas, image.Rect(r.Min.X, y, r.Max.X, min(y+animClearBatch, r.Max.Y)))
			if err := canceled(cl.ctx); err != nil {
				return err
			}
		}
	}
	if err := container.ParseInto(f.Fragment, &a.parsed); err != nil {
		return err
	}
	a.sink.Reset(a.canvas, frame)
	if a.forceScratch {
		a.sink.UseScratch()
	}
	// libwebp blends every frame with WEBP_MUX_BLEND that is not a
	// keyframe, frame 1 being one; a lossy frame without ALPH has no
	// pixel to blend (all are opaque), so it is placed as it is. The
	// demuxer's has_alpha is not the test: a lossless frame with real
	// alpha and the alpha hint cleared is blended all the same.
	if f.Blend && !key && (a.parsed.VP8L != nil || a.parsed.ALPH != nil) {
		var disposed image.Rectangle
		if a.prev.dispose {
			disposed = a.prev.rect.Sub(a.crop.Min)
		}
		a.sink.Blend(disposed)
	}
	if a.sink.NeedRows() > 0 {
		if err := decodeFrame(&a.parsed, &a.sink, cfg, cl); err != nil {
			return err
		}
	}
	a.prev.rect, a.prev.dispose, a.prev.key = rect, f.DisposeBackground, key
	a.end += int64(f.Duration)
	a.index++
	a.clean = false
	return nil
}

// isKeyFrame is libwebp's IsKeyFrame: whether frame a.index, f, of full
// rectangle rect, is composed on a transparent canvas rather than on the
// last one. It is frame 1; or it covers the canvas without blending (no
// alpha, or WEBP_MUX_NO_BLEND); or the last frame was disposed to the
// background and covered the canvas or was a keyframe itself.
func (a *animCompositor) isKeyFrame(f *container.Frame, rect image.Rectangle) bool {
	full := func(r image.Rectangle) bool { return r.Dx() == a.canvasW && r.Dy() == a.canvasH }
	switch {
	case a.index == 0:
		return true
	case (!f.HasAlpha || !f.Blend) && full(rect):
		return true
	}
	return a.prev.dispose && (full(a.prev.rect) || a.prev.key)
}

// clearRect sets the pixels of img inside r to transparent black.
func clearRect(img *image.NRGBA, r image.Rectangle) {
	r = r.Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		o := y * img.Stride
		clear(img.Pix[o+4*r.Min.X : o+4*r.Max.X])
	}
}

// checkAnimCanvas checks the canvas of dm, and the crop of it to compose
// (all of it when crop is empty), before the first frame. The whole
// canvas must fit libwebp's allocation cap whatever the crop, as
// WebPAnimDecoderNew allocates two canvases of that size whatever the
// output (decodePoster checks the same): this refuses only on 32-bit
// targets and wasm, as on 64-bit ones the demuxer keeps W*H below 2^32,
// and there a small crop would otherwise accept a file that libwebp
// rejects. A crop that does not lie inside the canvas is an INVALID_PARAM
// error.
func checkAnimCanvas(dm *container.Demuxed, crop image.Rectangle) error {
	if err := pipeline.CheckImageSize(dm.CanvasWidth, dm.CanvasHeight); err != nil {
		return err
	}
	if !crop.Empty() {
		p := pipeline.Params{SrcW: dm.CanvasWidth, SrcH: dm.CanvasHeight, Crop: crop}
		if _, _, _, err := p.Output(); err != nil {
			return err
		}
	}
	return nil
}

// composeAnimation demuxes data (container.Demux with lim, nil for no
// limit) and composes its frames for the crop of its canvas (all of it
// when crop is empty), calling yield with the index of each frame, the
// canvas with it and its end time in milliseconds (see animCompositor),
// until yield returns false. cl.dst is not used: the canvas never shares
// memory with data, which may share memory with a dst (NewDecoderBytes,
// DecodeInto). It returns the first error, of the demuxer, of
// checkAnimCanvas or of a frame.
func composeAnimation(data []byte, lim *container.DemuxLimits, crop image.Rectangle, cfg *Config, cl call, yield func(i int, canvas *image.NRGBA, end int64) bool) error {
	dm, err := container.Demux(data, lim)
	if err != nil {
		return err
	}
	if err := checkAnimCanvas(&dm, crop); err != nil {
		return err
	}
	a := newAnimCompositor(&dm, crop, nil)
	for i := 0; ; i++ {
		canvas, end, err := a.next(cfg, cl)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !yield(i, canvas, end) {
			return nil
		}
	}
}
