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
	"math/rand"
	"testing"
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

// blendExhaustiveRows returns, for the source alpha sa and destination
// alpha da, rows of 256 pixels with every source channel value c in each
// channel, over destination values derived from c three ways.
func blendExhaustiveRows(src, dst []byte, sa, da byte) {
	for c := range 256 {
		s, d := src[4*c:4*c+4:4*c+4], dst[4*c:4*c+4:4*c+4]
		s[0], s[1], s[2], s[3] = byte(c), byte(c), byte(c), sa
		d[0], d[1], d[2], d[3] = byte(c), 255-byte(c), byte(c*113)+sa+da, da
	}
}

// TestBlendKernelsExhaustive runs every kernel on every pair of source and
// destination alpha, with every source channel value in each channel,
// against the Go kernel; with TestBlendArithmetic, which covers the
// division for every input, it shows the kernels identical to libwebp's
// code. -short takes every fifth destination alpha (and 255).
func TestBlendKernelsExhaustive(t *testing.T) {
	step := 1
	if testing.Short() {
		step = 5
	}
	src, dst, want := make([]byte, 4*256), make([]byte, 4*256), make([]byte, 4*256)
	withBlendLevels(t, func(t *testing.T) {
		for sa := range 256 {
			for da := 0; da < 256; da += step {
				blendExhaustiveRows(src, want, byte(sa), byte(da))
				blendRowNonPremultGo(want, src)
				blendExhaustiveRows(src, dst, byte(sa), byte(da))
				blendRowNonPremult(dst, src)
				if !bytes.Equal(dst, want) {
					for i := 0; ; i += 4 {
						if !bytes.Equal(dst[i:i+4], want[i:i+4]) {
							t.Fatalf("sa %d, da %d, source channel %d: % x, want % x", sa, da, i/4, dst[i:i+4], want[i:i+4])
						}
					}
				}
			}
			if step > 1 && sa < 255 {
				// -short: 255 too, the largest destination alpha.
				blendExhaustiveRows(src, want, byte(sa), 255)
				blendRowNonPremultGo(want, src)
				blendExhaustiveRows(src, dst, byte(sa), 255)
				blendRowNonPremult(dst, src)
				if !bytes.Equal(dst, want) {
					t.Fatalf("sa %d, da 255: differ", sa)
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

// TestSetBlendKernelForTest checks the kernel selection that other
// packages' tests use: every name of BlendKernels selects its kernel and
// the restore function brings back the previous one; other names panic.
func TestSetBlendKernelForTest(t *testing.T) {
	names := BlendKernels()
	if names[0] != "go" {
		t.Fatalf("BlendKernels() = %v, want go first", names)
	}
	def := blendKernel()
	if def != names[len(names)-1] {
		t.Fatalf("default kernel %s, want the last of %v", def, names)
	}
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
	defer func() {
		if recover() == nil {
			t.Error("SetBlendKernelForTest(\"mmx\") did not panic")
		}
		if got := blendKernel(); got != def {
			t.Errorf("after the panic: kernel %s, want %s", got, def)
		}
	}()
	SetBlendKernelForTest("mmx")
}

// FuzzAnimBlendRowMatchesGo runs every blending kernel on a row made from
// the fuzzer's bytes, the first half the source and the second the
// destination, and compares the result with the Go kernel's.
func FuzzAnimBlendRowMatchesGo(f *testing.F) {
	r := rand.New(rand.NewSource(19))
	for _, n := range []int{1, 15, 16, 17, 33, 64, 100} {
		b := make([]byte, 8*n)
		randomBlendRuns(r, b)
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
