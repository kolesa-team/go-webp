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
// the time per frame added.
func BenchmarkAnimationEncoder(b *testing.B) {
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
