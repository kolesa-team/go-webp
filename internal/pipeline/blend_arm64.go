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

package pipeline

// blendRowNEON blends the n >= 16 pixels of src over those of dst, into
// dst (blend_arm64.s). dst and src must not overlap.
//
//go:noescape
func blendRowNEON(dst, src *byte, n int)

// blendNEON selects the NEON kernel; the tests clear it to run the Go
// one.
var blendNEON = true

// blendRowNonPremult blends the pixels of src over those of dst, into dst,
// as blendRowNonPremultGo does, bit for bit: with NEON from 16 pixels on.
// dst and src must not overlap.
func blendRowNonPremult(dst, src []byte) {
	dst = dst[:len(src)]
	n := len(src) / 4
	if !blendNEON || n < 16 {
		blendRowNonPremultGo(dst, src)
		return
	}
	blendRowNEON(&dst[0], &src[0], n)
}

func blendKernels() []string { return []string{"go", "neon"} }

func blendKernel() string {
	if blendNEON {
		return "neon"
	}
	return "go"
}

func setBlendKernel(name string) {
	switch name {
	case "go":
		blendNEON = false
	case "neon":
		blendNEON = true
	default:
		panic("pipeline: no blend kernel " + name)
	}
}
