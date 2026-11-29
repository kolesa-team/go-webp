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
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"math/rand"
	"testing"
)

// The tests below check the paletted snapshot (paletteLUT, nrgbaWord,
// paletteRow) against color.NRGBAModel, which v2.0.2 called for each
// palette entry, and against v2.0.2's per-pixel loop: the snapshot, and so
// the encoded bytes, must not change.

// wantNRGBAWord is color.NRGBAModel.Convert(c) packed as nrgbaWord packs it.
func wantNRGBAWord(c color.Color) uint32 {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	return uint32(n.R) | uint32(n.G)<<8 | uint32(n.B)<<16 | uint32(n.A)<<24
}

// rawColor returns its fields from RGBA as they are, also values above
// 0xffff and colors above alpha, which color.Color forbids but nothing
// stops: nrgbaWord must wrap them around exactly like the model.
type rawColor struct{ r, g, b, a uint32 }

func (c rawColor) RGBA() (r, g, b, a uint32) { return c.r, c.g, c.b, c.a }

// TestNRGBAWord8Bit checks nrgbaWord on every (color, alpha) pair of the
// 8-bit color types, in each of the three color channels: color.NRGBA and
// color.RGBA (the fast paths), *color.RGBA (the same values through the
// generic path), color.Gray and color.Alpha. The color.RGBA pairs include
// colors above alpha, invalid premultiplied input whose uint8 truncation
// must be reproduced.
func TestNRGBAWord8Bit(t *testing.T) {
	for a := range 256 {
		for c := range 256 {
			// A bijection of c in each channel, so that every (c, a)
			// pair is seen by each of them.
			r, g, b := uint8(c), uint8(255-c), uint8(c)^0x5a
			rgba := color.RGBA{r, g, b, uint8(a)}
			for _, col := range []color.Color{color.NRGBA{r, g, b, uint8(a)}, rgba, &rgba} {
				if got, want := nrgbaWord(col), wantNRGBAWord(col); got != want {
					t.Fatalf("nrgbaWord(%T%v) = %#08x, want %#08x", col, col, got, want)
				}
			}
		}
		for _, col := range []color.Color{color.Gray{uint8(a)}, color.Alpha{uint8(a)}} {
			if got, want := nrgbaWord(col), wantNRGBAWord(col); got != want {
				t.Fatalf("nrgbaWord(%T%v) = %#08x, want %#08x", col, col, got, want)
			}
		}
	}
}

// TestNRGBAWord16Bit checks the generic path on 16-bit premultiplied
// colors: for every alpha, the colors next to the boundaries of the
// arithmetic (0, alpha and their neighbors, 0xffff) and random ones, also
// above alpha; then random colors of every other color type, and rawColor
// values anywhere in uint32.
func TestNRGBAWord16Bit(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	check := func(col color.Color) {
		t.Helper()
		if got, want := nrgbaWord(col), wantNRGBAWord(col); got != want {
			t.Fatalf("nrgbaWord(%T%v) = %#08x, want %#08x", col, col, got, want)
		}
	}
	for a := range 0x10000 {
		cs := []int{0, 1, a / 2, max(a-1, 0), a, min(a+1, 0xffff), 0xfffe, 0xffff, rnd.Intn(a + 1), rnd.Intn(0x10000)}
		for i, c := range cs {
			g, b := cs[(i+3)%len(cs)], cs[(i+7)%len(cs)]
			check(color.RGBA64{uint16(c), uint16(g), uint16(b), uint16(a)})
		}
	}
	n := 200000
	if testing.Short() {
		n = 20000
	}
	u16 := func() uint16 { return uint16(rnd.Uint32()) }
	u8 := func() uint8 { return uint8(rnd.Uint32()) }
	for range n {
		check(color.NRGBA64{u16(), u16(), u16(), u16()})
		check(color.Gray16{u16()})
		check(color.Alpha16{u16()})
		check(color.CMYK{u8(), u8(), u8(), u8()})
		check(color.YCbCr{u8(), u8(), u8()})
		check(color.NYCbCrA{color.YCbCr{u8(), u8(), u8()}, u8()})
		check(rawColor{rnd.Uint32(), rnd.Uint32(), rnd.Uint32(), rnd.Uint32()})
		check(rawColor{rnd.Uint32() >> 15, rnd.Uint32() >> 15, rnd.Uint32() >> 15, rnd.Uint32() >> 16})
	}
	check(rawColor{0x1ffff, 0x10000, 0xffff, 0xffff}) // above 0xffff, opaque
	check(rawColor{0x1ffff, 0x10000, 0xffff, 0x10000})
}

// TestNRGBAWordNil checks that a nil palette entry, on which
// color.NRGBAModel panics, gives transparent black.
func TestNRGBAWordNil(t *testing.T) {
	if got := nrgbaWord(nil); got != 0 {
		t.Fatalf("nrgbaWord(nil) = %#08x, want 0", got)
	}
}

// v202PaletteLUT is the palette table of v2.0.2: color.NRGBAModel for the
// first 256 entries, transparent black beyond the palette. v2.0.2 panicked
// on a nil entry (in the model), used by a pixel or not; it is transparent
// black now.
func v202PaletteLUT(p color.Palette) (lut [256][4]byte) {
	for i, c := range p {
		if i >= len(lut) {
			break
		}
		if c == nil {
			continue
		}
		n := color.NRGBAModel.Convert(c).(color.NRGBA)
		lut[i] = [4]byte{n.R, n.G, n.B, n.A}
	}
	return lut
}

// v202Paletted is the paletted snapshot of v2.0.2, a 4-byte copy per pixel.
func v202Paletted(v *image.Paletted) *image.NRGBA {
	b := v.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	lut := v202PaletteLUT(v.Palette)
	for y := 0; y < h; y++ {
		s := v.Pix[v.PixOffset(b.Min.X, b.Min.Y+y):][:w]
		d := dst.Pix[y*dst.Stride:][:4*w]
		for x, ix := range s {
			copy(d[4*x:4*x+4], lut[ix][:])
		}
	}
	return dst
}

// randomColor returns a random color of one of the standard color types
// (or rawColor), or nil with probability nilRate.
func randomColor(rnd *rand.Rand, nilRate float64) color.Color {
	if rnd.Float64() < nilRate {
		return nil
	}
	u8 := func() uint8 { return uint8(rnd.Uint32()) }
	u16 := func() uint16 { return uint16(rnd.Uint32()) }
	switch rnd.Intn(9) {
	case 0:
		return color.NRGBA{u8(), u8(), u8(), u8()}
	case 1:
		a := rnd.Intn(256) // a valid premultiplied color
		return color.RGBA{uint8(rnd.Intn(a + 1)), uint8(rnd.Intn(a + 1)), uint8(rnd.Intn(a + 1)), uint8(a)}
	case 2:
		return color.RGBA{u8(), u8(), u8(), u8()} // also above alpha
	case 3:
		return color.RGBA64{u16(), u16(), u16(), u16()}
	case 4:
		return color.NRGBA64{u16(), u16(), u16(), u16()}
	case 5:
		return color.Gray{u8()}
	case 6:
		return color.Alpha16{u16()}
	case 7:
		return color.YCbCr{u8(), u8(), u8()}
	default:
		return rawColor{rnd.Uint32(), rnd.Uint32(), rnd.Uint32(), rnd.Uint32()}
	}
}

type namedPalette struct {
	name string
	p    color.Palette
}

// testPalettes returns palettes of every kind the conversion handles
// differently: none, shorter than the indices used (pixels beyond it are
// transparent black), longer than 256 entries (the rest is never reached),
// with nil entries, and the standard ones.
func testPalettes(rnd *rand.Rand) []namedPalette {
	gen := func(n int, nilRate float64) color.Palette {
		p := make(color.Palette, n)
		for i := range p {
			p[i] = randomColor(rnd, nilRate)
		}
		return p
	}
	return []namedPalette{
		{"nil", nil},
		{"one", color.Palette{color.NRGBA{1, 2, 3, 4}}},
		{"three", color.Palette{color.Black, color.NRGBA{10, 20, 30, 40}, color.White}},
		{"random-17", gen(17, 0)},
		{"random-255", gen(255, 0)},
		{"random-256", gen(256, 0)},
		{"random-300", gen(300, 0)},
		{"nil-40", gen(40, 0.2)},
		{"nil-256", gen(256, 0.1)},
		{"all-nil", make(color.Palette, 256)},
		{"websafe", palette.WebSafe},
		{"plan9", palette.Plan9},
	}
}

// TestPaletteLUT checks the whole table against v2.0.2's.
func TestPaletteLUT(t *testing.T) {
	rnd := rand.New(rand.NewSource(2))
	for _, np := range testPalettes(rnd) {
		name, p := np.name, np.p
		var lut [256]uint32
		for i := range lut {
			lut[i] = 0xdeadbeef // every entry is set, not only those of p
		}
		paletteLUT(&lut, p)
		want := v202PaletteLUT(p)
		for i := range lut {
			w := want[i]
			if wantWord := uint32(w[0]) | uint32(w[1])<<8 | uint32(w[2])<<16 | uint32(w[3])<<24; lut[i] != wantWord {
				t.Fatalf("%s: lut[%d] = %#08x, want %#08x", name, i, lut[i], wantWord)
			}
		}
	}
}

// TestPaletteRow checks paletteRow against a 4-byte copy per pixel on rows
// of every length up to 70 (all the remainders of the 8-pixel loop) and
// long ones, on random indices and tables, without writing past the row.
func TestPaletteRow(t *testing.T) {
	rnd := rand.New(rand.NewSource(3))
	var lut [256]uint32
	for i := range lut {
		lut[i] = rnd.Uint32()
	}
	ns := []int{1920, 4099}
	for n := range 71 {
		ns = append(ns, n)
	}
	for _, n := range ns {
		s := make([]uint8, n)
		rnd.Read(s)
		want := make([]byte, 4*n+4)
		for i, ix := range s {
			want[4*i], want[4*i+1], want[4*i+2], want[4*i+3] = byte(lut[ix]), byte(lut[ix]>>8), byte(lut[ix]>>16), byte(lut[ix]>>24)
		}
		got := make([]byte, 4*n+4)
		copy(got[4*n:], "\xa5\xa5\xa5\xa5")
		copy(want[4*n:], "\xa5\xa5\xa5\xa5")
		paletteRow(got[:4*n], s, &lut)
		if !bytes.Equal(got, want) {
			t.Fatalf("n=%d: paletteRow differs from a copy per pixel", n)
		}
	}
}

// TestConvertPaletted checks convertNRGBA on *image.Paletted against
// v2.0.2's loop and, where the standard library defines the result (no
// nil entry, no index beyond the palette), against color.NRGBAModel on
// Paletted.At: odd widths (the remainders of the 8-pixel loop), non-zero
// origins, sub-images (Stride above the width), every palette of
// testPalettes, and indices up to 255 whatever its length.
func TestConvertPaletted(t *testing.T) {
	rnd := rand.New(rand.NewSource(4))
	for _, np := range testPalettes(rnd) {
		name, p := np.name, np.p
		for _, sz := range []image.Point{{1, 1}, {7, 3}, {8, 2}, {9, 5}, {17, 4}, {31, 3}, {64, 2}, {203, 7}} {
			for _, sub := range []bool{false, true} {
				r := image.Rect(-5, 3, -5+sz.X, 3+sz.Y)
				full := r
				if sub {
					full = image.Rect(r.Min.X-3, r.Min.Y-2, r.Max.X+5, r.Max.Y+1)
				}
				img := image.NewPaletted(full, p)
				rnd.Read(img.Pix)
				if len(p) > 0 && len(p) < 256 && rnd.Intn(2) == 0 {
					for i := range img.Pix { // indices inside the palette only
						img.Pix[i] %= uint8(len(p))
					}
				}
				src := img
				if sub {
					src = img.SubImage(r).(*image.Paletted)
				}
				label := fmt.Sprintf("%s/%dx%d/sub=%v", name, sz.X, sz.Y, sub)

				got := image.NewNRGBA(image.Rect(0, 0, sz.X, sz.Y))
				rnd.Read(got.Pix) // every byte must be overwritten
				convertNRGBA(got, src)
				if want := v202Paletted(src); !bytes.Equal(got.Pix, want.Pix) {
					t.Fatalf("%s: snapshot differs from v2.0.2", label)
				}
				for y := r.Min.Y; y < r.Max.Y; y++ {
					for x := r.Min.X; x < r.Max.X; x++ {
						ix := int(src.ColorIndexAt(x, y))
						if ix >= len(p) || p[ix] == nil {
							continue
						}
						want := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
						if have := got.NRGBAAt(x-r.Min.X, y-r.Min.Y); have != want {
							t.Fatalf("%s at %d,%d: got %v, want %v", label, x, y, have, want)
						}
					}
				}
			}
		}
	}
}

// TestNewEncoderPalettedNil checks that a paletted picture with nil
// entries (which v2.0.2's NewEncoder panicked on, used or not) and indices
// beyond its palette encodes like its snapshot, those pixels transparent
// black, lossy and lossless.
func TestNewEncoderPalettedNil(t *testing.T) {
	r := image.Rect(2, 1, 2+37, 1+21)
	img := image.NewPaletted(r, color.Palette{color.NRGBA{200, 10, 30, 255}, nil, color.RGBA{0, 90, 0, 90}, nil})
	rnd := rand.New(rand.NewSource(5))
	for i := range img.Pix {
		img.Pix[i] = uint8(rnd.Intn(6)) // 4 and 5 are beyond the palette
	}
	ref := v202Paletted(img)
	for _, o := range lossyLossless(t) {
		var got, want bytes.Buffer
		if err := encodeTo(t, img, o, &got); err != nil {
			t.Fatal(err)
		}
		if err := encodeTo(t, ref, o, &want); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Fatalf("lossless=%v: the paletted picture encodes differently from its snapshot", o.Lossless)
		}
	}
}

// TestNewEncoderPalettedAllocs checks that the snapshot of a paletted
// picture allocates no more than that of an *image.RGBA: v2.0.2 allocated
// once per palette entry (color.NRGBAModel's boxed result).
func TestNewEncoderPalettedAllocs(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random under the race detector")
	}
	r := image.Rect(0, 0, 64, 48)
	pal := image.NewPaletted(r, palette.WebSafe)
	rand.New(rand.NewSource(6)).Read(pal.Pix)
	rgba := image.NewRGBA(r)
	o := lossyLossless(t)[0]
	allocs := func(src image.Image) float64 {
		return testing.AllocsPerRun(20, func() {
			e, err := NewEncoder(src, o)
			if err != nil {
				t.Fatal(err)
			}
			e.Release()
		})
	}
	if got, want := allocs(pal), allocs(rgba); got > want {
		t.Errorf("NewEncoder+Release of an *image.Paletted allocates %.1f times, of an *image.RGBA %.1f", got, want)
	}
}
