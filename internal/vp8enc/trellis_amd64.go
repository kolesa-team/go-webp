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

import "github.com/kolesa-team/go-webp/v2/internal/cpuinfo"

// trellisMatrix is empty: the amd64 kernels read the matrix themselves.
type trellisMatrix struct{}

func (*trellisMatrix) prepare(*matrix) {}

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

// trellisScratch is the workspace of the trellis kernels: the fields below
// are trellisModesAVX512's, y is trellisModesAVX2's.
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
	y       trellisScratchY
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

// trellisKernelOn tells whether trellisKernel may run: from the AVX2
// level on.
func trellisKernelOn() bool { return x86Level >= cpuinfo.AVX2 }

// trellisKernel runs the trellis kernel of the level: trellisModesAVX512
// at the AVX512 level, trellisModesAVX2 (on its part of w) at the AVX2
// level.
func trellisKernel(a *trellisArgs, w *trellisScratch) uint32 {
	if x86Level >= cpuinfo.AVX512 {
		return trellisModesAVX512(a, w)
	}
	return trellisModesAVX2(a, &w.y)
}
