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

//go:build (amd64 || arm64) && !purego

package rowdiff

import (
	"math/rand/v2"
	"testing"
)

// asmKernel is an assembly kernel of Lossy: Lossy on the n pixels at p
// and c, for limit in [0, maxLimit] and n at least the kernel's minimum.
type asmKernel func(p, c *byte, n, limit int) (first, last int)

// kernelLengths returns the row lengths, in pixels, of checkKernel for a
// kernel that takes rows from minN pixels on: every one from minN to
// 300, then those of rowLengths above 300.
func kernelLengths(minN int) []int {
	var ns []int
	for _, n := range rowLengths {
		if n >= minN {
			ns = append(ns, n)
		}
	}
	return ns
}

// checkKernel calls the assembly kernel k directly, without the choice of
// lossy, which sends a row too short for a level to the level below, on
// every row length from minN (kernelLengths), against wantDiff:
//   - random rows (randomRows), under random limits within [0, maxLimit],
//     at byte offsets 0 to 7 into their buffers (p and c at different
//     ones), with 16 pixels before and after each row that differ (p's
//     bytes 0, c's 255), so that a kernel that reads one of them gets
//     another result;
//   - rows that end right before a guard page, or start right after one,
//     random, then equal but for the alpha of their first pixel, of their
//     last, of both or of none, so that the scans run up to the pixels
//     next to the guard page from either side.
func checkKernel(t *testing.T, k asmKernel, minN int) {
	t.Helper()
	r := rand.New(rand.NewPCG(11, uint64(minN)))
	limit := func() int { return min(max(randomLimit(r), 0), maxLimit) }
	const pad = 64 // bytes: 16 pixels
	check := func(p, c []byte, limit int, what string) {
		t.Helper()
		n := len(p) / 4
		wf, wl := wantDiff(p, c, limit)
		if f, l := k(&p[0], &c[0], n, limit); f != wf || l != wl {
			t.Fatalf("%d pixels, %s, limit %d: %d, %d; want %d, %d", n, what, limit, f, l, wf, wl)
		}
	}
	for _, n := range kernelLengths(minN) {
		for off := range 8 {
			co := (off*5 + 3) % 8
			pb, cb := make([]byte, pad+off+4*n+pad), make([]byte, pad+co+4*n+pad)
			for i := range cb {
				cb[i] = 255
			}
			p, c := pb[pad+off:pad+off+4*n], cb[pad+co:pad+co+4*n]
			l := limit()
			randomRows(r, p, c, l)
			check(p, c, l, "padded")
		}
		for _, atEnd := range []bool{true, false} {
			p, c := guardedBytes(t, 4*n, atEnd), guardedBytes(t, 4*n, atEnd)
			l := limit()
			randomRows(r, p, c, l)
			check(p, c, l, "by a guard page")
			for _, ends := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
				copy(c, p)
				if ends[0] {
					c[3]++
				}
				if ends[1] {
					c[4*n-1] += 2
				}
				check(p, c, 0, "by a guard page, equal but for the ends")
			}
		}
	}
}

// probeLimit is a limit under which a kernel and the Go code disagree,
// so that a test can tell which of them lossy ran. The kernels take
// limits up to maxLimit only, and they read the low 16 bits of theirs
// (one word broadcast to every lane: VDUP .H8 on arm64, PSHUFLW or
// VPBROADCASTW on amd64), so they take 1<<16 for 0, while lossyGo
// compares with the whole of it. Lossy clamps the limit, so only lossy
// can be probed.
const probeLimit = 1 << 16

// ranKernel reports whether lossy ran an assembly kernel, and not
// lossyGo, on an opaque row of n pixels whose red channels differ by 1:
// under probeLimit a kernel finds every pixel different (0, n-1) and
// lossyGo none (-1, -1). Any other result fails the test.
func ranKernel(t *testing.T, n int) bool {
	t.Helper()
	p, c := make([]byte, 4*n), make([]byte, 4*n)
	for i := range n {
		p[4*i+3], c[4*i+3] = 255, 255
		c[4*i] = 1
	}
	switch f, l := lossy(p, c, probeLimit); {
	case f == -1 && l == -1:
		return false
	case n > 0 && f == 0 && l == n-1:
		return true
	default:
		t.Fatalf("%d pixels: lossy = %d, %d; want 0, %d from a kernel or -1, -1 from lossyGo", n, f, l, n-1)
		return false
	}
}
