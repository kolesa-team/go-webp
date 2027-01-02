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

// lossyNEON is Lossy on the n >= 16 pixels of p and c, for limit in [0,
// maxLimit] (rowdiff_arm64.s).
//
//go:noescape
func lossyNEON(p, c *byte, n, limit int) (first, last int)

// neon selects the NEON kernel; the tests clear it to run the Go one.
var neon = true

// lossy is Lossy for 0 <= limit <= maxLimit: with NEON where neonFor
// says so.
func lossy(p, c []byte, limit int) (first, last int) {
	if n := len(p) / 4; neonFor(n) {
		return lossyNEON(&p[0], &c[0], n, limit)
	}
	return lossyGo(p, c, limit)
}

// neonFor reports whether lossy runs the NEON kernel on a row of n
// pixels: when it is selected, from 16 pixels on. TestKernelChoice
// checks it, TestLossyDispatch the code of lossy and TestKernelRuns that
// the kernel runs, so that the tests and benchmarks of the NEON kernel
// run it.
func neonFor(n int) bool { return neon && n >= 16 }

func kernels() []string { return []string{"go", "neon"} }

func kernel() string {
	if neon {
		return "neon"
	}
	return "go"
}

func setKernel(name string) {
	switch name {
	case "go":
		neon = false
	case "neon":
		neon = true
	default:
		panic("rowdiff: no kernel " + name)
	}
}
