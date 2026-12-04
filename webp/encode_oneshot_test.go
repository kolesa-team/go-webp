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

package webp

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"math/rand"
	"testing"

	"github.com/kolesa-team/go-webp/v2/encoder"
)

// TestEncodeOneShotIdentical checks that the one-shot Encode, which recycles
// the snapshot of the source (lossy) or takes none (lossless), writes the
// same bytes as an Encoder that is never released, for the source types
// with a pooled snapshot.
func TestEncodeOneShotIdentical(t *testing.T) {
	skipUnderRace(t)
	jpg := loadJPEG(t, "source.jpg") // *image.YCbCr
	rgba := image.NewRGBA(image.Rect(0, 0, 301, 217))
	draw.Draw(rgba, rgba.Rect, jpg, image.Point{100, 200}, draw.Src)
	gray := image.NewGray(image.Rect(0, 0, 1, 77))
	draw.Draw(gray, gray.Rect, jpg, image.Point{300, 300}, draw.Src)
	lossy, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	if err != nil {
		t.Fatalf("NewLossyEncoderOptions: %v", err)
	}
	lossless, err := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 2)
	if err != nil {
		t.Fatalf("NewLosslessEncoderOptions: %v", err)
	}
	for round := 0; round < 2; round++ { // the second round reuses pooled storage
		for _, src := range []image.Image{jpg, rgba, gray} {
			for _, o := range []*encoder.Options{lossy, lossless} {
				e, err := encoder.NewEncoder(src, o)
				if err != nil {
					t.Fatalf("NewEncoder(%T lossless=%v): %v", src, o.Lossless, err)
				}
				var want, got bytes.Buffer
				if err := e.Encode(&want); err != nil {
					t.Fatalf("Encoder.Encode(%T lossless=%v): %v", src, o.Lossless, err)
				}
				if err := Encode(&got, src, o); err != nil {
					t.Fatalf("Encode(%T lossless=%v): %v", src, o.Lossless, err)
				}
				if !bytes.Equal(want.Bytes(), got.Bytes()) {
					t.Fatalf("%T lossless=%v: Encode output (%d bytes) differs from the Encoder's (%d bytes)", src, o.Lossless, got.Len(), want.Len())
				}
				got.Reset()
				if err := EncodeContext(context.Background(), &got, src, o); err != nil {
					t.Fatalf("EncodeContext(%T lossless=%v): %v", src, o.Lossless, err)
				}
				if !bytes.Equal(want.Bytes(), got.Bytes()) {
					t.Fatalf("%T lossless=%v: EncodeContext output (%d bytes) differs from the Encoder's (%d bytes)", src, o.Lossless, got.Len(), want.Len())
				}
			}
		}
	}
}

// TestEncodeOneShotLosslessTypes checks that the lossless Encode and
// EncodeContext, which convert the source straight into the encoder's
// working image instead of taking a snapshot, write the bytes of an
// Encoder for sources of every kind with transparent and translucent
// pixels, with and without Exact, also while EncodeContext polls its
// context.
func TestEncodeOneShotLosslessTypes(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	r := image.Rect(-3, 2, 44, 33)
	fill := func(p []byte) []byte {
		rnd.Read(p)
		for i := range p { // runs of transparent and opaque samples
			if i%23 < 5 {
				p[i] = 0
			} else if i%17 < 4 {
				p[i] = 0xff
			}
		}
		return p
	}
	rgba := image.NewRGBA(r)
	fill(rgba.Pix)
	for i := 0; i < len(rgba.Pix); i += 4 { // valid premultiplied colors
		for c := 0; c < 3; c++ {
			rgba.Pix[i+c] = min(rgba.Pix[i+c], rgba.Pix[i+3])
		}
	}
	nycca := image.NewNYCbCrA(r, image.YCbCrSubsampleRatio420)
	fill(nycca.Y)
	fill(nycca.Cb)
	fill(nycca.Cr)
	fill(nycca.A)
	pal := image.NewPaletted(r, color.Palette{color.NRGBA{1, 2, 3, 0}, color.NRGBA{200, 100, 50, 128}, color.White, color.RGBA{10, 20, 30, 40}})
	for i := range pal.Pix {
		pal.Pix[i] = uint8(rnd.Intn(5)) // index 4: beyond the palette
	}
	srcs := []image.Image{
		rgba,
		nycca,
		pal,
		&image.NRGBA64{Pix: fill(make([]byte, 8*r.Dx()*r.Dy())), Stride: 8 * r.Dx(), Rect: r},
		&image.RGBA64{Pix: fill(make([]byte, 8*r.Dx()*r.Dy())), Stride: 8 * r.Dx(), Rect: r},
		&image.Alpha16{Pix: fill(make([]byte, 2*r.Dx()*r.Dy())), Stride: 2 * r.Dx(), Rect: r},
		&image.CMYK{Pix: fill(make([]byte, 4*r.Dx()*r.Dy())), Stride: 4 * r.Dx(), Rect: r},
		r,
	}
	for _, level := range []int{0, 6, 9} {
		for _, exact := range []int{0, 1} {
			o, err := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, level)
			if err != nil {
				t.Fatalf("NewLosslessEncoderOptions: %v", err)
			}
			o.Exact = exact
			for _, src := range srcs {
				e, err := encoder.NewEncoder(src, o)
				if err != nil {
					t.Fatalf("NewEncoder(%T): %v", src, err)
				}
				var want, got bytes.Buffer
				if err := e.Encode(&want); err != nil {
					t.Fatalf("Encoder.Encode(%T): %v", src, err)
				}
				e.Release()
				if err := Encode(&got, src, o); err != nil {
					t.Fatalf("Encode(%T): %v", src, err)
				}
				if !bytes.Equal(want.Bytes(), got.Bytes()) {
					t.Fatalf("%T level %d exact %d: Encode output (%d bytes) differs from the Encoder's (%d bytes)", src, level, exact, got.Len(), want.Len())
				}
				got.Reset()
				// A context that can be canceled: the encoder polls it.
				ctx, cancel := context.WithCancel(context.Background())
				err = EncodeContext(ctx, &got, src, o)
				cancel()
				if err != nil {
					t.Fatalf("EncodeContext(%T): %v", src, err)
				}
				if !bytes.Equal(want.Bytes(), got.Bytes()) {
					t.Fatalf("%T level %d exact %d: EncodeContext output (%d bytes) differs from the Encoder's (%d bytes)", src, level, exact, got.Len(), want.Len())
				}
			}
		}
	}
}
