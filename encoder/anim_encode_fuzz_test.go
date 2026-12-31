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
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// fuzzInput reads the fields of FuzzAnimEncode's input, a byte each;
// past its end it reads zeros.
type fuzzInput struct{ b []byte }

func (r *fuzzInput) byte() byte {
	if len(r.b) == 0 {
		return 0
	}
	c := r.b[0]
	r.b = r.b[1:]
	return c
}

func (r *fuzzInput) intn(n int) int { return int(r.byte()) % n }

// bytes returns the next n bytes (fewer at the end).
func (r *fuzzInput) bytes(n int) []byte {
	n = min(n, len(r.b))
	p := r.b[:n:n]
	r.b = r.b[n:]
	return p
}

// fuzzDurations are the durations a frame of FuzzAnimEncode takes, by its
// duration byte: 0, the longest, fractions of a millisecond that round
// either way, and two invalid ones.
var fuzzDurations = []time.Duration{
	0, time.Millisecond, maxFrameDuration * time.Millisecond, 1500 * time.Microsecond,
	499999, 40 * time.Millisecond, (maxFrameDuration + 1) * time.Millisecond, -1,
}

// fuzzAnim is the animation that FuzzAnimEncode reads from its input.
type fuzzAnim struct {
	w, h   int
	opts   *Options
	anim   *AnimationOptions
	meta   *utils.Metadata
	frames []image.Image
	want   []*image.NRGBA // the frames converted, as AddFrame sees them
	durs   []time.Duration
	// cancelAt is the call cancelled by a countdown of cancelAfter polls
	// (newCountdown): AddFrameContext of frame cancelAt, or
	// EncodeContext if cancelAt is len(frames); -1 for none.
	cancelAt, cancelAfter int
}

// readFuzzAnim builds the animation of data: a canvas of up to 24 x 24,
// lossless or lossy options, up to 8 frames, each the previous one
// changed by an operation of the input (the first one too, from random
// pixels or transparent black) and passed as one of several image types,
// with its duration, and metadata and a cancellation point.
func readFuzzAnim(data []byte) *fuzzAnim {
	in := &fuzzInput{b: data}
	a := &fuzzAnim{w: 1 + in.intn(24), h: 1 + in.intn(24), cancelAt: -1}
	flags := in.byte()
	quality := float32(in.intn(101))
	level := in.intn(10)
	if flags&1 != 0 {
		a.opts, _ = NewLosslessEncoderOptions(PresetDefault, level)
	} else {
		a.opts, _ = NewLossyEncoderOptions(EncodingPreset(in.intn(6)), quality)
		a.opts.Method = level % 7
	}
	if flags&2 != 0 {
		a.opts.Exact = 1
	}
	a.opts.ThreadLevel = flags&4 != 0
	if flags&8 != 0 {
		a.meta = &utils.Metadata{ICCProfile: in.bytes(in.intn(5)), EXIF: in.bytes(in.intn(5)), XMP: in.bytes(in.intn(5))}
		a.opts.Metadata = a.meta
	}
	if flags&16 != 0 {
		a.anim = &AnimationOptions{LoopCount: int(in.byte()) | int(in.byte())<<8, Background: color.NRGBA{in.byte(), in.byte(), in.byte(), in.byte()}}
	}
	n := 1 + in.intn(8)
	if flags&32 != 0 {
		a.cancelAt, a.cancelAfter = in.intn(n+1), in.intn(24)
	}
	rng := rand.New(rand.NewPCG(uint64(in.byte()), uint64(in.byte())))
	canvas := image.NewNRGBA(image.Rect(0, 0, a.w, a.h))
	if flags&128 == 0 { // else transparent black
		for i := range canvas.Pix {
			canvas.Pix[i] = byte(rng.Uint32())
		}
	}
	if flags&64 != 0 { // opaque
		for i := 3; i < len(canvas.Pix); i += 4 {
			canvas.Pix[i] = 255
		}
	}
	for range n {
		canvas = cloneNRGBA(canvas)
		fuzzChange(in, rng, canvas, flags&64 != 0)
		img := fuzzImageType(in.intn(5), canvas)
		a.frames = append(a.frames, img)
		a.want = append(a.want, compactNRGBA(toNRGBA(img)))
		a.durs = append(a.durs, fuzzDurations[in.intn(len(fuzzDurations))])
	}
	return a
}

// compactNRGBA returns a copy of m at the origin, Stride 4 x width.
func compactNRGBA(m *image.NRGBA) *image.NRGBA {
	w, h := m.Rect.Dx(), m.Rect.Dy()
	c := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		copy(c.Pix[y*c.Stride:][:4*w], m.Pix[m.PixOffset(m.Rect.Min.X, m.Rect.Min.Y+y):])
	}
	return c
}

// fuzzChange changes c by the operation the input reads.
func fuzzChange(in *fuzzInput, rng *rand.Rand, c *image.NRGBA, opaque bool) {
	w, h := c.Rect.Dx(), c.Rect.Dy()
	x0, y0 := in.intn(w), in.intn(h)
	x1, y1 := x0+1+in.intn(w-x0), y0+1+in.intn(h-y0)
	px := []byte{in.byte(), in.byte(), in.byte(), in.byte()}
	if opaque {
		px[3] = 255
	}
	set := func(f func(p []byte)) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				f(c.Pix[c.PixOffset(x, y):][:4])
			}
		}
	}
	switch in.intn(8) {
	case 0: // the same frame
	case 1:
		set(func(p []byte) { copy(p, px) })
	case 2:
		set(func(p []byte) {
			for k := range p {
				p[k] = byte(rng.Uint32())
			}
			if opaque {
				p[3] = 255
			}
		})
	case 3: // other colors under alpha 0
		set(func(p []byte) {
			if p[3] == 0 {
				p[0], p[1], p[2] = byte(rng.Uint32()), byte(rng.Uint32()), byte(rng.Uint32())
			}
		})
	case 4: // a small change, which a lossy frame may leave
		set(func(p []byte) { p[px[0]%3] += px[1]%5 - 2 })
	case 5:
		if !opaque {
			set(func(p []byte) { p[3] = px[3] })
		}
	case 6:
		set(func(p []byte) { clear(p) })
	case 7: // a shift by one pixel
		for y := y1 - 1; y > y0; y-- {
			copy(c.Pix[c.PixOffset(x0, y):][:4*(x1-x0)], c.Pix[c.PixOffset(x0, y-1):][:4*(x1-x0)])
		}
	}
}

// fuzzImageType returns c as an image of kind k: c itself, a sub-image of
// a larger NRGBA, an *image.RGBA, an *image.NRGBA64 at another origin, or
// an *image.NYCbCrA.
func fuzzImageType(k int, c *image.NRGBA) image.Image {
	w, h := c.Rect.Dx(), c.Rect.Dy()
	switch k {
	case 1:
		big := image.NewNRGBA(image.Rect(-2, -1, w+1, h+3))
		for i := range big.Pix {
			big.Pix[i] = 0x5a
		}
		for y := range h {
			copy(big.Pix[big.PixOffset(0, y):], c.Pix[y*c.Stride:][:4*w])
		}
		return big.SubImage(image.Rect(0, 0, w, h))
	case 2:
		m := image.NewRGBA(c.Rect)
		for y := range h {
			for x := range w {
				m.Set(x, y, c.At(x, y))
			}
		}
		return m
	case 3:
		m := image.NewNRGBA64(image.Rect(5, -7, w+5, h-7))
		for y := range h {
			for x := range w {
				m.Set(x+5, y-7, c.At(x, y))
			}
		}
		return m
	case 4:
		m := image.NewNYCbCrA(c.Rect, image.YCbCrSubsampleRatio420)
		for y := range h {
			for x := range w {
				p := c.NRGBAAt(x, y)
				yy, cb, cr := color.RGBToYCbCr(p.R, p.G, p.B)
				m.Y[m.YOffset(x, y)], m.Cb[m.COffset(x, y)], m.Cr[m.COffset(x, y)] = yy, cb, cr
				m.A[m.AOffset(x, y)] = p.A
			}
		}
		return m
	}
	return c
}

// FuzzAnimEncode encodes the animations readFuzzAnim builds from its
// input through the public API of AnimationEncoder, with a cancellation
// of AddFrameContext or EncodeContext when the input asks for one, and
// decodes the file with AnimationDecoder. It must never panic, and:
//   - Size is the size of the headers and the metadata before the first
//     frame, never shrinks, counts every frame kept (checkAnimSize), is
//     unchanged by a call that fails, equals the length of the file
//     Encode writes for an animation, and is 0 after Release;
//   - an invalid duration is refused with VP8_STATUS_INVALID_PARAM and
//     changes nothing; a cancellation returns ctx.Err(), changes nothing
//     if ctx was done before any work and is sticky otherwise (every
//     later call returns it); a cancelled EncodeContext writes nothing
//     and is not sticky;
//   - the caller's *image.NRGBA frames are not read after AddFrame
//     returns (they are overwritten), and Encode writes the same bytes
//     again;
//   - the decoded file has the canvas, the frames (a still picture when
//     they reduce to one), the durations and the metadata of the
//     encoder, the loop count and background of the options; each
//     decoded frame shows its input frames: bit for bit when lossless
//     with Exact, in their visible pixels when lossless without; when
//     lossy, in their alpha (similar pixels have equal alphas) and in
//     their colors within the bound of checkDriftBound (lossyBound):
//     weighted by alpha, within maxdiff of the quality plus the codec's
//     error at that pixel when a frame last coded it.
//
// The seeds are in testdata/fuzz/FuzzAnimEncode, with those added here:
// each operation and image type, lossless and lossy, every duration, the
// metadata and the options, and cancellations. lossy_bound_right_edge is
// the input that found a rectangle search missing changes at the right
// edge of a row (a mutant), which the seeds above did not catch.
func FuzzAnimEncode(f *testing.F) {
	f.Add([]byte{7, 5, 0, 75, 4, 3, 1, 2, 3, 1, 1, 1, 2, 3, 4, 2, 0, 0})
	f.Add([]byte{23, 17, 1 | 2 | 8, 50, 1, 7, 2, 3, 4, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20})
	f.Add([]byte{16, 16, 1 | 16 | 64, 0, 0, 5, 0, 0, 9, 9, 1, 1, 30, 40, 50, 255, 1, 0, 2, 0, 3, 3, 3, 3, 0, 0, 2, 2})
	f.Add([]byte{12, 9, 32 | 4, 90, 6, 4, 2, 5, 1, 2, 0, 0, 5, 5, 7, 7, 7, 7, 2, 4, 6})
	f.Add([]byte{3, 3, 1 | 2 | 32, 0, 0, 2, 2, 0, 1, 1, 0, 0, 1, 1, 3, 0, 0, 0, 0, 6, 0, 0})
	f.Add([]byte{20, 20, 8 | 16 | 32, 30, 2, 7, 3, 2, 1, 1, 1, 1, 1, 3, 1, 2, 3, 0, 1, 2, 3, 4, 5, 6, 7})
	f.Fuzz(func(t *testing.T, data []byte) {
		checkFuzzAnim(t, readFuzzAnim(data))
	})
}

func checkFuzzAnim(t *testing.T, a *fuzzAnim) {
	e, err := NewAnimationEncoder(a.w, a.h, a.opts, a.anim)
	if err != nil {
		t.Fatalf("NewAnimationEncoder: %v", err)
	}
	defer e.Release()
	if want := int64(container.AnimationHeaderSize(a.meta)) + 8; e.Size() != want {
		t.Fatalf("fresh Size %d, want %d", e.Size(), want)
	}
	var shown [][]int // the input frames each frame of e shows
	var durs []time.Duration
	for i, img := range a.frames {
		size, n := e.Size(), len(e.frames)
		d := a.durs[i]
		if d < 0 || d > maxFrameDuration*time.Millisecond {
			wantInvalidParam(t, "invalid duration", e.AddFrame(img, d))
			if e.Size() != size || len(e.frames) != n {
				t.Fatal("an invalid duration changed e")
			}
			d = 0
		}
		if i == a.cancelAt {
			err = e.AddFrameContext(newCountdown(a.cancelAfter), img, d)
		} else {
			err = e.AddFrame(img, d)
		}
		if err != nil {
			if i != a.cancelAt || err != context.Canceled {
				t.Fatalf("AddFrame %d: %v", i, err)
			}
			if e.Size() != size || len(e.frames) != n {
				t.Fatalf("a cancelled AddFrameContext changed Size from %d to %d", size, e.Size())
			}
			if a.cancelAfter > 0 { // past the check before any work: sticky
				for _, err := range []error{e.AddFrame(img, d), e.Encode(io.Discard), e.EncodeContext(context.Background(), io.Discard)} {
					if err != context.Canceled {
						t.Fatalf("after a cancellation during the work: %v", err)
					}
				}
				return
			}
			if err = e.AddFrame(img, d); err != nil {
				t.Fatalf("AddFrame %d after a cancellation before any work: %v", i, err)
			}
		}
		durs = append(durs, d)
		if fi, ok := img.(*image.NRGBA); ok {
			for k := range fi.Pix { // not read after AddFrame
				fi.Pix[k] ^= 0xa5
			}
		}
		checkAnimSize(t, e)
		switch len(e.frames) - n {
		case 0:
			shown[len(shown)-1] = append(shown[len(shown)-1], i)
		case 1:
			shown = append(shown, []int{i})
		default:
			t.Fatalf("AddFrame %d added %d frames", i, len(e.frames)-n)
		}
		if e.Size() < size || len(e.frames) > n && e.Size() == size {
			t.Fatalf("AddFrame %d: Size from %d to %d, %d frames", i, size, e.Size(), len(e.frames))
		}
	}
	size := e.Size()
	if a.cancelAt == len(a.frames) {
		var buf bytes.Buffer
		err := e.EncodeContext(newCountdown(a.cancelAfter), &buf)
		if err != nil && (err != context.Canceled || buf.Len() != 0) {
			t.Fatalf("cancelled EncodeContext: %v, %d bytes written", err, buf.Len())
		}
		if a.cancelAfter == 0 {
			// Done before any work: the frames are still open.
			if err != context.Canceled {
				t.Fatalf("EncodeContext done before any work: %v", err)
			}
			if err := e.AddFrame(a.want[0], 0); err != nil {
				t.Fatalf("AddFrame after a cancelled EncodeContext: %v", err)
			}
			return
		}
	}
	var buf bytes.Buffer
	if err := e.EncodeContext(context.Background(), &buf); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	data := buf.Bytes()
	if e.Size() != size || len(e.frames) > 1 && int64(len(data)) != size {
		t.Fatalf("Encode wrote %d bytes, Size %d, was %d", len(data), e.Size(), size)
	}
	var again bytes.Buffer
	if err := e.Encode(&again); err != nil || !bytes.Equal(again.Bytes(), data) {
		t.Fatalf("Encode again: %v, other bytes", err)
	}
	if err := e.AddFrame(a.want[0], 0); err != errAddAfterEncode {
		t.Fatalf("AddFrame after Encode: %v", err)
	}
	checkFuzzDecode(t, a, e, shown, durs, data)
	e.Release()
	if e.Size() != 0 || !errors.Is(e.AddFrame(a.want[0], 0), ErrReleased) || e.Encode(io.Discard) != ErrReleased {
		t.Fatal("after Release")
	}
}

// checkFuzzDecode checks the decoded file data of a, which e wrote.
func checkFuzzDecode(t *testing.T, a *fuzzAnim, e *AnimationEncoder, shown [][]int, durs []time.Duration, data []byte) {
	if isAnimated(t, data) != (len(e.frames) > 1) {
		t.Fatalf("%d frames, animated %v", len(e.frames), isAnimated(t, data))
	}
	d, err := decoder.NewAnimationDecoder(bytes.NewReader(data), nil)
	if err != nil {
		t.Fatalf("NewAnimationDecoder: %v", err)
	}
	defer d.Release()
	info := d.Info()
	if info.Width != a.w || info.Height != a.h || info.FrameCount != len(e.frames) {
		t.Fatalf("decoded %dx%d, %d frames; encoded %dx%d, %d", info.Width, info.Height, info.FrameCount, a.w, a.h, len(e.frames))
	}
	if len(e.frames) > 1 {
		var opt AnimationOptions
		if a.anim != nil {
			opt = *a.anim
		}
		if info.LoopCount != opt.LoopCount || info.Background != opt.Background {
			t.Errorf("loop %d, background %v; want %d, %v", info.LoopCount, info.Background, opt.LoopCount, opt.Background)
		}
		ends := roundedEnds(durs)
		if info.Duration != time.Duration(ends[len(ends)-1])*time.Millisecond {
			t.Errorf("duration %v, want %d ms", info.Duration, ends[len(ends)-1])
		}
	}
	var meta utils.Metadata
	if a.meta != nil {
		meta = *a.meta
	}
	if m := d.Metadata(); !bytes.Equal(m.ICCProfile, meta.ICCProfile) || !bytes.Equal(m.EXIF, meta.EXIF) || !bytes.Equal(m.XMP, meta.XMP) {
		t.Errorf("metadata %q, want %q", m, meta)
	}
	exact := a.opts.Lossless && a.opts.Exact != 0
	var bound *lossyBound
	if !a.opts.Lossless {
		bound = newLossyBound(a.w, a.h, qualityToMaxDiff(e.config.Quality))
	}
	for k, g := range shown {
		img, fi, err := d.Next()
		if err != nil {
			t.Fatalf("Next %d: %v", k, err)
		}
		if len(e.frames) > 1 && fi.Duration != time.Duration(e.frames[k].Duration)*time.Millisecond {
			t.Errorf("frame %d: duration %v, encoded %d ms", k, fi.Duration, e.frames[k].Duration)
		}
		if bound != nil {
			bound.coded(e, k, img, a.want[g[0]])
		}
		for _, i := range g {
			want := a.want[i]
			switch {
			case exact:
				if !bytesEqualNRGBA(img, want) {
					t.Fatalf("frame %d (input %d): not the input, bit for bit", k, i)
				}
			case a.opts.Lossless:
				if !visibleEqual(img, want) {
					t.Fatalf("frame %d (input %d): not the visible input", k, i)
				}
			default:
				for p := 3; p < len(want.Pix); p += 4 {
					if img.Pix[p] != want.Pix[p] {
						t.Fatalf("frame %d (input %d): alpha %d at %d, input %d", k, i, img.Pix[p], p/4, want.Pix[p])
					}
				}
				if x, y, excess := bound.check(img, want); excess > 0 {
					t.Fatalf("frame %d (input %d): color at (%d, %d) %.2f past maxdiff %d and the codec's error %.2f there",
						k, i, x, y, excess, bound.maxdiff, bound.codec[y*a.w+x])
				}
			}
		}
	}
	if _, _, err := d.Next(); err != io.EOF {
		t.Fatalf("after the frames: %v", err)
	}
}

// lossyBound is the bound of the error of a lossy animation's frames, as
// checkDriftBound computes it: a pixel shown differs from an input frame
// it stands for, by its colors weighted by alpha (as pixelsAreSimilar
// compares them), by at most maxdiff plus the error the codec made at
// that pixel when a frame last coded it (codec, 0 until then: the canvas
// starts transparent black, and the reference holds the first frame's
// pixels of alpha 0 there).
type lossyBound struct {
	w, h    int
	maxdiff int
	codec   []float64
}

func newLossyBound(w, h, maxdiff int) *lossyBound {
	return &lossyBound{w: w, h: h, maxdiff: maxdiff, codec: make([]float64, w*h)}
}

// coded records the codec's error of frame k of e, decoded as shown (the
// canvas after it), whose payload codes first, the first input frame of
// its group: inside the frame's rectangle, or on the whole canvas when e
// wrote a still picture (coded from the reference, which holds first). A
// filler (a 1x1 transparent frame blended over the canvas) changes
// nothing shown nor the reference: the errors of the frames before it
// stay.
func (b *lossyBound) coded(e *AnimationEncoder, k int, shown, first *image.NRGBA) {
	f := &e.frames[k]
	if f.Blend {
		return
	}
	r := image.Rect(int(f.X), int(f.Y), int(f.X+f.Width), int(f.Y+f.Height))
	if len(e.frames) == 1 {
		r = image.Rect(0, 0, b.w, b.h)
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			b.codec[y*b.w+x] = weightedError(shown, first, x, y)
		}
	}
}

// check returns the pixel of shown whose error against the input frame in
// is the furthest past the bound, and by how much (0 or less if every
// pixel is within it).
func (b *lossyBound) check(shown, in *image.NRGBA) (x, y int, excess float64) {
	excess = math.Inf(-1)
	for py := range b.h {
		for px := range b.w {
			if d := weightedError(shown, in, px, py) - float64(b.maxdiff) - b.codec[py*b.w+px]; d > excess {
				x, y, excess = px, py, d
			}
		}
	}
	if excess <= 1e-9 {
		excess = min(excess, 0)
	}
	return x, y, excess
}
