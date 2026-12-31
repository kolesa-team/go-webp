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
	"bytes"
	"fmt"
	"math/rand"
	"runtime"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// Tests of the SIMD kernels of the blending of animation frames, at every
// kernel this machine can run (BlendKernels), against the Go kernel,
// blendRowNonPremultGo, which TestBlendVectors checks against libwebp.

// TestBlendArithmetic proves the arithmetic of the SIMD kernels over all
// of its inputs: blendScale is (1<<24)/ba for every blended alpha ba, and
// blendDiv16 is (u*scale)>>24 for every ba and every u = srcChannel*srcA +
// dstChannel*dstA it can see (u <= 255*ba, as srcA + dstA = ba).
func TestBlendArithmetic(t *testing.T) {
	for ba := uint32(1); ba < 256; ba++ {
		scale := blendScale(ba)
		if want := uint32(1<<24) / ba; scale != want {
			t.Fatalf("blendScale(%d) = %d, want %d", ba, scale, want)
		}
		for u := uint32(0); u <= 255*ba; u++ {
			if got, want := blendDiv16(u, scale), uint32((uint64(u)*uint64(scale))>>24); got != want {
				t.Fatalf("blendDiv16(%d, %d) = %d, want %d", u, scale, got, want)
			}
		}
	}
}

// blendExhaustiveRows fills src and dst with rows of 256 pixels for the
// alpha offsets sa and da. Pixel c has the source channels c, c^0x55 and
// 255-c, so that each channel takes every value and no two channels are
// equal, and the destination channels c, 255-c and c*113 plus its alphas.
// Its alphas are offset from (sa, da) by c (mod 256): the destination
// alpha is da+c, and the source alpha sa+c in pixels 0 to 127 and sa in
// pixels 128 to 255. So every block of a SIMD kernel mixes alphas as well
// as channel values, sources of alpha 0 and 255 included, while pixels
// 128 to 255 still make whole blocks of source alpha 0 or 255 for the
// kernels' shortcuts. For each pixel, (sa, da) -> (its source alpha, its
// destination alpha) is one to one: as (sa, da) runs over every pair, each
// pixel sees every pair of alphas.
func blendExhaustiveRows(src, dst []byte, sa, da byte) {
	for c := range 256 {
		s, d := src[4*c:4*c+4:4*c+4], dst[4*c:4*c+4:4*c+4]
		psa, pda := sa, da+byte(c)
		if c < 128 {
			psa += byte(c)
		}
		s[0], s[1], s[2], s[3] = byte(c), byte(c)^0x55, 255-byte(c), psa
		d[0], d[1], d[2], d[3] = byte(c), 255-byte(c), byte(c*113)+psa+pda, pda
	}
}

// blendExhaustiveSplit is the pixel at which TestBlendKernelsExhaustive
// splits its rows of 256 pixels into two calls, of 121 = 7*16+9 and 135 =
// 8*16+7 pixels: neither is a whole number of blocks of any kernel (16, 8
// or 4 pixels), so each call ends in the kernel's partial last block (the
// stash of NEON, SSE4.1 and AVX2).
const blendExhaustiveSplit = 121

// TestBlendKernelsExhaustive runs every kernel against the Go kernel on
// the rows of blendExhaustiveRows for every pair of alpha offsets (sa,
// da), in two calls (blendExhaustiveSplit). Each pixel sees every pair of
// source and destination alpha with its own value in each source channel,
// so each channel is checked with every source value under every pair of
// alphas; the blocks mix alphas and channel values, so a kernel that mixes
// up pixels, channels or the halves of their scales, or drops a pixel's
// select of the source (alpha 255) or the destination (alpha 0), fails.
// With TestBlendArithmetic, which covers the division for every input, it
// shows the kernels identical to libwebp's code. -short takes every fifth
// destination alpha offset.
func TestBlendKernelsExhaustive(t *testing.T) {
	step := 1
	if testing.Short() {
		step = 5
	}
	src, dst, want := make([]byte, 4*256), make([]byte, 4*256), make([]byte, 4*256)
	const split = 4 * blendExhaustiveSplit
	withBlendLevels(t, func(t *testing.T) {
		for sa := range 256 {
			for da := 0; da < 256; da += step {
				blendExhaustiveRows(src, want, byte(sa), byte(da))
				blendRowNonPremultGo(want, src)
				blendExhaustiveRows(src, dst, byte(sa), byte(da))
				blendRowNonPremult(dst[:split], src[:split])
				blendRowNonPremult(dst[split:], src[split:])
				if !bytes.Equal(dst, want) {
					orig := make([]byte, len(dst))
					blendExhaustiveRows(src, orig, byte(sa), byte(da))
					for i := 0; ; i += 4 {
						if !bytes.Equal(dst[i:i+4], want[i:i+4]) {
							t.Fatalf("offsets sa %d, da %d: pixel %d (source % x, destination % x) = % x, want % x",
								sa, da, i/4, src[i:i+4], orig[i:i+4], dst[i:i+4], want[i:i+4])
						}
					}
				}
			}
		}
	})
}

// randomBlendRuns fills b with random pixels whose source alphas come in
// runs of up to 40 pixels: all 255, all 0, all translucent, or mixed, so
// that the kernels' shortcuts for blocks of opaque or transparent pixels,
// and blocks that only partly qualify, all run.
func randomBlendRuns(r *rand.Rand, b []byte) {
	randomBlendPixels(r, b)
	for i := 3; i < len(b); {
		kind, run := r.Intn(4), 1+r.Intn(40)
		for ; run > 0 && i < len(b); run, i = run-1, i+4 {
			switch kind {
			case 0:
				b[i] = 255
			case 1:
				b[i] = 0
			case 2:
				b[i] = byte(1 + r.Intn(254))
			}
		}
	}
}

// blendKernelLengths are the row lengths, in pixels, of
// TestBlendKernelsMatchGo: every one up to 130 (a few blocks of every
// kernel, with every remainder), then some longer ones.
var blendKernelLengths = func() []int {
	var ns []int
	for n := range 131 {
		ns = append(ns, n)
	}
	return append(ns, 255, 256, 257, 511, 640, 1023, 1024, 1029, 4099)
}()

// TestBlendKernelsMatchGo runs every kernel on random rows of the lengths
// in blendKernelLengths, at offsets 0 to 3 pixels into their buffers, with
// alphas in runs (randomBlendRuns) or random per pixel, against the Go
// kernel: the destination changes only within the source's length, as the
// Go kernel changes it, and the source not at all. Rows by guard pages
// check that no kernel reads or writes past them.
func TestBlendKernelsMatchGo(t *testing.T) {
	r := rand.New(rand.NewSource(17))
	withBlendLevels(t, func(t *testing.T) {
		for _, n := range blendKernelLengths {
			for off := range 4 {
				fill := randomBlendRuns
				if off%2 == 1 {
					fill = randomBlendPixels
				}
				src := make([]byte, 4*(n+off+3))
				dst := make([]byte, len(src))
				fill(r, src)
				fill(r, dst)
				s, d := src[4*off:4*(off+n)], dst[4*off:4*(off+n)+4]
				want, srcCopy := bytes.Clone(dst), bytes.Clone(src)
				blendRowNonPremultGo(want[4*off:4*(off+n)], s)
				blendRowNonPremult(d, s)
				if !bytes.Equal(dst, want) || !bytes.Equal(src, srcCopy) {
					t.Fatalf("%d pixels at %d: differ from the Go kernel", n, off)
				}
			}
			for _, atEnd := range []bool{true, false} {
				src := guardedBytes(t, 4*n, atEnd)
				dst := guardedBytes(t, 4*n, atEnd)
				randomBlendRuns(r, src)
				randomBlendRuns(r, dst)
				want := bytes.Clone(dst)
				blendRowNonPremultGo(want, src)
				blendRowNonPremult(dst, src)
				if !bytes.Equal(dst, want) {
					t.Fatalf("%d pixels by a guard page (at end %v): differ", n, atEnd)
				}
			}
		}
	})
}

// blendBlockWidths are the widths, in pixels, of the blocks of the SIMD
// kernels: 4 for SSE4.1, 8 for AVX2 and 16 for NEON.
var blendBlockWidths = []int{4, 8, 16}

// blendNearSelectAlphas are source alphas that a block whose other alphas
// are all 0 or 255 must blend, not select: every alpha one bit away from
// 0 or 255 (the kernels test the bits of the alpha byte), and a few more
// near the ends and the middle.
var blendNearSelectAlphas = func() []byte {
	var as []byte
	for k := range 8 {
		as = append(as, 1<<k, 0xff^(1<<k))
	}
	return append(as, 0x03, 0xfc, 0x7e, 0x81, 0x55, 0xaa)
}()

// randomSelectRuns fills b with random pixels whose source alphas are 0
// and 255 in turn, in runs of 1 to maxRun pixels, as in animations
// converted from GIF, but for one pixel in about every partial (none if
// partial is 0), whose alpha is one of blendNearSelectAlphas or random.
func randomSelectRuns(r *rand.Rand, b []byte, maxRun, partial int) {
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	a := byte(255 * r.Intn(2))
	for i := 3; i < len(b); a = ^a {
		for run := 1 + r.Intn(maxRun); run > 0 && i < len(b); run, i = run-1, i+4 {
			b[i] = a
			if partial > 0 && r.Intn(partial) == 0 {
				b[i] = blendNearSelectAlphas[r.Intn(len(blendNearSelectAlphas))]
				if r.Intn(4) == 0 {
					b[i] = byte(1 + r.Intn(254))
				}
			}
		}
	}
}

// checkBlendBlocks runs the selected kernel on src over a copy of dst and
// compares the result with the Go kernel's. For the first pixel that
// differs it reports the source alphas of its block, the w pixels from
// the start of the row that hold it.
func checkBlendBlocks(t *testing.T, what string, w int, dst, src []byte) {
	t.Helper()
	want, got := bytes.Clone(dst), bytes.Clone(dst)
	blendRowNonPremultGo(want, src)
	blendRowNonPremult(got, src)
	if bytes.Equal(got, want) {
		return
	}
	for i := 0; ; i += 4 {
		if !bytes.Equal(got[i:i+4], want[i:i+4]) {
			b := i / (4 * w) * 4 * w
			var alphas []byte
			for j := b + 3; j < min(b+4*w, len(src)); j += 4 {
				alphas = append(alphas, src[j])
			}
			t.Fatalf("%s: pixel %d (source % x, destination % x) = % x, want % x; source alphas of its block: %v",
				what, i/4, src[i:i+4], dst[i:i+4], got[i:i+4], want[i:i+4], alphas)
		}
	}
}

// TestBlendKernelsSelectBlocks runs every kernel on blocks whose source
// alphas are each 0 or 255, which the SIMD kernels make by a select of the
// source or the destination pixel, with no arithmetic. For each block
// width of the kernels (blendBlockWidths) a row holds one block for each
// of the 2^w patterns of 0 and 255, the all-0 and all-255 ones included,
// aligned on the kernels' blocks, with random colours and a random
// destination (its alpha 0 to 255): each kernel sees every pattern of its
// own block, and the narrower patterns two or four to a block. -short
// takes every 17th pattern of 16 pixels: 0xffff, 0xff00 and 0x00ff are
// multiples of 17, so the all-255 block stays, and so do the two with
// one half all 0 and the other all 255.
func TestBlendKernelsSelectBlocks(t *testing.T) {
	r := rand.New(rand.NewSource(23))
	withBlendLevels(t, func(t *testing.T) {
		for _, w := range blendBlockWidths {
			step := 1
			if w == 16 && testing.Short() {
				step = 17
			}
			blocks := (1<<w-1)/step + 1
			n := w * blocks
			src, dst := make([]byte, 4*n), make([]byte, 4*n)
			for round := range 2 {
				randomBlendPixels(r, src)
				randomBlendPixels(r, dst)
				for k := range blocks {
					p := k * step
					for j := range w {
						src[4*(k*w+j)+3] = byte(255 * (p >> j & 1))
					}
				}
				checkBlendBlocks(t, fmt.Sprintf("%d-pixel patterns, round %d", w, round), w, dst, src)
			}
		}
	})
}

// TestBlendKernelsOnePartial runs every kernel on blocks whose source
// alphas are 0 or 255 but one, at each position of the block in turn,
// which takes each alpha of blendNearSelectAlphas: the SIMD kernels must
// blend such a block, not select it. In blocks of 4 and 8 pixels the
// other alphas take every pattern of 0 and 255, in blocks of 16 pixels 16
// random ones.
func TestBlendKernelsOnePartial(t *testing.T) {
	r := rand.New(rand.NewSource(29))
	withBlendLevels(t, func(t *testing.T) {
		for _, w := range blendBlockWidths {
			patterns := 1 << (w - 1)
			if w == 16 {
				patterns = 16
			}
			n := w * w * patterns * len(blendNearSelectAlphas)
			src, dst := make([]byte, 4*n), make([]byte, 4*n)
			randomBlendPixels(r, src)
			randomBlendPixels(r, dst)
			blk := 0
			for pos := range w {
				for k := range patterns {
					p := k
					if w == 16 {
						p = r.Intn(1 << (w - 1))
					}
					for _, a := range blendNearSelectAlphas {
						for j := range w {
							bit := j
							if j > pos {
								bit = j - 1
							}
							src[4*(blk*w+j)+3] = byte(255 * (p >> bit & 1))
						}
						src[4*(blk*w+pos)+3] = a
						blk++
					}
				}
			}
			checkBlendBlocks(t, fmt.Sprintf("%d-pixel blocks with one partial alpha", w), w, dst, src)
		}
	})
}

// TestBlendKernelsSelectRows runs every kernel on rows of every length
// from 0 to 64 pixels, at every byte offset from 0 to 15 into their
// buffers (the destination at another one), whose source alphas are 0 and
// 255 in runs of 1 to 8 pixels with about one in 16 partial
// (randomSelectRuns): the select-only blocks, those that must blend, and
// the partial last block at every alignment. The destination changes only
// within the source's length, as the Go kernel changes it, and the source
// not at all; rows by guard pages check that no kernel reads or writes
// past them.
func TestBlendKernelsSelectRows(t *testing.T) {
	r := rand.New(rand.NewSource(31))
	withBlendLevels(t, func(t *testing.T) {
		for n := range 65 {
			for off := range 16 {
				doff := (5*off + 3) % 16
				src := make([]byte, 4*n+off+16)
				dst := make([]byte, 4*n+doff+16)
				s, d := src[off:off+4*n], dst[doff:doff+4*n+4]
				randomSelectRuns(r, s, 8, 16)
				randomBlendPixels(r, dst)
				want, srcCopy := bytes.Clone(dst), bytes.Clone(src)
				blendRowNonPremultGo(want[doff:doff+4*n], s)
				blendRowNonPremult(d, s)
				if !bytes.Equal(dst, want) || !bytes.Equal(src, srcCopy) {
					t.Fatalf("%d pixels at byte %d (destination at %d): differ from the Go kernel", n, off, doff)
				}
			}
			for _, atEnd := range []bool{true, false} {
				src := guardedBytes(t, 4*n, atEnd)
				dst := guardedBytes(t, 4*n, atEnd)
				randomSelectRuns(r, src, 8, 16)
				randomBlendPixels(r, dst)
				want := bytes.Clone(dst)
				blendRowNonPremultGo(want, src)
				blendRowNonPremult(dst, src)
				if !bytes.Equal(dst, want) {
					t.Fatalf("%d pixels by a guard page (at end %v): differ", n, atEnd)
				}
			}
		}
	})
}

// TestSetBlendKernelForTest checks the kernel selection that other
// packages' tests use: every name of BlendKernels selects its kernel and
// the restore function brings back the previous one; other names panic,
// "avx512" among them, as there is no AVX-512 kernel (the AVX2 one serves
// that level).
func TestSetBlendKernelForTest(t *testing.T) {
	names := BlendKernels()
	if names[0] != "go" {
		t.Fatalf("BlendKernels() = %v, want go first", names)
	}
	def := blendKernel()
	if def != names[len(names)-1] {
		t.Fatalf("default kernel %s, want the last of %v", def, names)
	}
	t.Logf("%s, cpuinfo.Max %v: kernels %v, default %s", runtime.GOARCH, cpuinfo.Max, names, def)
	for _, k := range names {
		restore := SetBlendKernelForTest(k)
		if got := blendKernel(); got != k {
			t.Errorf("SetBlendKernelForTest(%s): kernel %s", k, got)
		}
		restore()
		if got := blendKernel(); got != def {
			t.Errorf("after restoring %s: kernel %s, want %s", k, got, def)
		}
	}
	for _, name := range []string{"mmx", "avx512"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("SetBlendKernelForTest(%q) did not panic", name)
				}
				if got := blendKernel(); got != def {
					t.Errorf("after the panic of %s: kernel %s, want %s", name, got, def)
				}
			}()
			SetBlendKernelForTest(name)
		}()
	}
}

// FuzzAnimBlendRowMatchesGo runs every blending kernel on a row made from
// the fuzzer's bytes, the first half the source and the second the
// destination, and compares the result with the Go kernel's. Six of the
// seeds have source alphas of 0 and 255 in runs of 1 to 8 pixels, three
// of them with a few partial ones (randomSelectRuns), so that the mutated
// rows often hold blocks that the SIMD kernels select, and blocks that
// one alpha keeps from it.
func FuzzAnimBlendRowMatchesGo(f *testing.F) {
	r := rand.New(rand.NewSource(19))
	for _, n := range []int{1, 15, 16, 17, 33, 64, 100} {
		b := make([]byte, 8*n)
		randomBlendRuns(r, b)
		f.Add(b)
	}
	for _, c := range []struct{ n, partial int }{{8, 0}, {16, 16}, {31, 0}, {64, 8}, {100, 0}, {257, 16}} {
		b := make([]byte, 8*c.n)
		randomSelectRuns(r, b[:4*c.n], 8, c.partial)
		randomBlendPixels(r, b[4*c.n:])
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		n := len(b) / 8
		src := b[:4*n]
		want := bytes.Clone(b[4*n : 8*n])
		blendRowNonPremultGo(want, src)
		for _, k := range BlendKernels() {
			dst := bytes.Clone(b[4*n : 8*n])
			restore := SetBlendKernelForTest(k)
			blendRowNonPremult(dst, src)
			restore()
			if !bytes.Equal(dst, want) {
				for i := 0; ; i += 4 {
					if !bytes.Equal(dst[i:i+4], want[i:i+4]) {
						t.Fatalf("%s, %d pixels: pixel %d (source % x, destination % x) = % x, want % x",
							k, n, i/4, src[i:i+4], b[4*n+i:4*n+i+4], dst[i:i+4], want[i:i+4])
					}
				}
			}
		}
	})
}
