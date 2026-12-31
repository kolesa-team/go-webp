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

//go:build amd64 && !purego

package rowdiff

import "github.com/kolesa-team/go-webp/v2/internal/cpuinfo"

// topLevel is the highest x86 SIMD level that has a kernel of Lossy. The
// AVX2 kernel also serves the AVX512 level: an AVX-512 kernel, 16 pixels
// per register, made the whole encode of a lossy fade only 0.3-0.7%
// faster than the AVX2 one on an AMD EPYC 4245P (Zen 5, full-width
// 512-bit units), less than the 1% a level must add over the one below
// it, although it took about 40% less time on a row it scans to the end.
// TestKernelsAMD64 pins it.
const topLevel = cpuinfo.AVX2

// level selects the x86 SIMD level of Lossy; the tests lower it to cover
// every level (TestKernelChoice also raises it, but runs no kernel).
var level = min(cpuinfo.Max, topLevel)

// lossySSE41 and lossyAVX2 are Lossy on the n pixels of p and c, for
// limit in [0, maxLimit] (rowdiff_amd64.s): n >= 4 and n >= 8.
//
//go:noescape
func lossySSE41(p, c *byte, n, limit int) (first, last int)

//go:noescape
func lossyAVX2(p, c *byte, n, limit int) (first, last int)

// lossy is Lossy for 0 <= limit <= maxLimit, with the kernel of the
// highest level that is selected and takes a row of n pixels, so that a
// row too short for a level takes the one below.
func lossy(p, c []byte, limit int) (first, last int) {
	n := len(p) / 4
	switch {
	case runsAVX2(n):
		return lossyAVX2(&p[0], &c[0], n, limit)
	case runsSSE41(n):
		return lossySSE41(&p[0], &c[0], n, limit)
	}
	return lossyGo(p, c, limit)
}

// runsAVX2 and runsSSE41 report whether the kernel of their level is
// selected (level is at least that level) and takes a row of n pixels:
// AVX2 from 8 pixels on and SSE4.1 from 4. lossy tries them from the
// higher level down. TestKernelChoice checks them, TestLossyDispatch the
// switch of lossy and TestKernelRuns that a kernel runs, so that the
// tests and benchmarks of a level run its kernel.
func runsAVX2(n int) bool { return level >= cpuinfo.AVX2 && n >= 8 }

func runsSSE41(n int) bool { return level >= cpuinfo.SSE41 && n >= 4 }

func kernels() []string {
	var names []string
	for _, l := range cpuinfo.Levels() {
		if l <= topLevel {
			names = append(names, l.String())
		}
	}
	return names
}

func kernel() string { return level.String() }

func setKernel(name string) {
	for _, l := range cpuinfo.Levels() {
		if l <= topLevel && l.String() == name {
			level = l
			return
		}
	}
	panic("rowdiff: no kernel " + name)
}
