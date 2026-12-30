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

package container

import (
	"image/color"
	"math"
	"testing"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// muxFuzzReader reads the fuzz input byte by byte, and zeros past its end.
type muxFuzzReader struct{ b []byte }

func (r *muxFuzzReader) u8() int {
	if len(r.b) == 0 {
		return 0
	}
	v := r.b[0]
	r.b = r.b[1:]
	return int(v)
}

func (r *muxFuzzReader) u16() int { return r.u8() | r.u8()<<8 }

func (r *muxFuzzReader) u24() int { return r.u16() | r.u8()<<16 }

func (r *muxFuzzReader) bytes(n int) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = byte(r.u8())
	}
	return p
}

// muxFuzzAnimation makes an animation and its metadata from the fuzz
// input: a valid description (a canvas, at the limits too; 1 to 5 frames
// of each kind, lossless, lossy, lossy with ALPH, of payloads of odd and
// even sizes, at even offsets inside the canvas, at its far edges too;
// every loop count, background, duration and blend and dispose method;
// the alpha flag forced or not; metadata absent, empty or not), with one
// change at most, which can break any check of WriteAnimation.
func muxFuzzAnimation(data []byte) (*Animation, *utils.Metadata) {
	r := &muxFuzzReader{data}
	mode := r.u8()
	a := &Animation{Width: 1 + r.u8()%64, Height: 1 + r.u8()%64, HasAlpha: mode&8 != 0}
	switch mode % 8 {
	case 1:
		a.Width = 1<<24 - r.u8()
	case 2:
		a.Height = 1<<24 - r.u8()
	case 3: // 2^32 pixels, or one row less
		a.Width, a.Height = 1<<16, 1<<16-r.u8()%2
	case 4:
		a.Width, a.Height = 1<<24, 256-r.u8()%2
	}
	a.LoopCount = r.u16()
	a.Background = color.NRGBA{R: uint8(r.u8()), G: uint8(r.u8()), B: uint8(r.u8()), A: uint8(r.u8())}
	for range 1 + r.u8()%5 {
		k := r.u8()
		f := AnimFrame{Blend: k&1 != 0, DisposeBackground: k&2 != 0}
		maxW, maxH := min(a.Width, 16383), min(a.Height, 16383)
		w, h := 1+r.u16()%maxW, 1+r.u16()%maxH
		if k&0x40 == 0 {
			w, h = 1+w%16, 1+h%16
			w, h = min(w, maxW), min(h, maxH)
		}
		f.Width, f.Height = int32(w), int32(h)
		if k&0x80 != 0 { // at the far edges
			f.X, f.Y = int32((a.Width-w)&^1), int32((a.Height-h)&^1)
		} else {
			f.X, f.Y = int32(r.u24()%(a.Width-w+1))&^1, int32(r.u24()%(a.Height-h+1))&^1
		}
		f.Duration = int32(r.u24())
		body := r.bytes(r.u8() % 6)
		switch k >> 2 % 3 {
		case 0:
			f.Lossless = true
			f.Image = vp8lOf(w, h, k&0x20 != 0, body...)
		case 1:
			f.Image = vp8Of(w, h, body...)
		case 2:
			f.Image = vp8Of(w, h, body...)
			f.ALPH = append([]byte{byte(r.u8())}, r.bytes(r.u8()%4)...)
		}
		a.Frames = append(a.Frames, f)
	}
	var meta *utils.Metadata
	if mm := r.u8(); mm != 0 {
		meta = &utils.Metadata{}
		for j, p := range []*[]byte{&meta.ICCProfile, &meta.EXIF, &meta.XMP} {
			switch mm >> (2 * j) & 3 {
			case 1:
				*p = []byte{}
			case 2, 3:
				*p = r.bytes(1 + r.u8()%5)
			}
		}
	}
	muxFuzzChange(r, a)
	return a, meta
}

// muxFuzzChange changes a, half the time, in a way that can break a
// check of WriteAnimation (or not: what WriteAnimation must do is up to
// the model, muxAnimError).
func muxFuzzChange(r *muxFuzzReader, a *Animation) {
	c, v := r.u8()%30, r.u8()
	f := &a.Frames[r.u8()%len(a.Frames)]
	switch c {
	case 15:
		a.Width = []int{0, -2, 1<<24 + 1, math.MaxInt}[v%4]
	case 16:
		a.Height = []int{0, -1, 1<<24 + 1, 1 << 24}[v%4]
	case 17:
		a.LoopCount = []int{-1, 65536, 1 << 20, math.MinInt}[v%4]
	case 18:
		a.Frames = a.Frames[:0]
	case 19:
		if v&1 != 0 {
			f.Image = nil
		} else {
			f.Image = f.Image[:int(v/2)%len(f.Image)]
		}
	case 20:
		if v&1 != 0 {
			f.ALPH = []byte{}
		} else {
			f.ALPH = []byte{byte(v)}
		}
	case 21:
		f.Image[int(v)%min(len(f.Image), 10)] ^= 1 << (r.u8() % 8)
	case 22:
		f.Width += int32(v%3) - 1
		f.Height += int32(v/3%3) - 1
	case 23:
		// Odd offsets, -1 included (the generated ones are even, >= 0).
		f.X += int32(v&1) - int32(v>>5&1)
		f.Y += int32(v>>1&1) - int32(v>>2&1)
	case 24:
		f.X = []int32{-2, int32(a.Width-int(f.Width)+2) &^ 1, 1 << 30, math.MaxInt32 - 1}[v%4]
	case 25:
		f.Y = []int32{-2, int32(a.Height-int(f.Height)+2) &^ 1, math.MinInt32, 1 << 24, math.MaxInt32 - 1}[v%5]
	case 26:
		f.Duration = []int32{-1, 1 << 24, 1<<24 + int32(v), math.MaxInt32}[v%4]
	case 27:
		f.Lossless = !f.Lossless
	case 28:
		// A WebP file, VP8X chunk included, for a payload.
		f.Image = riffOf(vp8xOf(0x10, int(f.Width), int(f.Height)), metaChunk("VP8 ", vp8Of(int(f.Width), int(f.Height))))
	case 29:
		f.ALPH = nil
		f.Lossless = false
		f.Image = append(vp8Of(int(f.Width), int(f.Height)), byte(v))
		putLE24(f.Image, 0x10|uint32(r.u8()%16)<<5) // partition length
	}
}

// FuzzMuxDemux checks WriteAnimation on animations made from the fuzz
// input (muxFuzzAnimation) with checkWriteAnimation: a valid description
// is written as the container specification lays it out, in Write calls
// of headers and payloads, and Demux gives back exactly its frames,
// flags and metadata; an invalid one is refused with the error of the
// model, before any Write. The seeds in testdata/fuzz/FuzzMuxDemux make
// an animation of each kind and break each check.
func FuzzMuxDemux(f *testing.F) {
	f.Add([]byte{})
	// A 64×64 canvas, the alpha flag forced, an endless loop and one
	// lossless frame at the far edges, without metadata.
	f.Add([]byte{8, 63, 63, 0, 0, 1, 2, 3, 4, 0, 0x80, 0, 0, 0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		a, meta := muxFuzzAnimation(data)
		if err := checkWriteAnimation(a, meta); err != nil {
			t.Fatal(err)
		}
	})
}
