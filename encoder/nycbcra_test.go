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
	"math"
	"math/rand"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
)

// The tests below check the lossy encoding of *image.NYCbCrA sources, which
// NewEncoder converts to YUV 4:2:0 directly since v2.1.0 (importNYCbCrA),
// where v2.0.3 took an NRGBA snapshot (convertNRGBA) and converted it to
// YUV at every Encode. The VP8 frame differs from v2.0.3's; everything else
// must stay as it was: the alpha plane and its ALPH chunk, the file's
// layout (an extended file with alpha, a simple one for opaque pictures),
// and lossless output. Encoding the NRGBA snapshot, which takes the same
// path as in v2.0.3, gives what v2.0.3 wrote.

// nyccaAlphaPatterns are the ways randomNYCbCrA fills the alpha plane:
// fully transparent, opaque and mixed 8x8 blocks (aligned on the picture's
// origin, as the cleanup's blocks), random samples, translucent samples
// that are never 0, opaque samples but for the last pixel (the scan for
// transparency must reach it), all 0 or all 0xff.
var nyccaAlphaPatterns = []string{"blocks", "random", "translucent", "last", "transparent", "opaque"}

// randomNYCbCrA returns an *image.NYCbCrA of bounds r with random Y'CbCr
// samples (including extremes) and alpha samples of the given pattern.
func randomNYCbCrA(r image.Rectangle, ratio image.YCbCrSubsampleRatio, pattern string, rnd *rand.Rand) *image.NYCbCrA {
	src := image.NewNYCbCrA(r, ratio)
	for _, p := range [][]byte{src.Y, src.Cb, src.Cr} {
		rnd.Read(p)
		for range len(p) / 4 {
			p[rnd.Intn(len(p))] = [2]byte{0, 0xff}[rnd.Intn(2)]
		}
	}
	bw := (r.Dx() + 7) / 8
	kind := make([]int, bw*((r.Dy()+7)/8))
	for i := range kind {
		kind[i] = rnd.Intn(3)
		if i > 0 && rnd.Intn(2) == 0 {
			kind[i] = kind[i-1] // runs of fully transparent blocks
		}
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			var a byte
			switch pattern {
			case "blocks":
				switch kind[(y-r.Min.Y)/8*bw+(x-r.Min.X)/8] {
				case 0:
					a = 0
				case 1:
					a = 0xff
				default:
					a = [3]byte{0, 0xff, byte(rnd.Intn(256))}[rnd.Intn(3)]
				}
			case "random":
				a = byte(rnd.Intn(256))
			case "translucent":
				a = byte(1 + rnd.Intn(255))
			case "last":
				a = 0xff
				if x == r.Max.X-1 && y == r.Max.Y-1 {
					a = 0xfe
				}
			case "transparent":
				a = 0
			default:
				a = 0xff
			}
			src.A[src.AOffset(x, y)] = a
		}
	}
	return src
}

// wantImport returns what importNYCbCrA must return for src: if its alpha
// samples, read pixel by pixel, are all 0xff, the picture of FromYCbCr and
// nil for them; else the picture of FromYCbCrAlpha under them, cleaned up
// under them unless exact, and the samples. The tests of vp8enc check
// FromYCbCr against v2.0.3's conversion of *image.YCbCr and FromYCbCrAlpha
// against a conversion written pixel by pixel.
func wantImport(src *image.NYCbCrA, exact bool) (*vp8enc.Picture, []byte) {
	b := src.Rect
	w := b.Dx()
	plane := make([]byte, w*b.Dy())
	opaque := true
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			a := src.A[src.AOffset(x, y)]
			plane[(y-b.Min.Y)*w+x-b.Min.X] = a
			opaque = opaque && a == 0xff
		}
	}
	if opaque {
		return vp8enc.SnapshotYCbCr(&src.YCbCr), nil
	}
	pic := vp8enc.FromYCbCrAlpha(&src.YCbCr, plane, w)
	if !exact {
		pic.CleanupTransparentArea(plane, w)
	}
	return pic, plane
}

// samePic reports the first sample in which got differs from want.
func samePic(got, want *vp8enc.Picture) error {
	if got.Width != want.Width || got.Height != want.Height {
		return fmt.Errorf("size %dx%d, want %dx%d", got.Width, got.Height, want.Width, want.Height)
	}
	uvw, uvh := (want.Width+1)/2, (want.Height+1)/2
	for _, p := range []struct {
		name         string
		g, w         []byte
		gs, ws, n, h int
	}{
		{"Y", got.Y, want.Y, got.YStride, want.YStride, want.Width, want.Height},
		{"U", got.U, want.U, got.UVStride, want.UVStride, uvw, uvh},
		{"V", got.V, want.V, got.UVStride, want.UVStride, uvw, uvh},
	} {
		for y := range p.h {
			for x := range p.n {
				if a, b := p.g[y*p.gs+x], p.w[y*p.ws+x]; a != b {
					return fmt.Errorf("%s(%d, %d) = %d, want %d", p.name, x, y, a, b)
				}
			}
		}
	}
	return nil
}

// panicked returns whether f panics.
func panicked(f func()) (p bool) {
	defer func() { p = recover() != nil }()
	f()
	return false
}

// checkImportNYCbCrA converts a random *image.NYCbCrA of bounds r, and
// random sub-images of it, with importNYCbCrA, with and without exact,
// and compares the results with wantImport's.
func checkImportNYCbCrA(t *testing.T, ratio image.YCbCrSubsampleRatio, r image.Rectangle, pattern string, rnd *rand.Rand) {
	t.Helper()
	nycca := randomNYCbCrA(r, ratio, pattern, rnd)
	srcs := []*image.NYCbCrA{nycca}
	// image.NewNYCbCrA rounds the chroma size toward zero, which leaves the
	// chroma planes one sample short when the bounds end at x or y in
	// (-4, 0]: NYCbCrAAt and SubImage panic there, and so did the NRGBA
	// snapshot of v2.0.3, which converted every pixel. importNYCbCrA reads
	// the chroma of an opaque picture as FromYCbCr reads that of an
	// *image.YCbCr since v2.0.0, which may not need the missing sample (it
	// takes the samples of a 2x2 block of a 4:2:0 picture at an even origin
	// from the block's first row): it must then give wantImport's result,
	// and panic where wantImport does.
	if nycca.COffset(r.Max.X-1, r.Max.Y-1) < len(nycca.Cb) {
		for range 3 {
			x0, y0 := r.Min.X+rnd.Intn(r.Dx()), r.Min.Y+rnd.Intn(r.Dy())
			s := image.Rect(x0, y0, x0+1+rnd.Intn(r.Max.X-x0), y0+1+rnd.Intn(r.Max.Y-y0))
			srcs = append(srcs, nycca.SubImage(s).(*image.NYCbCrA))
		}
	}
	for _, src := range srcs {
		for _, exact := range []bool{false, true} {
			name := fmt.Sprintf("%v of %v, ratio %v, alpha %s, exact %v", src.Rect, r, ratio, pattern, exact)
			var (
				want, got           *vp8enc.Picture
				wantAlpha, gotAlpha []byte
			)
			wantPanic := panicked(func() { want, wantAlpha = wantImport(src, exact) })
			gotPanic := panicked(func() { got, gotAlpha = importNYCbCrA(src, exact) })
			if gotPanic != wantPanic {
				t.Fatalf("%s: panics %v, want %v", name, gotPanic, wantPanic)
			}
			if gotPanic {
				continue
			}
			if err := samePic(got, want); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if (gotAlpha == nil) != (wantAlpha == nil) || !bytes.Equal(gotAlpha, wantAlpha) {
				t.Fatalf("%s: alpha snapshot %v, want %v", name, gotAlpha, wantAlpha)
			}
			got.Release()
			planePool.Put(gotAlpha)
		}
	}
}

// checkImportPanics checks that importNYCbCrA panics on src exactly when
// the NRGBA snapshot of v2.0.3 does.
func checkImportPanics(t *testing.T, src *image.NYCbCrA) {
	t.Helper()
	b := src.Rect
	want := panicked(func() { convertNRGBA(image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy())), src) })
	for _, exact := range []bool{false, true} {
		if got := panicked(func() { importNYCbCrA(src, exact) }); got != want {
			t.Fatalf("%v, ratio %v, exact %v: importNYCbCrA panics %v, the NRGBA snapshot %v", b, src.SubsampleRatio, exact, got, want)
		}
	}
}

// TestImportNYCbCrA checks every subsampling ratio and alpha pattern at
// origins that are odd, negative or both, with odd sizes, and as
// sub-images, whose strides are wider than the picture.
func TestImportNYCbCrA(t *testing.T) {
	rects := []image.Rectangle{
		image.Rect(0, 0, 1, 1),
		image.Rect(0, 0, 8, 8),
		image.Rect(0, 0, 37, 23),
		image.Rect(0, 0, 64, 16),
		image.Rect(3, 5, 20, 17),
		image.Rect(1, 1, 2, 9),
		image.Rect(5, 2, 13, 3),
		image.Rect(-7, -3, 12, 10),
		image.Rect(-9, -5, -1, -2),
		image.Rect(-2, -6, 31, 7),
		image.Rect(84, -10, 130, 0), // a chroma row short, but not for FromYCbCr
	}
	rnd := rand.New(rand.NewSource(1))
	n := 30
	if testing.Short() {
		n = 5
	}
	for range n {
		x, y := rnd.Intn(19)-9, rnd.Intn(19)-9
		rects = append(rects, image.Rect(x, y, x+1+rnd.Intn(70), y+1+rnd.Intn(30)))
	}
	for _, ratio := range ycbcrRatios {
		for _, r := range rects {
			for _, p := range nyccaAlphaPatterns {
				checkImportNYCbCrA(t, ratio, r, p, rnd)
			}
		}
	}
}

// TestImportNYCbCrAMalformed checks that a picture with a plane shorter
// than its bounds need panics in importNYCbCrA as it did in the NRGBA
// snapshot: no alpha samples, an alpha or chroma plane one sample short
// (with the sample still in its capacity), whether the alpha seen before
// the short row is opaque or not.
func TestImportNYCbCrAMalformed(t *testing.T) {
	for _, ratio := range ycbcrRatios {
		for _, r := range []image.Rectangle{image.Rect(1, 0, 9, 3), image.Rect(-3, 0, 5, 3), image.Rect(0, 1, 7, 4)} {
			for _, plane := range []string{"A nil", "A", "Cb", "Cr"} {
				for _, a := range []byte{0xff, 0x80} {
					src := image.NewNYCbCrA(r, ratio)
					for i := range src.A {
						src.A[i] = a
					}
					switch plane {
					case "A nil":
						src.A = nil
					case "A":
						src.A = src.A[:len(src.A)-1]
					case "Cb":
						src.Cb = src.Cb[:len(src.Cb)-1]
					case "Cr":
						src.Cr = src.Cr[:len(src.Cr)-1]
					}
					checkImportPanics(t, src)
				}
			}
		}
	}
}

// FuzzImportNYCbCrA is TestImportNYCbCrA for any geometry, samples and
// alpha pattern.
func FuzzImportNYCbCrA(f *testing.F) {
	f.Add(uint8(2), int8(3), int8(-1), uint8(17), uint8(9), uint8(0), int64(1))
	f.Add(uint8(0), int8(-6), int8(7), uint8(40), uint8(4), uint8(1), int64(2))
	f.Add(uint8(5), int8(1), int8(1), uint8(8), uint8(16), uint8(3), int64(3))
	f.Add(uint8(2), int8(84), int8(-10), uint8(45), uint8(9), uint8(0), int64(-21))
	f.Fuzz(func(t *testing.T, ratio uint8, x, y int8, w, h, pattern uint8, seed int64) {
		r := image.Rect(int(x), int(y), int(x)+1+int(w%96), int(y)+1+int(h%40))
		checkImportNYCbCrA(t, ycbcrRatios[int(ratio)%len(ycbcrRatios)], r, nyccaAlphaPatterns[int(pattern)%len(nyccaAlphaPatterns)], rand.New(rand.NewSource(seed)))
	})
}

// hiddenColorNYCbCrA returns an *image.NYCbCrA of bounds r with a disc of
// colors at its center, whose edge fades from opaque to transparent over
// a few pixels, and around it, under alpha 0, a green screen if hidden is
// true (the disc's colors else). The disc's chroma is a function of the
// sample's place, which a sample keeps if any of its pixels is visible,
// so that the two pictures differ only in samples that no visible pixel
// takes.
func hiddenColorNYCbCrA(r image.Rectangle, ratio image.YCbCrSubsampleRatio, hidden bool) *image.NYCbCrA {
	src := image.NewNYCbCrA(r, ratio)
	visible := make([]bool, len(src.Cb))
	cx, cy := float64(r.Min.X+r.Max.X)/2, float64(r.Min.Y+r.Max.Y)/2
	radius := 0.35 * float64(min(r.Dx(), r.Dy()))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy) - radius
			a := uint8(min(max(-d*64+128, 0), 255))
			src.A[src.AOffset(x, y)] = a
			src.Y[src.YOffset(x, y)] = uint8(120 + x%7*9 + y%5*5)
			if a == 0 && hidden {
				src.Y[src.YOffset(x, y)] = 144
			}
			visible[src.COffset(x, y)] = visible[src.COffset(x, y)] || a != 0
		}
	}
	for i := range src.Cb {
		src.Cb[i], src.Cr[i] = uint8(90+i%11*3), uint8(170+i%13*2)
		if hidden && !visible[i] {
			src.Cb[i], src.Cr[i] = 54, 34 // green
		}
	}
	return src
}

// TestNYCbCrAHiddenColor checks that the colors that transparent pixels
// hide (here a green screen around a disc) do not tint the visible pixels
// next to them where the chroma of a 2x2 block is averaged from more than
// one sample: for every ratio but 4:2:0, and for 4:2:0 at an odd or a
// negative origin (a sub-image). The RGB path of v2.0.3 weighted the
// colors of a block's pixels by their alpha, with or without exact, and
// so must importNYCbCrA weight the chroma samples: the chroma of every
// block with a visible pixel must be that of the same picture without the
// green screen.
func TestNYCbCrAHiddenColor(t *testing.T) {
	const w, h = 46, 38
	for _, c := range []struct {
		ratio  image.YCbCrSubsampleRatio
		origin image.Point
	}{
		{image.YCbCrSubsampleRatio444, image.Point{}},
		{image.YCbCrSubsampleRatio422, image.Point{}},
		{image.YCbCrSubsampleRatio440, image.Point{}},
		{image.YCbCrSubsampleRatio411, image.Point{}},
		{image.YCbCrSubsampleRatio410, image.Point{}},
		{image.YCbCrSubsampleRatio420, image.Point{}},
		{image.YCbCrSubsampleRatio420, image.Point{1, 1}},
		{image.YCbCrSubsampleRatio420, image.Point{1, 0}},
		{image.YCbCrSubsampleRatio420, image.Point{0, 3}},
		{image.YCbCrSubsampleRatio420, image.Point{-24, -20}},
		{image.YCbCrSubsampleRatio422, image.Point{-23, 5}},
	} {
		// A sub-image of a picture one pixel larger at each side, as an
		// offset crop of a decoded picture.
		r := image.Rect(0, 0, w, h).Add(c.origin)
		pics := [2]*image.NYCbCrA{}
		for i, hidden := range []bool{false, true} {
			pics[i] = hiddenColorNYCbCrA(r.Inset(-1), c.ratio, hidden).SubImage(r).(*image.NYCbCrA)
		}
		for _, exact := range []bool{false, true} {
			name := fmt.Sprintf("%v at %v, exact %v", c.ratio, c.origin, exact)
			want, wa := importNYCbCrA(pics[0], exact)
			got, ga := importNYCbCrA(pics[1], exact)
			if !bytes.Equal(ga, wa) {
				t.Fatalf("%s: the alpha snapshots differ", name)
			}
			blocks := 0
			for y := 0; y < (h+1)/2; y++ {
				for x := 0; x < (w+1)/2; x++ {
					if wa[2*y*w+2*x]|wa[2*y*w+min(2*x+1, w-1)]|wa[min(2*y+1, h-1)*w+2*x]|wa[min(2*y+1, h-1)*w+min(2*x+1, w-1)] == 0 {
						continue // no visible pixel
					}
					blocks++
					i := y*got.UVStride + x
					if got.U[i] != want.U[i] || got.V[i] != want.V[i] {
						t.Fatalf("%s: block (%d, %d), with a visible pixel, has chroma (%d, %d) with the green screen, (%d, %d) without", name, x, y, got.U[i], got.V[i], want.U[i], want.V[i])
					}
				}
			}
			if blocks == 0 || blocks == (w+1)/2*((h+1)/2) {
				t.Fatalf("%s: %d blocks with a visible pixel", name, blocks)
			}
			got.Release()
			want.Release()
			planePool.Put(ga)
			planePool.Put(wa)
		}
	}
}

// nrgbaSnapshot returns the snapshot that v2.0.3's NewEncoder took of src.
func nrgbaSnapshot(src image.Image) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	convertNRGBA(dst, src)
	return dst
}

// checkNYCbCrAEncode encodes src lossy with o and checks the output
// against the encode of its NRGBA snapshot (v2.0.3's path): the same
// features, the same ALPH chunk (or none for both), and an alpha plane
// that decodes to src's alpha samples when it is coded losslessly. It
// returns the output.
func checkNYCbCrAEncode(t *testing.T, name string, src *image.NYCbCrA, o *Options) []byte {
	t.Helper()
	e, err := NewEncoder(src, o)
	if err != nil {
		t.Fatalf("%s: NewEncoder: %v", name, err)
	}
	defer e.Release()
	if e.pic == nil || e.img != nil {
		t.Fatalf("%s: the lossy encode of an *image.NYCbCrA does not take the YUV snapshot", name)
	}
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		t.Fatalf("%s: Encode: %v", name, err)
	}
	got := buf.Bytes()
	want := encodeBytes(t, nrgbaSnapshot(src), o)
	pg, err := container.Parse(got)
	if err != nil {
		t.Fatalf("%s: container.Parse: %v", name, err)
	}
	pw, err := container.Parse(want)
	if err != nil {
		t.Fatalf("%s: container.Parse of the v2.0.3 path's output: %v", name, err)
	}
	if pg.Features != pw.Features {
		t.Fatalf("%s: features %+v, the v2.0.3 path %+v", name, pg.Features, pw.Features)
	}
	if !bytes.Equal(pg.ALPH, pw.ALPH) || (pg.ALPH == nil) != (pw.ALPH == nil) {
		t.Fatalf("%s: ALPH chunk of %d bytes differs from the v2.0.3 path's (%d bytes)", name, len(pg.ALPH), len(pw.ALPH))
	}
	// A simple file (VP8 chunk first) exactly when v2.0.3 wrote one.
	if string(got[12:16]) != string(want[12:16]) {
		t.Fatalf("%s: first chunk %q, the v2.0.3 path %q", name, got[12:16], want[12:16])
	}
	if pg.ALPH != nil && o.alphaQuality == 100 {
		w, h := src.Rect.Dx(), src.Rect.Dy()
		_, plane := decodeALPH(t, got, w, h)
		for y := range h {
			if !bytes.Equal(plane[y*w:][:w], src.A[y*src.AStride:][:w]) {
				t.Fatalf("%s: row %d of the decoded alpha differs from the source", name, y)
			}
		}
	}
	return got
}

// TestNYCbCrAEncode checks the lossy encode of *image.NYCbCrA pictures
// against v2.0.3's path (see checkNYCbCrAEncode) for the options that
// change the alpha plane or the handling of transparent areas, and that
// ThreadLevel, which codes the alpha plane on a helper goroutine for the
// larger picture, changes no byte.
func TestNYCbCrAEncode(t *testing.T) {
	checkNoLeak(t)
	rnd := rand.New(rand.NewSource(3))
	var srcs []*image.NYCbCrA
	for _, p := range nyccaAlphaPatterns {
		srcs = append(srcs, randomNYCbCrA(image.Rect(3, 1, 40, 30), image.YCbCrSubsampleRatio420, p, rnd))
	}
	big := randomNYCbCrA(image.Rect(0, 0, 330, 270), image.YCbCrSubsampleRatio420, "blocks", rnd)
	srcs = append(srcs,
		randomNYCbCrA(image.Rect(-5, 2, 30, 19), image.YCbCrSubsampleRatio444, "blocks", rnd),
		randomNYCbCrA(image.Rect(0, 0, 17, 33), image.YCbCrSubsampleRatio422, "random", rnd),
		big.SubImage(image.Rect(13, 7, 13+301, 7+251)).(*image.NYCbCrA), // 75551 px: the alpha helper runs
	)
	variants := []struct {
		name string
		mut  func(o *Options)
	}{
		{"default", func(o *Options) {}},
		{"exact", func(o *Options) { o.Exact = 1 }},
		{"m0 raw alpha", func(o *Options) { o.Method = 0; o.AlphaCompression = 0 }},
		{"best filter", func(o *Options) { o.AlphaFiltering = 2 }},
		{"no filter q50", func(o *Options) { o.AlphaFiltering = 0; o.alphaQuality = 50 }},
		{"m6 sharp", func(o *Options) { o.Method = 6; o.UseSharpYuv = true }},
	}
	if testing.Short() {
		variants = variants[:3]
	}
	for i, src := range srcs {
		large := src.Rect.Dx()*src.Rect.Dy() >= minParallelAlphaPixels
		for _, v := range variants {
			if large && v.name == "m6 sharp" {
				continue // slow, and nothing the small pictures miss
			}
			o, err := NewLossyEncoderOptions(PresetDefault, 75)
			if err != nil {
				t.Fatalf("NewLossyEncoderOptions: %v", err)
			}
			v.mut(o)
			name := fmt.Sprintf("picture %d %v %v/%s", i, src.Rect, src.SubsampleRatio, v.name)
			want := checkNYCbCrAEncode(t, name, src, o)
			o.ThreadLevel = true
			for _, b := range budgets {
				if !large && b != "8" {
					continue // the alpha plane is coded on the calling goroutine
				}
				withBudget(t, b, func() {
					if got := checkNYCbCrAEncode(t, name+"/ThreadLevel budget "+b, src, o); !bytes.Equal(got, want) {
						t.Fatalf("%s: ThreadLevel budget %s: output differs from the sequential one (%d bytes, want %d)", name, b, len(got), len(want))
					}
				})
			}
		}
	}
}

// TestNYCbCrALossless checks that lossless output for *image.NYCbCrA
// sources is still that of their NRGBA snapshot.
func TestNYCbCrALossless(t *testing.T) {
	rnd := rand.New(rand.NewSource(4))
	for _, ratio := range []image.YCbCrSubsampleRatio{image.YCbCrSubsampleRatio420, image.YCbCrSubsampleRatio444} {
		for _, p := range []string{"blocks", "opaque"} {
			src := randomNYCbCrA(image.Rect(3, 1, 40, 30), ratio, p, rnd)
			for _, exact := range []int{0, 1} {
				o, err := NewLosslessEncoderOptions(PresetDefault, 6)
				if err != nil {
					t.Fatalf("NewLosslessEncoderOptions: %v", err)
				}
				o.Exact = exact
				e, err := NewEncoder(src, o)
				if err != nil {
					t.Fatalf("NewEncoder: %v", err)
				}
				if e.pic != nil || e.snap != nil && e.snap.alpha != nil {
					t.Fatalf("%v alpha %s: the lossless encoder took the YUV snapshot", ratio, p)
				}
				var got bytes.Buffer
				if err := e.Encode(&got); err != nil {
					t.Fatalf("Encode: %v", err)
				}
				if want := encodeBytes(t, nrgbaSnapshot(src), o); !bytes.Equal(got.Bytes(), want) {
					t.Fatalf("%v alpha %s exact %d: lossless output differs from the NRGBA snapshot's (%d bytes, want %d)", ratio, p, exact, got.Len(), len(want))
				}
			}
		}
	}
}

// FuzzNYCbCrAEncode encodes *image.NYCbCrA pictures of any geometry,
// subsampling ratio and alpha pattern, with or without Exact and
// ThreadLevel, and checks the output with checkNYCbCrAEncode.
func FuzzNYCbCrAEncode(f *testing.F) {
	f.Add(uint8(2), int8(3), int8(-1), uint8(17), uint8(9), uint8(0), uint8(0x30), int64(1))
	f.Add(uint8(0), int8(-6), int8(7), uint8(40), uint8(4), uint8(1), uint8(0x71), int64(2))
	f.Add(uint8(5), int8(1), int8(1), uint8(8), uint8(16), uint8(3), uint8(0x02), int64(3))
	f.Fuzz(func(t *testing.T, ratio uint8, x, y int8, w, h, pattern, flags uint8, seed int64) {
		r := image.Rect(int(x), int(y), int(x)+1+int(w%64), int(y)+1+int(h%32))
		rnd := rand.New(rand.NewSource(seed))
		src := randomNYCbCrA(r, ycbcrRatios[int(ratio)%len(ycbcrRatios)], nyccaAlphaPatterns[int(pattern)%len(nyccaAlphaPatterns)], rnd)
		if src.COffset(r.Max.X-1, r.Max.Y-1) >= len(src.Cb) {
			return // malformed by image.NewNYCbCrA (see checkImportNYCbCrA)
		}
		o, err := NewLossyEncoderOptions(PresetDefault, float32(flags>>4)*6)
		if err != nil {
			t.Fatal(err)
		}
		o.Exact = int(flags & 1)
		o.ThreadLevel = flags&2 != 0
		o.AlphaFiltering = int(flags>>2) % 3
		checkNYCbCrAEncode(t, fmt.Sprintf("%v %v", r, src.SubsampleRatio), src, o)
	})
}

// BenchmarkNYCbCrAToYUV times the conversions of a lossy encode of a
// 1920x1080 4:2:0 *image.NYCbCrA (a smooth picture, as in
// BenchmarkConvertYCbCr) whose alpha is opaque, a cutout (an ellipse with
// a soft edge, transparent around it) or random 8x8 blocks: v2.0.3's
// NRGBA snapshot (NewEncoder, "rgb/snapshot") and its conversion to YUV
// with the transparency scan and the cleanup of transparent areas (every
// Encode, "rgb/encode"), and importNYCbCrA (NewEncoder, "direct").
func BenchmarkNYCbCrAToYUV(b *testing.B) {
	const w, h = 1920, 1080
	r := image.Rect(0, 0, w, h)
	rnd := rand.New(rand.NewSource(1))
	px := func(x, y, c int) uint8 { return uint8((x*(c+1) + y*(3-c) + rnd.Intn(16)) / 4) }
	for _, alpha := range []string{"opaque", "cutout", "blocks"} {
		src := randomNYCbCrA(r, image.YCbCrSubsampleRatio420, "blocks", rnd)
		for y := range h {
			for x := range w {
				src.Y[src.YOffset(x, y)] = px(x, y, 0)
				ci := src.COffset(x, y)
				src.Cb[ci], src.Cr[ci] = 96+px(x, y, 1)/4, 160-px(x, y, 2)/4
				switch alpha {
				case "opaque":
					src.A[src.AOffset(x, y)] = 0xff
				case "cutout":
					dx, dy := float64(x-w/2)/(w*0.4), float64(y-h/2)/(h*0.4)
					d := (1 - math.Sqrt(dx*dx+dy*dy)) * 255 * 16
					src.A[src.AOffset(x, y)] = uint8(min(max(d, 0), 255))
				}
			}
		}
		b.Run(alpha+"/rgb/snapshot", func(b *testing.B) {
			for b.Loop() {
				img, pix := pooledNRGBA(w, h)
				convertNRGBA(img, src)
				putPix(pix)
			}
		})
		img := nrgbaSnapshot(src)
		b.Run(alpha+"/rgb/encode", func(b *testing.B) {
			for b.Loop() {
				hasTransparency(img)
				vp8enc.FromNRGBADithered(img, false, false, 0).Release()
			}
		})
		b.Run(alpha+"/direct", func(b *testing.B) {
			for b.Loop() {
				pic, a := importNYCbCrA(src, false)
				pic.Release()
				planePool.Put(a)
			}
		})
	}
}
