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

import (
	"math"
	"math/rand"
	"testing"
)

// trellisSetting is a kernel setting for the trellis tests: name, how to
// select it, and whether the trellis kernel runs with it.
type trellisSetting struct {
	name   string
	set    func()
	kernel bool
}

// trellisKernelAt is a trellis kernel: its name, how to select it (the
// setting at which trellisSetup accepts blocks), how to run it, and the
// part of trellisScratch it uses: size bytes from offset off.
type trellisKernelAt struct {
	name      string
	set       func()
	run       func(a *trellisArgs, w *trellisScratch) uint32
	off, size uintptr
}

// forEachTrellisKernel runs f as a subtest per trellis kernel of the
// machine (trellisKernels), with the kernel selected.
func forEachTrellisKernel(t *testing.T, f func(t *testing.T, k trellisKernelAt)) {
	t.Helper()
	ks := trellisKernels()
	if len(ks) == 0 {
		t.Skip("no trellis kernel")
	}
	defer restoreTrellisSetting()
	for _, k := range ks {
		k.set()
		t.Run(k.name, func(t *testing.T) { f(t, k) })
	}
}

// TestTrellisModesDispatch checks when the trellis kernel runs: at the
// kernel settings that have it (trellisSettings) with the encoder's
// quantizers and lambdas, not with matrices or lambdas outside its exact
// range, nor at the other settings.
func TestTrellisModesDispatch(t *testing.T) {
	defer restoreTrellisSetting()
	e := new(encoder)
	e.proba.reset()
	e.proba.calculateLevelCosts()
	var it iterator
	it.enc = e
	for q := 0; q < 128; q++ {
		var dqm segmentInfo
		dqm.y1.q[0], dqm.y1.q[1] = uint32(kDcTable[q]), uint32(kAcTable[q])
		expandMatrix(&dqm.y1, 0)
		if !dqm.y1.trellisOK {
			t.Fatalf("q %d: trellisOK not set", q)
		}
		for _, s := range trellisSettings() {
			s.set()
			for _, lambda := range []int{1, (7 * int(dqm.y1.q[1]) * int(dqm.y1.q[1])) >> 3, math.MaxInt32, math.MaxInt32 + 1} {
				dqm.lambdaTrellisI4 = lambda
				_, ok := it.trellisModes(q%3, &dqm)
				if want := s.kernel && lambda <= math.MaxInt32; ok != want {
					t.Fatalf("q %d %s lambda %d: kernel %v, want %v", q, s.name, lambda, ok, want)
				}
			}
		}
	}
	for _, s := range trellisSettings() {
		s.set()
		var a trellisArgs
		var dqm segmentInfo
		dqm.y1.q[0], dqm.y1.q[1] = uint32(kDcTable[40]), uint32(kAcTable[40])
		expandMatrix(&dqm.y1, 0)
		if ok := it.trellisSetup(&a, typeI16AC, &dqm.y1, 1000); ok != s.kernel {
			t.Fatalf("%s: intra16 kernel %v", s.name, ok)
		}
	}
	var m matrix
	for j := range m.q {
		m.q[j] = 1
	}
	expandMatrix(&m, 0)
	if m.trellisOK {
		t.Fatal("trellisOK set with q = 1")
	}
}

// TestTrellisKernelLanes runs each trellis kernel directly on 1 to 16
// blocks of both coefficient types (first position 0 and 1), each with its
// own context, and compares every block with trellisQuantizeBlock; the
// DC position of typeI16AC blocks must be left alone in both arrays. Some
// sets have only small levels (the register lookups of trellisModesAVX2
// at every position), others mix them with large ones.
func TestTrellisKernelLanes(t *testing.T) {
	forEachTrellisKernel(t, testTrellisKernelLanes)
}

func testTrellisKernelLanes(t *testing.T, k trellisKernelAt) {
	rng := rand.New(rand.NewSource(8))
	e := new(encoder)
	var it iterator
	it.enc = e
	var w trellisScratch
	var in, inRef, out, outRef [16][16]int16
	for iter := 0; iter < vecIters(t, 20000); iter++ {
		if iter%200 == 0 {
			randomizeProba(rng, &e.proba)
		}
		var mtx matrix
		q := rng.Intn(128)
		mtx.q[0], mtx.q[1] = uint32(kDcTable[q]), uint32(kAcTable[q])
		expandMatrix(&mtx, rng.Intn(3))
		lambda := 1 + rng.Intn([]int{10, 1000, 100000, math.MaxInt32}[rng.Intn(4)])
		ctype := typeI4AC
		if rng.Intn(2) == 0 {
			ctype = typeI16AC
		}
		var a trellisArgs
		if !it.trellisSetup(&a, ctype, &mtx, lambda) {
			t.Fatalf("q %d lambda %d: no kernel", q, lambda)
		}
		lanes := 1 + rng.Intn(16)
		a.lanes = int64(lanes)
		var ctx, perm [16]int
		small := rng.Intn(3) == 0
		for m := 0; m < 16; m++ {
			fillCoeffs(rng, in[m][:])
			if small || rng.Intn(4) == 0 { // levels up to 4
				qs := int(mtx.q[1])
				for i := range in[m] {
					in[m][i] = int16(rng.Intn(9*qs+1) - 9*qs/2)
				}
			}
			for i := range out[m] {
				out[m][i] = int16(rng.Intn(1000))
			}
			ctx[m], perm[m] = rng.Intn(3), m
		}
		if rng.Intn(4) == 0 { // blocks in any order
			rng.Shuffle(lanes, func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })
		}
		for m := 0; m < lanes; m++ {
			a.in[m], a.out[m], a.ctx[m] = &in[perm[m]], &out[perm[m]], uint8(ctx[m])
		}
		inRef, outRef = in, out
		var nzRef uint32
		var infoRef [16]uint16
		for m := 0; m < lanes; m++ {
			k := perm[m]
			infoRef[m] = it.trellisQuantizeBlock(&inRef[k], &outRef[k], ctx[m], ctype, &mtx, lambda)
			if infoRef[m] != 0 {
				nzRef |= 1 << uint(m)
			}
		}
		nz := k.run(&a, &w)
		if nz != nzRef || in != inRef || out != outRef || !equalPrefix(a.info[:], infoRef[:], lanes) {
			t.Fatalf("iter %d (type %d, %d lanes, q %d, lambda %d, ctx %v): nz %#x/%#x info %v/%v\nin  %v\nwant %v\nout  %v\nwant %v",
				iter, ctype, lanes, q, lambda, ctx[:lanes], nz, nzRef, a.info[:lanes], infoRef[:lanes], in, inRef, out, outRef)
		}
	}
}

func equalPrefix(a, b []uint16, n int) bool {
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestTrellisKernelMatrixLimits runs each trellis kernel with matrices at
// the edges of trellisVecOK, which the encoder's own quantizers (q <= 440,
// sharpen <= 12) never reach: q from 2 to 30000 at each
// position with iq = 2^17/q, sharpen up to 13000, coefficients at the
// int16 extremes and next to multiples of q, and lambdas from 0 to
// 2^31-1. The 32-bit distortion terms of the kernels must stay exact
// there, and the levels above 14 take the memory lookups of the NEON
// kernel.
func TestTrellisKernelMatrixLimits(t *testing.T) {
	forEachTrellisKernel(t, testTrellisKernelMatrixLimits)
}

func testTrellisKernelMatrixLimits(t *testing.T, k trellisKernelAt) {
	rng := rand.New(rand.NewSource(24))
	e := new(encoder)
	var it iterator
	it.enc = e
	var w trellisScratch
	var in, out, inRef, outRef [16][16]int16
	qs := []uint32{2, 3, 4, 5, 7, 8, 100, 1000, 4096, 12345, 29999, 30000}
	sharpens := []uint32{0, 1, 12, 6500, 12999, 13000}
	for iter := 0; iter < vecIters(t, 100000); iter++ {
		if iter%200 == 0 {
			randomizeProba(rng, &e.proba)
		}
		var mtx matrix
		uniform := rng.Intn(2) == 0 // one AC step, as the encoder's matrices
		for j := range mtx.q {
			q := uint32(2 + rng.Intn(29999))
			if rng.Intn(2) == 0 {
				q = qs[rng.Intn(len(qs))]
			}
			if uniform && j > 1 {
				q = mtx.q[1]
			}
			mtx.q[j] = q
			mtx.iq[j] = (1 << qfix) / q
			mtx.bias[j] = rng.Uint32() >> 8
			mtx.sharpen[j] = uint32(rng.Intn(13001))
			if rng.Intn(2) == 0 {
				mtx.sharpen[j] = sharpens[rng.Intn(len(sharpens))]
			}
		}
		mtx.prepareVec()
		if !mtx.trellisOK {
			t.Fatalf("trellisOK not set: q %v sharpen %v", mtx.q, mtx.sharpen)
		}
		lambda := []int{0, 1, rng.Intn(1000), rng.Intn(1 << 20), math.MaxInt32 - rng.Intn(3), rng.Intn(math.MaxInt32)}[rng.Intn(6)]
		ctype := typeI4AC
		if rng.Intn(2) == 0 {
			ctype = typeI16AC
		}
		var a trellisArgs
		if !it.trellisSetup(&a, ctype, &mtx, lambda) {
			t.Fatalf("lambda %d: no kernel", lambda)
		}
		lanes := 1 + rng.Intn(16)
		a.lanes = int64(lanes)
		var ctx [16]int
		for m := 0; m < lanes; m++ {
			for i := range in[m] {
				switch rng.Intn(6) {
				case 0:
					in[m][i] = [4]int16{-32768, 32767, -32767, 0}[rng.Intn(4)]
				case 1: // next to a multiple of q, or of q/2 past it
					q := int(mtx.q[i])
					v := min(rng.Intn(2048)*q+rng.Intn(3)-1-q/2*rng.Intn(2), 32768)
					if rng.Intn(2) == 0 {
						v = -v
					}
					in[m][i] = int16(max(min(v, 32767), -32768))
				case 2:
					in[m][i] = 0
				default:
					in[m][i] = int16(rng.Intn(65536) - 32768)
				}
				out[m][i] = int16(rng.Intn(65536))
			}
			ctx[m] = rng.Intn(3)
			a.in[m], a.out[m], a.ctx[m] = &in[m], &out[m], uint8(ctx[m])
		}
		inRef, outRef = in, out
		var nzRef uint32
		var infoRef [16]uint16
		for m := 0; m < lanes; m++ {
			infoRef[m] = it.trellisQuantizeBlock(&inRef[m], &outRef[m], ctx[m], ctype, &mtx, lambda)
			if infoRef[m] != 0 {
				nzRef |= 1 << uint(m)
			}
		}
		nz := k.run(&a, &w)
		if nz != nzRef || in != inRef || out != outRef || !equalPrefix(a.info[:], infoRef[:], lanes) {
			for m := 0; m < lanes; m++ {
				if in[m] != inRef[m] || out[m] != outRef[m] || a.info[m] != infoRef[m] {
					t.Fatalf("iter %d lane %d (type %d, lambda %d, q %v, sharpen %v):\nin  %v\nwant %v\nout  %v\nwant %v\ninfo %#x, want %#x",
						iter, m, ctype, lambda, mtx.q, mtx.sharpen, in[m], inRef[m], out[m], outRef[m], a.info[m], infoRef[m])
				}
			}
			t.Fatalf("iter %d: nz %#x, want %#x", iter, nz, nzRef)
		}
	}
}

// FuzzTrellisKernel drives each trellis kernel directly in the shapes of
// both callers and beyond: 1 to 16 lanes, both coefficient types (first
// position 0 or 1), a context per lane, the blocks in any order, the
// quantizer of any quality index and lambdas up to 2^31-1. Each block is
// compared with trellisQuantizeBlock.
func FuzzTrellisKernel(f *testing.F) {
	f.Add([]byte{0, 1, 2, 0xff, 0x7f, 0, 0x80, 3, 0, 0, 0, 1}, uint8(10), false, uint32(0), uint8(40), uint32(2000), int64(1))
	f.Add([]byte{0xff, 0x7f, 0, 0x80, 0x01, 0x80}, uint8(16), true, uint32(0x6a5a5a96), uint8(0), uint32(1), int64(2))
	f.Add([]byte{0x10, 0, 0, 0, 0xf0, 0xff, 0x40, 0x01}, uint8(4), true, uint32(0x24), uint8(127), uint32(math.MaxInt32), int64(3))
	f.Fuzz(func(t *testing.T, data []byte, lanes uint8, i16 bool, ctxs uint32, q uint8, lambda uint32, seed int64) {
		ks := trellisKernels()
		if len(ks) == 0 {
			t.Skip("no trellis kernel")
		}
		defer restoreTrellisSetting()
		rng := rand.New(rand.NewSource(seed))
		e := new(encoder)
		var it iterator
		it.enc = e
		randomizeProba(rng, &e.proba)
		var mtx matrix
		qi := int(q) % 128
		mtx.q[0], mtx.q[1] = uint32(kDcTable[qi]), uint32(kAcTable[qi])
		expandMatrix(&mtx, rng.Intn(3))
		ctype := typeI4AC
		if i16 {
			ctype = typeI16AC
		}
		lam := int(lambda & math.MaxInt32)
		ks[0].set()
		var a trellisArgs
		if !it.trellisSetup(&a, ctype, &mtx, lam) {
			t.Fatalf("q %d lambda %d: no kernel", qi, lam)
		}
		n := 1 + int(lanes)%16
		a.lanes = int64(n)
		var in, out [16][16]int16
		for m := range in {
			for i := range in[m] {
				k := 2 * (m*16 + i) % max(len(data)&^1, 2)
				if k+1 < len(data) {
					in[m][i] = int16(uint16(data[k]) | uint16(data[k+1])<<8)
				}
				out[m][i] = int16(rng.Intn(65536))
			}
		}
		perm := rng.Perm(16)
		var ctx [16]int
		for m := 0; m < n; m++ {
			ctx[m] = int(ctxs>>(2*m)&3) % 3
			a.in[m], a.out[m], a.ctx[m] = &in[perm[m]], &out[perm[m]], uint8(ctx[m])
		}
		in0, out0 := in, out
		inRef, outRef := in, out
		var nzRef uint32
		var infoRef [16]uint16
		for m := 0; m < n; m++ {
			k := perm[m]
			infoRef[m] = it.trellisQuantizeBlock(&inRef[k], &outRef[k], ctx[m], ctype, &mtx, lam)
			if infoRef[m] != 0 {
				nzRef |= 1 << uint(m)
			}
		}
		var w trellisScratch
		for _, k := range ks {
			in, out = in0, out0
			a.info = [16]uint16{}
			nz := k.run(&a, &w)
			if nz != nzRef || in != inRef || out != outRef || !equalPrefix(a.info[:], infoRef[:], n) {
				t.Fatalf("%s: type %d, %d lanes, q %d, lambda %d, ctx %v: nz %#x/%#x info %v/%v\nin  %v\nwant %v\nout  %v\nwant %v",
					k.name, ctype, n, qi, lam, ctx[:n], nz, nzRef, a.info[:n], infoRef[:n], in, inRef, out, outRef)
			}
		}
	})
}
