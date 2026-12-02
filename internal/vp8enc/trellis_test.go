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

package vp8enc

import (
	"math"
	"math/rand"
	"testing"
)

// randomizeProba fills the token probabilities with random values,
// including the extremes 0 and 255, and refreshes the level costs.
func randomizeProba(rng *rand.Rand, p *encProba) {
	p.reset()
	for ty := range p.coeffs {
		for b := range p.coeffs[ty] {
			for c := range p.coeffs[ty][b] {
				for i := range p.coeffs[ty][b][c] {
					switch rng.Intn(5) {
					case 0:
						p.coeffs[ty][b][c][i] = uint8(rng.Intn(3) * 127) // 0, 127, 254
					case 1:
						p.coeffs[ty][b][c][i] = 255
					default:
						p.coeffs[ty][b][c][i] = uint8(1 + rng.Intn(255))
					}
				}
			}
		}
	}
	p.calculateLevelCosts()
}

// checkTrellisModes runs trellisI4Modes on the candidates in it.i4m.coeffs
// and compares the levels, summaries, dequantized coefficients and
// non-zero bits with trellisQuantizeBlock run on each candidate.
func checkTrellisModes(t *testing.T, level string, it *iterator, ctx int, dqm *segmentInfo) {
	t.Helper()
	s := &it.i4m
	coeffs := s.coeffs
	var levels [numBModes][16]int16
	var info [numBModes]uint16
	var nzRef uint32
	in := coeffs
	for m := range in {
		info[m] = it.trellisQuantizeBlock(&in[m], &levels[m], ctx, typeI4AC, &dqm.y1, dqm.lambdaTrellisI4)
		if info[m] != 0 {
			nzRef |= 1 << uint(m)
		}
	}
	for m := range s.levels { // must all be overwritten
		s.info[m] = 0xdead
		for i := range s.levels[m] {
			s.levels[m][i] = int16(0x5a5a + m + i)
		}
	}
	nz := it.trellisI4Modes(ctx, dqm)
	if nz != nzRef || s.coeffs != in || s.levels != levels || s.info != info {
		for m := range in {
			if s.coeffs[m] != in[m] || s.levels[m] != levels[m] || s.info[m] != info[m] {
				t.Fatalf("%s: ctx %d lambda %d q %v: mode %d of %v:\nlevels %v info %#x in %v\nwant   %v info %#x in %v (nz %#x, want %#x)",
					level, ctx, dqm.lambdaTrellisI4, dqm.y1.q, m, coeffs[m],
					s.levels[m], s.info[m], s.coeffs[m], levels[m], info[m], in[m], nz, nzRef)
			}
		}
		t.Fatalf("%s: nz %#x, want %#x", level, nz, nzRef)
	}
}

// TestTrellisModesExact compares the batched intra4 trellis with
// trellisQuantizeBlock on random candidates (every magnitude class up to
// the int16 extremes, sparse and dense, identical candidates), contexts,
// probabilities, the quantizers of every quality index and random ones,
// and lambdas from 1 to beyond the vector kernel's range.
func TestTrellisModesExact(t *testing.T) {
	forEachLevel(t, func(t *testing.T) {
		rng := rand.New(rand.NewSource(5))
		e := new(encoder)
		var it iterator
		it.enc = e
		ms := testMatrices(rng)
		n := vecIters(t, 30000)
		for iter := 0; iter < n; iter++ {
			if iter%300 == 0 {
				randomizeProba(rng, &e.proba)
			}
			var dqm segmentInfo
			if rng.Intn(4) == 0 {
				dqm.y1 = ms[rng.Intn(len(ms))]
			} else {
				q := rng.Intn(128)
				dqm.y1.q[0], dqm.y1.q[1] = uint32(kDcTable[q]), uint32(kAcTable[q])
				expandMatrix(&dqm.y1, 0)
			}
			switch rng.Intn(6) {
			case 0:
				dqm.lambdaTrellisI4 = 1 + rng.Intn(10)
			case 1:
				dqm.lambdaTrellisI4 = 1 + rng.Intn(1<<22)
			case 2:
				dqm.lambdaTrellisI4 = math.MaxInt32 - rng.Intn(2)*rng.Intn(1000)
			case 3: // beyond the kernel's range (64-bit int only)
				dqm.lambdaTrellisI4 = int(min(int64(math.MaxInt32)+1+int64(rng.Intn(1000)), math.MaxInt))
			default:
				q := int(dqm.y1.q[1])
				dqm.lambdaTrellisI4 = max((7*q*q)>>3, 1)
			}
			ctx := rng.Intn(3)
			s := &it.i4m
			kind := rng.Intn(4)
			for m := range s.coeffs {
				c := s.coeffs[m][:]
				switch {
				case kind == 0 && m > 0:
					s.coeffs[m] = s.coeffs[0]
				case kind == 1:
					// small coefficients around the quantizer step
					qs := int(dqm.y1.q[1])
					for i := range c {
						c[i] = 0
						if rng.Intn(3) == 0 {
							c[i] = int16(rng.Intn(4*qs+1) - 2*qs)
						}
					}
				default:
					fillCoeffs(rng, c)
				}
			}
			checkTrellisModes(t, "", &it, ctx, &dqm)
		}
	})
}

// TestTrellisModesLevels sweeps the coefficient magnitudes around the
// limits of the kernels (the largest level of their register lookups: 14
// on arm64, 4 at the AVX2 level and 30 at the AVX512 level on amd64;
// levels 66..68, the clamp of the cost tables; 2046..2048, of the fixed
// costs; the int16 extremes) at each position.
func TestTrellisModesLevels(t *testing.T) {
	forEachLevel(t, func(t *testing.T) {
		rng := rand.New(rand.NewSource(6))
		e := new(encoder)
		var it iterator
		it.enc = e
		randomizeProba(rng, &e.proba)
		for _, q := range []int{0, 1, 10, 60, 127} {
			var dqm segmentInfo
			dqm.y1.q[0], dqm.y1.q[1] = uint32(kDcTable[q]), uint32(kAcTable[q])
			expandMatrix(&dqm.y1, 0)
			dqm.lambdaTrellisI4 = max((7*int(dqm.y1.q[1])*int(dqm.y1.q[1]))>>3, 1)
			qs := int(dqm.y1.q[1])
			var mags []int
			for _, l := range []int{0, 1, 2, 3, 4, 5, 13, 14, 15, 16, 29, 30, 31, 32, 65, 66, 67, 68, 69, 2045, 2046, 2047, 2048, 2049} {
				for d := -qs; d <= qs; d += max(qs/3, 1) {
					mags = append(mags, l*qs+d)
				}
			}
			mags = append(mags, 32767, 32768)
			for _, mag := range mags {
				if mag < 0 || mag > 32768 {
					continue
				}
				s := &it.i4m
				for m := range s.coeffs {
					for i := range s.coeffs[m] {
						v := 0
						if rng.Intn(3) == 0 || i == m%16 {
							v = mag
						}
						if rng.Intn(2) == 0 {
							v = -v
						}
						s.coeffs[m][i] = int16(max(min(v, 32767), -32768))
					}
				}
				checkTrellisModes(t, "", &it, rng.Intn(3), &dqm)
			}
		}
	})
}

func FuzzTrellisModes(f *testing.F) {
	f.Add([]byte{0, 1, 2, 0xff, 0x7f, 0, 0x80, 3, 0, 0, 0, 1}, uint8(0), uint8(40), uint32(2000), int64(1))
	f.Add([]byte{0xff, 0x7f, 0, 0x80, 0x01, 0x80}, uint8(2), uint8(0), uint32(1), int64(2))
	f.Fuzz(func(t *testing.T, data []byte, ctx, q uint8, lambda uint32, seed int64) {
		rng := rand.New(rand.NewSource(seed))
		e := new(encoder)
		var it iterator
		it.enc = e
		randomizeProba(rng, &e.proba)
		var dqm segmentInfo
		qi := int(q) % 128
		dqm.y1.q[0], dqm.y1.q[1] = uint32(kDcTable[qi]), uint32(kAcTable[qi])
		expandMatrix(&dqm.y1, 0)
		dqm.lambdaTrellisI4 = int(lambda)
		s := &it.i4m
		for m := range s.coeffs {
			for i := range s.coeffs[m] {
				k := 2 * (m*16 + i) % max(len(data)&^1, 2)
				if k+1 < len(data) {
					s.coeffs[m][i] = int16(uint16(data[k]) | uint16(data[k+1])<<8)
				}
			}
		}
		coeffs := s.coeffs
		eachLevel(func(level string) {
			s.coeffs = coeffs
			checkTrellisModes(t, level, &it, int(ctx)%3, &dqm)
		})
	})
}

func BenchmarkTrellisModes(b *testing.B) {
	rng := rand.New(rand.NewSource(7))
	e := new(encoder)
	e.proba.reset()
	e.proba.calculateLevelCosts()
	var it iterator
	it.enc = e
	var dqm segmentInfo
	dqm.y1.q[0], dqm.y1.q[1] = uint32(kDcTable[40]), uint32(kAcTable[40])
	expandMatrix(&dqm.y1, 0)
	q := int(dqm.y1.q[1])
	dqm.lambdaTrellisI4 = (7 * q * q) >> 3
	sets := make([][numBModes][16]int16, 256)
	for i := range sets {
		for m := range sets[i] {
			for k := range sets[i][m] {
				if rng.Intn(2) == 0 {
					sets[i][m][k] = int16(rng.Intn(8*q) - 4*q)
				}
			}
		}
	}
	i := 0
	benchLevels(b, "i4", func() {
		it.i4m.coeffs = sets[i&255]
		it.trellisI4Modes(i%3, &dqm)
		i++
	})
}

// TestTrellisI16Modes compares the batched intra16 quantization
// (trellisI16Modes, then reconstructI16From per mode) with
// reconstructIntra16 with trellis on random sources, predictions,
// quantizers, probabilities and neighbour contexts. Builds without the
// vector trellis skip it.
func TestTrellisI16Modes(t *testing.T) {
	forEachLevel(t, func(t *testing.T) {
		rng := rand.New(rand.NewSource(9))
		e := new(encoder)
		e.mbW, e.mbH = 2, 1
		e.mbInfo = make([]mbInfo, 2)
		e.nz = make([]uint32, 3)
		var it iterator
		it.reset(e)
		it.doTrellis = true
		var outA, outB [yuvSize]byte
		for iter := 0; iter < vecIters(t, 3000); iter++ {
			if iter%100 == 0 {
				randomizeProba(rng, &e.proba)
			}
			it.x = rng.Intn(2)
			it.mbIdx = it.x
			seg := rng.Intn(numMBSegments)
			e.mbInfo[it.mbIdx].segment = uint8(seg)
			dqm := &e.dqm[seg]
			q := rng.Intn(128)
			dqm.y1.q[0], dqm.y1.q[1] = uint32(kDcTable[q]), uint32(kAcTable[q])
			expandMatrix(&dqm.y1, 0)
			dqm.y2.q[0], dqm.y2.q[1] = uint32(kDcTable[q])*2, uint32(kAcTable2[q])
			expandMatrix(&dqm.y2, 1)
			dqm.lambdaTrellisI16 = max((int(dqm.y1.q[1])*int(dqm.y1.q[1]))>>2, 1)
			for i := range e.nz {
				e.nz[i] = rng.Uint32()
			}
			fillPixels(rng, it.yuvIn)
			fillPixels(rng, it.yuvP)
			if rng.Intn(3) == 0 { // predictions close to the source
				for i := range it.yuvP {
					it.yuvP[i] = byte(min(max(int(it.yuvIn[i%yuvSize])+rng.Intn(9)-4, 0), 255))
				}
			}
			if !it.trellisI16Modes(dqm) {
				t.Skip("no vector trellis")
			}
			for mode := 0; mode < numPredModes; mode++ {
				var rdA, rdB modeScore
				nzA := it.reconstructI16From(&rdA, outA[:], mode)
				nzB := it.reconstructIntra16(&rdB, outB[:], mode, true)
				if nzA != nzB || rdA.yDCLevels != rdB.yDCLevels || rdA.yACLevels != rdB.yACLevels ||
					rdA.yDCInfo != rdB.yDCInfo || rdA.yACInfo != rdB.yACInfo || outA != outB {
					t.Fatalf("iter %d mode %d (q %d): nz %#x/%#x\nDC %v %v\nwant %v %v\nAC %v %v\nwant %v %v",
						iter, mode, q, nzA, nzB, rdA.yDCLevels, rdA.yDCInfo, rdB.yDCLevels, rdB.yDCInfo,
						rdA.yACLevels, rdA.yACInfo, rdB.yACLevels, rdB.yACInfo)
				}
			}
		}
	})
}
