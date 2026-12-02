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

package vp8enc

import "unsafe"

// trellisSettings returns the NEON kernels (with trellisModesNEON) and the
// Go reference.
func trellisSettings() []trellisSetting {
	return []trellisSetting{
		{"neon", func() { neonEnabled = true }, true},
		{"go", func() { neonEnabled = false }, false},
	}
}

// restoreTrellisSetting selects the NEON kernels again.
func restoreTrellisSetting() { neonEnabled = true }

// trellisKernels returns trellisModesNEON, which uses all of
// trellisScratch.
func trellisKernels() []trellisKernelAt {
	return []trellisKernelAt{{"neon", func() { neonEnabled = true }, trellisModesNEON, 0, unsafe.Sizeof(trellisScratch{})}}
}
