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

package vp8l

import (
	"bytes"
	"fmt"
	"image"
	"math/rand"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/vp8lenc"
)

// TestCanvasWindow decodes lossless frames into a window of a canvas
// (pipeline.CanvasSink in direct mode, the poster of an animation): rows
// at the stride of the canvas, the window ending with the frame's last
// pixel. The frame sits in the bottom-right corner of a canvas that ends
// at an inaccessible page, and in the top-left corner of one that starts
// right after one, so that an output kernel writing past the frame's
// columns faults at the last row or the first one, and changes canvas
// pixels beside the frame at the others. At every kernel level, for
// colour-indexed (packed and not) and full-colour frames, the canvas must
// equal the one that the same decode through scratch rows gives, and the
// pixels outside the frame must not change.
func TestCanvasWindow(t *testing.T) {
	type stream struct {
		name string
		w, h int
		data []byte
	}
	var streams []stream
	for _, w := range []int{33, 34, 65, 66, 129, 130} {
		h := 23
		r := rand.New(rand.NewSource(int64(w)))
		noise := image.NewNRGBA(image.Rect(0, 0, w, h))
		r.Read(noise.Pix)
		for _, c := range []struct {
			name string
			img  *image.NRGBA
		}{
			{"2 colours", fewColorImage(w, h, 2, int64(w))},
			{"16 colours", fewColorImage(w, h, 16, int64(w))},
			{"noise", noise},
		} {
			data, err := vp8lenc.Encode(c.img, &vp8lenc.Config{Quality: 75, Method: 4, Exact: true})
			if err != nil {
				t.Fatal(err)
			}
			streams = append(streams, stream{c.name, w, h, data})
		}
	}
	forEachLevel(t, func(t *testing.T) {
		for _, s := range streams {
			for _, atEnd := range []bool{true, false} {
				name := fmt.Sprintf("%s %dx%d atEnd=%v", s.name, s.w, s.h, atEnd)
				cw, ch := s.w+5, s.h+3
				frame := image.Rect(cw-s.w, ch-s.h, cw, ch)
				if !atEnd {
					frame = image.Rect(0, 0, s.w, s.h)
				}
				canvas := func(pix []byte) *image.NRGBA {
					for i := range pix {
						pix[i] = 0x5a
					}
					return &image.NRGBA{Pix: pix, Stride: 4 * cw, Rect: image.Rect(0, 0, cw, ch)}
				}
				got := canvas(guardedBytes(t, 4*cw*ch, atEnd))
				if err := DecodeWithOptions(s.data, pipeline.NewCanvasSink(got, frame), nil); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				want := canvas(make([]byte, 4*cw*ch))
				sink := pipeline.NewCanvasSink(want, frame)
				sink.UseScratch()
				if err := DecodeWithOptions(s.data, sink, nil); err != nil {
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
	})
}
