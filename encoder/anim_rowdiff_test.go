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
	"os"
	"slices"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/rowdiff"
)

// pixelsAreSimilar is PixelsAreSimilar on two RGBA pixels, src of the
// previous canvas and dst of the current one: their alphas are equal and
// each color channel differs by at most maxDiff times 255 / alpha (limit
// is 255*maxDiff), so that any two colors under alpha 0 are similar.
// TestRowDiff checks rowdiff.Lossy with it.
func pixelsAreSimilar(src, dst []byte, limit int) bool {
	a := int(dst[3])
	return int(src[3]) == a &&
		absDiff(src[0], dst[0])*a <= limit &&
		absDiff(src[1], dst[1])*a <= limit &&
		absDiff(src[2], dst[2])*a <= limit
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// TestAnimRowDiffKernels runs the tests that pin the lossy rectangles and
// files of the encoder with each kernel of rowdiff.Lossy in turn (the
// other tests use the one the CPU selects): TestRowDiff and libwebp's
// RefineRect and frame sequence vectors, which pin the rectangles, the
// only output that the kernel decides, and without -short the hashes of
// TestAnimationEncoderIdentity and TestAnimationEncoderDeterminism.
func TestAnimRowDiffKernels(t *testing.T) {
	for _, k := range rowdiff.Kernels() {
		t.Run(k, func(t *testing.T) {
			defer rowdiff.SetKernelForTest(k)()
			t.Run("RowDiff", TestRowDiff)
			t.Run("RefineRectVectors", TestRefineRectVectors)
			t.Run("AnimSeqVectors", TestAnimSeqVectors)
			if !testing.Short() {
				t.Run("Identity", TestAnimationEncoderIdentity)
				t.Run("Determinism", TestAnimationEncoderDeterminism)
			}
		})
	}
}

// animBenchDiff sets the kernel of rowdiff.Lossy for the encoder's
// benchmarks to the one ANIM_BENCH_DIFF names (one of rowdiff.Kernels:
// go, and neon, sse41, avx2 or avx512 as the CPU has them; the default
// when unset), so that runs of one binary with "go" and without compare a
// SIMD kernel with the Go one under the same benchmark names. It returns
// the function that restores the kernel.
func animBenchDiff(b *testing.B) (restore func()) {
	k := os.Getenv("ANIM_BENCH_DIFF")
	if k == "" {
		return func() {}
	}
	if !slices.Contains(rowdiff.Kernels(), k) {
		b.Fatalf("ANIM_BENCH_DIFF=%s: not one of %v", k, rowdiff.Kernels())
	}
	return rowdiff.SetKernelForTest(k)
}
