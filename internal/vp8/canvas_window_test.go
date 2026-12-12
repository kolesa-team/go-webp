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

package vp8

import (
	"bytes"
	"fmt"
	"image"
	"math/rand/v2"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
)

// canvasWindowWidths are the frame widths of the canvas window tests:
// around the 16- and 32-pixel blocks of the SIMD row converters, odd and
// even (the fancy upsampler's last pair).
var canvasWindowWidths = []int{33, 34, 65, 66, 129, 130}

// TestCanvasWindow decodes frames into a window of a canvas
// (pipeline.CanvasSink in direct mode, the poster of an animation): rows
// at the stride of the canvas, the window ending with the frame's last
// pixel. The frame sits in the bottom-right corner of a canvas that ends
// at an inaccessible page, and in the top-left corner of one that starts
// right after one, so that a row converter writing past the frame's
// columns faults at the last row or the first one, and changes canvas
// pixels beside the frame at the others. At every level of the row
// converters, with fancy and point upsampling, with and without alpha,
// the canvas must equal the one that the same decode through scratch rows
// gives, and the pixels outside the frame must not change.
func TestCanvasWindow(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	type stream struct {
		w, h  int
		data  []byte
		alpha []byte
	}
	var streams []stream
	for _, w := range canvasWindowWidths {
		h := 37 // a partial last macroblock row
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for i := range img.Pix {
			img.Pix[i] = byte(i*7/3 + r.IntN(40))
		}
		cfg := vp8enc.DefaultConfig()
		cfg.Quality = 90
		data, err := vp8enc.Encode(vp8enc.FromNRGBA(img, false, false), &cfg)
		if err != nil {
			t.Fatal(err)
		}
		alpha := make([]byte, w*h)
		for i := range alpha {
			alpha[i] = byte(r.IntN(256))
		}
		streams = append(streams, stream{w, h, data, alpha})
	}
	withLevels(t, &yuvLevel, func(t *testing.T) {
		for _, s := range streams {
			for _, nofancy := range []bool{false, true} {
				for _, alpha := range [][]byte{nil, s.alpha} {
					for _, atEnd := range []bool{true, false} {
						name := fmt.Sprintf("%dx%d nofancy=%v alpha=%v atEnd=%v", s.w, s.h, nofancy, alpha != nil, atEnd)
						cw, ch := s.w+5, s.h+3
						frame := image.Rect(cw-s.w, ch-s.h, cw, ch)
						if !atEnd {
							frame = image.Rect(0, 0, s.w, s.h)
						}
						opts := &Options{NoFancyUpsampling: nofancy}
						canvas := func(pix []byte) *image.NRGBA {
							for i := range pix {
								pix[i] = 0x5a
							}
							return &image.NRGBA{Pix: pix, Stride: 4 * cw, Rect: image.Rect(0, 0, cw, ch)}
						}
						got := canvas(guardedBytes(t, 4*cw*ch, atEnd))
						if err := Decode(s.data, alpha, opts, pipeline.NewCanvasSink(got, frame)); err != nil {
							t.Fatalf("%s: %v", name, err)
						}
						want := canvas(make([]byte, 4*cw*ch))
						sink := pipeline.NewCanvasSink(want, frame)
						sink.UseScratch()
						if err := Decode(s.data, alpha, opts, sink); err != nil {
							t.Fatalf("%s: %v", name, err)
						}
						if !bytes.Equal(got.Pix, want.Pix) {
							t.Fatalf("%s: the canvas differs from the decode through scratch rows", name)
						}
						for y := range ch {
							for x := range cw {
								if !image.Pt(x, y).In(frame) && !bytes.Equal(got.Pix[y*got.Stride+4*x:][:4], []byte{0x5a, 0x5a, 0x5a, 0x5a}) {
									t.Fatalf("%s: pixel (%d, %d) outside the frame changed", name, x, y)
								}
							}
						}
					}
				}
			}
		}
	})
}
