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

//go:build (amd64 || arm64) && (darwin || linux) && !purego

package vp8enc

import (
	"math"
	"math/rand"
	"os"
	"testing"
	"unsafe"
)

// guardSlot is room for one object of size bytes next to a guard page
// (see guarded): end holds exactly size bytes that end at an
// inaccessible page, start holds size+maxSkew bytes that begin right after
// one.
type guardSlot struct{ end, start []byte }

func newGuardSlot(tb testing.TB, size, maxSkew int) guardSlot {
	return guardSlot{guarded(tb, size, 0, true), guarded(tb, size+maxSkew, 0, false)}
}

// TestTrellisKernelGuardPages runs each trellis kernel with everything it
// follows a pointer to next to an inaccessible page: the block and the
// levels of every lane, the cost and probability tables of the
// coefficient type, the tables of trellisModesAVX2 (amd64), the matrix,
// the arguments and the part of the scratch area the kernel uses (the rest
// of trellisScratch lies in the guard pages). Each either ends exactly at
// a guard page or starts right after one, skewed by a random multiple of
// its alignment, so a load past the end of a table (a gather or a memory
// lookup whose clamp is off by one, the 64-byte VPERMI2W loads of the
// AVX-512 kernel or the 32-byte loads of the NEON kernel from the context
// tables) or a block faults instead of reading the memory next to it. The
// results are compared with trellisQuantizeBlock. The kernels' global
// tables (levelFixedCosts, kZigzag, encBands, entropyCost, trellisConstY)
// stay where the linker put them; TestTrellisModesLevels checks their
// clamps.
func TestTrellisKernelGuardPages(t *testing.T) {
	forEachTrellisKernel(t, testTrellisKernelGuardPages)
}

func testTrellisKernelGuardPages(t *testing.T, k trellisKernelAt) {
	// The fields of trellisScratch around the kernel's part must fit in
	// the guard page on either side of its slot.
	ps := uintptr(os.Getpagesize())
	if k.off > ps || unsafe.Sizeof(trellisScratch{})-k.off-k.size > ps {
		t.Fatalf("scratch part [%d, +%d) of %d bytes: the rest does not fit in a %d-byte page",
			k.off, k.size, unsafe.Sizeof(trellisScratch{}), ps)
	}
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
	// The tables of trellisModesAVX2, empty on arm64.
	hasYTab := unsafe.Sizeof(trellisTablesY{}) != 0
	var ytabSlot guardSlot
	if hasYTab {
		ytabSlot = newGuardSlot(t, int(unsafe.Sizeof(trellisTablesY{})), maxSkew)
	}
	mtxSlot := newGuardSlot(t, int(unsafe.Sizeof(matrix{})), maxSkew)
	argSlot := newGuardSlot(t, int(unsafe.Sizeof(trellisArgs{})), maxSkew)
	scratchSlot := newGuardSlot(t, int(k.size), maxSkew)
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
		var ytab *trellisTablesY
		if hasYTab {
			ytab = (*trellisTablesY)(place(ytabSlot, 4))
			*ytab = *e.proba.trellis.of(ctype)
		}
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
		args.costs, args.probas, args.ytab = costs, probas, ytab
		lanes := 1 + rng.Intn(16)
		if rng.Intn(4) == 0 {
			lanes = []int{1, 10, 15, 16}[rng.Intn(4)]
		}
		args.lanes = int64(lanes)
		var ctx [16]int
		for m := 0; m < lanes; m++ {
			fillCoeffs(rng, inRef[m][:])
			if rng.Intn(8) == 0 { // large levels: the memory lookups and their clamps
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
		w := (*trellisScratch)(unsafe.Add(place(scratchSlot, 8), -int(k.off)))

		var nzRef uint32
		var infoRef [16]uint16
		for m := 0; m < lanes; m++ {
			infoRef[m] = it.trellisQuantizeBlock(&inRef[m], &outRef[m], ctx[m], ctype, mtx, lambda)
			if infoRef[m] != 0 {
				nzRef |= 1 << uint(m)
			}
		}
		nz := k.run(a, w)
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
