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
	"fmt"
	"image"
	"io"
	"testing"
	"time"
)

// animBenchFrames returns the frames of BenchmarkAnimationEncoder: a 60x60
// square moving over a still picture (sprite: small changed rectangles),
// or the picture brightening by 1 a frame (fade: every pixel changes; the
// lossy tolerance merges most frames), as in the prototype corpus.
func animBenchFrames(b *testing.B, w, h, n int, kind string) []*image.NRGBA {
	bg := corpusBackground(b, w, h)
	switch kind {
	case "sprite":
		var fs []*image.NRGBA
		for i := range n {
			f := cloneNRGBA(bg)
			x0, y0 := 13+7*i, 21+5*i
			for y := y0; y < min(y0+60, h); y++ {
				for x := x0; x < min(x0+60, w); x++ {
					copy(f.Pix[f.PixOffset(x, y):], []byte{byte(4 * (x - x0)), byte(4 * (y - y0)), 200, 255})
				}
			}
			fs = append(fs, f)
		}
		return fs
	case "fade":
		return spriteFadeFrames(bg, n, false)
	}
	panic(kind)
}

// BenchmarkAnimationEncoder encodes 10 frames, from NewAnimationEncoder to
// Encode and Release: lossless (level 6, img2webp's -lossless) or lossy
// (quality 75), sprite or fade (animBenchFrames), 480x320 or 1024x768,
// with ThreadLevel off or on. It reports the frames kept in the file and
// the time per frame added. ANIM_BENCH_DIFF names the kernel of the lossy
// row compare. To compare kernels, set it for every kernel, the default
// included, and pad the environment, as animBenchDiff says.
func BenchmarkAnimationEncoder(b *testing.B) {
	defer animBenchDiff(b)()
	const n = 10
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 6)
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 75)
	for _, size := range [][2]int{{480, 320}, {1024, 768}} {
		for _, kind := range []string{"sprite", "fade"} {
			frames := animBenchFrames(b, size[0], size[1], n, kind)
			for _, o := range []*Options{lossless, lossy} {
				codec := "lossy"
				if o.Lossless {
					codec = "lossless"
				}
				for _, threads := range []bool{false, true} {
					name := fmt.Sprintf("%s/%s/%dx%d/threads=%v", codec, kind, size[0], size[1], threads)
					b.Run(name, func(b *testing.B) {
						o := *o
						o.ThreadLevel = threads
						b.ReportAllocs()
						kept := 0
						for b.Loop() {
							e, err := NewAnimationEncoder(size[0], size[1], &o, nil)
							if err != nil {
								b.Fatal(err)
							}
							for _, f := range frames {
								if err := e.AddFrame(f, 40*time.Millisecond); err != nil {
									b.Fatal(err)
								}
							}
							if err := e.Encode(io.Discard); err != nil {
								b.Fatal(err)
							}
							kept = len(e.frames)
							e.Release()
						}
						b.ReportMetric(float64(kept), "kept/op")
						b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*n), "ns/frame")
					})
				}
			}
		}
	}
}

// BenchmarkAnimationEncoderSteady times the frames after the first, which
// BenchmarkAnimationEncoder mixes with the first frame's full-canvas
// encode: per op, 40 frames are added to an encoder that has coded the
// first one outside the timer (as are Encode and Release). Lossless
// (level 6) sprite, lossy (quality 75) sprite and fade (animBenchFrames;
// most fade frames merge), 480x320 and 1024x768, ThreadLevel off. It
// reports the frames kept and the time per frame added. Lossless fade is
// left out: each of its frames is a full-canvas encode, which
// BenchmarkAnimationEncoder times. ANIM_BENCH_DIFF names the kernel of
// the lossy row compare, as in BenchmarkAnimationEncoder.
func BenchmarkAnimationEncoderSteady(b *testing.B) {
	defer animBenchDiff(b)()
	const n = 40
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 6)
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 75)
	for _, size := range [][2]int{{480, 320}, {1024, 768}} {
		for _, c := range []struct {
			codec, kind string
			o           *Options
		}{{"lossless", "sprite", lossless}, {"lossy", "sprite", lossy}, {"lossy", "fade", lossy}} {
			frames := animBenchFrames(b, size[0], size[1], n+1, c.kind)
			b.Run(fmt.Sprintf("%s/%s/%dx%d", c.codec, c.kind, size[0], size[1]), func(b *testing.B) {
				b.ReportAllocs()
				kept := 0
				for b.Loop() {
					b.StopTimer()
					e, err := NewAnimationEncoder(size[0], size[1], c.o, nil)
					if err != nil {
						b.Fatal(err)
					}
					if err := e.AddFrame(frames[0], 40*time.Millisecond); err != nil {
						b.Fatal(err)
					}
					b.StartTimer()
					for _, f := range frames[1:] {
						if err := e.AddFrame(f, 40*time.Millisecond); err != nil {
							b.Fatal(err)
						}
					}
					b.StopTimer()
					kept = len(e.frames)
					if err := e.Encode(io.Discard); err != nil {
						b.Fatal(err)
					}
					e.Release()
					b.StartTimer()
				}
				b.ReportMetric(float64(kept), "kept/op")
				b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*n), "ns/frame")
			})
		}
	}
}

// BenchmarkChangedRect times the search of a frame's rectangle against
// the previous one (changedRect), at 480x320 and 1024x768: lossless and
// lossy (quality 75) on the sprite frames (a 67x65 rectangle changes), a
// lossy fade frame (every pixel changes by 1: the lossless pass keeps the
// canvas, and the lossy one scans it all to find nothing, so the frame
// merges), a lossless frame equal to the previous one (a copy: the whole
// canvas is compared) and lossless and lossy frames that change every
// pixel (the first and last rows decide). ANIM_BENCH_DIFF names the
// kernel of the lossy row compare, as in BenchmarkAnimationEncoder.
func BenchmarkChangedRect(b *testing.B) {
	defer animBenchDiff(b)()
	for _, size := range [][2]int{{480, 320}, {1024, 768}} {
		w, h := size[0], size[1]
		sprite := animBenchFrames(b, w, h, 2, "sprite")
		fade := animBenchFrames(b, w, h, 2, "fade")
		inv := cloneNRGBA(sprite[0])
		for i := range inv.Pix {
			if i%4 != 3 {
				inv.Pix[i] = ^inv.Pix[i]
			}
		}
		for _, c := range []struct {
			name       string
			prev, curr *image.NRGBA
			lossless   bool
			want       animRect
		}{
			{"lossless/sprite", sprite[0], sprite[1], true, animRect{x: 12, y: 20, w: 68, h: 66}},
			{"lossy/sprite", sprite[0], sprite[1], false, animRect{x: 12, y: 20, w: 68, h: 66}},
			{"lossy/fade", fade[0], fade[1], false, animRect{}},
			{"lossless/same", sprite[0], cloneNRGBA(sprite[0]), true, animRect{}},
			{"lossless/full", sprite[0], inv, true, animRect{w: w, h: h}},
			{"lossy/full", sprite[0], inv, false, animRect{w: w, h: h}},
		} {
			b.Run(fmt.Sprintf("%s/%dx%d", c.name, w, h), func(b *testing.B) {
				prev, curr := viewOf(c.prev), viewOf(c.curr)
				for b.Loop() {
					if r, _ := changedRect(prev, curr, w, h, c.lossless, 75, false, nil); r != c.want {
						b.Fatalf("rectangle %+v, want %+v", r, c.want)
					}
				}
			})
		}
	}
}

// BenchmarkHasTransparency times the scan of the alphas of an opaque
// frame: of the whole canvas, 480x320 and 1024x768, and of the 68x66
// rectangle of a sprite frame (BenchmarkChangedRect).
func BenchmarkHasTransparency(b *testing.B) {
	for _, size := range [][2]int{{480, 320}, {1024, 768}} {
		f := animBenchFrames(b, size[0], size[1], 1, "sprite")[0]
		for _, c := range []struct {
			name string
			img  *image.NRGBA
		}{
			{fmt.Sprintf("canvas/%dx%d", size[0], size[1]), f},
			{fmt.Sprintf("rect/%dx%d", size[0], size[1]), f.SubImage(image.Rect(12, 20, 80, 86)).(*image.NRGBA)},
		} {
			b.Run(c.name, func(b *testing.B) {
				for b.Loop() {
					if hasTransparency(c.img) {
						b.Fatal("transparency in an opaque frame")
					}
				}
			})
		}
	}
}
