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

// blendMaxLevel is the highest level of blendRowNonPremult on this
// machine: cpuinfo.Max, but at most cpuinfo.AVX2, whose kernel also
// serves the AVX512 level. An AVX-512 kernel, 16 pixels per register,
// made the whole decode of blending animations only 0.3-0.8% faster than
// the AVX2 one on an AMD EPYC 4245P (Zen 5, full-width 512-bit units),
// less than the 1% a level must add over the one below it.
var blendMaxLevel = min(cpuinfo.Max, cpuinfo.AVX2)

// blendLevel selects the x86 SIMD level of blendRowNonPremult; the tests
// lower it to cover every level.
var blendLevel = blendMaxLevel

// blendRowSSE41 and blendRowAVX2 blend the n pixels of src over those of
// dst, into dst (blend_amd64.s): n >= 4 and n >= 8. dst and src must not
// overlap.
//
//go:noescape
func blendRowSSE41(dst, src *byte, n int)

//go:noescape
func blendRowAVX2(dst, src *byte, n int)

// blendRowNonPremult blends the pixels of src over those of dst, into dst,
// as blendRowNonPremultGo does, bit for bit, with the SIMD level of
// blendLevel; rows too short for a level take the one below. dst and src
// must not overlap.
func blendRowNonPremult(dst, src []byte) {
	dst = dst[:len(src)]
	n := len(src) / 4
	switch {
	case blendLevel >= cpuinfo.AVX2 && n >= 8:
		blendRowAVX2(&dst[0], &src[0], n)
	case blendLevel >= cpuinfo.SSE41 && n >= 4:
		blendRowSSE41(&dst[0], &src[0], n)
	default:
		blendRowNonPremultGo(dst, src)
	}
}

// blendLevels returns the levels of blendRowNonPremult on this machine,
// cpuinfo.Go first and blendMaxLevel last.
func blendLevels() []cpuinfo.Level {
	var ls []cpuinfo.Level
	for _, l := range cpuinfo.Levels() {
		if l <= blendMaxLevel {
			ls = append(ls, l)
		}
	}
	return ls
}

func blendKernels() []string {
	var names []string
	for _, l := range blendLevels() {
		names = append(names, l.String())
	}
	return names
}

func blendKernel() string { return blendLevel.String() }

func setBlendKernel(name string) {
	for _, l := range blendLevels() {
		if l.String() == name {
			blendLevel = l
			return
		}
	}
	panic("pipeline: no blend kernel " + name)
}
