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

package pipeline

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"image"
	"math/bits"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Tests of the blending of animation frames (blend.go) against the vectors
// of libwebp's own C code (testdata/blend_vectors.txt, written by
// testdata/blendvec.c; TestInteropBlendVectors rebuilds it), and of
// CanvasSink.Blend.

// blendVectorsPath is the table of TestBlendVectors.
var blendVectorsPath = filepath.Join("testdata", "blend_vectors.txt")

// withBlendLevels runs fn as a subtest once per blending kernel this
// machine can run (BlendKernels), with that kernel selected.
func withBlendLevels(t *testing.T, fn func(t *testing.T)) {
	for _, k := range blendKernels() {
		restore := SetBlendKernelForTest(k)
		t.Run(k, fn)
		restore()
	}
}

// blendVector is a vector line of the table: src over dst gives out.
type blendVector struct {
	src, dst, out uint32
	what          string
}

// blendTable is testdata/blend_vectors.txt.
type blendTable struct {
	vectors []blendVector
	checks  map[string]int
	sample  []byte
	hashes  [256]uint64 // by source alpha
}

// readBlendTable parses the table, strictly: every line known, every
// source alpha once and in order.
func readBlendTable(t *testing.T) *blendTable {
	t.Helper()
	data, err := os.ReadFile(blendVectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	tab := &blendTable{checks: map[string]int{}}
	sa := 0
	sc := bufio.NewScanner(bytes.NewReader(data))
	for ln := 1; sc.Scan(); ln++ {
		f := strings.Fields(sc.Text())
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		bad := func(err error) {
			t.Helper()
			t.Fatalf("%s:%d: %q: %v", blendVectorsPath, ln, sc.Text(), err)
		}
		hex32 := func(s string) uint32 {
			v, err := strconv.ParseUint(strings.TrimPrefix(s, "0x"), 16, 32)
			if err != nil {
				bad(err)
			}
			return uint32(v)
		}
		switch {
		case f[0] == "vector" && len(f) >= 5:
			tab.vectors = append(tab.vectors, blendVector{hex32(f[1]), hex32(f[2]), hex32(f[3]), strings.Join(f[4:], " ")})
		case f[0] == "check" && len(f) == 3:
			v, err := strconv.Atoi(f[2])
			if err != nil {
				bad(err)
			}
			tab.checks[f[1]] = v
		case f[0] == "sample" && len(f) > 1 && tab.sample == nil:
			for _, s := range f[1:] {
				v, err := strconv.ParseUint(s, 10, 8)
				if err != nil {
					bad(err)
				}
				tab.sample = append(tab.sample, byte(v))
			}
		case f[0] == "sa" && len(f) == 4 && f[2] == "fnv1a64" && tab.sample != nil:
			if f[1] != strconv.Itoa(sa) || sa > 255 {
				bad(fmt.Errorf("want sa %d", sa))
			}
			v, err := strconv.ParseUint(f[3], 16, 64)
			if err != nil {
				bad(err)
			}
			tab.hashes[sa] = v
			sa++
		default:
			bad(fmt.Errorf("unknown line"))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if sa != 256 || len(tab.vectors) == 0 || len(tab.checks) != 2 {
		t.Fatalf("%s: %d sa lines, %d vectors, %d checks: incomplete", blendVectorsPath, sa, len(tab.vectors), len(tab.checks))
	}
	return tab
}

// blendTableRows returns the source and destination rows of the table for
// source alpha sa and destination alpha da (see blendvec.c): every pair
// of sample values in each channel, pixel p having pair p in red, pair
// p + 1/3 of the pairs in green and pair p + 2/3 in blue.
func blendTableRows(sample []byte, sa, da byte) (src, dst []byte) {
	n := len(sample)
	pairs := n * n
	for p := range pairs {
		var s, d [4]byte
		for j := range 3 {
			k := (p + j*pairs/3) % pairs
			s[j], d[j] = sample[k/n], sample[k%n]
		}
		s[3], d[3] = sa, da
		src, dst = append(src, s[:]...), append(dst, d[:]...)
	}
	return src, dst
}

// blendRowRef is blendRowNonPremult written per pixel from
// blendPixelNonPremult, with libwebp's shortcut for opaque pixels.
func blendRowRef(dst, src []byte) {
	for i := 0; i+4 <= len(src); i += 4 {
		s := binary.LittleEndian.Uint32(src[i:])
		if s>>24 != 0xff {
			s = blendPixelNonPremult(s, binary.LittleEndian.Uint32(dst[i:]))
		}
		binary.LittleEndian.PutUint32(dst[i:], s)
	}
}

// TestBlendVectors checks blendPixelNonPremult and the row kernel, at
// every SIMD level, against the C code of libwebp: the named vectors, the
// two properties blendcheck.c counted, and every pair of source and
// destination alpha over a sample of channel values (16 values, every
// pair of them in each channel), as hashes of the outputs.
func TestBlendVectors(t *testing.T) {
	tab := readBlendTable(t)
	overflow, opaqueKept := 0, 1
	for sa := 1; sa < 256; sa++ {
		for da := range 256 {
			if sa+(da*(256-sa))>>8 > 255 {
				overflow++
			}
		}
		if sa < 255 && blendPixelNonPremult(uint32(sa)<<24, 0xff000000)>>24 != 255 {
			opaqueKept = 0
		}
	}
	if overflow != tab.checks["blend_a_overflow"] || opaqueKept != tab.checks["opaque_kept"] {
		t.Errorf("blend_a_overflow %d, opaque_kept %d; the table has %v", overflow, opaqueKept, tab.checks)
	}
	// The rows differ in their alphas only: make them once, and set the
	// alphas of copies.
	srcRow, dstRow := blendTableRows(tab.sample, 0, 0)
	src, dst := make([]byte, len(srcRow)), make([]byte, len(dstRow))
	rows := func(sa, da byte) {
		copy(src, srcRow)
		copy(dst, dstRow)
		for i := 3; i < len(src); i += 4 {
			src[i], dst[i] = sa, da
		}
	}
	for sa := range 256 {
		h := fnv.New64a()
		for da := range 256 {
			rows(byte(sa), byte(da))
			blendRowRef(dst, src)
			h.Write(dst)
		}
		if got := h.Sum64(); got != tab.hashes[sa] {
			t.Errorf("source alpha %d: blendPixelNonPremult's rows hash to %016x, libwebp's to %016x", sa, got, tab.hashes[sa])
		}
	}

	withBlendLevels(t, func(t *testing.T) {
		for _, v := range tab.vectors {
			if got := blendPixelNonPremult(v.src, v.dst); v.src>>24 != 0xff && got != v.out {
				t.Errorf("%s: blendPixelNonPremult(%#08x, %#08x) = %#08x, want %#08x", v.what, v.src, v.dst, got, v.out)
			}
			// The pixel alone, and among others, at every position of a
			// 33-pixel row.
			for at := range 33 {
				src, dst := make([]byte, 4*33), make([]byte, 4*33)
				for i := range 33 {
					binary.LittleEndian.PutUint32(src[4*i:], 0xff000000|uint32(i))
					binary.LittleEndian.PutUint32(dst[4*i:], uint32(i)<<8)
				}
				binary.LittleEndian.PutUint32(src[4*at:], v.src)
				binary.LittleEndian.PutUint32(dst[4*at:], v.dst)
				blendRowNonPremult(dst, src)
				if got := binary.LittleEndian.Uint32(dst[4*at:]); got != v.out {
					t.Fatalf("%s at pixel %d: %#08x, want %#08x", v.what, at, got, v.out)
				}
			}
		}

		for sa := range 256 {
			h := fnv.New64a()
			for da := range 256 {
				rows(byte(sa), byte(da))
				blendRowNonPremult(dst, src)
				h.Write(dst)
			}
			if got := h.Sum64(); got != tab.hashes[sa] {
				t.Errorf("source alpha %d: the rows hash to %016x, libwebp's to %016x", sa, got, tab.hashes[sa])
			}
		}
	})
}

// TestBlendProperties checks the properties of the arithmetic that the
// design relies on, for every pair of source and destination alpha: the
// blended alpha is sa + (da*(256-sa))>>8 and never wraps above 255; an
// opaque destination stays opaque; a transparent source keeps the
// destination, RGB included; and over transparent black a colour c comes
// out as c-1 when c > 0 and the source alpha is not a power of two, and
// as c otherwise.
func TestBlendProperties(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	for sa := range 256 {
		for da := range 256 {
			src := uint32(sa)<<24 | r.Uint32()&0xffffff
			dst := uint32(da)<<24 | r.Uint32()&0xffffff
			got := blendPixelNonPremult(src, dst)
			switch {
			case sa == 0:
				if got != dst {
					t.Fatalf("transparent %#08x over %#08x = %#08x, want the destination", src, dst, got)
				}
			default:
				ba := sa + (da*(256-sa))>>8
				if ba > 255 || got>>24 != uint32(ba) {
					t.Fatalf("%#08x over %#08x: alpha %d, want %d (<= 255)", src, dst, got>>24, ba)
				}
				if da == 255 && got>>24 != 255 {
					t.Fatalf("%#08x over opaque %#08x: alpha %d", src, dst, got>>24)
				}
			}
		}
	}
	for sa := 1; sa < 255; sa++ {
		dec := 0
		if bits.OnesCount(uint(sa)) != 1 {
			dec = 1
		}
		for c := range 256 {
			got := blendPixelNonPremult(uint32(sa)<<24|uint32(c)*0x010101, 0)
			want := uint32(c)
			if c > 0 {
				want -= uint32(dec)
			}
			if got != uint32(sa)<<24|want*0x010101 {
				t.Fatalf("colour %d alpha %d over transparent black: %#08x, want colour %d", c, sa, got, want)
			}
		}
	}
	// The row kernel copies opaque pixels as they are.
	src, dst := []byte{1, 2, 3, 255}, []byte{9, 9, 9, 0}
	blendRowNonPremult(dst, src)
	if !bytes.Equal(dst, src) {
		t.Errorf("opaque pixel: %v, want %v", dst, src)
	}
}

// randomBlendPixels fills b with pixels whose alpha is 0, 255 or random,
// and whose colours are random.
func randomBlendPixels(r *rand.Rand, b []byte) {
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	for i := 3; i < len(b); i += 4 {
		switch r.Intn(4) {
		case 0:
			b[i] = 0
		case 1:
			b[i] = 255
		}
	}
}

// TestBlendRowKernel runs the row kernel, at every SIMD level, on rows of
// every length up to 70 pixels at every offset in a buffer, against the
// per-pixel definition: the destination changes only within the source's
// length and the source not at all. Rows ending at a guard page check that
// a kernel neither reads nor writes past them.
func TestBlendRowKernel(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	withBlendLevels(t, func(t *testing.T) {
		for n := range 71 {
			for off := 0; off < 3; off++ {
				src := make([]byte, 4*(n+off+2))
				dst := make([]byte, len(src))
				randomBlendPixels(r, src)
				randomBlendPixels(r, dst)
				s, d := src[4*off:4*(off+n)], dst[4*off:4*(off+n)+4]
				want, srcCopy := bytes.Clone(dst), bytes.Clone(src)
				blendRowRef(want[4*off:4*(off+n)], s)
				blendRowNonPremult(d, s)
				if !bytes.Equal(dst, want) || !bytes.Equal(src, srcCopy) {
					t.Fatalf("%d pixels at %d: differ from the per-pixel blend", n, off)
				}
			}
			for _, atEnd := range []bool{true, false} {
				src := guardedBytes(t, 4*n, atEnd)
				dst := guardedBytes(t, 4*n, atEnd)
				randomBlendPixels(r, src)
				randomBlendPixels(r, dst)
				want := bytes.Clone(dst)
				blendRowRef(want, src)
				blendRowNonPremult(dst, src)
				if !bytes.Equal(dst, want) {
					t.Fatalf("%d pixels by a guard page (at end %v): differ", n, atEnd)
				}
			}
		}
	})
}

// TestFindBlendRangeAtRow compares findBlendRangeAtRow with its definition,
// for random rectangles and every row of src: the ranges hold exactly the
// columns of the row outside dst, the first one left of dst (or the whole
// row when the row misses dst), the second one right of it, and an empty
// range is (-1, 0).
func TestFindBlendRangeAtRow(t *testing.T) {
	for _, c := range []struct {
		src, dst       image.Rectangle
		y              int
		l1, w1, l2, w2 int
	}{
		{image.Rect(0, 0, 10, 4), image.Rect(2, 1, 5, 3), 0, 0, 10, -1, 0},
		{image.Rect(0, 0, 10, 4), image.Rect(2, 1, 5, 3), 1, 0, 2, 5, 5},
		{image.Rect(0, 0, 10, 4), image.Rect(0, 0, 10, 4), 2, -1, 0, -1, 0},
		{image.Rect(4, 0, 10, 4), image.Rect(0, 0, 6, 4), 2, -1, 0, 6, 4},
		{image.Rect(4, 0, 10, 4), image.Rect(10, 0, 16, 4), 2, 4, 6, -1, 0},
		{image.Rect(4, 0, 10, 4), image.Rect(0, 0, 4, 4), 2, 4, 6, -1, 0},
		{image.Rect(4, 0, 10, 4), image.Rectangle{}, 3, 4, 6, -1, 0},
	} {
		l1, w1, l2, w2 := findBlendRangeAtRow(c.src, c.dst, c.y)
		if l1 != c.l1 || w1 != c.w1 || l2 != c.l2 || w2 != c.w2 {
			t.Errorf("%v %v row %d: (%d, %d) (%d, %d), want (%d, %d) (%d, %d)", c.src, c.dst, c.y, l1, w1, l2, w2, c.l1, c.w1, c.l2, c.w2)
		}
	}
	r := rand.New(rand.NewSource(9))
	rect := func() image.Rectangle {
		x, y := r.Intn(20), r.Intn(20)
		return image.Rect(x, y, x+r.Intn(12), y+r.Intn(12))
	}
	for range 20000 {
		src, dst := rect(), rect()
		if src.Empty() {
			continue
		}
		for y := src.Min.Y; y < src.Max.Y; y++ {
			l1, w1, l2, w2 := findBlendRangeAtRow(src, dst, y)
			for _, rg := range [][2]int{{l1, w1}, {l2, w2}} {
				if rg[1] == 0 && rg[0] != -1 || rg[1] < 0 {
					t.Fatalf("%v %v row %d: range (%d, %d)", src, dst, y, rg[0], rg[1])
				}
			}
			for x := src.Min.X; x < src.Max.X; x++ {
				in1, in2 := x >= l1 && x < l1+w1, x >= l2 && x < l2+w2
				outside := !image.Pt(x, y).In(dst)
				if in1 == in2 && outside || in1 && in2 || !outside && (in1 || in2) {
					t.Fatalf("%v %v row %d: column %d in ranges (%d, %d) (%d, %d)", src, dst, y, x, l1, w1, l2, w2)
				}
				if in2 && x < dst.Max.X || in1 && w2 > 0 && x >= dst.Min.X {
					t.Fatalf("%v %v row %d: ranges (%d, %d) (%d, %d) out of order", src, dst, y, l1, w1, l2, w2)
				}
			}
			if w1+w2 > src.Dx() || l1 != -1 && l1 < src.Min.X || l2+w2 > src.Max.X {
				t.Fatalf("%v %v row %d: ranges (%d, %d) (%d, %d) outside the row", src, dst, y, l1, w1, l2, w2)
			}
		}
	}
}

// blendRef returns canvas with src, the pixels of a frame of rectangle
// frame (which may extend past the canvas), placed as CanvasSink.Blend
// places it: blended pixel by pixel, but copied inside disposed.
func blendRef(canvas, src *image.NRGBA, frame, disposed image.Rectangle) *image.NRGBA {
	out := &image.NRGBA{Pix: bytes.Clone(canvas.Pix), Stride: canvas.Stride, Rect: canvas.Rect}
	vis := frame.Intersect(canvas.Rect)
	for y := vis.Min.Y; y < vis.Max.Y; y++ {
		for x := vis.Min.X; x < vis.Max.X; x++ {
			d := out.Pix[y*out.Stride+4*x:][:4]
			s := src.Pix[(y-frame.Min.Y)*src.Stride+4*(x-frame.Min.X):][:4]
			if image.Pt(x, y).In(disposed) {
				copy(d, s)
			} else {
				blendRowRef(d, s)
			}
		}
	}
	return out
}

// TestCanvasSinkBlend blends random frames over random canvases, inside
// them and cut by their edges (the canvas being a crop of a larger one),
// with and without a disposed rectangle across the frame, with decoders
// that stop at NeedRows or deliver rows past it. One sink, Reset for
// every frame, serves all of them. The canvas must be blendRef's.
func TestCanvasSinkBlend(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	s := new(CanvasSink)
	withBlendLevels(t, func(t *testing.T) {
		for i := range 3000 {
			w, h := 1+r.Intn(30), 1+r.Intn(30)
			fw, fh := 1+r.Intn(w+8), 1+r.Intn(h+8)
			x, y := r.Intn(w+fw+4)-fw-2, r.Intn(h+fh+4)-fh-2
			if i%3 == 0 {
				fw, fh = min(fw, w), min(fh, h)
				x, y = r.Intn(w-fw+1), r.Intn(h-fh+1)
			}
			frame := image.Rect(x, y, x+fw, y+fh)
			var disposed image.Rectangle
			if r.Intn(4) != 0 {
				dx, dy := r.Intn(w+8)-4, r.Intn(h+8)-4
				disposed = image.Rect(dx, dy, dx+r.Intn(w+4), dy+r.Intn(h+4))
			}
			src := &image.NRGBA{Pix: make([]byte, 4*fw*fh), Stride: 4 * fw, Rect: image.Rect(0, 0, fw, fh)}
			randomBlendPixels(r, src.Pix)
			canvas := &image.NRGBA{Pix: make([]byte, 4*w*h), Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
			randomBlendPixels(r, canvas.Pix)
			want := blendRef(canvas, src, frame, disposed)
			s.Reset(canvas, frame)
			s.Blend(disposed)
			if s.NeedRows() > 0 {
				feedOver(t, s, src, r, r.Intn(3)*8)
			}
			if !bytes.Equal(canvas.Pix, want.Pix) {
				t.Fatalf("frame %v on %dx%d, disposed %v: canvas differs", frame, w, h, disposed)
			}
			if s.scratch != nil || s.direct {
				t.Fatalf("frame %v on %dx%d: scratch kept %v, direct %v", frame, w, h, s.scratch != nil, s.direct)
			}
		}
	})
}

// TestCanvasSinkReset checks that Reset leaves the state of NewCanvasSink
// (neither blending nor UseScratch carries over), and that it gives the
// scratch rows of a frame whose decode stopped early back to the pool.
func TestCanvasSinkReset(t *testing.T) {
	canvas := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	s := NewCanvasSink(canvas, image.Rect(1, 1, 5, 5))
	s.UseScratch()
	s.Blend(image.Rect(0, 0, 2, 2))
	s.Buffer(0, 2)
	if s.scratch == nil {
		t.Fatal("no scratch rows taken")
	}
	frame := image.Rect(2, 2, 6, 7)
	s.Reset(canvas, frame)
	if want := NewCanvasSink(canvas, frame); *s != *want {
		t.Fatalf("after Reset: %+v, want %+v", *s, *want)
	}

	// The race detector makes sync.Pool drop a share of what it is given.
	if raceEnabled {
		return
	}
	// Buffer takes the rows from the pool, emptying the slot of the
	// current P if they were there, and Reset puts them back into that
	// slot, from which Get takes them first. The goroutine may move to
	// another P in between, or a GC empty the pool: try a few times.
	for try := 0; ; try++ {
		s.UseScratch()
		s.Buffer(0, 2)
		p := s.scratch
		s.Reset(canvas, frame)
		got, _ := scratchPool.Get().(*[]byte)
		if got == p {
			break
		}
		if got != nil {
			scratchPool.Put(got)
		}
		if try == 20 {
			t.Fatal("Reset does not give the scratch rows back to the pool")
		}
	}
}

// BenchmarkBlendRowNonPremult measures every blending kernel on rows of 64
// and 1024 opaque, transparent, translucent and mixed pixels, and of
// alphas in runs (randomBlendRuns); compare the kernels with benchstat
// -col /kernel.
func BenchmarkBlendRowNonPremult(b *testing.B) {
	for _, kind := range []string{"opaque", "transparent", "translucent", "mixed", "runs"} {
		for _, n := range []int{64, 1024} {
			r := rand.New(rand.NewSource(13))
			src, dst := make([]byte, 4*n), make([]byte, 4*n)
			randomBlendPixels(r, src)
			randomBlendPixels(r, dst)
			if kind == "runs" {
				randomBlendRuns(r, src)
			}
			for i := 3; i < len(src); i += 4 {
				switch kind {
				case "opaque":
					src[i] = 255
				case "transparent":
					src[i] = 0
				case "translucent":
					src[i] = byte(1 + r.Intn(254))
				}
			}
			orig := bytes.Clone(dst)
			for _, k := range BlendKernels() {
				b.Run(fmt.Sprintf("%s/%d/kernel=%s", kind, n, k), func(b *testing.B) {
					defer SetBlendKernelForTest(k)()
					b.SetBytes(int64(4 * n))
					for b.Loop() {
						copy(dst, orig)
						blendRowNonPremult(dst, src)
					}
				})
			}
		}
	}
}

// BenchmarkCanvasSinkBlend measures the commit of a blended 512x384 frame,
// half of it over a disposed rectangle, in batches of 16 rows, as the
// lossless decoder delivers them, with every blending kernel; compare
// them with benchstat -col /kernel.
func BenchmarkCanvasSinkBlend(b *testing.B) {
	r := rand.New(rand.NewSource(15))
	const w, h = 640, 480
	canvas := &image.NRGBA{Pix: make([]byte, 4*w*h), Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
	randomBlendPixels(r, canvas.Pix)
	frame := image.Rect(64, 48, 64+512, 48+384)
	disposed := image.Rect(0, 0, 320, 480)
	rows := make([]byte, 4*512*16)
	randomBlendPixels(r, rows)
	s := new(CanvasSink)
	for _, k := range BlendKernels() {
		b.Run("kernel="+k, func(b *testing.B) {
			defer SetBlendKernelForTest(k)()
			b.SetBytes(int64(4 * frame.Dx() * frame.Dy()))
			for b.Loop() {
				s.Reset(canvas, frame)
				s.Blend(disposed)
				for y := 0; y < frame.Dy(); y += 16 {
					copy(s.Buffer(y, 16), rows)
					s.Commit(y, 16)
				}
			}
		})
	}
}
