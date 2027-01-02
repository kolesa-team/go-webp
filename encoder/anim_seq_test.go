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
	"image"
	"math/rand/v2"
	"strconv"
	"testing"
	"time"
)

// animSeq is a sequence of frames whose rectangles, as the encoder chooses
// them, are compared with libwebp's (TestAnimSeqVectors here, and
// TestInteropAnimSeqRefineRect against refine_rect).
type animSeq struct {
	name     string
	w, h     int
	lossless bool
	quality  float32
	frames   func() []*image.NRGBA
}

// seqOptions returns the fastest options of s's codec and quality: the
// rectangles do not depend on the method.
func (s *animSeq) options() *Options {
	if s.lossless {
		o, _ := NewLosslessEncoderOptions(PresetDefault, 0)
		return o
	}
	o, _ := NewLossyEncoderOptions(PresetDefault, s.quality)
	o.Method = 0
	return o
}

// gradientCanvas returns an opaque w x h gradient.
func gradientCanvas(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			copy(img.Pix[img.PixOffset(x, y):], []byte{byte(3 * x), byte(5 * y), byte(x ^ y), 255})
		}
	}
	return img
}

func cloneNRGBA(img *image.NRGBA) *image.NRGBA {
	c := *img
	c.Pix = append([]byte(nil), img.Pix...)
	return &c
}

// spriteSeqFrames returns n frames of a sz x sz square moving by (dx, dy)
// a frame over a gradient, from (x0, y0): the sprite of the prototype
// corpus, R and G gradients and B 200.
func spriteSeqFrames(w, h, n, sz, x0, y0, dx, dy int) []*image.NRGBA {
	bg := gradientCanvas(w, h)
	var fs []*image.NRGBA
	for i := range n {
		f := cloneNRGBA(bg)
		sx, sy := x0+dx*i, y0+dy*i
		for y := sy; y < min(sy+sz, h); y++ {
			for x := sx; x < min(sx+sz, w); x++ {
				copy(f.Pix[f.PixOffset(x, y):], []byte{byte(4 * (x - sx)), byte(4 * (y - sy)), 200, 255})
			}
		}
		fs = append(fs, f)
	}
	return fs
}

// fadeSeqFrames returns n frames of the gradient brightened by step a
// frame, as the fade of the prototype corpus.
func fadeSeqFrames(w, h, n, step int) []*image.NRGBA {
	bg := gradientCanvas(w, h)
	var fs []*image.NRGBA
	for i := range n {
		f := cloneNRGBA(bg)
		for j := 0; j < len(f.Pix); j += 4 {
			for c := range 3 {
				f.Pix[j+c] = byte(min(255, int(f.Pix[j+c])+step*i))
			}
		}
		fs = append(fs, f)
	}
	return fs
}

// alphaSeqFrames returns n frames of a transparent canvas whose colors
// under alpha 0 change on every frame, with a translucent blob moving
// across it, and an identical frame every fourth one.
func alphaSeqFrames(w, h, n int) []*image.NRGBA {
	rng := rand.New(rand.NewPCG(7, 11))
	var fs []*image.NRGBA
	for i := range n {
		if i%4 == 3 {
			fs = append(fs, cloneNRGBA(fs[len(fs)-1]))
			continue
		}
		f := image.NewNRGBA(image.Rect(0, 0, w, h))
		for j := 0; j < len(f.Pix); j += 4 {
			f.Pix[j], f.Pix[j+1], f.Pix[j+2] = byte(rng.IntN(256)), byte(rng.IntN(256)), byte(rng.IntN(256))
		}
		bx, by := 3+5*i, 1+3*i
		for y := by; y < min(by+9, h); y++ {
			for x := bx; x < min(bx+13, w); x++ {
				copy(f.Pix[f.PixOffset(x, y):], []byte{200, byte(10 * i), 50, byte(40 + 20*(x-bx))})
			}
		}
		fs = append(fs, f)
	}
	return fs
}

// randomSeqFrames returns n frames, each the previous one changed as
// changeCanvas changes a case (or not at all), from a random canvas.
func randomSeqFrames(seed uint64, w, h, n int, quality float32) []*image.NRGBA {
	rng := rand.New(rand.NewPCG(seed, 3))
	c := refineCase{w: w, h: h, prev: make([]byte, 4*w*h), quality: quality}
	randomCanvas(rng, c.prev, w, h)
	var fs []*image.NRGBA
	for range n {
		c.curr = append([]byte(nil), c.prev...)
		changeCanvas(rng, &c)
		fs = append(fs, &image.NRGBA{Pix: c.curr, Stride: 4 * w, Rect: image.Rect(0, 0, w, h)})
		c.prev = c.curr
	}
	return fs
}

// firstTransparentFrames returns an empty first frame, which becomes the
// pixel at (0, 0), then single pixels at odd and even offsets, a repeat,
// and the whole canvas.
func firstTransparentFrames(w, h int) []*image.NRGBA {
	f0 := image.NewNRGBA(image.Rect(0, 0, w, h))
	f1 := cloneNRGBA(f0)
	copy(f1.Pix[f1.PixOffset(5, 3):], []byte{255, 0, 0, 255})
	f2 := cloneNRGBA(f1)
	f3 := cloneNRGBA(f1)
	copy(f3.Pix[f3.PixOffset(w-1, h-1):], []byte{0, 0, 255, 128})
	f4 := gradientCanvas(w, h)
	return []*image.NRGBA{f0, f1, f2, f3, f4}
}

// animSeqs returns the sequences of the vectors.
func animSeqs() []animSeq {
	var ss []animSeq
	both := func(name string, w, h int, qualities []float32, frames func() []*image.NRGBA) {
		ss = append(ss, animSeq{name: name + "-lossless", w: w, h: h, lossless: true, quality: 75, frames: frames})
		for _, q := range qualities {
			ss = append(ss, animSeq{name: name + "-q" + formatQuality(q), w: w, h: h, quality: q, frames: frames})
		}
	}
	halves := maxDiffHalves()
	both("sprite", 96, 64, []float32{75, 0, 100}, func() []*image.NRGBA { return spriteSeqFrames(96, 64, 12, 20, 3, 1, 7, 5) })
	both("fade", 48, 32, []float32{75, 0, 100, halves[2], halves[3]}, func() []*image.NRGBA { return fadeSeqFrames(48, 32, 24, 1) })
	both("alpha", 64, 40, []float32{75, 30}, func() []*image.NRGBA { return alphaSeqFrames(64, 40, 12) })
	both("first", 17, 9, []float32{75}, func() []*image.NRGBA { return firstTransparentFrames(17, 9) })
	for i, q := range []float32{75, 50, halves[40], 90.25} {
		seed := uint64(100 + i)
		ss = append(ss,
			animSeq{name: "random" + strconv.Itoa(i) + "-lossless", w: 37, h: 23, lossless: true, quality: q,
				frames: func() []*image.NRGBA { return randomSeqFrames(seed, 37, 23, 40, q) }},
			animSeq{name: "random" + strconv.Itoa(i) + "-q" + formatQuality(q), w: 37, h: 23, quality: q,
				frames: func() []*image.NRGBA { return randomSeqFrames(seed, 37, 23, 40, q) }})
	}
	return ss
}

// formatQuality returns q in the shortest form that reads back.
func formatQuality(q float32) string { return strconv.FormatFloat(float64(q), 'g', -1, 32) }

// bytesEqualNRGBA reports whether a and b have the same size and pixels.
func bytesEqualNRGBA(a, b *image.NRGBA) bool {
	w, h := a.Rect.Dx(), a.Rect.Dy()
	if b.Rect.Dx() != w || b.Rect.Dy() != h {
		return false
	}
	for y := range h {
		ra := a.Pix[a.PixOffset(a.Rect.Min.X, a.Rect.Min.Y+y):][:4*w]
		rb := b.Pix[b.PixOffset(b.Rect.Min.X, b.Rect.Min.Y+y):][:4*w]
		if !bytes.Equal(ra, rb) {
			return false
		}
	}
	return true
}

// TestAnimSeqVectors compares the rectangles the encoder chooses for the
// frames of animSeqs with libwebp's.
func TestAnimSeqVectors(t *testing.T) {
	v := readRefineVectors(t)
	for _, s := range animSeqs() {
		want, ok := v.seqs[s.name]
		if !ok {
			t.Errorf("%s: no vectors", s.name)
			continue
		}
		got := seqRects(t, &s)
		if len(got) != len(want) {
			t.Errorf("%s: %d frames, %d vectors", s.name, len(got), len(want))
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s: frame %d: rect %s, libwebp %s", s.name, i, formatRect(got[i]), formatRect(want[i]))
			}
		}
	}
}

// seqRects encodes the frames of s and returns the rectangle of each
// frame the encoder kept, or the empty one for a merged frame. It checks
// that the reference is the last frame after each lossless frame (the
// painted reference is the source then).
func seqRects(t *testing.T, s *animSeq) []animRect {
	t.Helper()
	e, err := NewAnimationEncoder(s.w, s.h, s.options(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Release()
	var rs []animRect
	for i, f := range s.frames() {
		n := len(e.frames)
		if err := e.AddFrame(f, 40*time.Millisecond); err != nil {
			t.Fatalf("%s: frame %d: %v", s.name, i, err)
		}
		var r animRect
		if len(e.frames) > n {
			lf := e.frames[len(e.frames)-1]
			r = animRect{x: int(lf.X), y: int(lf.Y), w: int(lf.Width), h: int(lf.Height)}
		}
		rs = append(rs, r)
		if s.lossless && !bytesEqualNRGBA(e.ref, f) {
			t.Fatalf("%s: frame %d: the reference is not the frame", s.name, i)
		}
	}
	return rs
}
