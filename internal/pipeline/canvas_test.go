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
	"bytes"
	"fmt"
	"image"
	"math/rand"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/resample"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// placeRef returns a w x h transparent canvas with src placed at its rect
// frame (which may extend past the canvas), the pixels a CanvasSink must
// give.
func placeRef(w, h int, src *image.NRGBA, frame image.Rectangle) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := max(frame.Min.Y, 0); y < min(frame.Max.Y, h); y++ {
		for x := max(frame.Min.X, 0); x < min(frame.Max.X, w); x++ {
			copy(out.Pix[y*out.Stride+4*x:][:4], src.Pix[(y-frame.Min.Y)*src.Stride+4*(x-frame.Min.X):])
		}
	}
	return out
}

// feedOver is feed for a decoder that stops at a batch boundary past
// NeedRows (as VP8 stops at a macroblock row): it delivers up to over rows
// more, as long as the frame has them.
func feedOver(t testing.TB, s Sink, src *image.NRGBA, r *rand.Rand, over int) {
	t.Helper()
	h, w4 := src.Rect.Dy(), src.Rect.Dx()*4
	limit := min(h, s.NeedRows()+over)
	for y := 0; y < limit; {
		n := min(1+r.Intn(25), h-y)
		buf := s.Buffer(y, n)
		st := s.Stride()
		if len(buf) < (n-1)*st+w4 {
			t.Fatalf("Buffer(%d, %d): len = %d, want >= %d", y, n, len(buf), (n-1)*st+w4)
		}
		for i := range n {
			copy(buf[i*st:i*st+w4], src.Pix[(y+i)*src.Stride:])
		}
		if err := s.Commit(y, n); err != nil {
			t.Fatalf("Commit(%d, %d): %v", y, n, err)
		}
		y += n
	}
}

// TestParamsOutput checks that Output accepts the Params NewSink accepts,
// with the same error, and gives the crop and the size of its output.
func TestParamsOutput(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 3000; i++ {
		p := Params{SrcW: r.Intn(40) - 2, SrcH: r.Intn(40) - 2, Flip: r.Intn(2) == 0, Premultiply: r.Intn(2) == 0}
		if r.Intn(2) == 0 {
			x, y := r.Intn(45)-3, r.Intn(45)-3
			p.Crop = image.Rect(x, y, x+r.Intn(45)-3, y+r.Intn(45)-3)
		}
		if r.Intn(2) == 0 {
			p.ScaleW, p.ScaleH = r.Intn(70)-3, r.Intn(70)-3
		}
		crop, w, h, err := p.Output()
		sink, result, err2 := NewSink(p)
		if fmt.Sprint(err) != fmt.Sprint(err2) || status.CodeOf(err) != status.CodeOf(err2) {
			t.Fatalf("%+v: Output error %v, NewSink %v", p, err, err2)
		}
		if err != nil {
			continue
		}
		want := image.Rect(0, 0, p.SrcW, p.SrcH)
		if !p.Crop.Empty() {
			want = p.Crop
		}
		feed(t, sink, randomImage(r, p.SrcW, p.SrcH), 0, r, false)
		if img := result(); crop != want || img.Rect != image.Rect(0, 0, w, h) {
			t.Fatalf("%+v: Output %v %dx%d, want %v and the output %v", p, crop, w, h, want, img.Rect)
		}
	}
	defer func(old uint64) { maxOutputBytes = old }(maxOutputBytes)
	maxOutputBytes = 4 * 10 * 10
	for _, p := range []Params{{SrcW: 10, SrcH: 11}, {SrcW: 10, SrcH: 10, ScaleW: 11, ScaleH: 10}, {SrcW: 30, SrcH: 1, ScaleW: 29, ScaleH: 1}} {
		_, _, _, err := p.Output()
		if _, _, err2 := NewSink(p); status.CodeOf(err) != utils.Vp8StatusOutOfMemory || fmt.Sprint(err) != fmt.Sprint(err2) {
			t.Errorf("%+v: %v, NewSink %v; want VP8_STATUS_OUT_OF_MEMORY", p, err, err2)
		}
	}
}

// TestNewCanvas checks that NewCanvas lends the memory of reuse when it is
// large enough, and says so, and otherwise allocates a transparent image.
func TestNewCanvas(t *testing.T) {
	reuse := &image.NRGBA{Pix: bytes.Repeat([]byte{0xaa}, 4*6*5+7)}
	img, dirty, err := NewCanvas(6, 5, reuse)
	if err != nil || !dirty || &img.Pix[0] != &reuse.Pix[0] || len(img.Pix) != 4*6*5 || cap(img.Pix) != cap(reuse.Pix) || img.Stride != 24 || img.Rect != image.Rect(0, 0, 6, 5) {
		t.Fatalf("reused: %v %v %v", img.Rect, dirty, err)
	}
	for _, reuse := range []*image.NRGBA{nil, {Pix: make([]byte, 4*7*5-1)}} {
		img, dirty, err := NewCanvas(7, 5, reuse)
		if err != nil || dirty || img.Rect != image.Rect(0, 0, 7, 5) || !bytes.Equal(img.Pix, make([]byte, 4*7*5)) {
			t.Fatalf("new: %v %v %v", img.Rect, dirty, err)
		}
	}
	for _, s := range []image.Point{{0, 3}, {3, 0}, {-1, 2}} {
		if _, _, err := NewCanvas(s.X, s.Y, nil); status.CodeOf(err) != utils.Vp8StatusInvalidParam {
			t.Errorf("%v: %v, want VP8_STATUS_INVALID_PARAM", s, err)
		}
	}
	defer func(old uint64) { maxOutputBytes = old }(maxOutputBytes)
	maxOutputBytes = 4 * 10 * 10
	if _, _, err := NewCanvas(10, 10, nil); err != nil {
		t.Errorf("at the limit: %v", err)
	}
	if _, _, err := NewCanvas(10, 11, &image.NRGBA{Pix: make([]byte, 1000)}); status.CodeOf(err) != utils.Vp8StatusOutOfMemory {
		t.Errorf("above the limit: %v, want VP8_STATUS_OUT_OF_MEMORY", err)
	}
}

// TestClearOutside checks ClearOutside on every row range of images with
// keep rectangles inside, across and outside them.
func TestClearOutside(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 2000; i++ {
		w, h := 1+r.Intn(9), 1+r.Intn(9)
		x, y := r.Intn(w+4)-2, r.Intn(h+4)-2
		keep := image.Rect(x, y, x+r.Intn(w+3), y+r.Intn(h+3))
		y0 := r.Intn(h + 1)
		y1 := y0 + r.Intn(h-y0+1)
		img := &image.NRGBA{Pix: make([]byte, 4*w*h), Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
		r.Read(img.Pix)
		want := bytes.Clone(img.Pix)
		k := keep.Intersect(img.Rect)
		for yy := y0; yy < y1; yy++ {
			for xx := range w {
				if !image.Pt(xx, yy).In(k) {
					clear(want[yy*4*w+4*xx:][:4])
				}
			}
		}
		ClearOutside(img, keep, y0, y1)
		if !bytes.Equal(img.Pix, want) {
			t.Fatalf("%dx%d, keep %v, rows [%d, %d)", w, h, keep, y0, y1)
		}
	}
}

// TestCanvasSink places random frames on canvases, inside them (direct
// mode, and the same with UseScratch) and cut by their edges (scratch
// mode, the canvas being a crop of a larger one), with decoders that stop
// at NeedRows or deliver rows past it: the canvas must hold the frame's
// visible pixels and nothing else may change.
func TestCanvasSink(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for i := 0; i < 3000; i++ {
		w, h := 1+r.Intn(30), 1+r.Intn(30)
		fw, fh := 1+r.Intn(w+8), 1+r.Intn(h+8)
		x, y := r.Intn(w+fw+4)-fw-2, r.Intn(h+fh+4)-fh-2
		if i%3 == 0 {
			// Inside the canvas.
			fw, fh = min(fw, w), min(fh, h)
			x, y = r.Intn(w-fw+1), r.Intn(h-fh+1)
		}
		frame := image.Rect(x, y, x+fw, y+fh)
		src := randomImage(r, fw, fh)
		want := placeRef(w, h, src, frame)
		for _, scratch := range []bool{false, true} {
			canvas := &image.NRGBA{Pix: make([]byte, 4*w*h), Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
			s := NewCanvasSink(canvas, frame)
			if scratch {
				s.UseScratch()
			}
			vis := frame.Intersect(canvas.Rect)
			if s.Visible() != vis {
				t.Fatalf("frame %v on %dx%d: visible %v, want %v", frame, w, h, s.Visible(), vis)
			}
			wantNeed := 0
			if !vis.Empty() {
				wantNeed = vis.Max.Y - frame.Min.Y
			}
			if s.NeedRows() != wantNeed {
				t.Fatalf("frame %v on %dx%d: NeedRows %d, want %d", frame, w, h, s.NeedRows(), wantNeed)
			}
			if s.NeedRows() > 0 {
				feedOver(t, s, src, r, r.Intn(3)*8)
			}
			if !bytes.Equal(canvas.Pix, want.Pix) {
				t.Fatalf("frame %v on %dx%d (scratch %v): canvas differs", frame, w, h, scratch)
			}
			if s.scratch != nil {
				t.Fatalf("frame %v on %dx%d: scratch kept", frame, w, h)
			}
			if direct := !scratch && vis == frame; s.direct != direct {
				t.Fatalf("frame %v on %dx%d: direct %v, want %v", frame, w, h, s.direct, direct)
			}
		}
	}
}

// TestCanvasSinkRelease checks Release on a sink whose decode stopped
// before the last row: the scratch rows go back to the pool, and the
// sink drops the canvas; Reset makes it work again.
func TestCanvasSinkRelease(t *testing.T) {
	canvas := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	s := NewCanvasSink(canvas, image.Rect(2, 2, 6, 6))
	s.UseScratch()
	s.Buffer(0, 2)
	if s.scratch == nil {
		t.Fatal("no scratch rows")
	}
	s.Release()
	if *s != (CanvasSink{}) {
		t.Fatalf("Release kept %+v", *s)
	}
	s.Release()
	s.Reset(canvas, image.Rect(0, 0, 8, 8))
	if s.NeedRows() != 8 || !s.direct {
		t.Fatalf("after Reset: NeedRows %d, direct %v", s.NeedRows(), s.direct)
	}
}

// TestCanvasSinkWindow checks the window of direct mode: the frame's rows
// at the stride of the canvas, ending with the frame's last pixel, so
// that with the frame in the bottom-right corner of a canvas that ends
// at a guard page, a decoder writing past a row of the frame would fault.
func TestCanvasSinkWindow(t *testing.T) {
	r := rand.New(rand.NewSource(4))
	for _, fw := range []int{1, 2, 33, 34, 65, 66, 129, 130} {
		w, h, fh := fw+3, 21, 17
		canvas := &image.NRGBA{Pix: guardedBytes(t, 4*w*h, true), Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
		clear(canvas.Pix)
		frame := image.Rect(w-fw, h-fh, w, h)
		s := NewCanvasSink(canvas, frame)
		src := randomImage(r, fw, fh)
		for y := 0; y < fh; {
			n := min(1+r.Intn(16), fh-y)
			b := s.Buffer(y, n)
			if len(b) != (n-1)*canvas.Stride+4*fw || s.Stride() != canvas.Stride || &b[0] != &canvas.Pix[(frame.Min.Y+y)*canvas.Stride+4*frame.Min.X] {
				t.Fatalf("fw %d: Buffer(%d, %d): %d bytes, stride %d", fw, y, n, len(b), s.Stride())
			}
			for i := range n {
				copy(b[i*canvas.Stride:i*canvas.Stride+4*fw], src.Pix[(y+i)*src.Stride:])
			}
			s.Commit(y, n)
			y += n
		}
		if want := placeRef(w, h, src, frame); !bytes.Equal(canvas.Pix, want.Pix) {
			t.Fatalf("fw %d: canvas differs", fw)
		}
	}
}

// canvasRef feeds a whole canvas, transparent with src placed at frame,
// to NewSink(p), in random batches: the output FrameRows must give.
func canvasRef(t testing.TB, p Params, src *image.NRGBA, frame image.Rectangle, r *rand.Rand) *image.NRGBA {
	t.Helper()
	p.Dst = nil
	sink, result, err := NewSink(p)
	if err != nil {
		t.Fatal(err)
	}
	feed(t, sink, placeRef(p.SrcW, p.SrcH, src, frame), 0, r, false)
	return result()
}

// TestFrameRows checks that FrameRows gives the output of the whole canvas
// fed to NewSink, for random frames on random canvases, with Crop, Scale
// (with and without premultiplied rescaling), Flip and a dirty Dst, with
// decoders that stop at NeedRows or deliver rows past it, and with
// decoders that deliver premultiplied rows (a palette image) when
// AcceptPremultiplied lets them, which it does exactly for premultiplied
// rescaling; and that it writes nothing beyond the bytes of Dst it is
// given. Half of the cases bound the batches of canvas rows to a few rows,
// as a canvas much wider than the frame does (TestFrameRowsBatches).
func TestFrameRows(t *testing.T) {
	defer func(old int) { rowsBatchBytes = old }(rowsBatchBytes)
	r := rand.New(rand.NewSource(5))
	for i := 0; i < 3000; i++ {
		rowsBatchBytes = 1 << 20
		w, h := 1+r.Intn(30), 1+r.Intn(30)
		if r.Intn(2) == 0 {
			rowsBatchBytes = r.Intn(4 * w * 4)
		}
		fw, fh := 1+r.Intn(w), 1+r.Intn(h)
		x, y := r.Intn(w-fw+1), r.Intn(h-fh+1)
		frame := image.Rect(x, y, x+fw, y+fh)
		p := Params{SrcW: w, SrcH: h, Flip: r.Intn(2) == 0, Premultiply: r.Intn(4) != 0}
		if r.Intn(2) == 0 {
			cx, cy := r.Intn(w), r.Intn(h)
			p.Crop = image.Rect(cx, cy, cx+1+r.Intn(w-cx), cy+1+r.Intn(h-cy))
		}
		if r.Intn(2) == 0 {
			p.ScaleW, p.ScaleH = 1+r.Intn(40), 1+r.Intn(40)
		}
		src := randomImage(r, fw, fh)
		want := canvasRef(t, p, src, frame, r)
		buf := bytes.Repeat([]byte{0xaa}, len(want.Pix)+5)
		if r.Intn(2) == 0 {
			p.Dst = &image.NRGBA{Pix: buf[: 0 : len(want.Pix)+1]}
		}
		s, result, err := NewFrameRows(p, frame)
		if err != nil {
			t.Fatal(err)
		}
		fill := func() {
			for {
				more, err := s.Fill(1 + r.Intn(20))
				if err != nil {
					t.Fatal(err)
				}
				if !more {
					return
				}
			}
		}
		fill()
		visible := frame.Overlaps(image.Rect(0, 0, w, h))
		if !p.Crop.Empty() {
			visible = frame.Overlaps(p.Crop)
		}
		if (s.NeedRows() > 0) != visible {
			t.Fatalf("%+v, frame %v: NeedRows %d", p, frame, s.NeedRows())
		}
		if s.NeedRows() > 0 {
			rows := src
			if r.Intn(2) == 0 {
				accepted := s.AcceptPremultiplied()
				if accepted != (p.ScaleW > 0 && p.Premultiply) {
					t.Fatalf("%+v, frame %v: AcceptPremultiplied %v", p, frame, accepted)
				}
				if accepted {
					pre := *src
					pre.Pix = bytes.Clone(src.Pix)
					resample.PremultiplyRGBA(pre.Pix)
					rows = &pre
				}
			}
			feedOver(t, s, rows, r, r.Intn(2)*8)
		}
		s.Done()
		fill()
		if s.AcceptPremultiplied() {
			t.Fatalf("%+v, frame %v: AcceptPremultiplied once every row is out", p, frame)
		}
		got := result()
		if got.Rect != want.Rect || !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("%+v, frame %v: output differs", p, frame)
		}
		if p.Dst != nil && (&got.Pix[0] != &buf[0] || !bytes.Equal(buf[len(want.Pix):], bytes.Repeat([]byte{0xaa}, 5))) {
			t.Fatalf("%+v, frame %v: Dst not used, or written past", p, frame)
		}
	}
}

// batchSink records the largest batch of rows asked of its Sink.
type batchSink struct {
	Sink
	most int
}

func (s *batchSink) Buffer(y, n int) []byte {
	s.most = max(s.most, n)
	return s.Sink.Buffer(y, n)
}

// TestFrameRowsBatches checks that FrameRows never hands its output sink a
// batch of more than rowsBatchBytes of canvas rows, or one row, whatever
// the batches of Fill and of the frame decoder (up to 25 rows, as VP8
// gives): the output sink takes scratch memory for each batch, and a row
// of a canvas 1<<24 pixels wide is 64 MiB. A larger batch of the decoder
// goes through scratch rows of the frame's width, given back to the pool
// once the frame is done; the output is still that of the whole canvas.
func TestFrameRowsBatches(t *testing.T) {
	defer func(old int) { rowsBatchBytes = old }(rowsBatchBytes)
	r := rand.New(rand.NewSource(9))
	own := 0
	for i := 0; i < 2000; i++ {
		w, h := 1+r.Intn(40), 1+r.Intn(60)
		fw, fh := 1+r.Intn(w), 1+r.Intn(h)
		x, y := r.Intn(w-fw+1), r.Intn(h-fh+1)
		frame := image.Rect(x, y, x+fw, y+fh)
		p := Params{SrcW: w, SrcH: h, Flip: true, Premultiply: true}
		if r.Intn(2) == 0 {
			cx, cy := r.Intn(w), r.Intn(h)
			p.Crop = image.Rect(cx, cy, cx+1+r.Intn(w-cx), cy+1+r.Intn(h-cy))
		}
		if r.Intn(3) != 0 {
			p.Flip = r.Intn(2) == 0
			p.ScaleW, p.ScaleH = 1+r.Intn(40), 1+r.Intn(40)
		}
		rowsBatchBytes = r.Intn(4 * w * 5)
		most := max(1, rowsBatchBytes/(4*w))
		src := randomImage(r, fw, fh)
		want := canvasRef(t, p, src, frame, r)
		s, result, err := NewFrameRows(p, frame)
		if err != nil {
			t.Fatal(err)
		}
		out := &batchSink{Sink: s.out}
		s.out = out
		for more := true; more; {
			if more, err = s.Fill(1 + r.Intn(70)); err != nil {
				t.Fatal(err)
			}
		}
		for y := 0; y < min(fh, s.NeedRows()+r.Intn(2)*8); {
			n := min(1+r.Intn(25), fh-y)
			b := s.Buffer(y, n)
			st := s.Stride()
			if s.own {
				own++
				if st != 4*fw || len(b) != n*st {
					t.Fatalf("%+v, frame %v: Buffer(%d, %d) of the frame's width: %d bytes, stride %d", p, frame, y, n, len(b), st)
				}
			}
			for i := range n {
				copy(b[i*st:i*st+4*fw], src.Pix[(y+i)*src.Stride:])
			}
			if err := s.Commit(y, n); err != nil {
				t.Fatal(err)
			}
			y += n
		}
		if s.scratch != nil {
			t.Fatalf("%+v, frame %v: scratch kept once the frame is done", p, frame)
		}
		s.Done()
		for more := true; more; {
			if more, err = s.Fill(1 + r.Intn(70)); err != nil {
				t.Fatal(err)
			}
		}
		if out.most > most {
			t.Fatalf("%+v, frame %v: a batch of %d rows of %d bytes, rowsBatchBytes %d", p, frame, out.most, 4*w, rowsBatchBytes)
		}
		if got := result(); got.Rect != want.Rect || !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("%+v, frame %v: output differs", p, frame)
		}
	}
	if own < 1000 {
		t.Errorf("%d batches of the frame's width", own)
	}
}

// TestFrameRowsUndelivered checks that the rows of the frame that a
// decoder does not deliver come out transparent, not stale, once Done, and
// that Done gives back the scratch rows of the frame's width (batches of
// one canvas row).
func TestFrameRowsUndelivered(t *testing.T) {
	defer func(old int) { rowsBatchBytes = old }(rowsBatchBytes)
	rowsBatchBytes = 4 * 8
	p := Params{SrcW: 8, SrcH: 10, Flip: true, Dst: &image.NRGBA{Pix: bytes.Repeat([]byte{0xaa}, 4*8*10)}}
	frame := image.Rect(2, 3, 6, 9)
	s, result, err := NewFrameRows(p, frame)
	if err != nil {
		t.Fatal(err)
	}
	src := randomImage(rand.New(rand.NewSource(6)), 4, 6)
	for more := true; more; {
		if more, err = s.Fill(2); err != nil {
			t.Fatal(err)
		}
	}
	b := s.Buffer(0, 2)
	for i := range 2 {
		copy(b[i*s.Stride():i*s.Stride()+16], src.Pix[i*src.Stride:])
	}
	s.Commit(0, 2)
	if !s.own || s.scratch == nil {
		t.Fatal("two rows of the frame not in scratch")
	}
	s.Done()
	if s.scratch != nil {
		t.Fatal("Done keeps the scratch rows")
	}
	for more := true; more; {
		if more, err = s.Fill(3); err != nil {
			t.Fatal(err)
		}
	}
	part := image.NewNRGBA(src.Rect)
	copy(part.Pix, src.Pix[:2*src.Stride])
	want := flipRef(placeRef(8, 10, part, frame))
	if got := result(); !bytes.Equal(got.Pix, want.Pix) {
		t.Fatal("output differs")
	}
}

// TestFrameRowsErrors checks that NewFrameRows refuses what NewSink
// refuses.
func TestFrameRowsErrors(t *testing.T) {
	for _, p := range []Params{{SrcW: 0, SrcH: 5}, {SrcW: 10, SrcH: 10, Crop: image.Rect(5, 5, 11, 6)}, {SrcW: 10, SrcH: 10, ScaleW: -1}} {
		if _, _, err := NewFrameRows(p, image.Rect(0, 0, 1, 1)); status.CodeOf(err) != utils.Vp8StatusInvalidParam {
			t.Errorf("%+v: %v, want VP8_STATUS_INVALID_PARAM", p, err)
		}
	}
}

// failSink is a Sink whose Commit fails.
type failSink struct{ Sink }

func (failSink) Commit(y, n int) error { return status.New(utils.Vp8StatusUserAbort, "stop") }

// TestFrameRowsCommitError checks that Fill and Commit return the error of
// the output sink.
func TestFrameRowsCommitError(t *testing.T) {
	s, _, err := NewFrameRows(Params{SrcW: 4, SrcH: 6}, image.Rect(0, 2, 4, 4))
	if err != nil {
		t.Fatal(err)
	}
	s.out = failSink{s.out}
	if more, err := s.Fill(8); more || status.CodeOf(err) != utils.Vp8StatusUserAbort {
		t.Errorf("Fill: %v, %v", more, err)
	}
	s.Buffer(0, 1)
	if err := s.Commit(0, 1); status.CodeOf(err) != utils.Vp8StatusUserAbort {
		t.Errorf("Commit: %v", err)
	}
	// Rows of the frame's width, handed over in batches of one row.
	defer func(old int) { rowsBatchBytes = old }(rowsBatchBytes)
	rowsBatchBytes = 16
	s.Buffer(0, 2)
	if err := s.Commit(0, 2); !s.own || status.CodeOf(err) != utils.Vp8StatusUserAbort || s.scratch != nil {
		t.Errorf("Commit from scratch: %v", err)
	}
}

// TestSinkRowsPastBottom checks that the crop and scale sinks give their
// scratch buffer back when a decoder delivers rows past their bottom.
func TestSinkRowsPastBottom(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	src := randomImage(r, 9, 20)
	for _, p := range []Params{
		{SrcW: 9, SrcH: 20, Crop: image.Rect(1, 2, 7, 9)},
		{SrcW: 9, SrcH: 20, Crop: image.Rect(0, 2, 9, 9), Flip: true},
		{SrcW: 9, SrcH: 20, Crop: image.Rect(1, 2, 7, 9), ScaleW: 3, ScaleH: 4, Premultiply: true},
	} {
		sink, result, err := NewSink(p)
		if err != nil {
			t.Fatal(err)
		}
		feed(t, sink, src, 4, r, true)
		var sc *[]byte
		switch s := sink.(type) {
		case *cropSink:
			sc = s.scratch
		case *scaleSink:
			sc = s.scratch
		}
		if sc != nil {
			t.Errorf("%+v: scratch kept after rows past the bottom", p)
		}
		want := canvasRef(t, p, src, src.Rect, r)
		if got := result(); !bytes.Equal(got.Pix, want.Pix) {
			t.Errorf("%+v: output differs", p)
		}
	}
}
