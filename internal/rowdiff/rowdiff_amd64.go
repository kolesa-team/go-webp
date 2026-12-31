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

// topLevel is the highest x86 SIMD level that has a kernel of Lossy.
const topLevel = cpuinfo.AVX512

// level selects the x86 SIMD level of Lossy; the tests lower it to cover
// every level (TestKernelChoice also raises it, but runs no kernel).
// AVX-512 (with BW) is about 40% faster than AVX2 on a row it scans to
// the end, on Zen 5.
var level = min(cpuinfo.Max, topLevel)

// lossySSE41 and lossyAVX2 are Lossy on the n pixels of p and c, for
// limit in [0, maxLimit] (rowdiff_amd64.s): n >= 4 and n >= 8.
//
//go:noescape
func lossySSE41(p, c *byte, n, limit int) (first, last int)

//go:noescape
func lossyAVX2(p, c *byte, n, limit int) (first, last int)

// lossyAVX512 is Lossy on the n >= 1 pixels of p and c, for limit in [0,
// maxLimit] (rowdiff_amd64.s).
//
//go:noescape
func lossyAVX512(p, c *byte, n, limit int) (first, last int)

// lossy is Lossy for 0 <= limit <= maxLimit, with the kernel of the
// highest level that is selected and takes a row of n pixels, so that a
// row too short for a level takes the one below.
func lossy(p, c []byte, limit int) (first, last int) {
	n := len(p) / 4
	switch {
	case runsAVX512(n):
		return lossyAVX512(&p[0], &c[0], n, limit)
	case runsAVX2(n):
		return lossyAVX2(&p[0], &c[0], n, limit)
	case runsSSE41(n):
		return lossySSE41(&p[0], &c[0], n, limit)
	}
	return lossyGo(p, c, limit)
}

// runsAVX512, runsAVX2 and runsSSE41 report whether the kernel of their
// level is selected (level is at least that level) and takes a row of n
// pixels: AVX-512, which loads the pixels after its last whole block with
// a mask, from 1 pixel on, AVX2 from 8 and SSE4.1 from 4. lossy tries
// them from the highest level down. TestKernelChoice checks them,
// TestLossyDispatch the switch of lossy and TestKernelRuns that a kernel
// runs, so that the tests and benchmarks of a level run its kernel.
func runsAVX512(n int) bool { return level >= cpuinfo.AVX512 && n > 0 }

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
