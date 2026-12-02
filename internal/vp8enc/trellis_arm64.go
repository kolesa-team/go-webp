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

// trellisRow is what trellisModesNEON needs of the matrix at one position
// (zigzag index n).
type trellisRow struct {
	q, iq uint32 // q[j] and iq[j] with j = kZigzag[n]
	w     uint32 // rdDistoMult * kWeightTrellis[j]
	off   uint32 // the byte offsets of costs[encBands[n]] (low half) and of the end-of-block costs after n in trellisScratch.e (high half)
}

// trellisMatrix is the matrix in the order of the positions, for
// trellisModesNEON.
type trellisMatrix [16]trellisRow

// trnTableBytes is the size of a levelCostTable.
const trnTableBytes = (maxVariableLevel + 1) * 2

func (t *trellisMatrix) prepare(m *matrix) {
	const bandBytes = numCtx * trnTableBytes // costs[band]
	for n := range t {
		j := kZigzag[n]
		e := 8 * uint32(encBands[n+1])
		if n == 15 {
			e = 8 * numBands // no end of block after the last position
		}
		t[n] = trellisRow{m.q[j], m.iq[j], rdDistoMult * uint32(kWeightTrellis[j]), uint32(encBands[n])*bandBytes | e<<16}
	}
}

// trellisCostTables and trellisTablesY are empty: the tables of
// trellisModesAVX2 are amd64's, and trellisModesNEON reads the level costs
// and probabilities of trellisArgs itself.
type (
	trellisCostTables struct{}
	trellisTablesY    struct{}
)

func (*trellisCostTables) of(int) *trellisTablesY { return nil }

func (p *encProba) updateTrellisTables() {}

// trellisRec is what the forward pass of trellisModesNEON records of one
// position for the backtracking, one lane per block of the group.
type trellisRec struct {
	l0 [4]uint32 // level0 (node 1 has level0+1)
	p0 [4]uint32 // -1 where the best predecessor of node 0 is node 1
	p1 [4]uint32 // the same for node 1
}

// trellisScratch is the workspace of trellisModesNEON, which runs the
// blocks in groups of 4 (one per 32-bit lane).
type trellisScratch struct {
	e    [numBands + 1][4]uint16 // bitCost(0, probas[band][ctx][0]) for ctx 0, 1, 2, 2 (band numBands: 0)
	c    [16][4]uint16           // by position: |in|+sharpen of each block of the group, 0 beyond its last position
	s    [16][4]int16            // by position: -1 where the coefficient is negative
	rec  [16]trellisRec
	zz   [16][4]int16 // the levels by position (zigzag order)
	nat  [16][4]int16 // the levels by coefficient index (natural order)
	zero [16]int16    // the input of the lanes beyond a.lanes
}

// trellisModesNEON runs trellisQuantizeBlock on the a.lanes blocks of a,
// 4 at a time (a.lanes in 1..16, a.ctx[m] in 0..2; see trellis_arm64.s),
// sets a.info and returns the blocks with a non-zero summary as a bit
// mask.
//
//go:noescape
func trellisModesNEON(a *trellisArgs, w *trellisScratch) uint32

// trellisKernelOn tells whether trellisKernel may run: with the NEON
// kernels.
func trellisKernelOn() bool { return neonEnabled }

// trellisKernel is trellisModesNEON.
func trellisKernel(a *trellisArgs, w *trellisScratch) uint32 { return trellisModesNEON(a, w) }
