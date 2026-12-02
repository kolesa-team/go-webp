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

package vp8enc

import (
	"math/rand"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// trellisSettings returns every kernel level of this machine; the AVX2
// level runs trellisModesAVX2 and the AVX512 level trellisModesAVX512.
func trellisSettings() []trellisSetting {
	var s []trellisSetting
	for _, l := range kernelLevels() {
		s = append(s, trellisSetting{l.String(), atLevel(l), l >= cpuinfo.AVX2})
	}
	return s
}

// atLevel returns a function that selects the kernel level l.
func atLevel(l cpuinfo.Level) func() { return func() { x86Level = l } }

// restoreTrellisSetting selects the default level again.
func restoreTrellisSetting() { x86Level = x86MaxLevel }

// trellisKernels returns the trellis kernels this machine runs, each with
// its level and its part of trellisScratch: y for trellisModesAVX2, the
// fields before y for trellisModesAVX512.
func trellisKernels() []trellisKernelAt {
	var ks []trellisKernelAt
	if x86MaxLevel >= cpuinfo.AVX2 {
		const off = unsafe.Offsetof(trellisScratch{}.y)
		ks = append(ks, trellisKernelAt{cpuinfo.AVX2.String(), atLevel(cpuinfo.AVX2), func(a *trellisArgs, w *trellisScratch) uint32 {
			// Not &w.y: its nil check reads w[0], which
			// TestTrellisKernelGuardPages may put in a guard page.
			return trellisModesAVX2(a, (*trellisScratchY)(unsafe.Add(unsafe.Pointer(w), off)))
		}, off, unsafe.Sizeof(trellisScratchY{})})
	}
	if x86MaxLevel >= cpuinfo.AVX512 {
		ks = append(ks, trellisKernelAt{cpuinfo.AVX512.String(), atLevel(cpuinfo.AVX512), trellisModesAVX512, 0, unsafe.Offsetof(trellisScratch{}.y)})
	}
	return ks
}

func TestTrellisW256(t *testing.T) {
	for i, w := range kWeightTrellis {
		if trellisW256[i] != rdDistoMult*int64(w) {
			t.Fatalf("trellisW256[%d] = %d", i, trellisW256[i])
		}
	}
}

// TestTrellisTablesY checks the tables of trellisModesAVX2 against the
// level costs and probabilities they come from, after calculateLevelCosts,
// read the way the kernel indexes them, and its per-position constants.
func TestTrellisTablesY(t *testing.T) {
	rng := rand.New(rand.NewSource(25))
	p := new(encProba)
	for iter := 0; iter < 50; iter++ {
		randomizeProba(rng, p)
		for _, ctype := range []int{typeI16AC, typeI4AC} {
			tab := p.trellis.of(ctype)
			for b := 0; b < numBands; b++ {
				bt := &tab.band[b]
				for ctx := 0; ctx < numCtx; ctx++ {
					for l := 0; l <= 3; l++ {
						lo, hi := bt.lo0[l], bt.hi0[l]
						if ctx > 0 {
							lo, hi = bt.lo12[4*(ctx-1)+l], bt.hi12[4*(ctx-1)+l]
						}
						table := &p.levelCost[ctype][b][ctx]
						if int64(lo) != trellisLevelCost(table, l) || int64(hi) != trellisLevelCost(table, l+1) {
							t.Fatalf("type %d band %d ctx %d level %d: costs %d %d, want %d %d", ctype, b, ctx, l,
								lo, hi, trellisLevelCost(table, l), trellisLevelCost(table, l+1))
						}
					}
				}
			}
			for n := 0; n < 16; n++ {
				for ctx := 0; ctx < numCtx; ctx++ {
					want := 0
					if n < 15 {
						want = bitCost(0, p.coeffs[ctype][encBands[n+1]][ctx][0])
					}
					if got := tab.e[n][(ctx+7)&7]; got != uint32(want) {
						t.Fatalf("type %d position %d ctx %d: end-of-block cost %d, want %d", ctype, n, ctx, got, want)
					}
				}
			}
		}
	}
	for n, c := range trellisConstY {
		j := kZigzag[n]
		want := trellisPosConstY{j: uint32(j), band: uint32(encBands[n]) * 128, costs: uint32(encBands[n]) * 408, e: 1024 + 32*uint32(n)}
		for i := range want.w {
			want.w[i] = trellisW256[j]
		}
		for i := range want.nm1 {
			want.nm1[i] = int32(n - 1)
		}
		if c != want {
			t.Fatalf("trellisConstY[%d] = %+v, want %+v", n, c, want)
		}
	}
}
