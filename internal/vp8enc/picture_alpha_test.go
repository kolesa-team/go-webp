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
	"bytes"
	"fmt"
	"math"
	"math/rand"
	"testing"
)

// The tests below check cleanupTransparentArea, which FromNRGBA runs on the
// A bytes of RGBA pixels and Picture.CleanupTransparentArea on an alpha
// plane, against cleanupV203, the function of v2.0.0 to v2.0.3 (which read
// the A bytes of RGBA pixels only), and against cleanupLibwebp, a port of
// the YUV branch of libwebp's WebPCleanupTransparentArea written pixel by
// pixel.

// cleanupV203 is cleanupTransparentArea as of v2.0.3: 'a' points to the
// first alpha sample, 4 bytes per pixel, aStride bytes per row.
func cleanupV203(pic *Picture, a []byte, aStride int) {
	smoothen := func(a []byte, aStride int, yp []byte, yStride, w, h int) bool {
		sum, count := 0, 0
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if a[y*aStride+4*x] != 0 {
					count++
					sum += int(yp[y*yStride+x])
				}
			}
		}
		if count > 0 && count < w*h {
			avg := byte(sum / count)
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					if a[y*aStride+4*x] == 0 {
						yp[y*yStride+x] = avg
					}
				}
			}
		}
		return count == 0
	}
	const size, size2 = 8, 4
	width, height := pic.Width, pic.Height
	var values [3]byte
	y := 0
	for ; y+size <= height; y += size {
		needReset := true
		ap := a[y*aStride:]
		yp := pic.Y[y*pic.YStride:]
		up := pic.U[(y>>1)*pic.UVStride:]
		vp := pic.V[(y>>1)*pic.UVStride:]
		x := 0
		for ; x+size <= width; x += size {
			if smoothen(ap[4*x:], aStride, yp[x:], pic.YStride, size, size) {
				if needReset {
					values[0] = yp[x]
					values[1] = up[x>>1]
					values[2] = vp[x>>1]
					needReset = false
				}
				flatten(yp[x:], values[0], pic.YStride, size)
				flatten(up[x>>1:], values[1], pic.UVStride, size2)
				flatten(vp[x>>1:], values[2], pic.UVStride, size2)
			} else {
				needReset = true
			}
		}
		if x < width {
			smoothen(ap[4*x:], aStride, yp[x:], pic.YStride, width-x, size)
		}
	}
	if y < height {
		sub := height - y
		ap := a[y*aStride:]
		yp := pic.Y[y*pic.YStride:]
		x := 0
		for ; x+size <= width; x += size {
			smoothen(ap[4*x:], aStride, yp[x:], pic.YStride, size, sub)
		}
		if x < width {
			smoothen(ap[4*x:], aStride, yp[x:], pic.YStride, width-x, sub)
		}
	}
}

// cleanupLibwebp is the YUV branch of libwebp's WebPCleanupTransparentArea
// (src/enc/picture_tools_enc.c), with alpha(x, y) for the alpha plane and
// the picture's samples indexed per pixel.
func cleanupLibwebp(pic *Picture, alpha func(x, y int) byte) {
	const size, size2 = 8, 4
	// SmoothenBlock on the block of w x h pixels at (x0, y0).
	smoothen := func(x0, y0, w, h int) bool {
		sum, count := 0, 0
		for y := y0; y < y0+h; y++ {
			for x := x0; x < x0+w; x++ {
				if alpha(x, y) != 0 {
					count++
					sum += int(pic.Y[y*pic.YStride+x])
				}
			}
		}
		if count > 0 && count < w*h {
			avg := uint8(sum / count)
			for y := y0; y < y0+h; y++ {
				for x := x0; x < x0+w; x++ {
					if alpha(x, y) == 0 {
						pic.Y[y*pic.YStride+x] = avg
					}
				}
			}
		}
		return count == 0
	}
	fill := func(p []byte, stride, x0, y0, n int, v byte) {
		for y := y0; y < y0+n; y++ {
			for x := x0; x < x0+n; x++ {
				p[y*stride+x] = v
			}
		}
	}
	width, height := pic.Width, pic.Height
	var values [3]byte
	y := 0
	for ; y+size <= height; y += size {
		needReset := true
		x := 0
		for ; x+size <= width; x += size {
			if smoothen(x, y, size, size) {
				if needReset {
					values[0] = pic.Y[y*pic.YStride+x]
					values[1] = pic.U[y/2*pic.UVStride+x/2]
					values[2] = pic.V[y/2*pic.UVStride+x/2]
					needReset = false
				}
				fill(pic.Y, pic.YStride, x, y, size, values[0])
				fill(pic.U, pic.UVStride, x/2, y/2, size2, values[1])
				fill(pic.V, pic.UVStride, x/2, y/2, size2, values[2])
			} else {
				needReset = true
			}
		}
		if x < width {
			smoothen(x, y, width-x, size)
		}
	}
	if y < height {
		x := 0
		for ; x+size <= width; x += size {
			smoothen(x, y, size, height-y)
		}
		if x < width {
			smoothen(x, y, width-x, height-y)
		}
	}
}

// alphaPatterns are the ways checkCleanup fills an alpha plane: per 8x8
// block (aligned with the cleanup's blocks), fully transparent (in runs,
// so that flattened blocks take the samples of the first of their run),
// opaque, or a mix; and per pixel.
var alphaPatterns = []string{"blocks", "runs", "random", "binary", "transparent", "opaque", "one"}

// randomAlpha fills a w x h alpha plane (stride bytes per row) following
// pattern.
func randomAlpha(a []byte, w, h, stride int, pattern string, rnd *rand.Rand) {
	at := func(x, y int) *byte { return &a[y*stride+x] }
	switch pattern {
	case "blocks", "runs":
		bw, bh := (w+7)/8, (h+7)/8
		kind := make([]int, bw*bh) // 0 transparent, 1 opaque, 2 mixed, 3 translucent
		for i := range kind {
			kind[i] = rnd.Intn(4)
			if pattern == "runs" && i > 0 && rnd.Intn(3) > 0 {
				kind[i] = kind[i-1]
			}
		}
		for y := range h {
			for x := range w {
				p := at(x, y)
				switch kind[y/8*bw+x/8] {
				case 0:
					*p = 0
				case 1:
					*p = 0xff
				case 2:
					*p = [3]byte{0, 0xff, byte(rnd.Intn(256))}[rnd.Intn(3)]
				default:
					*p = byte(1 + rnd.Intn(254))
				}
			}
		}
	case "random":
		for y := range h {
			for x := range w {
				*at(x, y) = byte(rnd.Intn(256))
			}
		}
	case "binary":
		for y := range h {
			for x := range w {
				*at(x, y) = [2]byte{0, 0xff}[rnd.Intn(2)]
			}
		}
	case "transparent":
		for y := range h {
			for x := range w {
				*at(x, y) = 0
			}
		}
	case "opaque":
		for y := range h {
			for x := range w {
				*at(x, y) = 0xff
			}
		}
	default: // one transparent pixel, the rest opaque
		for y := range h {
			for x := range w {
				*at(x, y) = 0xff
			}
		}
		*at(rnd.Intn(w), rnd.Intn(h)) = 0
	}
}

// randomPicture returns a w x h picture of random samples whose rows are
// pad samples wider than the picture.
func randomPicture(w, h, pad int, rnd *rand.Rand) *Picture {
	uvw, uvh := (w+1)/2, (h+1)/2
	p := &Picture{Width: w, Height: h, YStride: w + pad, UVStride: uvw + pad}
	p.Y = make([]byte, h*p.YStride)
	p.U = make([]byte, uvh*p.UVStride)
	p.V = make([]byte, uvh*p.UVStride)
	rnd.Read(p.Y)
	rnd.Read(p.U)
	rnd.Read(p.V)
	return p
}

func clonePicture(p *Picture) *Picture {
	c := *p
	c.Y, c.U, c.V = bytes.Clone(p.Y), bytes.Clone(p.U), bytes.Clone(p.V)
	return &c
}

// checkCleanup cleans up a random w x h picture under an alpha plane of
// the given pattern with Picture.CleanupTransparentArea, and under the same
// alpha in RGBA pixels with cleanupTransparentArea (what FromNRGBA runs),
// and compares both with cleanupV203 and cleanupLibwebp, padding included.
func checkCleanup(t *testing.T, w, h int, pattern string, rnd *rand.Rand) {
	t.Helper()
	pad := rnd.Intn(3) * 5
	aStride := w + rnd.Intn(3)*3
	plane := make([]byte, h*aStride)
	rnd.Read(plane) // the padding holds anything
	randomAlpha(plane, w, h, aStride, pattern, rnd)
	planeCopy := bytes.Clone(plane)
	// The same alpha in RGBA pixels, whose colors (ignored) are random.
	rgbaStride := 4*w + rnd.Intn(3)*4
	rgba := make([]byte, h*rgbaStride)
	rnd.Read(rgba)
	for y := range h {
		for x := range w {
			rgba[y*rgbaStride+4*x+3] = plane[y*aStride+x]
		}
	}

	src := randomPicture(w, h, pad, rnd)
	want := clonePicture(src)
	cleanupV203(want, rgba[3:], rgbaStride)
	lib := clonePicture(src)
	cleanupLibwebp(lib, func(x, y int) byte { return plane[y*aStride+x] })
	if err := samePictureAll(lib, want); err != nil {
		t.Fatalf("%dx%d %s: cleanupLibwebp differs from cleanupV203: %v", w, h, pattern, err)
	}

	got := clonePicture(src)
	got.CleanupTransparentArea(plane, aStride)
	if err := samePictureAll(got, want); err != nil {
		t.Fatalf("%dx%d %s: CleanupTransparentArea: %v", w, h, pattern, err)
	}
	if !bytes.Equal(plane, planeCopy) {
		t.Fatalf("%dx%d %s: CleanupTransparentArea wrote to the alpha plane", w, h, pattern)
	}
	got = clonePicture(src)
	cleanupTransparentArea(got, rgba[3:], rgbaStride, 4)
	if err := samePictureAll(got, want); err != nil {
		t.Fatalf("%dx%d %s: cleanupTransparentArea of RGBA pixels: %v", w, h, pattern, err)
	}
}

// samePictureAll is samePicture for whole planes, padding included.
func samePictureAll(got, want *Picture) error {
	if err := samePicture(got, want); err != nil {
		return err
	}
	if !bytes.Equal(got.Y, want.Y) || !bytes.Equal(got.U, want.U) || !bytes.Equal(got.V, want.V) {
		return fmt.Errorf("padding differs")
	}
	return nil
}

// TestCleanupTransparentArea checks sizes below, at and around multiples
// of the 8x8 blocks, with every alpha pattern.
func TestCleanupTransparentArea(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	sizes := [][2]int{{1, 1}, {7, 7}, {8, 8}, {9, 8}, {8, 9}, {16, 16}, {17, 15}, {33, 24}, {64, 40}, {5, 70}, {70, 5}}
	for range 40 {
		sizes = append(sizes, [2]int{1 + rnd.Intn(80), 1 + rnd.Intn(40)})
	}
	for _, s := range sizes {
		for _, p := range alphaPatterns {
			for range 3 {
				checkCleanup(t, s[0], s[1], p, rnd)
			}
		}
	}
}

// FuzzCleanupTransparentArea is TestCleanupTransparentArea for any size,
// pattern and samples.
func FuzzCleanupTransparentArea(f *testing.F) {
	f.Add(uint8(17), uint8(9), uint8(0), int64(1))
	f.Add(uint8(64), uint8(16), uint8(1), int64(2))
	f.Add(uint8(3), uint8(30), uint8(2), int64(3))
	f.Fuzz(func(t *testing.T, w, h, pattern uint8, seed int64) {
		checkCleanup(t, 1+int(w%128), 1+int(h%48), alphaPatterns[int(pattern)%len(alphaPatterns)], rand.New(rand.NewSource(seed)))
	})
}

// BenchmarkCleanupTransparentArea times the cleanup of a 1920x1080 picture
// under the alpha of RGBA pixels (FromNRGBA) and under an alpha plane:
// alpha in runs of 8x8 blocks of every kind (a quarter of them mixed, with
// zeros in no order), and a cutout (an ellipse with a soft edge, mixed
// blocks only along it).
func BenchmarkCleanupTransparentArea(b *testing.B) {
	const w, h = 1920, 1080
	rnd := rand.New(rand.NewSource(1))
	src := randomPicture(w, h, 0, rnd)
	pic := clonePicture(src)
	for _, pattern := range []string{"runs", "cutout"} {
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
		rgba := make([]byte, 4*w*h)
		for i, a := range plane {
			rgba[4*i+3] = a
		}
		b.Run(pattern+"/rgba", func(b *testing.B) {
			for b.Loop() {
				copy(pic.Y, src.Y)
				cleanupTransparentArea(pic, rgba[3:], 4*w, 4)
			}
		})
		b.Run(pattern+"/plane", func(b *testing.B) {
			for b.Loop() {
				copy(pic.Y, src.Y)
				pic.CleanupTransparentArea(plane, w)
			}
		})
	}
}
