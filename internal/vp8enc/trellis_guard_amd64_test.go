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

//go:build (darwin || linux) && !purego

package vp8enc

import (
	"math"
	"math/rand"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// guardSlot is room for one object of size bytes next to a guard page
// (see guarded): end holds exactly size bytes that end at an
// inaccessible page, start holds size+maxSkew bytes that begin right after
// one.
type guardSlot struct{ end, start []byte }

func newGuardSlot(tb testing.TB, size, maxSkew int) guardSlot {
	return guardSlot{guarded(tb, size, 0, true), guarded(tb, size+maxSkew, 0, false)}
}

// TestTrellisKernelGuardPages runs trellisModesAVX512 with everything it
// follows a pointer to next to an inaccessible page: the block and the
// levels of every lane, the cost and probability tables of the
// coefficient type, the matrix, the arguments and the scratch area. Each
// either ends exactly at a guard page or starts right after one, skewed
// by a random multiple of its alignment, so a load past the end of a
// table (a gather whose clamp is off by one, the 64-byte VPERMI2W loads of
// the context tables) or a block faults instead of reading the memory next
// to it. The results are compared with trellisQuantizeBlock. The kernel's
// global tables (levelFixedCosts, kZigzag, encBands, entropyCost) stay
// where the linker put them; TestTrellisModesLevels checks their clamps.
func TestTrellisKernelGuardPages(t *testing.T) {
	if x86MaxLevel < cpuinfo.AVX512 {
		t.Skip("no AVX512 level")
	}
	defer func() { x86Level = x86MaxLevel }()
	x86Level = cpuinfo.AVX512
	rng := rand.New(rand.NewSource(23))
	e := new(encoder)
	var it iterator
	it.enc = e

	const maxSkew = 64
	var inSlot, outSlot [16]guardSlot
	for m := range inSlot {
		inSlot[m] = newGuardSlot(t, 32, maxSkew)
		outSlot[m] = newGuardSlot(t, 32, maxSkew)
	}
	costSlot := newGuardSlot(t, int(unsafe.Sizeof([numBands][numCtx]levelCostTable{})), maxSkew)
	probaSlot := newGuardSlot(t, int(unsafe.Sizeof([numBands][numCtx][numProbas]uint8{})), maxSkew)
	mtxSlot := newGuardSlot(t, int(unsafe.Sizeof(matrix{})), maxSkew)
	argSlot := newGuardSlot(t, int(unsafe.Sizeof(trellisArgs{})), maxSkew)
	scratchSlot := newGuardSlot(t, int(unsafe.Sizeof(trellisScratch{})), maxSkew)
	// place picks the end of the slot or its start, skewed by a random
	// multiple of align half of the time.
	place := func(s guardSlot, align int) unsafe.Pointer {
		if rng.Intn(2) == 0 {
			return unsafe.Pointer(unsafe.SliceData(s.end))
		}
		k := 0
		if rng.Intn(2) == 0 {
			k = align * rng.Intn(maxSkew/align)
		}
		return unsafe.Pointer(&s.start[k])
	}

	var inRef, outRef [16][16]int16
	for iter := 0; iter < vecIters(t, 40000); iter++ {
		if iter%100 == 0 {
			randomizeProba(rng, &e.proba)
		}
		ctype := typeI4AC
		if rng.Intn(2) == 0 {
			ctype = typeI16AC
		}
		costs := (*[numBands][numCtx]levelCostTable)(place(costSlot, 2))
		*costs = e.proba.levelCost[ctype]
		probas := (*[numBands][numCtx][numProbas]uint8)(place(probaSlot, 1))
		*probas = e.proba.coeffs[ctype]
		mtx := (*matrix)(place(mtxSlot, 4))
		*mtx = matrix{}
		q := rng.Intn(128)
		mtx.q[0], mtx.q[1] = uint32(kDcTable[q]), uint32(kAcTable[q])
		expandMatrix(mtx, rng.Intn(3))
		lambda := 1 + rng.Intn([]int{10, 1000, 100000, math.MaxInt32}[rng.Intn(4)])
		var args trellisArgs
		if !it.trellisSetup(&args, ctype, mtx, lambda) {
			t.Fatalf("q %d lambda %d: no kernel", q, lambda)
		}
		args.costs, args.probas = costs, probas
		lanes := 1 + rng.Intn(16)
		if rng.Intn(4) == 0 {
			lanes = []int{1, 10, 15, 16}[rng.Intn(4)]
		}
		args.lanes = int64(lanes)
		var ctx [16]int
		for m := 0; m < lanes; m++ {
			fillCoeffs(rng, inRef[m][:])
			if rng.Intn(8) == 0 { // large levels: the gathers and their clamps
				for i := range inRef[m] {
					inRef[m][i] = int16(rng.Intn(65536) - 32768)
				}
			}
			for i := range outRef[m] {
				outRef[m][i] = int16(rng.Intn(65536))
			}
			in := (*[16]int16)(place(inSlot[m], 2))
			out := (*[16]int16)(place(outSlot[m], 2))
			*in, *out = inRef[m], outRef[m]
			ctx[m] = rng.Intn(3)
			args.in[m], args.out[m], args.ctx[m] = in, out, uint8(ctx[m])
		}
		a := (*trellisArgs)(place(argSlot, 8))
		*a = args
		w := (*trellisScratch)(place(scratchSlot, 8))

		var nzRef uint32
		var infoRef [16]uint16
		for m := 0; m < lanes; m++ {
			infoRef[m] = it.trellisQuantizeBlock(&inRef[m], &outRef[m], ctx[m], ctype, mtx, lambda)
			if infoRef[m] != 0 {
				nzRef |= 1 << uint(m)
			}
		}
		nz := trellisModesAVX512(a, w)
		if nz != nzRef {
			t.Fatalf("iter %d (type %d, %d lanes, q %d, lambda %d): nz %#x, want %#x", iter, ctype, lanes, q, lambda, nz, nzRef)
		}
		for m := 0; m < lanes; m++ {
			if *a.in[m] != inRef[m] || *a.out[m] != outRef[m] || a.info[m] != infoRef[m] {
				t.Fatalf("iter %d lane %d (type %d, %d lanes, q %d, lambda %d, ctx %d):\nin  %v\nwant %v\nout  %v\nwant %v\ninfo %#x, want %#x",
					iter, m, ctype, lanes, q, lambda, ctx[m], *a.in[m], inRef[m], *a.out[m], outRef[m], a.info[m], infoRef[m])
			}
		}
	}
}
