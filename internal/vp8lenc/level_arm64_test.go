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

//go:build arm64 && !purego

package vp8lenc

import "github.com/kolesa-team/go-webp/v2/internal/cpuinfo"

// The arm64 kernels form one level, which the tests put at cpuinfo.SSE41
// (the first kernel level, the one the differential tests run in full) and
// name "neon".

// testLevels are the kernel levels the tests run: the Go code, then the
// assembly kernels.
func testLevels() []cpuinfo.Level { return []cpuinfo.Level{cpuinfo.Go, cpuinfo.SSE41} }

// kernelLevels are the levels with kernels of their own: both.
func kernelLevels() []cpuinfo.Level { return testLevels() }

// levelName is the name of level l in the tests.
func levelName(l cpuinfo.Level) string {
	if l == cpuinfo.Go {
		return l.String()
	}
	return "neon"
}

// setLevel selects the kernels of level l and returns a function restoring
// the previous selection.
func setLevel(l cpuinfo.Level) (restore func()) {
	old := neonEnabled
	neonEnabled = l != cpuinfo.Go
	return func() { neonEnabled = old }
}

// setPrefetch sets the prefetch distance of the hash chain kernel.
func setPrefetch(pf int) (restore func()) {
	old := hcPrefetch
	hcPrefetch = pf
	return func() { hcPrefetch = old }
}

// setAddRefsMin sets the smallest parse of the addRefs kernel.
func setAddRefsMin(n int) (restore func()) {
	old := addRefsMin
	addRefsMin = n
	return func() { addRefsMin = old }
}

// setLz77ReachMin sets the smallest range of the lz77Reach kernel.
func setLz77ReachMin(m int) (restore func()) {
	old := lz77ReachMin
	lz77ReachMin = m
	return func() { lz77ReachMin = old }
}

// setChunks sets the chunks of the whole-image kernels to n (pixChunk to n
// rounded up to a multiple of 4).
func setChunks(n int) (restore func()) {
	h, r, c, p := hcChunk, refsChunk, cacheChunk, pixChunk
	hcChunk, refsChunk, cacheChunk, pixChunk = n, n, n, (n+3)&^3
	return func() { hcChunk, refsChunk, cacheChunk, pixChunk = h, r, c, p }
}
