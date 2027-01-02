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

package pipeline

import (
	"image"

	"github.com/kolesa-team/go-webp/v2/internal/resample"
	"github.com/kolesa-team/go-webp/v2/internal/status"
)

// This file places a frame of an animation on its canvas, as libwebp's
// WebPAnimDecoder does: without blending, as it places a keyframe (the
// poster of an animation is its first frame on transparent black), or
// blended over the canvas (CanvasSink.Blend, see blend.go). CanvasSink
// writes the rows of a frame decoder into an image of the canvas (or of
// its crop); FrameRows makes up the rows of such a canvas one batch at a
// time, the frame's rows among them, for the sink of NewSink (Scale and
// Flip), without a canvas.

// Output checks p as NewSink does, without making a sink, and returns the
// crop rectangle (the whole source without Crop) and the size of the
// output image: the crop, or its scaled size. Its errors are those of
// NewSink for p, in the same order.
func (p *Params) Output() (crop image.Rectangle, w, h int, err error) {
	if p.SrcW <= 0 || p.SrcH <= 0 {
		return image.Rectangle{}, 0, 0, status.InvalidParam("invalid source dimensions")
	}
	crop = image.Rect(0, 0, p.SrcW, p.SrcH)
	if !p.Crop.Empty() {
		x, y, cw, ch := p.Crop.Min.X, p.Crop.Min.Y, p.Crop.Dx(), p.Crop.Dy()
		if x < 0 || y < 0 || x >= p.SrcW || cw > p.SrcW-x || y >= p.SrcH || ch > p.SrcH-y {
			return image.Rectangle{}, 0, 0, status.InvalidParam("crop rectangle outside of the frame")
		}
		crop = p.Crop
	}
	w, h = crop.Dx(), crop.Dy()
	if p.ScaleW < 0 || p.ScaleH < 0 {
		return image.Rectangle{}, 0, 0, status.InvalidParam("negative scaled dimensions")
	}
	if p.YUVPlanes != 0 && p.YUVPlanes != 3 && p.YUVPlanes != 4 {
		return image.Rectangle{}, 0, 0, status.InvalidParam("invalid number of YUV planes")
	}
	if p.ScaleW > 0 || p.ScaleH > 0 {
		var ok bool
		if w, h, ok = resample.ScaledDimensions(w, h, p.ScaleW, p.ScaleH); !ok {
			return image.Rectangle{}, 0, 0, status.InvalidParam("invalid scaled dimensions")
		}
		if err := checkImageSize(w, h); err != nil {
			return image.Rectangle{}, 0, 0, err
		}
		if err := checkRescalerSize(w, p.YUVPlanes); err != nil {
			return image.Rectangle{}, 0, 0, err
		}
		return crop, w, h, nil
	}
	if err := checkImageSize(w, h); err != nil {
		return image.Rectangle{}, 0, 0, err
	}
	return crop, w, h, nil
}

// NewCanvas returns the w x h image that a frame is placed on, the output
// of a poster without Scale and Flip: newOutput(w, h, reuse), with the
// errors of NewSink for an output of that size. dirty reports that it is
// the memory of reuse, whose bytes are stale: the caller clears it
// (ClearOutside) before it places the frame. A new image is transparent
// black already, and clearing it again would only cost time (1 GiB of
// writes for a canvas of 1<<28 pixels).
func NewCanvas(w, h int, reuse *image.NRGBA) (img *image.NRGBA, dirty bool, err error) {
	if w <= 0 || h <= 0 {
		return nil, false, status.InvalidParam("invalid source dimensions")
	}
	if err := checkImageSize(w, h); err != nil {
		return nil, false, err
	}
	return newOutput(w, h, reuse), reuses(w, h, reuse), nil
}

// ClearOutside sets rows [y0, y1) of img, an output of newOutput, to
// transparent black, but for the pixels inside keep, which the caller
// overwrites: those of the frame placed on img.
func ClearOutside(img *image.NRGBA, keep image.Rectangle, y0, y1 int) {
	keep = keep.Intersect(img.Rect)
	s, w4 := img.Stride, img.Rect.Dx()*4
	for y := y0; y < y1; {
		if y < keep.Min.Y || y >= keep.Max.Y {
			// Whole rows, which follow each other in memory: up to keep,
			// or to y1.
			end := y1
			if y < keep.Min.Y {
				end = min(end, keep.Min.Y)
			}
			clear(img.Pix[y*s : (end-1)*s+w4])
			y = end
			continue
		}
		for end := min(y1, keep.Max.Y); y < end; y++ {
			row := img.Pix[y*s : y*s+w4]
			clear(row[:keep.Min.X*4])
			clear(row[keep.Max.X*4:])
		}
	}
}

// CanvasSink is the sink of a frame decoder that places the frame on a
// canvas image. Without blending, each pixel of the frame inside the
// canvas replaces the canvas pixel; with Blend, it is blended over it as
// WebPAnimDecoder blends it. The rest of the canvas is not touched.
//
// When the frame lies inside the canvas and is not blended (direct mode),
// Buffer returns a window of the canvas memory with the stride of the
// canvas, and the decoder writes the final pixels in place: row r of the
// window is the 4*fw bytes of the frame on its canvas row, and the window
// ends with the last of them, so a decoder that wrote past a row of the
// frame would change canvas pixels beside the frame, or fault past the
// end of the canvas. Otherwise (a frame that a crop of the canvas cuts,
// or a blended one), Buffer returns scratch rows of the frame, and Commit
// copies or blends their part inside the canvas; NeedRows stops the
// decoder at the bottom of the canvas.
//
// CanvasSink does not implement PremultipliedSink (a canvas holds
// non-premultiplied pixels) nor YUVSink.
type CanvasSink struct {
	canvas  *image.NRGBA
	frame   image.Rectangle // in the coordinates of the canvas
	visible image.Rectangle // frame ∩ canvas
	direct  bool
	blend   bool
	// disposed is the rectangle inside which a blended frame is copied
	// rather than blended (see Blend).
	disposed image.Rectangle
	need     int
	scratch  *[]byte // from scratchPool, nil when not held
}

// NewCanvasSink returns the sink that places a frame of rectangle frame
// on canvas, whose Rect.Min is (0, 0): the frame of an animation cropped
// at crop is at frame.Sub(crop.Min) on the crop.
func NewCanvasSink(canvas *image.NRGBA, frame image.Rectangle) *CanvasSink {
	s := new(CanvasSink)
	s.Reset(canvas, frame)
	return s
}

// Reset makes s the sink of a frame of rectangle frame on canvas, as
// NewCanvasSink does, without allocating: one CanvasSink serves every
// frame of an animation. Nothing of the last frame is kept; the scratch
// rows it held, if its decode stopped early, go back to the pool.
func (s *CanvasSink) Reset(canvas *image.NRGBA, frame image.Rectangle) {
	putScratch(&s.scratch)
	*s = CanvasSink{canvas: canvas, frame: frame, visible: frame.Intersect(canvas.Rect)}
	if !s.visible.Empty() {
		s.need = s.visible.Max.Y - frame.Min.Y
		s.direct = s.visible == frame
	}
}

// Release gives the scratch rows of s back to the pool, if it holds any
// (a decode that failed or was cancelled leaves them with s), and drops
// its references to the canvas. Reset makes s usable again.
func (s *CanvasSink) Release() {
	putScratch(&s.scratch)
	*s = CanvasSink{}
}

// Blend makes s blend the frame over the canvas, as WebPAnimDecoder (in
// MODE_RGBA) blends a frame with WEBP_MUX_BLEND that is not a keyframe:
// each pixel of the frame whose alpha is below 255 is blended over the
// canvas pixel by blendPixelNonPremult, except inside disposed, the
// rectangle of the previous frame if that frame was disposed to the
// background (empty otherwise), in the coordinates of the canvas: there,
// where the dispose has just cleared the canvas, the frame's pixels are
// copied as they are (findBlendRangeAtRow).
//
// Blending reads the canvas, so it works on scratch rows. Call Blend
// before the first Buffer call.
func (s *CanvasSink) Blend(disposed image.Rectangle) {
	s.blend, s.disposed, s.direct = true, disposed, false
}

// Visible returns the part of the canvas that the frame covers. When it is
// empty, NeedRows is 0: the frame need not be decoded at all.
func (s *CanvasSink) Visible() image.Rectangle { return s.visible }

// UseScratch makes s copy every row from scratch, as for a frame that the
// canvas cuts, so that tests can compare the two modes. Call it before the
// first Buffer.
func (s *CanvasSink) UseScratch() { s.direct = false }

// Buffer implements Sink.
func (s *CanvasSink) Buffer(y, n int) []byte {
	fw4 := s.frame.Dx() * 4
	if s.direct {
		st := s.canvas.Stride
		off := (s.frame.Min.Y+y)*st + s.frame.Min.X*4
		return s.canvas.Pix[off : off+(n-1)*st+fw4]
	}
	return takeScratch(&s.scratch, n*fw4)
}

// Stride implements Sink.
func (s *CanvasSink) Stride() int {
	if s.direct {
		return s.canvas.Stride
	}
	return s.frame.Dx() * 4
}

// Commit implements Sink.
func (s *CanvasSink) Commit(y, n int) error {
	if !s.direct && s.scratch != nil {
		src, fw4 := *s.scratch, s.frame.Dx()*4
		st := s.canvas.Stride
		x0, w4 := (s.visible.Min.X-s.frame.Min.X)*4, s.visible.Dx()*4
		from := max(y, s.visible.Min.Y-s.frame.Min.Y)
		to := min(y+n, s.visible.Max.Y-s.frame.Min.Y)
		for r := from; r < to; r++ {
			if s.blend {
				s.blendRow(s.frame.Min.Y+r, src[(r-y)*fw4:(r-y+1)*fw4])
				continue
			}
			o := (s.frame.Min.Y+r)*st + s.visible.Min.X*4
			so := (r-y)*fw4 + x0
			copy(s.canvas.Pix[o:o+w4], src[so:so+w4])
		}
	}
	if y+n >= s.need {
		// Done (a decoder may still deliver rows past the canvas, which
		// take a buffer again and give it back here).
		putScratch(&s.scratch)
	}
	return nil
}

// blendRow places row cy of the canvas, src (the frame's row, all of its
// columns), as Blend says: the frame is blended over the canvas outside
// the disposed rectangle (the ranges of findBlendRangeAtRow) and copied
// inside it, the visible columns only.
func (s *CanvasSink) blendRow(cy int, src []byte) {
	left1, width1, left2, width2 := findBlendRangeAtRow(s.frame, s.disposed, cy)
	// The columns between the two ranges are those of the disposed
	// rectangle; with no overlap the first range is the whole row.
	c0, c1 := s.frame.Min.X, s.frame.Max.X
	if width1 > 0 {
		c0 = left1 + width1
	}
	if width2 > 0 {
		c1 = left2
	}
	row := s.canvas.Pix[cy*s.canvas.Stride:]
	s.run(row, src, left1, left1+width1, true)
	s.run(row, src, c0, c1, false)
	s.run(row, src, left2, left2+width2, true)
}

// run blends (or copies) the columns [x0, x1) of the frame's row src into
// the canvas row, those of them that are visible.
func (s *CanvasSink) run(row, src []byte, x0, x1 int, blend bool) {
	x0, x1 = max(x0, s.visible.Min.X), min(x1, s.visible.Max.X)
	if x0 >= x1 {
		return
	}
	d := row[x0*4 : x1*4]
	sx := (x0 - s.frame.Min.X) * 4
	f := src[sx : sx+len(d)]
	if blend {
		blendRowNonPremult(d, f)
	} else {
		copy(d, f)
	}
}

// NeedRows implements Sink.
func (s *CanvasSink) NeedRows() int { return s.need }

// rowsBatchBytes bounds the batches of canvas rows that FrameRows hands
// its output sink: at most this many bytes, or one row. The output sink
// takes scratch memory for each batch, and a canvas can be 1<<24 pixels
// wide, 64 MiB a row, where a row of a still picture is at most 64 KiB. A
// variable so that tests can lower it.
var rowsBatchBytes = 1 << 20

// FrameRows feeds a canvas of transparent black with one frame on it to the
// sink that NewSink returns for Params whose SrcW and SrcH are the canvas
// size, without the canvas: it makes up the rows of the canvas one batch
// at a time, in order. FrameRows is the sink of the frame decoder: the rows
// of the frame go into the output sink's own buffer, at the frame's
// columns, and FrameRows clears the columns beside the frame before
// committing them. Fill feeds the rows above and below the frame.
//
// Every batch that FrameRows hands the output sink holds at most
// rowsBatchBytes of canvas rows, or one row. A batch of the frame decoder
// that would take more (a canvas much wider than the frame) goes through
// scratch rows of the frame's width instead, which Commit copies into
// smaller batches. So FrameRows needs no memory besides O(width) rows of
// the canvas and of the frame, and the output sink's (the output image,
// the rescaler).
//
// FrameRows implements PremultipliedSink for the frame decoder when the
// output sink premultiplies (Scale with Premultiply): see
// AcceptPremultiplied.
type FrameRows struct {
	out           Sink
	frame         image.Rectangle // on the canvas
	left4, right4 int             // the crop columns, in bytes: what out reads
	next          int             // the next canvas row for out
	bottom        int             // the rows out needs
	need          int             // the rows of the frame needed
	done          bool            // the frame is done, or not needed
	buf           []byte          // out's buffer for the frame's rows
	own           bool            // the last Buffer call returned scratch
	scratch       *[]byte         // rows of the frame's width, from scratchPool
}

// NewFrameRows returns the FrameRows of a frame of rectangle frame on the
// SrcW x SrcH canvas of p, and the function that returns the output image
// of NewSink(p) once every row is fed. Its errors are those of NewSink.
func NewFrameRows(p Params, frame image.Rectangle) (*FrameRows, func() *image.NRGBA, error) {
	out, result, err := NewSink(p)
	if err != nil {
		return nil, nil, err
	}
	crop, _, _, _ := p.Output() // NewSink has checked p
	s := &FrameRows{out: out, frame: frame, left4: crop.Min.X * 4, right4: crop.Max.X * 4, next: crop.Min.Y, bottom: out.NeedRows()}
	if frame.Overlaps(crop) {
		s.need = min(frame.Dy(), s.bottom-frame.Min.Y)
	} else {
		s.done = true
	}
	return s, result, nil
}

// Fill feeds up to n transparent rows to the output sink, from the first
// row it needs: while the frame is pending, up to the frame's first row;
// once it is done (Done), up to the last row the output sink needs. It
// reports whether it fed any row; call it until it does not, before the
// frame is decoded and after it. Its error is that of the output sink's
// Commit.
func (s *FrameRows) Fill(n int) (bool, error) {
	end := s.bottom
	if !s.done {
		end = min(end, s.frame.Min.Y)
	}
	n = min(n, s.batch(), end-s.next)
	if n <= 0 {
		return false, nil
	}
	b := s.out.Buffer(s.next, n)
	st := s.out.Stride()
	for r := range n {
		clear(b[r*st+s.left4 : r*st+s.right4])
	}
	if err := s.out.Commit(s.next, n); err != nil {
		return false, err
	}
	s.next += n
	return true, nil
}

// Done marks the frame done: Fill then feeds the rows below it, and any
// row of the frame that the decoder did not deliver, as transparent rows.
func (s *FrameRows) Done() {
	s.done = true
	putScratch(&s.scratch)
}

// batch returns the most canvas rows that FrameRows hands the output sink
// at once: rowsBatchBytes of them, at least one.
func (s *FrameRows) batch() int { return max(1, rowsBatchBytes/s.out.Stride()) }

// Buffer implements Sink. The rows above the frame must have been fed
// (Fill) first.
func (s *FrameRows) Buffer(y, n int) []byte {
	fw4 := s.frame.Dx() * 4
	if s.own = n > s.batch(); s.own {
		// Too many canvas rows for one batch: rows of the frame's width,
		// which Commit hands over in batches.
		return takeScratch(&s.scratch, n*fw4)
	}
	st := s.out.Stride()
	s.buf = s.out.Buffer(s.frame.Min.Y+y, n)
	x4 := s.frame.Min.X * 4
	return s.buf[x4 : x4+(n-1)*st+fw4]
}

// Stride implements Sink.
func (s *FrameRows) Stride() int {
	if s.own {
		return s.frame.Dx() * 4
	}
	return s.out.Stride()
}

// AcceptPremultiplied implements PremultipliedSink. The output sink accepts
// premultiplied rows only before its first row (scaleSink), but the rows
// FrameRows has fed it before the frame are transparent black, which
// premultiplying leaves as they are, and all committed: from the frame
// on, every row can come premultiplied, the columns beside the frame and
// the rows below it being transparent too. The output sink then no longer
// premultiplies; call it before the first Buffer call, as the interface
// says.
func (s *FrameRows) AcceptPremultiplied() bool {
	out, ok := s.out.(*scaleSink)
	if !ok || !out.premult || out.done {
		return false
	}
	out.preDone = true
	return true
}

// Commit implements Sink.
func (s *FrameRows) Commit(y, n int) error {
	cy := s.frame.Min.Y + y
	s.next = max(s.next, cy+n)
	var err error
	if s.own {
		err = s.commitScratch(cy, n)
	} else {
		s.clearBeside(s.buf, n)
		err = s.out.Commit(cy, n)
	}
	if y+n >= s.need {
		// Done (rows past the bottom take a buffer again and give it
		// back here).
		putScratch(&s.scratch)
	}
	return err
}

// commitScratch hands the n rows of the frame in scratch, from canvas row
// cy, to the output sink, in batches.
func (s *FrameRows) commitScratch(cy, n int) error {
	src, fw4, x0 := *s.scratch, s.frame.Dx()*4, s.frame.Min.X*4
	for i, k := 0, s.batch(); i < n; i += k {
		m := min(k, n-i)
		b := s.out.Buffer(cy+i, m)
		st := s.out.Stride()
		for r := range m {
			copy(b[r*st+x0:r*st+x0+fw4], src[(i+r)*fw4:])
		}
		s.clearBeside(b, m)
		if err := s.out.Commit(cy+i, m); err != nil {
			return err
		}
	}
	return nil
}

// clearBeside clears the columns beside the frame, inside the crop, in the
// n rows of b, a buffer of the output sink.
func (s *FrameRows) clearBeside(b []byte, n int) {
	st := s.out.Stride()
	x0, x1 := s.frame.Min.X*4, s.frame.Max.X*4
	for r := range n {
		row := b[r*st : r*st+st]
		if s.left4 < x0 {
			clear(row[s.left4:x0])
		}
		if x1 < s.right4 {
			clear(row[x1:s.right4])
		}
	}
}

// NeedRows implements Sink.
func (s *FrameRows) NeedRows() int { return s.need }
