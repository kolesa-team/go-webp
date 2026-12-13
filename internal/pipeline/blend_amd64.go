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

package pipeline

import "github.com/kolesa-team/go-webp/v2/internal/cpuinfo"

// blendLevel selects the x86 SIMD level of blendRowNonPremult; the tests
// lower it to cover every level.
var blendLevel = cpuinfo.Max

// blendRowSSE41, blendRowAVX2 and blendRowAVX512 blend the n pixels of src
// over those of dst, into dst (blend_amd64.s): n >= 4, n >= 8 and n >= 1.
// dst and src must not overlap.
//
//go:noescape
func blendRowSSE41(dst, src *byte, n int)

//go:noescape
func blendRowAVX2(dst, src *byte, n int)

//go:noescape
func blendRowAVX512(dst, src *byte, n int)

// blendRowNonPremult blends the pixels of src over those of dst, into dst,
// as blendRowNonPremultGo does, bit for bit, with the SIMD level of
// blendLevel; rows too short for a level take the one below. dst and src
// must not overlap.
func blendRowNonPremult(dst, src []byte) {
	dst = dst[:len(src)]
	n := len(src) / 4
	switch {
	case blendLevel >= cpuinfo.AVX512 && n > 0:
		blendRowAVX512(&dst[0], &src[0], n)
	case blendLevel >= cpuinfo.AVX2 && n >= 8:
		blendRowAVX2(&dst[0], &src[0], n)
	case blendLevel >= cpuinfo.SSE41 && n >= 4:
		blendRowSSE41(&dst[0], &src[0], n)
	default:
		blendRowNonPremultGo(dst, src)
	}
}

func blendKernels() []string {
	var names []string
	for _, l := range cpuinfo.Levels() {
		names = append(names, l.String())
	}
	return names
}

func blendKernel() string { return blendLevel.String() }

func setBlendKernel(name string) {
	for _, l := range cpuinfo.Levels() {
		if l.String() == name {
			blendLevel = l
			return
		}
	}
	panic("pipeline: no blend kernel " + name)
}
