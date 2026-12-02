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
	"math"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// trellisArgs are the parameters of trellisModesAVX512: the blocks, which
// share the coefficient type, quantizer, lambda and probabilities of
// trellisQuantizeBlock, each with its own context.
type trellisArgs struct {
	costs  *[numBands][numCtx]levelCostTable // levelCost of the coefficient type
	probas *[numBands][numCtx][numProbas]uint8
	mtx    *matrix
	lambda int64
	first  int64          // first position: 0, or 1 for typeI16AC (position 0 is left alone)
	lanes  int64          // number of blocks, 1..16
	tq     int64          // matrix.trellisTQ
	score0 [8]int64       // initial score of both nodes by context: lambda * (ctx == 0 ? bitCost(1, p0) : 0)
	best0  [8]int64       // initial best score by context: lambda * bitCost(0, p0)
	in     [16]*[16]int16 // the blocks (natural order), dequantized on return
	out    [16]*[16]int16 // their levels (zigzag order)
	ctx    [16]uint8      // the context of each block
	info   [16]uint16     // returned: the trellisQuantizeBlock summary of each block
}

// trellisPos is what trellisModesAVX512 keeps of one position (zigzag
// index n) of its trellises; lane m is block m except in v.
type trellisPos struct {
	v  [16]int32  // in[m][kZigzag[n]], block m in lane 2m (m < 8) or 2(m-8)+1
	l0 [16]uint16 // level0 (the level of node 0; node 1 has level0+1)
	e  [4]uint32  // bitCost(0, probas[encBands[n+1]][ctx][0]) for ctx 0..2; 0 at n = 15
	p0 uint16     // bit m: the best predecessor of node 0 is node 1
	p1 uint16     // the same for node 1
	s  uint16     // bit m: in[m][kZigzag[n]] < 0
	_  [5]uint16
}

// trellisScratch is the workspace of trellisModesAVX512.
type trellisScratch struct {
	pos     [16]trellisPos
	stage   [16][16]int16 // the blocks, then their levels
	deq     [16][16]int16 // the dequantized blocks
	last    [16]int64     // last position of each trellis (-1 beyond lanes)
	bn      [16]int32     // position of the best end of block, -1 if none
	maxLast int64
	first   int64
	lanes   int64
	kvalid  int64 // the lanes in use, dword order
}

// trellisW256 is rdDistoMult*kWeightTrellis, the factors of the distortion
// terms, as int64 for the broadcasts of trellisModesAVX512 (VPMULDQ takes
// their low 32 bits).
var trellisW256 = func() (t [16]int64) {
	for j, w := range kWeightTrellis {
		t[j] = rdDistoMult * int64(w)
	}
	return
}()

// trellisModesAVX512 runs trellisQuantizeBlock on the a.lanes blocks of
// a at once (a.lanes in 1..16, see trellis_amd64.s), sets a.info and
// returns the blocks with a non-zero summary as a bit mask.
//
//go:noescape
func trellisModesAVX512(a *trellisArgs, w *trellisScratch) uint32

// trellisSetup fills the parameters of a that its blocks of type ctype
// share. It reports false (the blocks take trellisQuantizeBlock) below the
// AVX512 level or when the kernel would not be exact: matrices outside
// trellisVecOK and lambdas >= 2^31 (the 64-bit products of the kernel take
// 32-bit factors).
func (it *iterator) trellisSetup(a *trellisArgs, ctype int, mtx *matrix, lambda int) bool {
	if x86Level < cpuinfo.AVX512 || !mtx.trellisOK || lambda < 0 || lambda > math.MaxInt32 {
		return false
	}
	p := &it.enc.proba
	first := 0
	if ctype == typeI16AC {
		first = 1
	}
	a.costs, a.probas, a.mtx = &p.levelCost[ctype], &p.coeffs[ctype], mtx
	a.lambda, a.first, a.tq = int64(lambda), int64(first), int64(mtx.trellisTQ)
	for ctx := 0; ctx < numCtx; ctx++ {
		p0 := p.coeffs[ctype][encBands[first]][ctx][0]
		rate := 0
		if ctx == 0 {
			rate = bitCost(1, p0)
		}
		a.score0[ctx] = rdScoreTrellis(lambda, int64(rate), 0)
		a.best0[ctx] = rdScoreTrellis(lambda, int64(bitCost(0, p0)), 0)
	}
	return true
}

// trellisModes runs trellisModesAVX512 on the 10 intra4 candidates of
// it.i4m when trellisSetup allows it.
func (it *iterator) trellisModes(ctx int, dqm *segmentInfo) (uint32, bool) {
	if x86Level < cpuinfo.AVX512 || uint(ctx) > 2 { // before a is cleared
		return 0, false
	}
	var a trellisArgs
	if !it.trellisSetup(&a, typeI4AC, &dqm.y1, dqm.lambdaTrellisI4) {
		return 0, false
	}
	s := &it.i4m
	a.lanes = numBModes
	for m := 0; m < numBModes; m++ {
		a.in[m], a.out[m], a.ctx[m] = &s.coeffs[m], &s.levels[m], uint8(ctx)
	}
	nz := trellisModesAVX512(&a, &s.tw)
	copy(s.info[:], a.info[:numBModes])
	return nz, true
}

// i16Batch holds the luma of the 4 intra16 candidates of a macroblock,
// transformed and quantized by trellisI16Modes for reconstructI16From.
type i16Batch struct {
	tmp      [numPredModes][16][16]int16 // dequantized coefficients
	dcTmp    [numPredModes][1][16]int16
	dcLev    [numPredModes][1][16]int16
	dcInfo   [numPredModes][1]uint16
	acLevels [numPredModes][16][16]int16
	acInfo   [numPredModes][16]uint16
	nz       [numPredModes]uint32
}

// trellisI16Modes does the transform and quantization part of
// reconstructIntra16 (with trellis) for the 4 intra16 candidates at once,
// into it.i16b, and reports whether it did. The AC blocks of all
// candidates go through trellisModesAVX512 one diagonal of the macroblock
// at a time (blocks x+y = d, up to 16 per call): the context of a block
// depends on its top and left neighbours, which belong to the previous
// diagonal, as in the raster order of reconstructIntra16.
func (it *iterator) trellisI16Modes(dqm *segmentInfo) bool {
	if x86Level < cpuinfo.AVX512 { // before a is cleared
		return false
	}
	var a trellisArgs
	if !it.trellisSetup(&a, typeI16AC, &dqm.y1, dqm.lambdaTrellisI16) {
		return false
	}
	b := &it.i16b
	src := it.yuvIn[yOff:]
	for mode := 0; mode < numPredModes; mode++ {
		fTransformPairs(src, it.yuvP[vp8I16ModeOffsets[mode]:], &tabY16, b.tmp[mode][:])
		fTransformWHT(&b.tmp[mode], &b.dcTmp[mode][0])
		b.nz[mode] = quantizeBlocks(b.dcTmp[mode][:], b.dcLev[mode][:], &dqm.y2, b.dcInfo[mode][:]) << 24
	}
	it.nzToBytes()
	var top, left [numPredModes][4]uint8
	for mode := range top {
		for i := 0; i < 4; i++ {
			top[mode][i], left[mode][i] = uint8(it.topNz[i]), uint8(it.leftNz[i])
		}
	}
	for d := 0; d < 7; d++ {
		x0, x1 := max(0, d-3), min(d, 3)
		l := 0
		for mode := 0; mode < numPredModes; mode++ {
			for x := x0; x <= x1; x++ {
				y := d - x
				n := x + 4*y
				a.in[l], a.out[l] = &b.tmp[mode][n], &b.acLevels[mode][n]
				a.ctx[l] = top[mode][x] + left[mode][y]
				l++
			}
		}
		a.lanes = int64(l)
		trellisModesAVX512(&a, &it.i4m.tw)
		l = 0
		for mode := 0; mode < numPredModes; mode++ {
			for x := x0; x <= x1; x++ {
				y := d - x
				n := x + 4*y
				info := a.info[l]
				v := uint8(b2i(info != 0))
				top[mode][x], left[mode][y] = v, v
				b.acLevels[mode][n][0] = 0
				b.nz[mode] |= uint32(v) << uint(n)
				b.acInfo[mode][n] = info
				l++
			}
		}
	}
	return true
}

// reconstructI16From finishes reconstructIntra16 (withInfo set) for mode
// from what trellisI16Modes left in it.i16b.
func (it *iterator) reconstructI16From(rd *modeScore, yuvOut []byte, mode int) uint32 {
	b := &it.i16b
	mode &= 3
	rd.yDCLevels = b.dcLev[mode][0]
	rd.yDCInfo = b.dcInfo[mode]
	rd.yACLevels = b.acLevels[mode]
	rd.yACInfo = b.acInfo[mode]
	iTransformWHT(&b.dcTmp[mode][0], &b.tmp[mode])
	iTransformPairs(it.yuvP[vp8I16ModeOffsets[mode]:], b.tmp[mode][:], yuvOut, &tabY16)
	return b.nz[mode]
}
