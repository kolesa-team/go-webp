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

package rowdiff

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// benchLimit is the tolerance at quality 75 (max_diff 5), the default
// of the lossy encoder.
const benchLimit = 5 * 255

// benchRows returns the rows of BenchmarkLossy of kind, n pixels each,
// with the result Lossy must give:
//   - similar: opaque pixels whose channels differ by up to the
//     tolerance, as in a fade that merges (the whole row is scanned);
//   - equal: the same pixels (the whole row is scanned);
//   - translucent: alphas 1 to 254, the channels within the tolerance of
//     the alpha (the whole row is scanned);
//   - ends: the first and the last pixels differ (each scan stops at
//     once);
//   - middle: only the pixel in the middle differs (each scan goes
//     through half of the row).
func benchRows(kind string, n int) (p, c []byte, first, last int) {
	r := rand.New(rand.NewPCG(uint64(n), 11))
	p, c = make([]byte, 4*n), make([]byte, 4*n)
	for i := range p {
		p[i] = byte(r.IntN(256))
	}
	for i := 3; i < len(p); i += 4 {
		p[i] = 255
		if kind == "translucent" {
			p[i] = byte(1 + r.IntN(254))
		}
	}
	copy(c, p)
	first, last = -1, -1
	switch kind {
	case "similar", "translucent":
		for i := 0; i < len(p); i += 4 {
			for o := range 3 {
				setChannel(r, p[i:i+4], c[i:i+4], o, r.IntN(tolerance(p[i+3], benchLimit)+1), r.IntN(2) == 0)
			}
		}
	case "ends":
		c[3]--
		c[4*n-1]--
		first, last = 0, n-1
	case "middle":
		c[4*(n/2)+3]--
		first, last = n/2, n/2
	}
	return p, c, first, last
}

// BenchmarkLossy times Lossy at every kernel on rows of 7 to 4096
// pixels (1000 leaves a tail after the blocks of 16) of the kinds of
// benchRows, at quality 75's tolerance. The
// throughput counts the bytes of both rows; benchstat -col /kernel
// compares the kernels.
func BenchmarkLossy(b *testing.B) {
	for _, kind := range []string{"similar", "equal", "translucent", "ends", "middle"} {
		for _, n := range []int{7, 16, 64, 256, 1000, 4096} {
			p, c, wf, wl := benchRows(kind, n)
			for _, k := range Kernels() {
				b.Run(fmt.Sprintf("%s/%d/kernel=%s", kind, n, k), func(b *testing.B) {
					defer SetKernelForTest(k)()
					b.SetBytes(int64(8 * n))
					for b.Loop() {
						if f, l := Lossy(p, c, benchLimit); f != wf || l != wl {
							b.Fatalf("Lossy = %d, %d; want %d, %d", f, l, wf, wl)
						}
					}
				})
			}
		}
	}
}
