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

// blendRowNonPremult blends the pixels of src over those of dst, into dst;
// see blendRowNonPremultGo. The SIMD kernels go here, selected by
// blendLevel.
func blendRowNonPremult(dst, src []byte) {
	blendRowNonPremultGo(dst, src)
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
