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

import "unsafe"

// Tables and workspace of trellisModesAVX2 (trellis_avx2_amd64.s), the
// AVX2 version of trellisModesAVX512: the same trellises side by side, 8
// blocks per 256-bit register, two registers of 64-bit scores.

// trellisBandY holds the level costs of one band that trellisModesAVX2
// looks up in registers (VPERMD), for the levels 0..4 of the two nodes of
// a position whose level0 is at most 3: entry l of lo0 is
// trellisLevelCost(&costs[band][0], l), entry l of hi0 the same for level
// l+1, and entry 4*(ctx-1)+l of lo12 and hi12 the same with the tables of
// the contexts 1 and 2. The context left by node 1 is never 0, so the
// lookups after node 1 take one register; those after node 0 take two
// (lo0 when the context is 0).
type trellisBandY struct {
	lo0, hi0, lo12, hi12 [8]uint32
}

// trellisTablesY are the tables of trellisModesAVX2 for one coefficient
// type: the level costs of each band and, for each position n, the cost
// of ending the block there (bitCost(0, probas[encBands[n+1]][ctx][0]),
// 0 at n = 15) at index (ctx+7)&7, the index the kernel derives from the
// level that sets the context.
type trellisTablesY struct {
	band [numBands]trellisBandY
	e    [16][8]uint32
}

// trellisCostTables are the trellisTablesY of typeI16AC and typeI4AC,
// refreshed with the level costs (updateTrellisTables), so that the
// kernel does not rebuild them on every call.
type trellisCostTables [2]trellisTablesY

// of returns the tables of the coefficient type ctype (typeI16AC or
// typeI4AC).
func (t *trellisCostTables) of(ctype int) *trellisTablesY {
	if ctype == typeI4AC {
		return &t[1]
	}
	return &t[0]
}

// updateTrellisTables fills p.trellis from p.levelCost and p.coeffs.
func (p *encProba) updateTrellisTables() {
	for _, ctype := range [2]int{typeI16AC, typeI4AC} {
		t := p.trellis.of(ctype)
		costs := &p.levelCost[ctype]
		for b := range t.band {
			bt := &t.band[b]
			*bt = trellisBandY{}
			for l := 0; l < 4; l++ {
				bt.lo0[l] = uint32(trellisLevelCost(&costs[b][0], l))
				bt.hi0[l] = uint32(trellisLevelCost(&costs[b][0], l+1))
				for ctx := 1; ctx < numCtx; ctx++ {
					bt.lo12[4*(ctx-1)+l] = uint32(trellisLevelCost(&costs[b][ctx], l))
					bt.hi12[4*(ctx-1)+l] = uint32(trellisLevelCost(&costs[b][ctx], l+1))
				}
			}
		}
		for n := range t.e {
			t.e[n] = [8]uint32{}
			if n < 15 {
				for ctx := 0; ctx < numCtx; ctx++ {
					t.e[n][(ctx+7)&7] = uint32(bitCost(0, p.coeffs[ctype][encBands[n+1]][ctx][0]))
				}
			}
		}
	}
}

// trellisPosY is what trellisModesAVX2 keeps of one position n of the 8
// trellises of a group for the backtracking, in slot order (see the
// kernel); the masks are -1 (true) or 0.
type trellisPosY struct {
	l0     [8]int32 // level0 (node 0; node 1 has level0+1)
	p0, p1 [8]int32 // the best predecessor of node 0 (node 1) is node 1
	u0, u1 [8]int32 // node 0 (node 1) improved the best end of block
}

// trellisScratchY is the workspace of trellisModesAVX2.
type trellisScratchY struct {
	pos          [16]trellisPosY
	tv           [16][16]int16 // coefficient j of the block in slot s of group g at tv[j][8g+s]
	wv           [16][8]int16  // the levels of position n of a group (slot order)
	gtab         [6][8]uint32  // the costs of a position found by gathers, as trellisBandY (see the kernel)
	lastd        [8]int32      // last position of each slot of the group
	ce0, ce1, nx [8]int32      // the masks of the current position
	lam          [4]int64      // lambda
	lastw        [16]uint16    // last position of each slot (both groups)
	ctx          [16]uint8     // the contexts, at most 2
	first        int64
	lanes        int64
	maxLast      int64 // the largest last position of the group
	g            int64 // 8 * the group
	nz           int64 // the blocks with a non-zero summary
}

// trellisPosConstY are the constants of position n (zigzag order) for
// trellisModesAVX2.
type trellisPosConstY struct {
	w     [4]int64 // rdDistoMult*kWeightTrellis[kZigzag[n]] (VPMULDQ takes the low 32 bits)
	nm1   [8]int32 // n-1
	j     uint32   // kZigzag[n]
	band  uint32   // byte offset of the tables of band encBands[n] in trellisTablesY
	costs uint32   // byte offset of the level costs of that band in trellisArgs.costs
	e     uint32   // byte offset of the end-of-block costs of n in trellisTablesY
}

var trellisConstY = func() (t [16]trellisPosConstY) {
	for n := range t {
		c := &t[n]
		j := kZigzag[n]
		for i := range c.w {
			c.w[i] = rdDistoMult * int64(kWeightTrellis[j])
		}
		for i := range c.nm1 {
			c.nm1[i] = int32(n - 1)
		}
		c.j = uint32(j)
		c.band = uint32(unsafe.Offsetof(trellisTablesY{}.band)) + uint32(encBands[n])*uint32(unsafe.Sizeof(trellisBandY{}))
		c.costs = uint32(encBands[n]) * uint32(unsafe.Sizeof([numCtx]levelCostTable{}))
		c.e = uint32(unsafe.Offsetof(trellisTablesY{}.e)) + uint32(n)*uint32(unsafe.Sizeof([8]uint32{}))
	}
	return
}()

// trellisModesAVX2 is trellisModesAVX512 for the AVX2 level: it runs
// trellisQuantizeBlock on the a.lanes blocks of a (a.lanes in 1..16, 8 at
// a time), sets a.info and returns the blocks with a non-zero summary as a
// bit mask. a.ytab must hold the tables of the coefficient type.
//
//go:noescape
func trellisModesAVX2(a *trellisArgs, w *trellisScratchY) uint32
