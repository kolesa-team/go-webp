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

package vp8lenc

import (
	"math"
	"slices"
)

// Assembly implementations of the kernel entry points on arm64, written in
// dsp_arm64.s, and Go bindings of the others. As on amd64 (dsp_amd64.go),
// the wrappers check every bound before calling the assembly, which then
// reads and writes exactly the elements the Go reference touches, and the
// kernels are bit-exact with the Go reference, so the encoded bytes do not
// depend on the arm64 CPU or on the purego tag.
//
// Bit-exact means with the Go reference as the arm64 compiler builds it:
// that compiler fuses the streak term of the population cost,
// entropy -= slog2(v) * float64(streak), into one FMSUBD, so popStatsNEON
// does too. The amd64 compiler does not fuse it, so the two architectures
// can compute cost estimates that differ in the last bit (as v2.0.3 did in
// pure Go), and identical bytes on arm64 and amd64 are not guaranteed by
// construction. Should a later compiler stop fusing, the differential
// tests fail instead of the output changing unnoticed.

// neonEnabled selects the assembly kernels. The tests clear it to run the
// Go references in the same binary.
var neonEnabled = true

// The kernels that walk a whole image or parse are called on chunks of it,
// each through a Go function that is not inlined, so that a stop-the-world
// of the process does not wait for a whole-image call (see hcChunk in
// dsp_amd64.go). (Variables for the tests.)
var (
	// hcChunk is the most positions one hcRunNEON call searches.
	hcChunk = 1024
	// cacheChunk is the most references one cacheCountsNEON call counts
	// (a copy inserts up to 4096 pixels into every cache).
	cacheChunk = 256
	// refsChunk is the most references one call of rleNEON, addRefsNEON,
	// addTileRefsNEON or writeImageDataNEON takes.
	refsChunk = 4096
	// pixChunk is the most pixels one subtractGreenNEON call transforms (a
	// multiple of 4).
	pixChunk = 1 << 16
)

// hcRunChunk is hcRunNEON behind a preemption point (see hcChunk).
//
//go:noinline
func hcRunChunk(s *hcSearcher, hi, lo, stop int, marks *uint64) (last, next int) {
	return hcRunNEON(s, hi, lo, stop, marks, hcPrefetch)
}

//go:noescape
func hcRunNEON(s *hcSearcher, hi, lo, stop int, marks *uint64, pf int) (last, next int)

// hcPrefetch is how many searches ahead hcRunNEON prefetches the first
// node of the hash chain (a variable for the benchmarks; 0: none). None:
// unlike on amd64, the prefetch does not pay on arm64 (Apple M5, the
// 960x1280 photo: level 0 5.75 -> 6.55 ms with 4, 8 or 16 searches ahead,
// level 6 unchanged within 1%).
var hcPrefetch = 0

// run is runGo: the kernel runs the same searches and extensions, without
// bound checks, with the match lengths compared 4 pixels at a time (two
// 16-byte load pairs and an exclusive or), and can prefetch the first
// chain node of the search hcPrefetch positions below.
//
// The kernel trusts the chain (buildChain): every link from a position is
// -1 or a lower position, as are the links of the positions it searches.
func (s *hcSearcher) run(hi, lo, stop int, marks []uint64) (last, next int) {
	if neonEnabled && stop >= 1 && hi <= s.size-2 && s.size >= 2 {
		// Every access is below size: positions and links are below hi.
		_ = s.argb[s.size-1]
		_ = s.chain[s.size-1]
		_ = s.ol[s.size-1]
		var m *uint64
		if marks != nil && hi >= stop {
			_ = marks[hi>>6]
			m = &marks[0]
		}
		// The searches from hi down to stop, at most hcChunk per call (each
		// call searches at least its first position).
		next = hi
		for next >= stop {
			last, next = hcRunChunk(s, next, lo, max(stop, next-hcChunk+1), m)
		}
		return last, next
	}
	return s.runGo(hi, lo, stop, marks)
}

//go:noescape
func predictRowNEON(mode int, cur, up, out *uint32, n int)

// predictRow is predictRowGo, 4 pixels per step (rows of at least 4
// pixels).
func predictRow(mode int, cur, up []uint32, x0, x1 int, out []uint32) {
	n := x1 - x0
	if neonEnabled && n >= 4 && x0 >= 1 && uint(mode) < numPredModes {
		// The kernel reads cur[x0-1:x1] and up[x0-1:x1+1], and writes
		// out[:n].
		_ = up[x1]
		_ = cur[x1-1]
		out = out[:n]
		predictRowNEON(mode, &cur[x0], &up[x0], &out[0], n)
		return
	}
	predictRowGo(mode, cur, up, x0, x1, out)
}

//go:noescape
func combinedShannonEntropyNEON(x, y *[256]int32, acc *accEntropy) float64

// combinedShannonEntropy is combinedShannonEntropyGo: the kernel visits
// only the non-zero bins of x (a bit mask built 16 bins at a time) instead
// of branching on every bin, and adds the same terms in the same order.
func combinedShannonEntropy(x, y *[256]int32, acc *accEntropy) float64 {
	if neonEnabled {
		return combinedShannonEntropyNEON(x, y, acc)
	}
	return combinedShannonEntropyGo(x, y, acc)
}

//go:noescape
func popStatsNEON(a, b *uint32, n int, st *popStats)

// combinedPopulationCost is combinedPopulationCostGo: the kernel finds the
// ends of the streaks of a+b 16 bins at a time (a bit mask) and updates the
// statistics of each streak without branches, with the floating-point
// operations of the Go code in its order; the cost is then computed from
// the statistics as in the Go code.
func combinedPopulationCost(a, b []uint32) float64 {
	n := len(a)
	if neonEnabled && n > 16 && n < 1<<16 {
		b = b[:n]
		var st popStats
		popStatsNEON(&a[0], &b[0], n, &st)
		st.e.entropy += slog2(st.e.sum)
		return st.e.refine() + st.s.finalHuffmanCost()
	}
	return combinedPopulationCostGo(a, b)
}

// zeroPop is the second operand of popStatsNEON for populationCost: zeros
// as long as the longest population (the literal histogram with the
// largest color cache). Never written.
var zeroPop [numLiteralCodes + numLengthCodes + 1<<maxColorCacheBits]uint32

// populationCost is populationCostGo, which is combinedPopulationCostGo
// with a zero second operand: the same kernel with zeroPop as that operand
// (pop[i]+0 == pop[i]), so the statistics and the cost are those of the Go
// code.
func populationCost(pop []uint32) float64 {
	n := len(pop)
	if neonEnabled && n > 16 && n <= len(zeroPop) {
		var st popStats
		popStatsNEON(&pop[0], &zeroPop[0], n, &st)
		st.e.entropy += slog2(st.e.sum)
		return st.e.refine() + st.s.finalHuffmanCost()
	}
	return populationCostGo(pop)
}

//go:noescape
func accEntropyInitNEON(h *[256]int32, a *accEntropy)

// init is initGo: the kernel adds up the bins with vector adds, stores
// zeros for the zero bins and visits only the non-zero ones (a bit mask
// built 16 bins at a time), whose terms it adds to the total in the order
// of the Go code. The skipped terms of the Go code are slog2(0) = +0, and
// x + (+0) == x for every total it can reach (a sum of non-negative terms
// from +0, never -0), so the total is bit-identical.
func (a *accEntropy) init(h *[256]int32) {
	if neonEnabled {
		accEntropyInitNEON(h, a)
		return
	}
	a.initGo(h)
}

//go:noescape
func subtractGreenNEON(p *uint32, n int)

// subtractGreen is subtractGreenGo: the kernel transforms the pixels 16
// then 4 at a time, as many as fill whole blocks of 4; the Go code
// transforms the rest. (The transform is not idempotent, so the last block
// cannot overlap pixels already transformed.)
func subtractGreen(p []uint32) {
	m := 0
	if neonEnabled {
		m = len(p) &^ 3
	}
	// (pixChunk pixels per call at most, see hcChunk.)
	for i := 0; i < m; i += pixChunk {
		subtractGreenChunk(&p[i], min(m-i, pixChunk))
	}
	subtractGreenGo(p[m:])
}

// subtractGreenChunk is subtractGreenNEON (n a multiple of 4) behind a
// preemption point (see hcChunk).
//
//go:noinline
func subtractGreenChunk(p *uint32, n int) { subtractGreenNEON(p, n) }

//go:noescape
func cacheCountsNEON(argb *uint32, npix int, refs *pixOrCopy, nrefs, maxBits int, h *cacheHistos) int

// cacheCountsChunk is cacheCountsNEON behind a preemption point (see
// hcChunk).
//
//go:noinline
func cacheCountsChunk(argb *uint32, npix int, refs *pixOrCopy, nrefs, maxBits int, h *cacheHistos) int {
	return cacheCountsNEON(argb, npix, refs, nrefs, maxBits, h)
}

// bestCacheBits is bestCacheBitsGo, with the histograms of every cache
// size counted by cacheCountsNEON (the counting loop of bestCacheBitsGo
// without bound checks; it returns -1, and the Go code then runs, if refs
// does not fit argb). The costs are computed as in the Go code.
//
// The kernel pays on photos only, but there it does: with every other
// kernel in place, it makes level 6 encodes of photos 3-4% faster, and
// changes that of the 3000x2000 logo, whose parse is mostly copies (their
// pixels go into every cache either way), by less than the noise.
func bestCacheBits(argb []uint32, quality int, refs []pixOrCopy, maxBits int, sc *scratch) int {
	if !neonEnabled || quality <= 25 || maxBits <= 0 || maxBits > maxColorCacheBits || len(refs) == 0 || len(argb) == 0 {
		return bestCacheBitsGo(argb, quality, refs, maxBits, sc)
	}
	var h cacheHistos
	var lits [maxColorCacheBits + 1][]uint32
	total := 0
	for i := 0; i <= maxBits; i++ {
		n := numLiteralCodes + numLengthCodes
		if i > 0 {
			n += 1 << uint(i)
		}
		total += n
	}
	buf := sc.u32a(total + (2 << uint(maxBits)))
	clear(buf)
	off := 0
	for i := 0; i <= maxBits; i++ {
		n := numLiteralCodes + numLengthCodes
		if i > 0 {
			n += 1 << uint(i)
		}
		lits[i] = buf[off : off+n]
		h.lit[i] = &buf[off]
		off += n
	}
	for i := 1; i <= maxBits; i++ {
		h.cache[i] = &buf[off]
		off += 1 << uint(i)
	}
	_ = buf[off-1]
	// The references, cacheChunk per call; each call starts at the pixel of
	// its first reference (none left: that reference does not fit argb).
	for k, pos := 0, 0; k < len(refs); k += cacheChunk {
		c := -1
		if pos < len(argb) {
			c = cacheCountsChunk(&argb[pos], len(argb)-pos, &refs[k], min(len(refs)-k, cacheChunk), maxBits, &h)
		}
		if c < 0 {
			return bestCacheBitsGo(argb, quality, refs, maxBits, sc)
		}
		pos += c
	}
	best := 0
	bestCost := math.MaxFloat64
	for i := 0; i <= maxBits; i++ {
		c := populationCost(lits[i]) + populationCost(h.red[i][:]) +
			populationCost(h.blue[i][:]) + populationCost(h.alpha[i][:]) +
			extraCost(lits[i][numLiteralCodes:numLiteralCodes+numLengthCodes])
		if i == 0 || c < bestCost {
			bestCost = c
			best = i
		}
	}
	return best
}

//go:noescape
func rleNEON(argb *uint32, n, xsize, i int, refs *pixOrCopy, room int) (count, next int)

// rleChunk is rleNEON behind a preemption point (see hcChunk).
//
//go:noinline
func rleChunk(argb *uint32, n, xsize, i int, refs *pixOrCopy, room int) (count, next int) {
	return rleNEON(argb, n, xsize, i, refs, room)
}

// backwardRefsRle is backwardRefsRleGo: the kernel parses from position i
// until the end or until refs is full (the buffer then grows as in the Go
// code), with a pixel equal to neither its left nor its top neighbor taken
// as a literal at once and the match lengths compared 4 pixels at a time.
func backwardRefsRle(xsize, n int, argb []uint32, refs []pixOrCopy) []pixOrCopy {
	if !neonEnabled || n < 1 || xsize < 1 {
		return backwardRefsRleGo(xsize, n, argb, refs)
	}
	refs = refs[:0]
	argb = argb[:n]
	if cap(refs) == 0 {
		refs = growRefs(refs, n)
	}
	refs = append(refs, mkLiteral(argb[0]))
	for i := 1; i < n; {
		if len(refs) == cap(refs) {
			refs = growRefs(refs, n)
		}
		room := refs[len(refs):cap(refs)]
		k, next := rleChunk(&argb[0], n, xsize, i, &room[0], min(len(room), refsChunk))
		refs = refs[:len(refs)+k]
		i = next
	}
	return refs
}

//go:noescape
func nrgbaRowNEON(dst *uint32, src *byte, n int, exact bool) (flags int)

// nrgbaRow is nrgbaRowGo, 16 pixels per step (rows of at least 16 pixels).
// dst must not overlap src.
func nrgbaRow(dst []uint32, src []byte, exact bool) (hasAlpha, transparent bool) {
	n := len(dst)
	if neonEnabled && n >= 16 {
		src = src[:4*n]
		f := nrgbaRowNEON(&dst[0], &src[0], n, exact)
		return f&1 != 0, f&2 != 0
	}
	return nrgbaRowGo(dst, src, exact)
}

//go:noescape
func writeImageDataNEON(st *imgWriter, refs *pixOrCopy, n int) (done int)

// writeImageDataChunk is writeImageDataNEON behind a preemption point (see
// hcChunk).
//
//go:noinline
func writeImageDataChunk(st *imgWriter, refs *pixOrCopy, n int) (done int) {
	return writeImageDataNEON(st, refs, n)
}

// writeImageData is writeImageDataGo: the kernel writes the bits of the
// references with the same putBits sequence, but without bound checks and
// with branchless flushes (the flush of every other literal is not
// predictable), stopping when the buffer is nearly full (it then grows here
// as the Go code would let it grow).
func writeImageData(bw *bitWriter, w int, refs []pixOrCopy, histoBits int, symbols []uint16, codes []huffCode) {
	ng := len(codes) / 5
	if !neonEnabled || len(refs) == 0 || w < 1 || w > maxDim || ng == 0 ||
		symbols != nil && (len(symbols) == 0 || histoBits < 0 || histoBits > 16) {
		writeImageDataGo(bw, w, refs, histoBits, symbols, codes)
		return
	}
	st := imgWriter{acc: bw.acc, nbits: uint64(bw.nbits), w: w, g: &codes[0], codes: &codes[0], ngroups: ng,
		len0: maxDim, len4: maxDim}
	// Every literal symbol must be in range in every group.
	for i := range 5 * ng {
		c := &codes[i]
		l := min(len(c.lengths), len(c.codes))
		switch i % 5 {
		case 0:
			st.len0 = min(st.len0, l)
		case 4:
			st.len4 = min(st.len4, l)
		default:
			if l < 256 {
				writeImageDataGo(bw, w, refs, histoBits, symbols, codes)
				return
			}
		}
	}
	if st.len0 < 256 || st.nbits >= 32 {
		writeImageDataGo(bw, w, refs, histoBits, symbols, codes)
		return
	}
	if symbols != nil {
		st.hb = histoBits
		st.tileMask = ^(1<<uint(histoBits) - 1)
		st.hx = subSampleSize(w, histoBits)
		st.tileX, st.tileY = -1, -1
		st.symbols = &symbols[0]
		st.nsym = len(symbols)
	}
	start, acc0, nbits0 := len(bw.buf), bw.acc, bw.nbits
	all := refs
	for len(refs) > 0 {
		// A reference writes at most 8 bytes, plus 4 bytes the kernel
		// stores at the current position whether it flushes or not.
		if cap(bw.buf)-len(bw.buf) < 16 {
			bw.buf = slices.Grow(bw.buf, 16)
		}
		b := bw.buf[:cap(bw.buf)]
		st.buf, st.pos, st.limit = &b[0], len(bw.buf), len(b)-16
		k := writeImageDataChunk(&st, &refs[0], min(len(refs), refsChunk))
		bw.buf = bw.buf[:st.pos]
		refs = refs[k:]
		if st.err != 0 {
			// A reference or a tile is out of range: the Go code panics on
			// it, after writing the same bits.
			bw.buf, bw.acc, bw.nbits = bw.buf[:start], acc0, nbits0
			writeImageDataGo(bw, w, all, histoBits, symbols, codes)
			return
		}
	}
	bw.acc, bw.nbits = st.acc, uint(st.nbits)
}

//go:noescape
func addRefsNEON(q *uint32, stride, litLen int, refs *pixOrCopy, n, xsize int, raw bool) (done int)

// addRefsChunk is addRefsNEON behind a preemption point (see hcChunk).
//
//go:noinline
func addRefsChunk(q *uint32, stride, litLen int, refs *pixOrCopy, n, xsize int, raw bool) (done int) {
	return addRefsNEON(q, stride, litLen, refs, n, xsize, raw)
}

// addRefsMin is the smallest parse the addRefs kernel takes (below,
// clearing and adding up its 4 partial histograms costs more than it
// saves; a variable for the tests).
var addRefsMin = 2048

// addRefs is addRefsGo (addRefsRawDistGo when raw): the kernel adds the
// references in turn to 4 partial histograms, so that the increments of
// consecutive references do not wait for each other when they hit the
// same bins (the alpha bin of an opaque image, for one); they are then
// added to h. The sums are the Go ones (integer counts).
func (s *histoSet) addRefs(h *histo, refs []pixOrCopy, xsize int) {
	if !s.addRefsAsm(h, refs, xsize, false) {
		s.addRefsGo(h, refs, xsize)
	}
}

// addRefsRawDist is addRefsRawDistGo (see addRefs).
func (s *histoSet) addRefsRawDist(h *histo, refs []pixOrCopy) {
	if !s.addRefsAsm(h, refs, 0, true) {
		s.addRefsRawDistGo(h, refs)
	}
}

func (s *histoSet) addRefsAsm(h *histo, refs []pixOrCopy, xsize int, raw bool) bool {
	d := h.d
	L := s.litLen
	n := len(d)
	// The literal bins (below 256 and L+768) are in range when
	// L >= numLiteralCodes; the kernel checks the cache indices against n
	// and the distance codes against numDistanceCodes.
	if !neonEnabled || len(refs) < addRefsMin || L < numLiteralCodes+numLengthCodes ||
		n != L+3*256+numDistanceCodes || !raw && (xsize < 1 || xsize > maxDim) {
		return false
	}
	if cap(s.quad) < 4*n {
		s.quad = make([]uint32, 4*n)
	}
	q := s.quad[:4*n]
	clear(q)
	// refsChunk references per call at most (see hcChunk).
	k := 0
	for k < len(refs) {
		m := min(len(refs)-k, refsChunk)
		d := addRefsChunk(&q[0], n, L, &refs[k], m, xsize, raw)
		k += d
		if d < m {
			break
		}
	}
	q0, q1, q2, q3 := q[:n], q[n:2*n], q[2*n:3*n], q[3*n:4*n]
	for i := range d {
		d[i] += q0[i] + q1[i] + q2[i] + q3[i]
	}
	if k < len(refs) {
		// refs[k] is out of range: the Go code panics on it.
		if raw {
			s.addRefsRawDistGo(h, refs[k:])
		} else {
			s.addRefsGo(h, refs[k:], xsize)
		}
	}
	return true
}

//go:noescape
func addTileRefsNEON(data *uint32, stride, litLen int, refs *pixOrCopy, n, xsize, hb, hx, ntiles, x0, y0 int) (done, x, y int)

// addTileRefsChunk is addTileRefsNEON behind a preemption point (see
// hcChunk).
//
//go:noinline
func addTileRefsChunk(data *uint32, stride, litLen int, refs *pixOrCopy, n, xsize, hb, hx, ntiles, x0, y0 int) (done, x, y int) {
	return addTileRefsNEON(data, stride, litLen, refs, n, xsize, hb, hx, ntiles, x0, y0)
}

// addTileRefs is addTileRefsGo: the kernel adds the references to the
// histograms of their tiles as addRefsGo does, with the alpha increments
// of consecutive literals to the same bin counted in a register and added
// at once (the alpha bin of an opaque image would otherwise make every
// literal wait for the previous one).
func (s *histoSet) addTileRefs(refs []pixOrCopy, xsize, histoBits, hx int) {
	L, n, nt := s.litLen, s.stride, len(s.h)
	if !neonEnabled || len(refs) == 0 || nt == 0 || L < numLiteralCodes+numLengthCodes ||
		n != L+3*256+numDistanceCodes || len(s.data) != nt*n || xsize < 1 || xsize > maxDim ||
		histoBits < 0 || histoBits > 16 || hx < 1 {
		s.addTileRefsGo(refs, xsize, histoBits, hx)
		return
	}
	// The kernel adds to tile i at data[i*n:]: the histograms must be
	// these views (as init makes them).
	for i := range s.h {
		if d := s.h[i].d; len(d) != n || &d[0] != &s.data[i*n] {
			s.addTileRefsGo(refs, xsize, histoBits, hx)
			return
		}
	}
	// refsChunk references per call at most (see hcChunk), each call
	// starting at the position (x, y) where the previous one ended.
	x, y := 0, 0
	for k := 0; k < len(refs); {
		m := min(len(refs)-k, refsChunk)
		d, nx, ny := addTileRefsChunk(&s.data[0], n, L, &refs[k], m, xsize, histoBits, hx, nt, x, y)
		k, x, y = k+d, nx, ny
		if d < m {
			// refs[k] is out of range: the Go code panics on it.
			s.addTileRefsFrom(refs[k:], xsize, histoBits, hx, x, y)
			return
		}
	}
}

// The cross-color cost histograms stay in Go: a NEON kernel shaped as
// ccHistoSSE41 (8 values per step in 16-bit lanes, the counts added one by
// one) took the histograms of BenchmarkCCHisto from 4.9 to 3.2 us, but
// they are about 3% of a level 6 encode, and the encode did not get
// measurably faster.

func ccHistoRed(histo *[256]int32, r, g []int8, c []int32, m int8) { ccHistoRedGo(histo, r, g, c, m) }

func ccHistoBlue(histo *[256]int32, b, g, r []int8, c []int32, mg, mr int8) {
	ccHistoBlueGo(histo, b, g, r, c, mg, mr)
}

//go:noescape
func lz77ReachNEON(ol *uint32, i, jMax, n int) (l int)

// lz77ReachMin is the smallest jMax-i for which lz77Reach runs its kernel
// (at least 4; a variable for the tests).
var lz77ReachMin = 8

// lz77Reach is lz77ReachGo: the kernel computes the reaches 4 positions at
// a time, capped at n (the Go loop stops at the first position reaching
// n, which is then the first one with the maximal capped reach), and
// looks for the first position of a block maximum only when it beats the
// best reach so far.
func lz77Reach(ol []uint32, i, jMax, n, l int) int {
	if neonEnabled && jMax-i >= lz77ReachMin && i >= 0 && n > 0 && n < 1<<30 && jMax < 1<<30 {
		_ = ol[jMax]
		return lz77ReachNEON(&ol[0], i, jMax, n)
	}
	return lz77ReachGo(ol, i, jMax, n, l)
}
