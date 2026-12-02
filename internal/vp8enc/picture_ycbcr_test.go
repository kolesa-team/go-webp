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

package vp8enc

import (
	"fmt"
	"image"
	"math"
	"math/rand"
	"slices"
	"testing"
)

// The tests below check FromYCbCr and SnapshotYCbCr against
// fromYCbCrV203, the conversion of v2.0.0 to v2.0.3, which called COffset
// for each of the four pixels of every 2x2 block whose chroma it
// averaged. Any other byte would change the encoded output.

// fromYCbCrV203 is fromYCbCr as of v2.0.3, with unpooled storage.
func fromYCbCrV203(img *image.YCbCr) *Picture {
	b := img.Rect
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return &Picture{}
	}
	pic := unpooledPicture(w, h)
	var lumaLUT, chromaLUT [256]uint8
	for v := 0; v < 256; v++ {
		lumaLUT[v] = uint8((56318*v + (16 << 16) + (1 << 15)) >> 16)
		c := 128 + ((v-128)*57600+(1<<15))>>16
		chromaLUT[v] = uint8(clipInt(c, 0, 255))
	}
	for y := 0; y < h; y++ {
		src := img.Y[img.YOffset(b.Min.X, b.Min.Y+y):]
		src = src[:w]
		dst := pic.Y[y*pic.YStride : y*pic.YStride+w]
		for x, v := range src {
			dst[x] = lumaLUT[v]
		}
	}
	uvw, uvh := (w+1)>>1, (h+1)>>1
	if img.SubsampleRatio == image.YCbCrSubsampleRatio420 && b.Min.X&1 == 0 && b.Min.Y&1 == 0 {
		for y := 0; y < uvh; y++ {
			co := img.COffset(b.Min.X, b.Min.Y+2*y)
			cb := img.Cb[co : co+uvw]
			cr := img.Cr[co : co+uvw]
			du := pic.U[y*pic.UVStride : y*pic.UVStride+uvw]
			dv := pic.V[y*pic.UVStride : y*pic.UVStride+uvw]
			for x := range du {
				du[x] = chromaLUT[cb[x]]
				dv[x] = chromaLUT[cr[x]]
			}
		}
		return pic
	}
	for y := 0; y < uvh; y++ {
		y0 := b.Min.Y + 2*y
		y1 := min(y0+1, b.Max.Y-1)
		for x := 0; x < uvw; x++ {
			x0 := b.Min.X + 2*x
			x1 := min(x0+1, b.Max.X-1)
			o00, o01 := img.COffset(x0, y0), img.COffset(x1, y0)
			o10, o11 := img.COffset(x0, y1), img.COffset(x1, y1)
			sb := int(img.Cb[o00]) + int(img.Cb[o01]) + int(img.Cb[o10]) + int(img.Cb[o11])
			sr := int(img.Cr[o00]) + int(img.Cr[o01]) + int(img.Cr[o10]) + int(img.Cr[o11])
			pic.U[y*pic.UVStride+x] = chromaLUT[(sb+2)>>2]
			pic.V[y*pic.UVStride+x] = chromaLUT[(sr+2)>>2]
		}
	}
	return pic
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

// samePicture reports the first sample in which got differs from want.
func samePicture(got, want *Picture) error {
	if got.Width != want.Width || got.Height != want.Height {
		return fmt.Errorf("size %dx%d, want %dx%d", got.Width, got.Height, want.Width, want.Height)
	}
	plane := func(name string, g, w []byte, gs, ws, pw, ph int) error {
		for y := range ph {
			for x := range pw {
				if a, b := g[y*gs+x], w[y*ws+x]; a != b {
					return fmt.Errorf("%s(%d, %d) = %d, want %d", name, x, y, a, b)
				}
			}
		}
		return nil
	}
	uvw, uvh := (want.Width+1)>>1, (want.Height+1)>>1
	if err := plane("Y", got.Y, want.Y, got.YStride, want.YStride, want.Width, want.Height); err != nil {
		return err
	}
	if err := plane("U", got.U, want.U, got.UVStride, want.UVStride, uvw, uvh); err != nil {
		return err
	}
	return plane("V", got.V, want.V, got.UVStride, want.UVStride, uvw, uvh)
}

// TestFromYCbCrV203 checks every subsampling ratio with random samples,
// at origins that are odd or not multiples of the chroma sample's width or
// height, negative (where COffset's division rounds toward zero, not
// down), or both, with odd sizes, and as sub-images, whose strides are
// wider than the picture and whose first pixel may share its chroma
// sample with pixels outside of it.
func TestFromYCbCrV203(t *testing.T) {
	rects := []image.Rectangle{
		image.Rect(0, 0, 1, 1),
		image.Rect(0, 0, 2, 2),
		image.Rect(0, 0, 37, 23),
		image.Rect(0, 0, 64, 16),
		image.Rect(3, 5, 20, 17),
		image.Rect(1, 1, 2, 9),
		image.Rect(5, 2, 13, 3),
		image.Rect(2, 3, 41, 30),
		image.Rect(-7, -3, 12, 10),
		image.Rect(-9, -5, -1, -2),
		image.Rect(-4, 2, 4, 5),
		image.Rect(-1, -1, 0, 0),
		image.Rect(-2, -6, 31, 7),
	}
	rnd := rand.New(rand.NewSource(1))
	for range 60 {
		x, y := rnd.Intn(19)-9, rnd.Intn(19)-9
		rects = append(rects, image.Rect(x, y, x+1+rnd.Intn(70), y+1+rnd.Intn(14)))
	}
	for _, ratio := range ycbcrRatios {
		for _, r := range rects {
			checkFromYCbCr(t, ratio, r, rnd)
		}
	}
}

// FuzzFromYCbCr is TestFromYCbCrV203 for any geometry and samples.
func FuzzFromYCbCr(f *testing.F) {
	f.Add(uint8(0), int8(3), int8(-1), uint8(17), uint8(5), int64(1))
	f.Add(uint8(1), int8(-6), int8(7), uint8(9), uint8(4), int64(2))
	f.Add(uint8(4), int8(1), int8(1), uint8(40), uint8(3), int64(3))
	f.Fuzz(func(t *testing.T, ratio uint8, x, y int8, w, h uint8, seed int64) {
		r := image.Rect(int(x), int(y), int(x)+1+int(w%96), int(y)+1+int(h%24))
		checkFromYCbCr(t, ycbcrRatios[int(ratio)%len(ycbcrRatios)], r, rand.New(rand.NewSource(seed)))
	})
}

// checkFromYCbCr converts a random *image.YCbCr of bounds r, and random
// sub-images of it, with FromYCbCr and SnapshotYCbCr, and compares the
// pictures with fromYCbCrV203's.
func checkFromYCbCr(t *testing.T, ratio image.YCbCrSubsampleRatio, r image.Rectangle, rnd *rand.Rand) {
	t.Helper()
	ycc := image.NewYCbCr(r, ratio)
	for _, p := range [][]byte{ycc.Y, ycc.Cb, ycc.Cr} {
		rnd.Read(p)
		// extremes, where a sum or a table index could overflow
		for range len(p) / 4 {
			p[rnd.Intn(len(p))] = [2]byte{0, 0xff}[rnd.Intn(2)]
		}
	}
	srcs := []*image.YCbCr{ycc}
	// image.NewYCbCr rounds the chroma size toward zero, which leaves the
	// chroma planes one sample short when the bounds end at x or y in
	// (-4, 0]: YCbCrAt panics there, and so do the conversions and
	// SubImage.
	if ycc.COffset(r.Max.X-1, r.Max.Y-1) < len(ycc.Cb) {
		for range 4 {
			x0, y0 := r.Min.X+rnd.Intn(r.Dx()), r.Min.Y+rnd.Intn(r.Dy())
			s := image.Rect(x0, y0, x0+1+rnd.Intn(r.Max.X-x0), y0+1+rnd.Intn(r.Max.Y-y0))
			srcs = append(srcs, ycc.SubImage(s).(*image.YCbCr))
		}
	}
	for _, src := range srcs {
		want, wantPanic := tryConvert(fromYCbCrV203, src)
		for _, f := range []struct {
			name string
			conv func(*image.YCbCr) *Picture
		}{{"FromYCbCr", FromYCbCr}, {"SnapshotYCbCr", SnapshotYCbCr}} {
			got, gotPanic := tryConvert(f.conv, src)
			if gotPanic != wantPanic {
				t.Fatalf("%s of %v (in %v), ratio %v: panics %t, v2.0.3 %t", f.name, src.Rect, r, ratio, gotPanic, wantPanic)
			}
			if gotPanic {
				continue
			}
			if err := samePicture(got, want); err != nil {
				t.Fatalf("%s of %v (in %v), ratio %v: %v", f.name, src.Rect, r, ratio, err)
			}
			got.Release()
		}
	}
}

// tryConvert returns conv(src), or whether it panicked.
func tryConvert(conv func(*image.YCbCr) *Picture, src *image.YCbCr) (pic *Picture, panicked bool) {
	defer func() {
		if recover() != nil {
			pic, panicked = nil, true
		}
	}()
	return conv(src), false
}

// TestFromYCbCrMalformed checks that a picture with a chroma plane one
// sample short panics as it did in v2.0.3, which indexed the plane for
// every sample, even when the plane has spare capacity, and that one with
// every sample converts.
func TestFromYCbCrMalformed(t *testing.T) {
	for _, ratio := range ycbcrRatios {
		for _, r := range []image.Rectangle{image.Rect(1, 0, 9, 3), image.Rect(-3, 0, 5, 3),
			image.Rect(0, 1, 7, 4), image.Rect(2, 2, 40, 6)} {
			for _, plane := range []string{"", "Cb", "Cr"} {
				src := image.NewYCbCr(r, ratio)
				if plane == "Cb" {
					src.Cb = src.Cb[:len(src.Cb)-1] // the capacity still holds the sample
				} else if plane == "Cr" {
					src.Cr = src.Cr[:len(src.Cr)-1]
				}
				want, wantPanic := tryConvert(fromYCbCrV203, src)
				got, gotPanic := tryConvert(FromYCbCr, src)
				if gotPanic != wantPanic {
					t.Errorf("ratio %v, %v, %s one sample short: panics %t, v2.0.3 %t", ratio, r, plane, gotPanic, wantPanic)
				} else if !gotPanic {
					if err := samePicture(got, want); err != nil {
						t.Errorf("ratio %v, %v, %s one sample short: %v", ratio, r, plane, err)
					}
					got.Release()
				}
			}
		}
	}
}

// fromYCbCrAlphaRef is FromYCbCrAlpha written pixel by pixel: the luma
// of fromYCbCrV203, and for each 2x2 block the average of the chroma
// samples that COffset finds for its four pixels (a block in the last
// column or row of an odd width or height counting that column's or row's
// pixels twice), weighted by their alpha, rounded, or with equal weights
// if the alpha is all 0. That is the weighting of libwebp's
// AccumulateRGBA, which keeps the plain average for blocks that are all
// opaque too: equal weights give it. Where the four pixels take one
// sample, as in a 4:2:0 picture at an even origin that is not negative,
// the block takes that sample.
func fromYCbCrAlphaRef(img *image.YCbCr, a []byte, aStride int) *Picture {
	pic := fromYCbCrV203(img)
	b := img.Rect
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return pic
	}
	alpha := func(x, y int) int { return int(a[(y-b.Min.Y)*aStride+x-b.Min.X]) }
	var lut [256]uint8
	for v := range lut {
		lut[v] = uint8(clipInt(128+((v-128)*57600+(1<<15))>>16, 0, 255))
	}
	for y := 0; y < (b.Dy()+1)/2; y++ {
		y0 := b.Min.Y + 2*y
		y1 := min(y0+1, b.Max.Y-1)
		for x := 0; x < (b.Dx()+1)/2; x++ {
			x0 := b.Min.X + 2*x
			x1 := min(x0+1, b.Max.X-1)
			var t, sb, sr int
			for _, p := range [4]image.Point{{x0, y0}, {x1, y0}, {x0, y1}, {x1, y1}} {
				w, o := alpha(p.X, p.Y), img.COffset(p.X, p.Y)
				t += w
				sb += w * int(img.Cb[o])
				sr += w * int(img.Cr[o])
			}
			if t == 0 {
				for _, p := range [4]image.Point{{x0, y0}, {x1, y0}, {x0, y1}, {x1, y1}} {
					o := img.COffset(p.X, p.Y)
					t++
					sb += int(img.Cb[o])
					sr += int(img.Cr[o])
				}
			}
			pic.U[y*pic.UVStride+x] = lut[(sb+t/2)/t]
			pic.V[y*pic.UVStride+x] = lut[(sr+t/2)/t]
		}
	}
	return pic
}

// checkFromYCbCrAlpha converts a random *image.YCbCr of bounds r under a
// random alpha plane of the given pattern (see randomAlpha), and random
// sub-images of it under the same plane, with FromYCbCrAlpha, and
// compares the pictures with fromYCbCrAlphaRef's. The alpha plane must
// not be written.
func checkFromYCbCrAlpha(t *testing.T, ratio image.YCbCrSubsampleRatio, r image.Rectangle, pattern string, rnd *rand.Rand) {
	t.Helper()
	ycc := image.NewYCbCr(r, ratio)
	for _, p := range [][]byte{ycc.Y, ycc.Cb, ycc.Cr} {
		rnd.Read(p)
		for range len(p) / 4 {
			p[rnd.Intn(len(p))] = [2]byte{0, 0xff}[rnd.Intn(2)]
		}
	}
	aStride := r.Dx() + rnd.Intn(3)*3
	plane := make([]byte, r.Dy()*aStride)
	rnd.Read(plane) // the padding holds anything
	randomAlpha(plane, r.Dx(), r.Dy(), aStride, pattern, rnd)
	planeCopy := slices.Clone(plane)
	srcs := []*image.YCbCr{ycc}
	if ycc.COffset(r.Max.X-1, r.Max.Y-1) < len(ycc.Cb) { // see checkFromYCbCr
		for range 4 {
			x0, y0 := r.Min.X+rnd.Intn(r.Dx()), r.Min.Y+rnd.Intn(r.Dy())
			s := image.Rect(x0, y0, x0+1+rnd.Intn(r.Max.X-x0), y0+1+rnd.Intn(r.Max.Y-y0))
			srcs = append(srcs, ycc.SubImage(s).(*image.YCbCr))
		}
	}
	for _, src := range srcs {
		a := plane[(src.Rect.Min.Y-r.Min.Y)*aStride+src.Rect.Min.X-r.Min.X:]
		want, wantPanic := tryConvert(func(img *image.YCbCr) *Picture { return fromYCbCrAlphaRef(img, a, aStride) }, src)
		got, gotPanic := tryConvert(func(img *image.YCbCr) *Picture { return FromYCbCrAlpha(img, a, aStride) }, src)
		name := fmt.Sprintf("%v (in %v), ratio %v, alpha %s", src.Rect, r, ratio, pattern)
		if gotPanic != wantPanic {
			t.Fatalf("%s: panics %t, the reference %t", name, gotPanic, wantPanic)
		}
		if gotPanic {
			continue
		}
		if err := samePicture(got, want); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got.Release()
		if !slices.Equal(plane, planeCopy) {
			t.Fatalf("%s: FromYCbCrAlpha wrote to the alpha plane", name)
		}
	}
}

// TestFromYCbCrAlpha checks FromYCbCrAlpha against fromYCbCrAlphaRef for
// every subsampling ratio and alpha pattern, at the origins and sizes of
// TestFromYCbCrV203 (odd, negative, sub-images) and at sizes of a few
// 8-pixel words, which the word test of weightChroma reads, with their
// tails.
func TestFromYCbCrAlpha(t *testing.T) {
	rects := []image.Rectangle{
		image.Rect(0, 0, 1, 1),
		image.Rect(0, 0, 2, 2),
		image.Rect(0, 0, 37, 23),
		image.Rect(0, 0, 64, 16),
		image.Rect(0, 0, 47, 9),
		image.Rect(3, 5, 20, 17),
		image.Rect(1, 1, 2, 9),
		image.Rect(5, 2, 13, 3),
		image.Rect(2, 3, 41, 30),
		image.Rect(-7, -3, 12, 10),
		image.Rect(-9, -5, -1, -2),
		image.Rect(-4, 2, 4, 5),
		image.Rect(-2, -6, 31, 7),
		image.Rect(-17, 1, 30, 6),
	}
	rnd := rand.New(rand.NewSource(1))
	n := 30
	if testing.Short() {
		n = 6
	}
	for range n {
		x, y := rnd.Intn(19)-9, rnd.Intn(19)-9
		rects = append(rects, image.Rect(x, y, x+1+rnd.Intn(70), y+1+rnd.Intn(14)))
	}
	for _, ratio := range ycbcrRatios {
		for _, r := range rects {
			for _, p := range alphaPatterns {
				checkFromYCbCrAlpha(t, ratio, r, p, rnd)
			}
		}
	}
}

// FuzzFromYCbCrAlpha is TestFromYCbCrAlpha for any geometry, samples and
// alpha pattern.
func FuzzFromYCbCrAlpha(f *testing.F) {
	f.Add(uint8(0), int8(3), int8(-1), uint8(17), uint8(5), uint8(0), int64(1))
	f.Add(uint8(1), int8(-6), int8(7), uint8(33), uint8(4), uint8(2), int64(2))
	f.Add(uint8(2), int8(1), int8(1), uint8(40), uint8(3), uint8(3), int64(3))
	f.Add(uint8(4), int8(-9), int8(2), uint8(70), uint8(9), uint8(1), int64(4))
	f.Fuzz(func(t *testing.T, ratio uint8, x, y int8, w, h, pattern uint8, seed int64) {
		r := image.Rect(int(x), int(y), int(x)+1+int(w%96), int(y)+1+int(h%24))
		checkFromYCbCrAlpha(t, ycbcrRatios[int(ratio)%len(ycbcrRatios)], r, alphaPatterns[int(pattern)%len(alphaPatterns)], rand.New(rand.NewSource(seed)))
	})
}

// TestAverageKernels compares the functions that average a row of blocks,
// on 64-bit targets both their word loops and the loops that 32-bit
// targets run alone, with the average of each block's samples, through an
// identity table: for rows of 0 to 40 blocks (up to five words and every
// tail), with samples 0, 0xff or random, and for every sum of a block's
// samples in all blocks of a row at once. The bytes past d must stay
// unwritten.
func TestAverageKernels(t *testing.T) {
	var lut [256]uint8
	for i := range lut {
		lut[i] = uint8(i)
	}
	kernels := []struct {
		name string
		f    func(d, s0, s1 []byte, lut *[256]uint8)
		ns   func(n int) int // samples per row for n blocks
		ix   func(x int) (int, int)
	}{
		{"average2x2", average2x2, func(n int) int { return 2 * n }, func(x int) (int, int) { return 2 * x, 2*x + 1 }},
		{"average2x2Bytes", average2x2Bytes, func(n int) int { return 2 * n }, func(x int) (int, int) { return 2 * x, 2*x + 1 }},
		{"average1x2", average1x2, func(n int) int { return n }, func(x int) (int, int) { return x, x }},
		{"average1x2Bytes", average1x2Bytes, func(n int) int { return n }, func(x int) (int, int) { return x, x }},
		{"averageNeighbors", averageNeighbors, func(n int) int { return n + 1 }, func(x int) (int, int) { return x, x + 1 }},
		{"averageNeighborsBytes", averageNeighborsBytes, func(n int) int { return n + 1 }, func(x int) (int, int) { return x, x + 1 }},
	}
	rnd := rand.New(rand.NewSource(1))
	for _, k := range kernels {
		check := func(n int, s0, s1 []byte) {
			t.Helper()
			buf := make([]byte, n+9)
			for i := range buf {
				buf[i] = 0x5a
			}
			k.f(buf[:n], s0, s1, &lut)
			for x := range n {
				i, j := k.ix(x)
				want := (int(s0[i]) + int(s0[j]) + int(s1[i]) + int(s1[j]) + 2) >> 2
				if int(buf[x]) != want {
					t.Fatalf("%s, %d blocks, rows %v and %v: block %d = %d, want %d", k.name, n, s0, s1, x, buf[x], want)
				}
			}
			for i, v := range buf[n:] {
				if v != 0x5a {
					t.Fatalf("%s, %d blocks: byte %d past d written", k.name, n, i)
				}
			}
		}
		for n := range 41 {
			for range 200 {
				s0, s1 := make([]byte, k.ns(n)), make([]byte, k.ns(n))
				for _, p := range [][]byte{s0, s1} {
					for i := range p {
						p[i] = [3]byte{0, 0xff, byte(rnd.Intn(256))}[rnd.Intn(3)]
					}
				}
				check(n, s0, s1)
			}
		}
		// Every sum from 0 to 4*0xff, in all 24 blocks of a row: the samples
		// are the sum's quarters, the first ones rounded up, in turn, so
		// that the two samples of each row in a block are one of each
		// (average1x2, whose block counts one sample of each row twice,
		// takes the even sums).
		for sum := range 4*0xff + 1 {
			const n = 24
			q := [4]byte{byte((sum + 3) / 4), byte((sum + 2) / 4), byte((sum + 1) / 4), byte(sum / 4)}
			if i, j := k.ix(1); i == j {
				q = [4]byte{byte((sum/2 + 1) / 2), byte((sum/2 + 1) / 2), byte(sum / 4), byte(sum / 4)}
			}
			s0, s1 := make([]byte, k.ns(n)), make([]byte, k.ns(n))
			for i := range s0 {
				s0[i], s1[i] = q[i&1], q[2+i&1]
			}
			check(n, s0, s1)
		}
	}
}

// BenchmarkFromYCbCrAlpha times FromYCbCrAlpha and FromYCbCr on a
// 1920x1080 *image.YCbCr whose chroma is averaged (4:4:4 at the origin,
// 4:2:0 at an odd one), under alpha that is opaque, a cutout (an ellipse
// with a soft edge, transparent around it) or in runs of 8x8 blocks of
// every kind, a quarter of them with alpha in no order.
func BenchmarkFromYCbCrAlpha(b *testing.B) {
	const w, h = 1920, 1080
	rnd := rand.New(rand.NewSource(1))
	for _, c := range []struct {
		ratio  image.YCbCrSubsampleRatio
		origin image.Point
	}{{image.YCbCrSubsampleRatio444, image.Point{}}, {image.YCbCrSubsampleRatio420, image.Point{3, 1}}} {
		r := image.Rect(0, 0, w, h).Add(c.origin)
		ycc := image.NewYCbCr(r, c.ratio)
		for _, p := range [][]byte{ycc.Y, ycc.Cb, ycc.Cr} {
			rnd.Read(p)
		}
		name := fmt.Sprintf("%v/%d,%d", c.ratio, c.origin.X, c.origin.Y)
		b.Run(name+"/FromYCbCr", func(b *testing.B) {
			for b.Loop() {
				FromYCbCr(ycc).Release()
			}
		})
		for _, pattern := range []string{"opaque", "cutout", "runs"} {
			plane := make([]byte, w*h)
			if pattern == "cutout" {
				for y := range h {
					for x := range w {
						dx, dy := float64(x-w/2)/(w*0.4), float64(y-h/2)/(h*0.4)
						plane[y*w+x] = uint8(min(max((1-math.Sqrt(dx*dx+dy*dy))*255*16, 0), 255))
					}
				}
			} else {
				randomAlpha(plane, w, h, w, pattern, rnd)
			}
			b.Run(name+"/"+pattern, func(b *testing.B) {
				for b.Loop() {
					FromYCbCrAlpha(ycc, plane, w).Release()
				}
			})
		}
	}
}

// BenchmarkFromYCbCr times the conversion of a 1920x1080 *image.YCbCr for
// each subsampling ratio, at the origin (as decoders return pictures) and
// at an odd one, of noise (the conversion does not depend on the samples'
// values).
func BenchmarkFromYCbCr(b *testing.B) {
	rnd := rand.New(rand.NewSource(1))
	for _, ratio := range ycbcrRatios[:6] {
		for _, origin := range []image.Point{{}, {3, 1}} {
			r := image.Rect(0, 0, 1920, 1080).Add(origin)
			ycc := image.NewYCbCr(r, ratio)
			for _, p := range [][]byte{ycc.Y, ycc.Cb, ycc.Cr} {
				rnd.Read(p)
			}
			b.Run(fmt.Sprintf("%v/%d,%d", ratio, origin.X, origin.Y), func(b *testing.B) {
				b.SetBytes(int64(r.Dx() * r.Dy()))
				for b.Loop() {
					FromYCbCr(ycc).Release()
				}
			})
		}
	}
}
