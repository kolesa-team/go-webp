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

package vp8enc

import "math"

// The driver of the vector trellis quantization (method 6), shared by the
// AVX-512 and AVX2 kernels (trellis_amd64.s, trellis_avx2_amd64.s) and the
// NEON one (trellis_arm64.s): each runs trellisQuantizeBlock on up to 16
// blocks per call, 16, 8 or 4 of them side by side (one block per lane),
// through trellisKernel, and each needs trellisKernelOn and its own part
// of trellisScratch.

// trellisArgs are the parameters of the trellis kernel: the blocks, which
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
	ctx    [16]uint8      // the context of each block, 0..2
	info   [16]uint16     // returned: the trellisQuantizeBlock summary of each block

	ytab *trellisTablesY // the cost tables of trellisModesAVX2 for the coefficient type (nil on arm64)
}

// trellisSetup fills the parameters of a that its blocks of type ctype
// (typeI4AC or typeI16AC) share. It reports false (the blocks take
// trellisQuantizeBlock) when there is no trellis kernel at the current
// level or when the kernel would not be exact: matrices outside
// trellisVecOK and lambdas >= 2^31 (the 64-bit products of the kernels
// take 32-bit factors).
func (it *iterator) trellisSetup(a *trellisArgs, ctype int, mtx *matrix, lambda int) bool {
	if !trellisKernelOn() || !mtx.trellisOK || lambda < 0 || lambda > math.MaxInt32 {
		return false
	}
	p := &it.enc.proba
	first := 0
	if ctype == typeI16AC {
		first = 1
	}
	a.costs, a.probas, a.mtx = &p.levelCost[ctype], &p.coeffs[ctype], mtx
	a.ytab = p.trellis.of(ctype)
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

// trellisModes runs the trellis kernel on the 10 intra4 candidates of
// it.i4m when trellisSetup allows it.
func (it *iterator) trellisModes(ctx int, dqm *segmentInfo) (uint32, bool) {
	if !trellisKernelOn() || uint(ctx) > 2 { // before a is cleared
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
	nz := trellisKernel(&a, &s.tw)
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
// candidates go through the trellis kernel one diagonal of the macroblock
// at a time (blocks x+y = d, up to 16 per call): the context of a block
// depends on its top and left neighbours, which belong to the previous
// diagonal, as in the raster order of reconstructIntra16.
func (it *iterator) trellisI16Modes(dqm *segmentInfo) bool {
	if !trellisKernelOn() { // before a is cleared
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
		trellisKernel(&a, &it.i4m.tw)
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
