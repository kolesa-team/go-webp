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

package vp8lenc

import (
	"math/rand"
	"slices"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// TestCacheCountsExact compares every histogram and cache of the kernel
// with the Go loop.
func TestCacheCountsExact(t *testing.T) {
	if cpuinfo.Max < cpuinfo.SSE41 {
		t.Skip("no SSE4.1")
	}
	rng := rand.New(rand.NewSource(13))
	for i := 0; i < 300; i++ {
		n := 1 + rng.Intn(20000)
		argb := randHashImage(rng, n, 1+rng.Intn(100))
		if rng.Intn(2) == 0 {
			for k := range argb {
				argb[k] &= 0x01030507
			}
		}
		refs := randRefs(rng, n, rng.Intn(4) == 0)
		maxBits := 1 + rng.Intn(maxColorCacheBits)
		hw, lw, cw := newCacheHistos(maxBits)
		cacheCountsRef(argb, refs, maxBits, hw, lw, cw)
		hg, lg, cg := newCacheHistos(maxBits)
		if got := cacheCountsSSE41(&argb[0], n, &refs[0], len(refs), maxBits, hg); got != n {
			t.Fatalf("n %d: kernel covered %d pixels", n, got)
		}
		if hg.red != hw.red || hg.blue != hw.blue || hg.alpha != hw.alpha {
			t.Fatalf("n %d maxBits %d: channel histograms differ", n, maxBits)
		}
		for k := range lw {
			if !slices.Equal(lg[k], lw[k]) || !slices.Equal(cg[k], cw[k]) {
				t.Fatalf("n %d maxBits %d: literal histogram or cache %d differs", n, maxBits, k)
			}
		}
	}
}

func TestCacheCountsRefuses(t *testing.T) {
	if cpuinfo.Max < cpuinfo.SSE41 {
		t.Skip("no SSE4.1")
	}
	argb := make([]uint32, 10)
	for _, refs := range [][]pixOrCopy{
		{mkCopy(1, 11)},
		{mkLiteral(0), mkCopy(1, 9), mkLiteral(0)},
		{mkCopy(1, 0)},
		{mkCopy(1, 4097)},
	} {
		h, _, _ := newCacheHistos(3)
		if got := cacheCountsSSE41(&argb[0], len(argb), &refs[0], len(refs), 3, h); got != -1 {
			t.Errorf("refs %v: got %d, want -1", refs, got)
		}
	}
}
