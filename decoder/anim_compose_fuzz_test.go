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
	"bytes"
	"fmt"
	"image"
	"io"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/internal/vp8"
	"github.com/kolesa-team/go-webp/v2/internal/vp8l"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
)

// fuzzChoices turns the input of a fuzz target into the choices of
// randomAnimComposeCase: next(n) takes the bytes that a number below n
// needs, big-endian, and returns it modulo n; 0 once the input runs out.
type fuzzChoices []byte

func (b *fuzzChoices) next(n int) int {
	if n <= 1 {
		return 0
	}
	v := 0
	for m := n - 1; m > 0; m >>= 8 {
		v <<= 8
		if len(*b) > 0 {
			v |= int((*b)[0])
			*b = (*b)[1:]
		}
	}
	return v % n
}

// FuzzAnimCompose builds an animation from its input
// (randomAnimComposeCase: a canvas up to 64 x 64, up to 8 frames from the
// pool of bitstreams, random ANMF fields), with a crop chosen by
// animFuzzCrop, and requires:
//   - animCompositor to give the canvases, timestamps and verdicts of the
//     reference model, the crop of its canvases with a crop; with threads,
//     scratch rows or a lent canvas full of stale bytes (T14) as the input
//     asks, the reference composing without threads (checkAnimCompose);
//   - each frame to allocate at most 16 bytes per pixel of the frame and 16
//     per byte of its bitstream, plus 96 KiB, and the first frame 4 bytes
//     per pixel of the crop more (checkAnimComposeAllocs);
//   - AnimationDecoder, with that crop and the Scale and Flip the input
//     asks for, to give the reference's canvases cut to the crop, then
//     resampled as the pipeline resamples a still picture of them
//     (checkAnimTransform).
//
// The helper goroutines start on frames this small, as in
// TestAnimationThreads.
func FuzzAnimCompose(f *testing.F) {
	limit := workers.SetLimitForTest(4)
	f.Cleanup(func() { workers.SetLimitForTest(limit) })
	f.Cleanup(vp8.SetThreadsForTest(1, 0))
	smallBands(f, 4, 64)
	f.Cleanup(vp8l.SetAsyncForTest())
	r := rand.New(rand.NewPCG(31, 32))
	for i := range 12 {
		b := make([]byte, 16+24*i)
		noise(r, b)
		f.Add(b)
	}
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		in := fuzzChoices(data)
		c := randomAnimComposeCase(t, in.next)
		dm, err := container.Demux(c.data, nil)
		if err == nil {
			c.crop = animFuzzCrop(&dm, c.crop, in.next)
		}
		checkAnimCompose(t, c)
		if err != nil {
			return
		}
		checkAnimComposeAllocs(t, &dm, c)
		o := &Options{UseThreads: c.threads, Flip: in.next(2) == 1}
		crop := c.crop
		if crop.Empty() {
			crop = image.Rect(0, 0, dm.CanvasWidth, dm.CanvasHeight)
		} else {
			o.Crop = cropOpt(crop.Min.X, crop.Min.Y, crop.Dx(), crop.Dy())
		}
		if in.next(2) == 1 {
			o.Scale = image.Rectangle{Max: image.Pt(1+in.next(2*crop.Dx()+1), 1+in.next(2*crop.Dy()+1))}
		}
		var modes []string
		if c.scratch {
			modes = append(modes, "scratch")
		}
		if c.garbage {
			modes = append(modes, "garbage")
		}
		checkAnimTransform(t, c.data, o, modes...)
	})
}

// animFuzzCrop returns the crop of the canvas of dm (empty for all of it)
// that next chooses: crop, the one of randomAnimComposeCase; none; one
// whose edges cut a frame on the sides next chooses, each such edge
// strictly inside the frame and each other edge outside it or on its
// border (animCutSpan); or one strictly inside the canvas from an odd
// corner.
func animFuzzCrop(dm *container.Demuxed, crop image.Rectangle, next func(int) int) image.Rectangle {
	w, h := dm.CanvasWidth, dm.CanvasHeight
	switch next(4) {
	case 0:
		return crop
	case 1:
		return image.Rectangle{}
	case 2:
		f := &dm.Frames[next(len(dm.Frames))]
		sides := 1 + next(15) // left, right, top, bottom
		x0, x1, okX := animCutSpan(int(f.X), int(f.X)+int(f.Width), w, sides&1 != 0, sides&2 != 0, next)
		y0, y1, okY := animCutSpan(int(f.Y), int(f.Y)+int(f.Height), h, sides&4 != 0, sides&8 != 0, next)
		if okX && okY {
			return image.Rect(x0, y0, x1, y1)
		}
		return crop
	}
	if w < 3 || h < 3 {
		return crop
	}
	x0, y0 := 1+2*next((w-1)/2), 1+2*next((h-1)/2)
	return image.Rect(x0, y0, x0+1+next(w-1-x0), y0+1+next(h-1-y0))
}

// animCutSpan returns the span [lo, hi) of a crop along one axis of a
// canvas of size pixels, for a frame that spans [a, b) of it (0 <= a < b
// <= size): with cutLo the crop starts strictly inside the frame (a < lo
// < b), else at or before its start (lo <= a); with cutHi it ends strictly
// inside the frame (hi < b), else at or after its end (hi >= b). It
// reports false when the frame is too narrow for the cuts asked.
func animCutSpan(a, b, size int, cutLo, cutHi bool, next func(int) int) (lo, hi int, ok bool) {
	inner := b - a - 1 // the positions strictly inside the frame
	if cutLo && cutHi {
		inner-- // and one more for the end
	}
	if (cutLo || cutHi) && inner < 1 {
		return 0, 0, false
	}
	if cutLo {
		lo = a + 1 + next(inner)
	} else {
		lo = next(a + 1)
	}
	if cutHi {
		from := max(lo, a) + 1
		hi = from + next(b-from)
	} else {
		hi = b + next(size-b+1)
	}
	return lo, hi, true
}

// checkAnimComposeAllocs composes c again, frame by frame, and requires
// each frame to allocate at most 16 bytes per pixel of the frame and 16
// per byte of its bitstream, plus 96 KiB for the tables of the decoder (at
// most 45 KiB measured, with and without purego and the race detector, on
// 386 too), and the first frame the canvas, 4 bytes per pixel of the crop,
// more: the memory of a frame is c*(canvas + frame) + O(input), whatever
// the frames before it. The bitstreams come from the pool, so the slack
// covers all of them. TestAnimComposeAllocs counts the allocations of
// frames outside the crop exactly (none).
func checkAnimComposeAllocs(t *testing.T, dm *container.Demuxed, c animComposeCase) {
	t.Helper()
	a := newAnimCompositor(dm, c.crop, nil)
	a.forceScratch = c.scratch
	cfg := &Config{UseThreads: c.threads}
	canvas := uint64(a.crop.Dx()) * uint64(a.crop.Dy())
	for k := range dm.Frames {
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		_, _, err := a.next(cfg, call{})
		runtime.ReadMemStats(&m1)
		f := &dm.Frames[k]
		limit := 16*uint64(f.Width)*uint64(f.Height) + 16*uint64(len(f.Fragment)) + 96<<10
		if k == 0 {
			limit += 4 * canvas
		}
		if got := m1.TotalAlloc - m0.TotalAlloc; got > limit {
			t.Fatalf("%v: frame %d (%dx%d, %d bytes) allocates %d bytes, over %d", c, k, f.Width, f.Height, len(f.Fragment), got, limit)
		}
		if err != nil {
			return
		}
	}
}

// checkAnimTransform decodes data with the AnimationDecoder of o (its
// Crop, Scale, Flip and UseThreads), in the modes of setAnimMode given,
// and holds it to the reference model, composing without threads: the
// same verdict for the file; Info; each frame the reference's canvas cut
// to the crop, then scaled as the decoder scales a lossless still picture
// of it (scaledByDecode, Flip included) or flipped; FrameInfo from the
// reference's frame; after the last frame io.EOF, or the error of the
// frame where the reference fails, with its code, or with a crop that
// frame or none (K1: the reference fails, so its canvases end there). It
// returns the number of frames compared.
func checkAnimTransform(t *testing.T, data []byte, o *Options, modes ...string) int {
	t.Helper()
	msg := fmt.Sprintf("Crop %v Scale %v Flip %v UseThreads %v %v", o.Crop, o.Scale.Max, o.Flip, o.UseThreads, modes)
	ref, refErr := newRefAnimDecoder(data, &Config{})
	d, err := NewDecoderBytes(data, nil)
	if err != nil {
		t.Fatalf("%s: NewDecoderBytes: %v", msg, err)
	}
	a, err := d.Animation(o)
	if refErr != nil {
		if err == nil || status.CodeOf(err) != status.CodeOf(refErr) {
			t.Fatalf("%s: Animation: %v; the reference: %v", msg, err, refErr)
		}
		return 0
	}
	if err != nil {
		t.Fatalf("%s: Animation: %v", msg, err)
	}
	defer a.Release()
	for _, mode := range modes {
		setAnimMode(a, mode)
	}
	cw, ch := ref.canvasWidth, ref.canvasHeight
	crop := image.Rect(0, 0, cw, ch)
	if o.Crop.Max.X > 0 {
		crop = image.Rectangle{Min: o.Crop.Min, Max: o.Crop.Min.Add(o.Crop.Max)}
	}
	w, h := crop.Dx(), crop.Dy()
	if o.Scale.Max.X > 0 {
		w, h = o.Scale.Max.X, o.Scale.Max.Y
	}
	if info := a.Info(); info.Width != w || info.Height != h || info.CanvasWidth != cw || info.CanvasHeight != ch || info.FrameCount != ref.frameCount {
		t.Fatalf("%s: Info %+v, want %dx%d of a %dx%d canvas of %d frames", msg, info, w, h, cw, ch, ref.frameCount)
	}
	var start time.Duration
	for k := 0; ; k++ {
		img, fi, err := a.Next()
		if !ref.hasMoreFrames() {
			if err != io.EOF {
				t.Fatalf("%s: after the last frame: %v, want io.EOF", msg, err)
			}
			return k
		}
		canvas, _, refErr := ref.getNext()
		if refErr != nil {
			switch {
			case err == nil && crop == image.Rect(0, 0, cw, ch):
				t.Fatalf("%s: frame %d decoded, the reference fails: %v", msg, k, refErr)
			case err != nil && status.CodeOf(err) != status.CodeOf(refErr):
				t.Fatalf("%s: frame %d fails with %v, the reference with %v", msg, k, err, refErr)
			}
			return k
		}
		if err != nil {
			t.Fatalf("%s: frame %d: %v; the reference decodes it", msg, k, err)
		}
		want := subImage(&image.NRGBA{Pix: canvas, Stride: 4 * cw, Rect: image.Rect(0, 0, cw, ch)}, crop)
		switch {
		case o.Scale.Max.X > 0:
			want = scaledByDecode(t, want, w, h, o.Flip)
		case o.Flip:
			want = flipped(want)
		}
		if img.Rect != want.Rect {
			t.Fatalf("%s: frame %d: bounds %v, want %v", msg, k, img.Rect, want.Rect)
		}
		for y := range h {
			if !bytes.Equal(img.Pix[y*img.Stride:][:4*w], want.Pix[y*want.Stride:][:4*w]) {
				t.Fatalf("%s: frame %d differs from the reference's on row %d", msg, k, y)
			}
		}
		f := &ref.frames[k]
		wantFI := FrameInfo{
			Index:    k,
			Start:    start,
			Duration: time.Duration(f.Duration) * time.Millisecond,
			Rect:     image.Rect(int(f.X), int(f.Y), int(f.X)+int(f.Width), int(f.Y)+int(f.Height)),
		}
		if fi != wantFI {
			t.Fatalf("%s: frame %d: %+v, want %+v", msg, k, fi, wantFI)
		}
		start += wantFI.Duration
	}
}

// TestAnimComposeCropInside composes frames that each cover the canvas
// (64 x 48) through crops strictly inside it, so that every edge of the
// crop cuts every frame, from odd corners: lossy frames with and without
// alpha, lossless ones with alpha (one with the alpha hint off) and
// without, blended over the frame before, not blended, disposed to the
// background. The compositor must give the crop of the reference's
// canvases in every mode, and AnimationDecoder the same, also scaled
// and flipped (with -short, in each mode on two of the crops).
func TestAnimComposeCropInside(t *testing.T) {
	const w, h = 64, 48
	size := slices.Index(animPoolSizes, image.Pt(w, h))
	if size < 0 {
		t.Fatalf("no %dx%d frame in the pool", w, h)
	}
	le24 := func(b []byte, v int) []byte { return append(b, byte(v), byte(v>>8), byte(v>>16)) }
	chunks := [][]byte{vp8xChunk(0x02|0x10, w, h), riffChunk("ANIM", []byte{0x40, 0x80, 0xc0, 0x7f, 0, 0})}
	frames := []struct {
		kind   int
		method byte // bit 1: no blend; bit 0: dispose to the background
	}{
		{animKindLossy, 0},
		{animKindLossyAlpha, 0}, // blended over frame 1
		{animKindLossless, 1},   // blended over frame 2, then disposed
		{animKindHintOff, 0},    // a keyframe: frame 3 covers the canvas and is disposed
		{animKindLossless, 2},   // not blended: a keyframe
		{animKindLossless, 0},   // blended over frame 5
		{animKindOpaque, 0},     // without alpha: a keyframe
		{animKindLossyAlpha, 0}, // blended over frame 7
	}
	for i, fr := range frames {
		p := le24(le24(nil, 0), 0)
		p = le24(le24(p, w-1), h-1)
		p = le24(p, 10*(i+1))
		p = append(p, fr.method)
		chunks = append(chunks, riffChunk("ANMF", append(p, animPoolChunks(t, fr.kind, size)...)))
	}
	data := riffFile(chunks...)
	crops := []image.Rectangle{
		image.Rect(1, 3, w-3, h-1),
		image.Rect(1, 1, w-1, h-1),
		image.Rect(5, 7, 6, 8),
		image.Rect(31, 1, 33, h-1),
		image.Rect(17, 13, 40, 14),
		image.Rect(3, 9, 4, 40),
	}
	for i, crop := range crops {
		for mode := range 8 {
			c := animComposeCase{data: data, crop: crop, threads: mode&1 != 0, scratch: mode&2 != 0, garbage: mode&4 != 0}
			if n := checkAnimCompose(t, c); n != len(frames) {
				t.Fatalf("%v: %d canvases compared, want %d", c, n, len(frames))
			}
		}
		modes := []string{"direct", "scratch", "garbage"}
		if testing.Short() {
			modes = modes[i%3 : i%3+1] // each mode on two crops
		}
		for _, o := range []Options{
			{},
			{UseThreads: true},
			{Flip: true},
			{Scale: image.Rect(0, 0, 2*crop.Dx()+1, crop.Dy()+2)},
			{Scale: image.Rect(0, 0, (crop.Dx()+1)/2, (crop.Dy()+2)/3), Flip: true},
		} {
			o.Crop = cropOpt(crop.Min.X, crop.Min.Y, crop.Dx(), crop.Dy())
			for _, mode := range modes {
				if n := checkAnimTransform(t, data, &o, mode); n != len(frames) {
					t.Fatalf("%v %+v %s: %d frames compared, want %d", crop, o, mode, n, len(frames))
				}
			}
		}
	}
}
