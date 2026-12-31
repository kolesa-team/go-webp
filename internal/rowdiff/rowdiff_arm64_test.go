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

package rowdiff

import "testing"

// TestAsmKernels calls the NEON kernel directly (checkKernel), so that it
// is tested even if lossy did not choose it.
func TestAsmKernels(t *testing.T) {
	t.Run("neon", func(t *testing.T) { checkKernel(t, lossyNEON, 16) })
}

// TestKernelChoice checks that lossy runs the NEON kernel on every row of
// 16 pixels or more when it is selected, and on none otherwise, so that
// the tests and benchmarks of the "neon" kernel run it.
func TestKernelChoice(t *testing.T) {
	defer func(on bool) { neon = on }(neon)
	for _, on := range []bool{false, true} {
		neon = on
		for n := range 4100 {
			if got, want := neonFor(n), on && n >= 16; got != want {
				t.Fatalf("neon %v, %d pixels: neonFor = %v, want %v", on, n, got, want)
			}
		}
	}
}

// TestKernelRuns checks at run time that lossy runs the NEON kernel, and
// not the Go code, exactly on the rows of rowLengths of 16 pixels or more
// when "neon" is selected by SetKernelForTest, as the encoder's tests and
// ANIM_BENCH_DIFF select it, and on none when "go" is (ranKernel).
func TestKernelRuns(t *testing.T) {
	for _, k := range Kernels() {
		t.Run(k, func(t *testing.T) {
			defer SetKernelForTest(k)()
			for _, n := range rowLengths {
				if got, want := ranKernel(t, n), k == "neon" && n >= 16; got != want {
					t.Fatalf("%d pixels: kernel ran %v, want %v", n, got, want)
				}
			}
		})
	}
}
