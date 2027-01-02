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
	"encoding/binary"
	"image"
	"testing"
)

// BenchmarkPoster decodes into one reused image the poster of animations
// made of the bitstream of a still picture, next to that picture itself
// ("still"): with frame 1 on the whole canvas ("fast", the path of a
// still picture), on a canvas 64 pixels larger on each side ("canvas":
// the frame is decoded into a window of the output and the margins are
// cleared; "canvas-crop" crops inside the frame, the crop of
// "still-crop", and "canvas-crop-edge" across its top-left corner), and
// through the rows of the canvas ("rows-flip", "rows-scale", next to
// "still-flip", "still-scale" and "fast-scale"). The poster of the canvas
// path should cost the still decode plus the clearing of the margins.
func BenchmarkPoster(b *testing.B) {
	for _, file := range []string{"m4_q75.webp", "webp-logo-lossless.webp"} {
		still := readFile(b, file)
		d, err := NewDecoderBytes(still, nil)
		if err != nil {
			b.Fatal(err)
		}
		w, h := d.GetFeatures().Width, d.GetFeatures().Height
		frame := benchFrameChunks(still)
		const m = 64
		whole := animFile(w, h, animFrame{0, 0, w, h, frame})
		inside := animFile(w+2*m, h+2*m, animFrame{m, m, w, h, frame})
		for _, c := range []struct {
			name string
			data []byte
			o    *Options
		}{
			{"still", still, nil},
			{"still-flip", still, &Options{Flip: true}},
			{"still-crop", still, &Options{Crop: cropOpt(m/2, m/2, w-m, h-m)}},
			{"still-scale", still, &Options{Scale: image.Rect(0, 0, w/2, h/2)}},
			{"fast", whole, nil},
			{"fast-scale", whole, &Options{Scale: image.Rect(0, 0, w/2, h/2)}},
			{"canvas", inside, nil},
			{"canvas-crop", inside, &Options{Crop: cropOpt(m+m/2, m+m/2, w-m, h-m)}},
			{"canvas-crop-edge", inside, &Options{Crop: cropOpt(m/2, m/2, w, h)}},
			{"rows-flip", inside, &Options{Flip: true}},
			{"rows-scale", inside, &Options{Scale: image.Rect(0, 0, (w+2*m)/2, (h+2*m)/2)}},
		} {
			b.Run(file+"/"+c.name, func(b *testing.B) {
				var dst image.NRGBA
				decodeInto := func() {
					d, err := NewDecoderBytes(c.data, c.o)
					if err == nil {
						_, err = d.DecodeInto(&dst)
					}
					if err != nil {
						b.Fatal(err)
					}
				}
				decodeInto()
				b.ReportAllocs()
				b.SetBytes(int64(len(dst.Pix)))
				for b.Loop() {
					decodeInto()
				}
			})
		}
	}
}

// benchFrameChunks returns the ALPH, VP8 and VP8L chunks of the still
// picture data, the fragment of a frame.
func benchFrameChunks(data []byte) []byte {
	var out []byte
	for off := 12; off+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[off+4:]))
		end := min(off+8+size+size&1, len(data))
		switch string(data[off : off+4]) {
		case "ALPH", "VP8 ", "VP8L":
			out = append(out, data[off:end]...)
		}
		off = end
	}
	return out
}
