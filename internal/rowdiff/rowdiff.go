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

// Package rowdiff compares rows of an animation's canvases for the
// encoder's search of the rectangle that a frame changes
// (encoder/anim_rect.go, a port of libwebp 1.6.0's src/mux/anim_encode.c).
// Lossy finds the first and the last pixels of a row that are not similar
// under libwebp's PixelsAreSimilar. On a lossy fade, which scans every
// pixel of the frames it merges, the search spends its time there: about
// 16% of a steady lossy fade frame, in an arm64 profile of the Go code
// before these kernels. So Lossy has SIMD kernels: NEON on arm64, SSE4.1
// and AVX2 on amd64 (an AVX-512 machine runs the AVX2 one). Each one
// gives the results of the Go code, lossyGo, for every input. The other part of the search that shows in
// profiles is the exact compare it starts with, bytes.Equal (memequal) in
// the encoder over the rows that did not change: about 36% of a steady
// lossy sprite frame in the same kind of profile. That compare stays as
// it is.
package rowdiff

// Algorithm adapted from libwebp (BSD-3-Clause): src/mux/anim_encode.c
// (PixelsAreSimilar, ComparePixelsLossy).

// maxLimit is the largest tolerance that can change Lossy's result: a
// color channel differs by at most 255 and is weighed by an alpha of at
// most 255, so a larger limit leaves only the alphas to compare. The
// kernels compare 16-bit products with it.
const maxLimit = 255 * 255

// Lossy returns the indices of the first and the last pixels of the rows
// p, of the previous canvas, and c, of the current one, that are not
// similar, or -1, -1 if every pixel is. Two pixels are similar, as in
// libwebp's PixelsAreSimilar, when their alphas are equal and each color
// channel differs by at most limit/alpha, that is |p-c|*alpha <= limit
// with the alpha of c (libwebp's limit is max_allowed_diff*255). So any
// two colors under alpha 0 are similar, and a negative limit makes every
// pixel differ. The rows hold len(p)/4 pixels of non-premultiplied RGBA,
// red first; bytes after the last whole pixel are not read, and c must be
// at least as long as p.
func Lossy(p, c []byte, limit int) (first, last int) {
	c = c[:len(p)]
	if limit < 0 {
		return lossyGo(p, c, limit)
	}
	return lossy(p, c, min(limit, maxLimit))
}

// lossyGo is Lossy in Go: PixelsAreSimilar written out in its two loops,
// from the start to the first pixel that differs and, if there is one,
// from the end to the last.
func lossyGo(p, c []byte, limit int) (first, last int) {
	n := len(p) / 4
	p, c = p[:4*n], c[:4*n]
	first = -1
	for i := 0; i+4 <= len(p); i += 4 {
		s, d := p[i:i+4:i+4], c[i:i+4:i+4]
		a := int(d[3])
		if int(s[3]) != a || absDiff(s[0], d[0])*a > limit || absDiff(s[1], d[1])*a > limit || absDiff(s[2], d[2])*a > limit {
			first = i / 4
			break
		}
	}
	if first < 0 {
		return -1, -1
	}
	for i := len(p) - 4; i >= 0; i -= 4 {
		s, d := p[i:i+4:i+4], c[i:i+4:i+4]
		a := int(d[3])
		if int(s[3]) != a || absDiff(s[0], d[0])*a > limit || absDiff(s[1], d[1])*a > limit || absDiff(s[2], d[2])*a > limit {
			return first, i / 4
		}
	}
	return first, first // not reached: the pixel first differs
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// Kernels returns the names of the kernels of Lossy that this machine can
// run: "go" first, the default last ("sse41" and "avx2" on amd64, as far
// as the CPU goes; "neon" on arm64; only "go" with the purego tag and on
// other architectures).
func Kernels() []string { return kernels() }

// SetKernelForTest selects the kernel of Lossy named name, one of
// Kernels, and returns a function that restores the previous one, so that
// the tests and benchmarks of other packages can compare the kernels. It
// panics on another name. It must not run while Lossy does.
func SetKernelForTest(name string) (restore func()) {
	prev := kernel()
	setKernel(name)
	return func() { setKernel(prev) }
}
