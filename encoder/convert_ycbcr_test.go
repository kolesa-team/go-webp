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
	"image/color"
	"math/rand"
	"testing"
)

// The tests below check convertYCbCr against what the snapshot of an
// *image.YCbCr or *image.NYCbCrA has been since v2.0.0: color.YCbCrToRGB of
// the samples the image package finds for each pixel (YCbCrAt,
// NYCbCrAAt), with alpha 0xff or the pixel's alpha sample, which for an
// *image.YCbCr is color.NRGBAModel's conversion too. Any other byte would
// change the encoded output.

// TestConvertYCbCrExhaustive converts every (Y, Cb, Cr) triple with each
// of the functions that convert a row's pixels: the ycbcrBlock functions,
// through 4:4:4, 4:2:2 and 4:1:1 pictures (a chroma sample spans 1, 2 or
// 4 pixels of a row; how many rows it spans changes no row's conversion),
// *image.YCbCr and *image.NYCbCrA, and ycbcrPixels, for every row of the
// 4:4:4 picture. A picture of chroma samples spanning 1<<hs pixels is
// 256<<hs x 256>>hs pixels, with one Cr: Cb is x>>hs, Y is y<<hs plus the
// pixel's place in its sample, so that for each Cb the pixels take every
// Y. With -short, every 15th Cr only.
func TestConvertYCbCrExhaustive(t *testing.T) {
	type picture struct {
		hs  uint
		src *image.NYCbCrA
		dst *image.NRGBA
	}
	var pics []picture
	for _, ratio := range []image.YCbCrSubsampleRatio{image.YCbCrSubsampleRatio444, image.YCbCrSubsampleRatio422, image.YCbCrSubsampleRatio411} {
		hs := map[image.YCbCrSubsampleRatio]uint{image.YCbCrSubsampleRatio422: 1, image.YCbCrSubsampleRatio411: 2}[ratio]
		r := image.Rect(0, 0, 256<<hs, 256>>hs)
		src := image.NewNYCbCrA(r, ratio)
		for y := range r.Dy() {
			for x := range r.Dx() {
				src.Y[src.YOffset(x, y)] = uint8(y<<hs | x&(1<<hs-1))
				src.Cb[src.COffset(x, y)] = uint8(x >> hs)
				src.A[src.AOffset(x, y)] = uint8(x*7 + y*13)
			}
		}
		pics = append(pics, picture{hs, src, image.NewNRGBA(r)})
	}
	var want [256][256][3]uint8 // [Cb][Y]
	step := 1
	if testing.Short() {
		step = 15
	}
	for cr := 0; cr < 256; cr += step {
		for cb := range 256 {
			for y := range 256 {
				p := &want[cb][y]
				p[0], p[1], p[2] = color.YCbCrToRGB(uint8(y), uint8(cb), uint8(cr))
			}
		}
		check := func(name string, pic picture, alpha bool) {
			t.Helper()
			r, m := pic.dst.Rect, 1<<pic.hs-1
			for y := range r.Dy() {
				row := pic.dst.Pix[y*pic.dst.Stride:][:4*r.Dx()]
				for x := range r.Dx() {
					cb, yv := x>>pic.hs, y<<pic.hs|x&m
					w, a := want[cb][yv], uint8(0xff)
					if alpha {
						a = uint8(x*7 + y*13)
					}
					if p := row[4*x : 4*x+4]; p[0] != w[0] || p[1] != w[1] || p[2] != w[2] || p[3] != a {
						t.Fatalf("%s, Y, Cb, Cr = %d, %d, %d: got %v, want %v, alpha %d", name, yv, cb, cr, p, w, a)
					}
				}
			}
		}
		for _, pic := range pics {
			for i := range pic.src.Cr {
				pic.src.Cr[i] = uint8(cr)
			}
			for _, alpha := range []bool{false, true} {
				clear(pic.dst.Pix)
				var src image.Image = &pic.src.YCbCr
				if alpha {
					src = pic.src
				}
				convertNRGBA(pic.dst, src)
				check(fmt.Sprintf("%T %v", src, pic.src.SubsampleRatio), pic, alpha)
			}
		}
		pic := pics[0]
		clear(pic.dst.Pix)
		for y := range 256 {
			s := &pic.src.YCbCr
			ycbcrPixels(&yccTab, pic.dst.Pix[y*pic.dst.Stride:][:4*256], s.Y[y*s.YStride:][:256],
				s.Cb[y*s.CStride:][:256], s.Cr[y*s.CStride:][:256], nil, 0, 0)
		}
		check("ycbcrPixels", pic, false)
	}
}

// TestYCbCrRow converts, with ycbcrRow and with ycbcrPixels, rows of
// every length from 1 to 4 blocks and 3 pixels at every phase, so that
// every head (0 to 3 pixels) is followed by 0 to 4 blocks and a tail of
// every length (0 to 31 pixels), with and without alpha, and compares each
// pixel with color.YCbCrToRGB of its samples. Samples are 0, 0xff or
// random, and the bytes past the end of d must stay unwritten.
func TestYCbCrRow(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	fill := func(n int) []byte {
		p := make([]byte, n)
		for i := range p {
			p[i] = [3]byte{0, 0xff, byte(rnd.Intn(256))}[rnd.Intn(3)]
		}
		return p
	}
	convs := []struct {
		name string
		f    func(d, ys, cb, cr, as []byte, hs uint, phase int)
	}{
		{"ycbcrRow", ycbcrRow},
		{"ycbcrPixels", func(d, ys, cb, cr, as []byte, hs uint, phase int) {
			ycbcrPixels(&yccTab, d, ys, cb, cr, as, hs, phase)
		}},
	}
	for hs := uint(0); hs <= 2; hs++ {
		for phase := range 1 << hs {
			for n := 1; n <= 4*yccBlock+3; n++ {
				nc := (phase+n-1)>>hs + 1
				ys, cb, cr := fill(n), fill(nc), fill(nc)
				for _, as := range [][]byte{nil, fill(n)} {
					for _, c := range convs {
						buf := make([]byte, 4*n+8)
						for i := range buf {
							buf[i] = 0x5a
						}
						c.f(buf[:4*n], ys, cb, cr, as, hs, phase)
						for x := range n {
							j := (phase + x) >> hs
							r, g, b := color.YCbCrToRGB(ys[x], cb[j], cr[j])
							a := byte(0xff)
							if as != nil {
								a = as[x]
							}
							if p := buf[4*x : 4*x+4]; p[0] != r || p[1] != g || p[2] != b || p[3] != a {
								t.Fatalf("%s, hs %d, phase %d, %d pixels, alpha %t: pixel %d = %v, want %v",
									c.name, hs, phase, n, as != nil, x, p, []byte{r, g, b, a})
							}
						}
						for i, v := range buf[4*n:] {
							if v != 0x5a {
								t.Fatalf("%s, hs %d, phase %d, %d pixels: byte %d past the row written", c.name, hs, phase, n, i)
							}
						}
					}
				}
			}
		}
	}
}

// TestYCCTables checks the clamped bytes of yccTables against the
// if-else of color.YCbCrToRGB for every sum v from -1<<24 to 3<<24 - 1,
// which holds every sum color.YCbCrToRGB computes (from -128*116130 to
// 255*0x10101 + 127*116130), and the terms against the formula.
func TestYCCTables(t *testing.T) {
	want := func(v int32) uint32 {
		if uint32(v)&0xff000000 == 0 {
			v >>= 16
		} else {
			v = ^(v >> 31)
		}
		return uint32(uint8(v))
	}
	tab := &yccTab
	for v := int32(-1 << 24); v < 3<<24; v++ {
		i := yccIndex(v + 1<<24)
		c := want(v)
		if tab.r[i] != c || tab.g[i] != c<<8 || tab.b[i] != c<<16 || tab.ba[i] != c<<16|0xff<<24 {
			t.Fatalf("sum %d: entries %#x %#x %#x %#x, want byte %#x", v, tab.r[i], tab.g[i], tab.b[i], tab.ba[i], c)
		}
	}
	for i := range int32(256) {
		if tab.y[i] != i*0x10101+1<<24 || tab.crR[i] != 91881*(i-128) || tab.cbG[i] != -22554*(i-128) ||
			tab.crG[i] != -46802*(i-128) || tab.cbB[i] != 116130*(i-128) {
			t.Fatalf("terms of %d: %d %d %d %d %d", i, tab.y[i], tab.crR[i], tab.cbG[i], tab.crG[i], tab.cbB[i])
		}
	}
}

var ycbcrRatios = []image.YCbCrSubsampleRatio{
	image.YCbCrSubsampleRatio444,
	image.YCbCrSubsampleRatio422,
	image.YCbCrSubsampleRatio420,
	image.YCbCrSubsampleRatio440,
	image.YCbCrSubsampleRatio411,
	image.YCbCrSubsampleRatio410,
	image.YCbCrSubsampleRatio(99), // unknown: the image package treats it as 4:4:4
}

// TestConvertYCbCr checks every subsampling ratio of *image.YCbCr and
// *image.NYCbCrA pictures with random samples, at origins that are odd,
// negative (where COffset's division rounds toward zero, not down) or
// both, with odd sizes, and as sub-images, whose strides are wider than
// the picture and whose first pixel may share its chroma sample with
// pixels outside of it.
func TestConvertYCbCr(t *testing.T) {
	rects := []image.Rectangle{
		image.Rect(0, 0, 1, 1),
		image.Rect(0, 0, 37, 23),
		image.Rect(3, 5, 20, 17),
		image.Rect(1, 1, 2, 9),
		image.Rect(5, 2, 13, 3),
		image.Rect(-7, -3, 12, 10),
		image.Rect(-9, -5, -1, -2),
		image.Rect(-4, 2, 4, 5),
		image.Rect(-1, -1, 0, 0),
		// pixels before, in and after the blocks of ycbcrRow
		image.Rect(1, 2, 100, 5),
		image.Rect(3, 0, 134, 3),
		image.Rect(0, 0, 64, 2),
		image.Rect(2, 1, 67, 3),
	}
	rnd := rand.New(rand.NewSource(1))
	for range 40 {
		x, y := rnd.Intn(19)-9, rnd.Intn(19)-9
		rects = append(rects, image.Rect(x, y, x+1+rnd.Intn(40), y+1+rnd.Intn(12)))
	}
	for _, ratio := range ycbcrRatios {
		for _, r := range rects {
			checkConvertYCbCr(t, ratio, r, rnd)
		}
	}
}

// TestConvertYCbCrMalformed checks that a picture with a plane shorter
// than its bounds need panics, as it did when every pixel indexed its
// samples, even when the plane has spare capacity: a chroma plane one
// sample short, and an *image.NYCbCrA without alpha samples.
func TestConvertYCbCrMalformed(t *testing.T) {
	panics := func(f func()) (p bool) {
		defer func() { p = recover() != nil }()
		f()
		return
	}
	for _, ratio := range ycbcrRatios {
		for _, r := range []image.Rectangle{image.Rect(1, 0, 9, 3), image.Rect(-3, 0, 5, 3)} {
			dst := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
			for _, plane := range []string{"Cb", "Cr"} {
				src := image.NewYCbCr(r, ratio)
				p := &src.Cb
				if plane == "Cr" {
					p = &src.Cr
				}
				*p = (*p)[:len(*p)-1] // the capacity still holds the sample
				if !panics(func() { convertNRGBA(dst, src) }) {
					t.Errorf("ratio %v, %v: %s one sample short does not panic", ratio, r, plane)
				}
			}
			src := image.NewNYCbCrA(r, ratio)
			src.A = nil
			if !panics(func() { convertNRGBA(dst, src) }) {
				t.Errorf("ratio %v, %v: *image.NYCbCrA with nil A does not panic", ratio, r)
			}
		}
	}
}

// FuzzConvertYCbCr is TestConvertYCbCr for any geometry.
func FuzzConvertYCbCr(f *testing.F) {
	f.Add(uint8(2), int8(3), int8(-1), uint8(17), uint8(5), int64(1))
	f.Add(uint8(5), int8(-6), int8(7), uint8(9), uint8(4), int64(2))
	f.Fuzz(func(t *testing.T, ratio uint8, x, y int8, w, h uint8, seed int64) {
		r := image.Rect(int(x), int(y), int(x)+1+int(w%64), int(y)+1+int(h%16))
		checkConvertYCbCr(t, ycbcrRatios[int(ratio)%len(ycbcrRatios)], r, rand.New(rand.NewSource(seed)))
	})
}

// checkConvertYCbCr converts a random *image.YCbCr and *image.NYCbCrA of
// bounds r, and random sub-images of them, and compares each pixel with
// color.YCbCrToRGB of its samples.
func checkConvertYCbCr(t *testing.T, ratio image.YCbCrSubsampleRatio, r image.Rectangle, rnd *rand.Rand) {
	t.Helper()
	ycc := image.NewYCbCr(r, ratio)
	nycca := image.NewNYCbCrA(r, ratio)
	if ycc.COffset(r.Max.X-1, r.Max.Y-1) >= len(ycc.Cb) {
		// image.NewYCbCr rounds the chroma size toward zero too, which is
		// one sample short when the bounds end at x or y in (-4, 0]:
		// YCbCrAt panics, and so does convertNRGBA, before and after
		// convertYCbCr.
		return
	}
	for _, p := range [][]byte{ycc.Y, ycc.Cb, ycc.Cr, nycca.Y, nycca.Cb, nycca.Cr, nycca.A} {
		rnd.Read(p)
	}
	srcs := []image.Image{ycc, nycca}
	for range 3 {
		x0, y0 := r.Min.X+rnd.Intn(r.Dx()), r.Min.Y+rnd.Intn(r.Dy())
		s := image.Rect(x0, y0, x0+1+rnd.Intn(r.Max.X-x0), y0+1+rnd.Intn(r.Max.Y-y0))
		srcs = append(srcs, ycc.SubImage(s), nycca.SubImage(s))
	}
	for _, src := range srcs {
		b := src.Bounds()
		dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		for i := range dst.Pix {
			dst.Pix[i] = 0x5a // every byte must be written
		}
		convertNRGBA(dst, src)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				var want color.NRGBA
				switch v := src.(type) {
				case *image.YCbCr:
					c := v.YCbCrAt(x, y)
					want.R, want.G, want.B = color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
					want.A = 0xff
					if m := color.NRGBAModel.Convert(c).(color.NRGBA); m != want {
						t.Fatalf("color.NRGBAModel of %v = %v, want %v", c, m, want)
					}
				case *image.NYCbCrA:
					c := v.NYCbCrAAt(x, y)
					want.R, want.G, want.B = color.YCbCrToRGB(c.Y, c.Cb, c.Cr)
					want.A = c.A
				}
				if got := dst.NRGBAAt(x-b.Min.X, y-b.Min.Y); got != want {
					t.Fatalf("%T %v of %v, ratio %v: pixel %d,%d = %v, want %v", src, b, r, ratio, x, y, got, want)
				}
			}
		}
	}
}

// BenchmarkConvertYCbCr times the snapshot of a 1920x1080 *image.YCbCr or
// *image.NYCbCrA for each subsampling ratio, of the smooth picture of
// BenchmarkLifecycle and of noise (whose colors often need clamping).
func BenchmarkConvertYCbCr(b *testing.B) {
	r := image.Rect(0, 0, 1920, 1080)
	rnd := rand.New(rand.NewSource(1))
	px := func(x, y, c int) uint8 { return uint8((x*(c+1) + y*(3-c) + rnd.Intn(16)) / 4) }
	dst := image.NewNRGBA(r)
	for _, ratio := range ycbcrRatios[:6] {
		for _, alpha := range []bool{false, true} {
			for _, noise := range []bool{false, true} {
				nycca := image.NewNYCbCrA(r, ratio)
				ycc := &nycca.YCbCr
				if noise {
					for _, p := range [][]byte{ycc.Y, ycc.Cb, ycc.Cr, nycca.A} {
						rnd.Read(p)
					}
				} else {
					for y := range r.Dy() {
						for x := range r.Dx() {
							ycc.Y[ycc.YOffset(x, y)] = px(x, y, 0)
							ci := ycc.COffset(x, y)
							ycc.Cb[ci], ycc.Cr[ci] = 96+px(x, y, 1)/4, 160-px(x, y, 2)/4
							nycca.A[nycca.AOffset(x, y)] = px(x, y, 1)
						}
					}
				}
				var src image.Image = ycc
				name := "YCbCr"
				if alpha {
					src, name = nycca, "NYCbCrA"
				}
				content := "smooth"
				if noise {
					content = "noise"
				}
				b.Run(fmt.Sprintf("%s/%v/%s", name, ratio, content), func(b *testing.B) {
					b.SetBytes(int64(len(dst.Pix)))
					for b.Loop() {
						convertNRGBA(dst, src)
					}
				})
			}
		}
	}
}
