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
	"image"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
)

// posterBatch is the number of rows decodePoster clears or feeds to the
// output between two checks of the context.
const posterBatch = 64

// decodePoster decodes the poster of an animation, whose canvas has passed
// MaxPixels: its first frame at its offset on a transparent black canvas,
// the first image of libwebp's WebPAnimDecoder (MODE_RGBA; frame 1 is
// never blended), then cropped, scaled and flipped like a lossless still
// picture. The codec options of the Config apply to the frame's bitstream.
//
// The demuxer checks the whole input as WebPAnimDecoderNew does, holding
// frame 1 and a count, so that neither the memory nor the work besides the
// walk depends on the number of frames; the canvas must then fit libwebp's
// allocation cap, as WebPAnimDecoderNew allocates it. The output is made
// only through the pipeline (NewSink, NewCanvas, NewFrameRows) with Dst
// c.dst, as for a still picture, so that decodeInto's rule for a dst that
// overlaps the input holds; the scratch rows come from the pipeline's
// pools and never reach the caller.
func (d *Decoder) decodePoster(c call) (*image.NRGBA, error) {
	var lim container.DemuxLimits
	if c.ctx != nil && c.ctx.Done() != nil {
		lim.Interrupt = func() error { return canceled(c.ctx) }
	}
	dm, err := container.DemuxFirst(d.data, &lim)
	if err != nil {
		return nil, err
	}
	cfg := d.config
	w, h := dm.CanvasWidth, dm.CanvasHeight
	// WebPAnimDecoderNew allocates the canvas once its demuxer has accepted
	// the file, and fails above libwebp's allocation cap, whatever the
	// output: before Crop and Scale. This refuses only on 32-bit targets
	// and wasm (on 64-bit ones the demuxer keeps W*H below 2^32), where it
	// also keeps every batch of canvas rows (posterRows) below 2^31 bytes.
	if err := pipeline.CheckImageSize(w, h); err != nil {
		return nil, err
	}
	p := pipeline.Params{SrcW: w, SrcH: h, Flip: cfg.Flip, Premultiply: true, Dst: c.dst}
	if cfg.UseCropping {
		p.Crop = image.Rect(cfg.CropLeft, cfg.CropTop, cfg.CropLeft+cfg.CropWidth, cfg.CropTop+cfg.CropHeight)
	}
	if cfg.UseScaling {
		p.ScaleW, p.ScaleH = cfg.ScaledWidth, cfg.ScaledHeight
	}
	// Crop and Scale are checked against the canvas, before frame 1.
	crop, _, _, err := p.Output()
	if err != nil {
		return nil, err
	}
	f := &dm.First
	var parsed container.Image
	if err := container.ParseInto(f.Fragment, &parsed); err != nil {
		return nil, err
	}
	frame := image.Rect(int(f.X), int(f.Y), int(f.X)+int(f.Width), int(f.Y)+int(f.Height))
	switch {
	case frame == image.Rect(0, 0, w, h):
		// Frame 1 covers the canvas: it is decoded straight into the
		// output, as a lossless still picture would be (with Crop, Scale
		// and Flip on premultiplied RGBA, the crop not rounded to even).
		sink, result, err := pipeline.NewSink(p)
		if err != nil {
			return nil, err
		}
		if err := decodeFrame(&parsed, sink, cfg, c); err != nil {
			return nil, err
		}
		return result(), nil
	case p.ScaleW == 0 && !p.Flip:
		return posterCanvas(&parsed, frame.Sub(crop.Min), crop.Dx(), crop.Dy(), cfg, c)
	}
	return posterRows(&parsed, frame, p, cfg, c)
}

// posterCanvas places a frame of rectangle frame (on the w x h output, the
// crop of the canvas) on a transparent output, without Scale and Flip.
func posterCanvas(parsed *container.Image, frame image.Rectangle, w, h int, cfg *Config, c call) (*image.NRGBA, error) {
	img, dirty, err := pipeline.NewCanvas(w, h, c.dst)
	if err != nil {
		return nil, err
	}
	if err := canceled(c.ctx); err != nil {
		return nil, err
	}
	sink := pipeline.NewCanvasSink(img, frame)
	if vis := sink.Visible(); dirty && vis != img.Rect {
		// The memory of dst: all but the frame's pixels are cleared. A
		// new image is clear already.
		for y := 0; y < h; y += posterBatch {
			pipeline.ClearOutside(img, vis, y, min(y+posterBatch, h))
			if err := canceled(c.ctx); err != nil {
				return nil, err
			}
		}
	}
	if sink.NeedRows() > 0 {
		if err := decodeFrame(parsed, sink, cfg, c); err != nil {
			return nil, err
		}
	}
	return img, nil
}

// posterRows feeds the canvas with frame on it, row by row, to the output
// sink of p (Scale or Flip), without a canvas.
func posterRows(parsed *container.Image, frame image.Rectangle, p pipeline.Params, cfg *Config, c call) (*image.NRGBA, error) {
	rows, result, err := pipeline.NewFrameRows(p, frame)
	if err != nil {
		return nil, err
	}
	fill := func() error {
		for {
			if err := canceled(c.ctx); err != nil {
				return err
			}
			more, err := rows.Fill(posterBatch)
			if err != nil || !more {
				return err
			}
		}
	}
	if err := fill(); err != nil {
		return nil, err
	}
	if rows.NeedRows() > 0 {
		if err := decodeFrame(parsed, rows, cfg, c); err != nil {
			return nil, err
		}
	}
	rows.Done()
	if err := fill(); err != nil {
		return nil, err
	}
	return result(), nil
}
