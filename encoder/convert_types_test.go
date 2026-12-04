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
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math/rand"
	"testing"
)

// The tests below check the snapshots of the image types that v2.0.3
// converted a pixel at a time through At and color.NRGBAModel (*image.Gray16,
// *image.Alpha, *image.Alpha16, *image.RGBA64, *image.NRGBA64 and
// *image.CMYK), and of *image.Gray, against that path: the snapshot, and so
// the encoded bytes, must not change.

// modelSnapshot is the snapshot of src as v2.0.3 took it for those types,
// and still takes it for any other image: color.NRGBAModel on each pixel's
// At.
func modelSnapshot(src image.Image) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			dst.SetNRGBA(x-b.Min.X, y-b.Min.Y, color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA))
		}
	}
	return dst
}

// checkSnapshot converts src into a destination filled with garbage (pooled
// snapshot storage is not cleared) and compares every pixel with
// modelSnapshot's.
func checkSnapshot(t *testing.T, label string, src image.Image) {
	t.Helper()
	b := src.Bounds()
	got := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for i := range got.Pix {
		got.Pix[i] = 0xa5
	}
	convertNRGBA(got, src)
	want := modelSnapshot(src)
	if bytes.Equal(got.Pix, want.Pix) {
		return
	}
	for y := range b.Dy() {
		for x := range b.Dx() {
			if g, w := got.NRGBAAt(x, y), want.NRGBAAt(x, y); g != w {
				t.Fatalf("%s %T at %d,%d (%v): got %v, want %v", label, src, b.Min.X+x, b.Min.Y+y, src.At(b.Min.X+x, b.Min.Y+y), g, w)
			}
		}
	}
	t.Fatalf("%s %T: snapshot differs from color.NRGBAModel's", label, src)
}

// put16 stores the 16-bit samples v at p, big-endian, as the image types
// hold them.
func put16(p []byte, v ...uint16) {
	for i, s := range v {
		binary.BigEndian.PutUint16(p[2*i:], s)
	}
}

// TestConvertGrayAlphaExhaustive converts every sample value of
// *image.Gray, *image.Alpha (256), *image.Gray16 and *image.Alpha16
// (65536), as 256-pixel rows, so that paletteRow's 8-pixel loop and the
// 16-bit loops meet every value.
func TestConvertGrayAlphaExhaustive(t *testing.T) {
	r8 := image.Rect(0, 0, 256, 1)
	gray, alpha := image.NewGray(r8), image.NewAlpha(r8)
	for i := range 256 {
		gray.Pix[i], alpha.Pix[i] = uint8(i), uint8(255-i)
	}
	r16 := image.Rect(0, 0, 256, 256)
	gray16, alpha16 := image.NewGray16(r16), image.NewAlpha16(r16)
	for i := range 0x10000 {
		put16(gray16.Pix[2*i:], uint16(i))
		put16(alpha16.Pix[2*i:], uint16(i*0x9e37)) // a bijection of i
	}
	for _, src := range []image.Image{gray, alpha, gray16, alpha16} {
		checkSnapshot(t, "every value", src)
	}
}

// TestConvertCMYKExhaustive converts every (C, K), (M, K) and (Y, K)
// pair: color.CMYK's RGBA method computes each color from its own sample
// and K only.
func TestConvertCMYKExhaustive(t *testing.T) {
	src := image.NewCMYK(image.Rect(0, 0, 256, 256))
	for k := range 256 {
		for c := range 256 {
			p := src.Pix[src.PixOffset(c, k):][:4]
			p[0], p[1], p[2], p[3] = uint8(c), uint8(255-c), uint8(c)^0x5a, uint8(k)
		}
	}
	checkSnapshot(t, "every (sample, K)", src)
}

// TestCMYKMultiplier checks the claim of cmykRow's comment: X*33025 >> 23
// is (X*0x10201 / 0xffff) >> 8, color.CMYKToRGB's arithmetic, for every
// X up to 255*255, also those that are no product (255-C)*(255-K).
func TestCMYKMultiplier(t *testing.T) {
	for x := uint32(0); x <= 255*255; x++ {
		if got, want := x*33025>>23, x*0x10201/0xffff>>8; got != want {
			t.Fatalf("X = %d: X*33025 >> 23 = %d, want %d", x, got, want)
		}
	}
	for k := range 256 {
		if got, want := cmykK[k], uint32(255-k)*33025; got != want {
			t.Fatalf("cmykK[%d] = %d, want %d", k, got, want)
		}
	}
}

// TestConvertRGBA64Alphas converts, for every 16-bit alpha, *image.RGBA64
// and *image.NRGBA64 pixels whose colors are next to the boundaries of
// the arithmetic (0, alpha and their neighbors, the 8-bit steps, 0xffff)
// or random, in each color channel; the *image.RGBA64 ones include colors
// above alpha (invalid premultiplied input, which the model wraps around)
// and colors under alpha 0.
func TestConvertRGBA64Alphas(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	const n = 18 // pixels per alpha
	r := image.Rect(0, 0, n, 0x10000)
	rgba64, nrgba64 := image.NewRGBA64(r), image.NewNRGBA64(r)
	for a := range 0x10000 {
		cs := [n]int{0, 1, 0xff, 0x100, 0x7fff, 0x8000, 0xfeff, 0xff00, 0xfffe, 0xffff,
			a / 2, max(a-1, 0), a, min(a+1, 0xffff), rnd.Intn(a + 1), rnd.Intn(a + 1), rnd.Intn(0x10000), rnd.Intn(0x10000)}
		for i, c := range cs {
			g, b := cs[(i+5)%n], cs[(i+11)%n]
			put16(rgba64.Pix[rgba64.PixOffset(i, a):], uint16(c), uint16(g), uint16(b), uint16(a))
			put16(nrgba64.Pix[nrgba64.PixOffset(i, a):], uint16(b), uint16(c), uint16(g), uint16(a))
		}
	}
	checkSnapshot(t, "every alpha", rgba64)
	checkSnapshot(t, "every alpha", nrgba64)
}

// TestConvertNRGBA64Colors converts every 16-bit color under the alphas
// where the premultiplication round trip loses the most (1 to 0x100), at
// each step of the high byte (0x101 times 1 to 254), and near opaque
// (0xff00 to 0xfffe); with -short, every 16th of each.
func TestConvertNRGBA64Colors(t *testing.T) {
	var alphas []int
	step := 1
	if testing.Short() {
		step = 16
	}
	for a := 1; a <= 0x100; a += step {
		alphas = append(alphas, a)
	}
	for k := 1; k < 255; k += step {
		alphas = append(alphas, 0x101*k)
	}
	for a := 0xff00; a < 0xffff; a += step {
		alphas = append(alphas, a)
	}
	r := image.Rect(0, 0, 0x10000/4, 4)
	src := image.NewNRGBA64(r)
	for _, a := range alphas {
		for i := range 0x10000 {
			c := uint16(i)
			put16(src.Pix[8*i:], c, c^0xa5a5, ^c, uint16(a))
		}
		checkSnapshot(t, fmt.Sprintf("alpha %#x", a), src)
	}
}

// typedSources returns pictures of each type with a dedicated loop, with
// bounds r, whose pixels mix the cases the loops tell apart: opaque,
// transparent (with nonzero colors), translucent, alpha 0xfffe, 16-bit
// samples whose high byte is 0, and random bytes (for *image.RGBA64,
// colors above alpha). The 16-bit alphas and gray values come in runs, so
// that groups of opaque or transparent pixels meet every other kind.
func typedSources(r image.Rectangle, rnd *rand.Rand) []image.Image {
	runs := func() func() uint16 {
		var v uint16
		return func() uint16 {
			if rnd.Intn(3) == 0 { // a new run
				switch rnd.Intn(8) {
				case 0, 1:
					v = 0xffff
				case 2:
					v = 0
				case 3:
					v = 0xfffe
				case 4:
					v = uint16(rnd.Intn(0x100))
				default:
					v = uint16(rnd.Uint32())
				}
			}
			return v
		}
	}
	rgba64A, nrgba64A, gray16Y, alpha16A := runs(), runs(), runs(), runs()
	rgba64, nrgba64 := image.NewRGBA64(r), image.NewNRGBA64(r)
	gray16, alpha16img := image.NewGray16(r), image.NewAlpha16(r)
	gray, alpha, cmyk := image.NewGray(r), image.NewAlpha(r), image.NewCMYK(r)
	rnd.Read(gray.Pix)
	rnd.Read(alpha.Pix)
	rnd.Read(cmyk.Pix)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			a := rgba64A()
			c := func() uint16 {
				if rnd.Intn(4) == 0 {
					return uint16(rnd.Uint32()) // also above alpha
				}
				return uint16(rnd.Intn(int(a) + 1))
			}
			put16(rgba64.Pix[rgba64.PixOffset(x, y):], c(), c(), c(), a)
			put16(nrgba64.Pix[nrgba64.PixOffset(x, y):], uint16(rnd.Uint32()), uint16(rnd.Uint32()), uint16(rnd.Uint32()), nrgba64A())
			put16(gray16.Pix[gray16.PixOffset(x, y):], gray16Y())
			put16(alpha16img.Pix[alpha16img.PixOffset(x, y):], alpha16A())
		}
	}
	return []image.Image{rgba64, nrgba64, gray16, alpha16img, gray, alpha, cmyk}
}

// subImages returns the part r of each picture typedSources makes with
// bounds larger than r, so that its Stride is larger than a row of r and
// its Pix starts before r.
func subImages(r image.Rectangle, rnd *rand.Rand) []image.Image {
	full := image.Rect(r.Min.X-3, r.Min.Y-2, r.Max.X+5, r.Max.Y+1)
	var subs []image.Image
	for _, m := range typedSources(full, rnd) {
		subs = append(subs, m.(interface {
			SubImage(image.Rectangle) image.Image
		}).SubImage(r))
	}
	return subs
}

// TestConvertTypes converts pictures of every type with a dedicated loop
// at odd widths (the remainders of the 8-pixel and 4-pixel loops, whose
// loops for the last pixels are those of 32-bit targets), at negative and
// positive origins, and sub-images of them (Stride above the width).
func TestConvertTypes(t *testing.T) {
	rnd := rand.New(rand.NewSource(2))
	for _, sz := range []image.Point{{1, 1}, {2, 3}, {3, 2}, {7, 3}, {8, 2}, {9, 5}, {17, 4}, {31, 3}, {64, 2}, {203, 7}} {
		for _, o := range []image.Point{{-5, 3}, {0, 0}, {6, -9}} {
			r := image.Rectangle{o, o.Add(sz)}
			for _, src := range typedSources(r, rnd) {
				checkSnapshot(t, fmt.Sprintf("%v", r), src)
			}
			for _, src := range subImages(r, rnd) {
				checkSnapshot(t, fmt.Sprintf("sub-image %v", r), src)
			}
		}
	}
}

// TestConvertTypesMalformed checks that a picture with Pix shorter than
// its bounds need panics exactly when v2.0.3's per-pixel path did: the At
// methods of the types with 1-byte and 2-byte samples index Pix (which
// panics past its length), those of the others slice it (which panics
// past its capacity). Where neither panics, the snapshots are the same.
// An *image.Gray, which v2.0.3 already converted a row at a time, still
// reads its rows up to the capacity, as v2.0.3 did.
func TestConvertTypesMalformed(t *testing.T) {
	panics := func(f func()) (p bool) {
		defer func() { p = recover() != nil }()
		f()
		return
	}
	pix := func(m image.Image) *[]byte {
		switch m := m.(type) {
		case *image.RGBA64:
			return &m.Pix
		case *image.NRGBA64:
			return &m.Pix
		case *image.Gray16:
			return &m.Pix
		case *image.Alpha16:
			return &m.Pix
		case *image.Gray:
			return &m.Pix
		case *image.Alpha:
			return &m.Pix
		case *image.CMYK:
			return &m.Pix
		}
		panic(fmt.Sprintf("%T", m))
	}
	rnd := rand.New(rand.NewSource(3))
	r := image.Rect(-2, 1, 9, 4)
	for _, short := range []int{1, 2, 9} {
		for _, keepCap := range []bool{true, false} {
			for _, src := range typedSources(r, rnd) {
				if _, ok := src.(*image.Gray); ok {
					continue
				}
				p := pix(src)
				if keepCap {
					*p = (*p)[:len(*p)-short]
				} else {
					*p = (*p)[: len(*p)-short : len(*p)-short]
				}
				dst := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
				var want *image.NRGBA
				wantPanic := panics(func() { want = modelSnapshot(src) })
				gotPanic := panics(func() { convertNRGBA(dst, src) })
				label := fmt.Sprintf("%T, %d bytes short, capacity kept %v", src, short, keepCap)
				switch {
				case gotPanic != wantPanic:
					t.Errorf("%s: convertNRGBA panics: %v, the per-pixel path: %v", label, gotPanic, wantPanic)
				case !gotPanic && !bytes.Equal(dst.Pix, want.Pix):
					t.Errorf("%s: snapshot differs from color.NRGBAModel's", label)
				}
			}
		}
	}
}

// nrgbaAtImage is an image of another package whose At returns a
// color.NRGBA, which color.NRGBAModel returns as is: the snapshot is the
// high bytes of the samples, also for translucent pixels.
type nrgbaAtImage struct{ *image.NRGBA64 }

func (m nrgbaAtImage) At(x, y int) color.Color {
	c := m.NRGBA64At(x, y)
	return color.NRGBA{uint8(c.R >> 8), uint8(c.G >> 8), uint8(c.B >> 8), uint8(c.A >> 8)}
}

// embeddedRGBA64 is an image of another package that embeds a standard
// one: it has the same At and RGBA64At, and goes through At like any image
// of another package.
type embeddedRGBA64 struct{ *image.RGBA64 }

// TestConvertOtherTypes checks that images of other packages, also
// image.RGBA64Image ones that embed or wrap the types with dedicated
// loops, are converted through At and color.NRGBAModel.
func TestConvertOtherTypes(t *testing.T) {
	rnd := rand.New(rand.NewSource(4))
	r := image.Rect(1, 2, 20, 9)
	srcs := typedSources(r, rnd)
	nrgba64 := srcs[1].(*image.NRGBA64)
	checkSnapshot(t, "wrapped", nrgbaAtImage{nrgba64})
	checkSnapshot(t, "embedded", embeddedRGBA64{srcs[0].(*image.RGBA64)})

	got := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	convertNRGBA(got, nrgbaAtImage{nrgba64})
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := nrgba64.NRGBA64At(x, y)
			want := color.NRGBA{uint8(c.R >> 8), uint8(c.G >> 8), uint8(c.B >> 8), uint8(c.A >> 8)}
			if have := got.NRGBAAt(x-r.Min.X, y-r.Min.Y); have != want {
				t.Fatalf("at %d,%d: got %v, want the high bytes %v", x, y, have, want)
			}
		}
	}
}

// FuzzConvertTypes converts a picture of each type with a dedicated loop
// whose samples are the fuzzer's bytes, at any origin and odd sizes, and
// sub-images of it, and compares the snapshots with color.NRGBAModel's.
func FuzzConvertTypes(f *testing.F) {
	f.Add(uint8(0), int8(-3), int8(2), uint8(9), uint8(3), []byte{0xff, 0xff, 0, 0, 0x12, 0x34, 0xff, 0xff, 1, 2, 3, 4, 0, 1})
	f.Add(uint8(1), int8(5), int8(-7), uint8(17), uint8(2), []byte{0x80, 0x01, 0x7f, 0xff, 0, 0, 0, 1, 0xff, 0xfe})
	f.Add(uint8(3), int8(0), int8(0), uint8(31), uint8(1), []byte{0, 0, 0, 0xff, 0x01, 0x00})
	f.Fuzz(func(t *testing.T, kind uint8, x, y int8, w, h uint8, data []byte) {
		if len(data) == 0 {
			data = []byte{0}
		}
		r := image.Rect(int(x), int(y), int(x)+1+int(w%70), int(y)+1+int(h%8))
		src := typedSources(r, rand.New(rand.NewSource(0)))[int(kind)%7]
		var p []byte
		switch m := src.(type) {
		case *image.RGBA64:
			p = m.Pix
		case *image.NRGBA64:
			p = m.Pix
		case *image.Gray16:
			p = m.Pix
		case *image.Alpha16:
			p = m.Pix
		case *image.Gray:
			p = m.Pix
		case *image.Alpha:
			p = m.Pix
		case *image.CMYK:
			p = m.Pix
		}
		for i := range p {
			p[i] = data[i%len(data)]
		}
		checkSnapshot(t, "fuzz", src)
		sub := image.Rect(r.Min.X+int(w)%r.Dx(), r.Min.Y+int(h)%r.Dy(), r.Max.X, r.Max.Y)
		checkSnapshot(t, "fuzz sub-image", src.(interface {
			SubImage(image.Rectangle) image.Image
		}).SubImage(sub))
	})
}

// TestNewEncoderTypesEncode checks that pictures of each type with a
// dedicated loop encode, lossy and lossless, with and without Exact, to
// the bytes of their color.NRGBAModel snapshot, which is what v2.0.3
// encoded.
func TestNewEncoderTypesEncode(t *testing.T) {
	rnd := rand.New(rand.NewSource(5))
	r := image.Rect(3, -2, 3+45, -2+29)
	for _, src := range typedSources(r, rnd) {
		ref := modelSnapshot(src)
		for _, o := range lossyLossless(t) {
			for _, exact := range []int{0, 1} {
				o := *o
				o.Exact = exact
				var got, want bytes.Buffer
				if err := encodeTo(t, src, &o, &got); err != nil {
					t.Fatal(err)
				}
				if err := encodeTo(t, ref, &o, &want); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got.Bytes(), want.Bytes()) {
					t.Fatalf("%T, lossless=%v, exact=%d: encodes differently from its color.NRGBAModel snapshot", src, o.Lossless, exact)
				}
			}
		}
	}
}

// TestNewEncoderTypesAllocs checks that the snapshot of each type with a
// dedicated loop allocates no more than that of an *image.RGBA: through At
// and color.NRGBAModel it allocated up to twice per pixel.
func TestNewEncoderTypesAllocs(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random under the race detector")
	}
	r := image.Rect(0, 0, 64, 48)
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
	want := allocs(image.NewRGBA(r))
	for _, src := range typedSources(r, rand.New(rand.NewSource(6))) {
		if got := allocs(src); got > want {
			t.Errorf("NewEncoder+Release of an %T allocates %.1f times, of an *image.RGBA %.1f", src, got, want)
		}
	}
}
