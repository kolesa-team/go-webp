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

package rowdiff

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
)

// Tests of Lossy at every kernel this machine can run (Kernels) against
// similar, PixelsAreSimilar as libwebp writes it, and against lossyGo.

// similar is libwebp's PixelsAreSimilar on the pixels p (of the previous
// canvas) and c (of the current one), with max_allowed_diff*255 = limit.
func similar(p, c []byte, limit int) bool {
	a := int(c[3])
	abs := func(v int) int { return max(v, -v) }
	return int(p[3]) == a &&
		abs(int(p[0])-int(c[0]))*a <= limit &&
		abs(int(p[1])-int(c[1]))*a <= limit &&
		abs(int(p[2])-int(c[2]))*a <= limit
}

// wantDiff returns what Lossy must: the first and the last of the
// len(p)/4 pixels that are not similar, or -1, -1.
func wantDiff(p, c []byte, limit int) (first, last int) {
	first, last = -1, -1
	for i := 0; i+4 <= len(p); i += 4 {
		if !similar(p[i:i+4], c[i:i+4], limit) {
			if first < 0 {
				first = i / 4
			}
			last = i / 4
		}
	}
	return first, last
}

// withKernels runs fn as a subtest once per kernel this machine can run,
// with that kernel selected.
func withKernels(t *testing.T, fn func(t *testing.T)) {
	for _, k := range Kernels() {
		restore := SetKernelForTest(k)
		t.Run(k, fn)
		restore()
	}
}

// forKernels calls fn once per kernel this machine can run, with that
// kernel selected and its name.
func forKernels(fn func(k string)) {
	for _, k := range Kernels() {
		func() {
			defer SetKernelForTest(k)()
			fn(k)
		}()
	}
}

// tolerance returns the largest channel difference that is similar under
// the alpha a: limit/a, or 255 for a = 0 or a limit that allows any
// difference.
func tolerance(a byte, limit int) int {
	if limit < 0 {
		return -1
	}
	if a == 0 {
		return 255
	}
	return min(limit/int(a), 255)
}

// setChannel sets channel ch of the pixels p and c to values that differ
// by d (c above p when up), from a random base where both fit.
func setChannel(r *rand.Rand, p, c []byte, ch, d int, up bool) {
	lo := byte(r.IntN(256 - d))
	if up {
		p[ch], c[ch] = lo, lo+byte(d)
	} else {
		p[ch], c[ch] = lo+byte(d), lo
	}
}

// casePixel is the pixel of index k (0 to 65535) of the exhaustive rows,
// a permutation that changes the high byte (an alpha in both tests) from
// a pixel to the next, so that every block of a kernel mixes alphas.
func casePixel(k int) (hi, lo byte) {
	j := (k * 40503) & 0xffff
	return byte(j >> 8), byte(j)
}

// enumWindows are the sizes, in pixels, of the windows that
// checkEnumerated splits a row into, cycled: whole blocks of every kernel
// (4, 8, 16) and sizes around them.
var enumWindows = []int{64, 17, 33, 16, 40, 23, 8, 31, 65, 48, 5, 47, 32, 100}

// checkEnumerated checks every pixel of the rows p and c against diff,
// the pixels that are not similar, through Lossy alone. In each window
// of the row (enumWindows), it finds the pixels that differ from the
// start, by calling Lossy on the part of the window after the last pixel
// found, and from the end, by calling it on the part before. Every call
// then returns the next pixel that differs as its first (from the start)
// or its last (from the end), and the other end of the part's
// differences as the other result. Each call runs on another start and
// length, and the calls of a window see every pixel.
func checkEnumerated(t *testing.T, p, c []byte, limit int, diff []bool, what string) {
	t.Helper()
	n := len(diff)
	var ds []int // the pixels of the window that differ
	for s, wi := 0, 0; s < n; wi++ {
		e := min(s+enumWindows[wi%len(enumWindows)], n)
		ds = ds[:0]
		for i := s; i < e; i++ {
			if diff[i] {
				ds = append(ds, i)
			}
		}
		fail := func(lo, hi, f, l, wf, wl int) {
			t.Helper()
			t.Fatalf("%s: pixels %d to %d (limit %d): Lossy = %d, %d; want %d, %d", what, lo, hi-1, limit, lo+f, lo+l, wf, wl)
		}
		// From the start: the call on [k, e) gives ds[j] and the last.
		k := s
		for j := 0; ; j++ {
			f, l := Lossy(p[4*k:4*e], c[4*k:4*e], limit)
			if j == len(ds) {
				if f != -1 || l != -1 {
					fail(k, e, f, l, k-1, k-1)
				}
				break
			}
			if k+f != ds[j] || k+l != ds[len(ds)-1] {
				fail(k, e, f, l, ds[j], ds[len(ds)-1])
			}
			k = ds[j] + 1
		}
		// From the end: the call on [s, m) gives the first and ds[j].
		m := e
		for j := len(ds) - 1; ; j-- {
			f, l := Lossy(p[4*s:4*m], c[4*s:4*m], limit)
			if j < 0 {
				if f != -1 || l != -1 {
					fail(s, m, f, l, s-1, s-1)
				}
				break
			}
			if s+f != ds[0] || s+l != ds[j] {
				fail(s, m, f, l, ds[0], ds[j])
			}
			m = ds[j]
		}
		s = e
	}
}

// channelLimits are the tolerances of TestLossyChannels: those of every
// max_diff libwebp may use (QualityToMaxDiff gives 1 to 31; 0 is the
// exact compare), the bounds of the 8-bit and 16-bit arithmetic, and the
// values next to them. shortChannelLimits are those of -short.
var (
	channelLimits = func() []int {
		ls := []int{1, 2, 3, 127, 128, 129, 253, 254, 256, 257, 509, 511, 1274, 1276, 7904, 7906, 16383, 16384, 32767, 32768, 32769, 65023, 65024, 65025}
		for k := range 32 {
			ls = append(ls, 255*k)
		}
		return ls
	}()
	shortChannelLimits = []int{0, 1, 254, 255, 1275, 7905, 32768, 65024, 65025}
)

// TestLossyChannels checks the kernels against similar on every pair of
// an alpha (the same in both pixels) and a difference 0 to 255 of each
// color channel, up and down, under every tolerance of channelLimits: a
// row of the 65536 pairs (casePixel) per channel, direction and limit,
// whose every pixel checkEnumerated checks. The other two channels differ
// as much as the tolerance of the pixel's alpha allows, and no more, so
// that a kernel that adds the channels up or takes the wrong one fails.
func TestLossyChannels(t *testing.T) {
	limits := channelLimits
	if testing.Short() {
		limits = shortChannelLimits
	}
	const n = 65536
	r := rand.New(rand.NewPCG(1, 2))
	p, c, diff := make([]byte, 4*n), make([]byte, 4*n), make([]bool, n)
	for _, limit := range limits {
		for ch := range 3 {
			for _, up := range []bool{true, false} {
				for k := range n {
					a, d := casePixel(k)
					pp, cp := p[4*k:4*k+4:4*k+4], c[4*k:4*k+4:4*k+4]
					pp[3], cp[3] = a, a
					tol := min(tolerance(a, limit), int(d))
					for o := range 3 {
						if o == ch {
							setChannel(r, pp, cp, o, int(d), up)
						} else {
							setChannel(r, pp, cp, o, tol, r.IntN(2) == 0)
						}
					}
					diff[k] = !similar(pp, cp, limit)
				}
				forKernels(func(k string) {
					checkEnumerated(t, p, c, limit, diff, fmt.Sprintf("%s, channel %d up %v", k, ch, up))
				})
			}
		}
	}
}

// TestLossyAlphas checks the kernels against similar on every pair of
// alphas, equal or not: a row of the 65536 pairs (casePixel) per limit,
// whose every pixel checkEnumerated checks. The colors differ within the
// tolerance of the alpha of c, so that only the alphas decide (pixels
// whose alphas differ differ, also under alpha 0), or are equal.
func TestLossyAlphas(t *testing.T) {
	const n = 65536
	r := rand.New(rand.NewPCG(3, 4))
	p, c, diff := make([]byte, 4*n), make([]byte, 4*n), make([]bool, n)
	for _, limit := range []int{0, 255, 1275, 65025} {
		for _, equal := range []bool{true, false} {
			for k := range n {
				pa, ca := casePixel(k)
				pp, cp := p[4*k:4*k+4:4*k+4], c[4*k:4*k+4:4*k+4]
				pp[3], cp[3] = pa, ca
				tol := tolerance(ca, limit)
				for o := range 3 {
					d := 0
					if !equal {
						d = r.IntN(tol + 1)
					}
					setChannel(r, pp, cp, o, d, r.IntN(2) == 0)
				}
				diff[k] = !similar(pp, cp, limit)
				if diff[k] != (pa != ca) {
					t.Fatalf("pixel %d: % x, % x: the colors decide", k, pp, cp)
				}
			}
			forKernels(func(k string) {
				checkEnumerated(t, p, c, limit, diff, fmt.Sprintf("%s, alphas, colors equal %v", k, equal))
			})
		}
	}
}

// randomRows fills p and c, of the same length, with pixels in runs of up
// to 40 of a kind: alphas 255, 0, 1 or 254, or random; c equal to p,
// similar to it under limit, at the edge of the tolerance (just within or
// just beyond), or random. So rows mix similar pixels and pixels that
// differ by a channel, by the alpha or by both, with every alpha edge.
func randomRows(r *rand.Rand, p, c []byte, limit int) {
	for i := 0; i+4 <= len(p); {
		alpha, kind := r.IntN(6), r.IntN(5)
		for run := 1 + r.IntN(40); run > 0 && i+4 <= len(p); run, i = run-1, i+4 {
			pp, cp := p[i:i+4:i+4], c[i:i+4:i+4]
			for o := range 4 {
				pp[o] = byte(r.IntN(256))
			}
			switch alpha {
			case 0, 1, 2, 3:
				pp[3] = []byte{255, 0, 1, 254}[alpha]
			}
			copy(cp, pp)
			tol := tolerance(pp[3], limit)
			switch kind {
			case 1: // similar
				for o := range 3 {
					setChannel(r, pp, cp, o, r.IntN(max(tol, 0)+1), r.IntN(2) == 0)
				}
			case 2: // at the edge of the tolerance
				for o := range 3 {
					d := tol
					if r.IntN(4) == 0 {
						d++
					}
					setChannel(r, pp, cp, o, min(max(d, 0), 255), r.IntN(2) == 0)
				}
			case 3: // random
				for o := range 4 {
					cp[o] = byte(r.IntN(256))
				}
			case 4: // a single change of one byte
				if r.IntN(3) == 0 {
					cp[r.IntN(4)] += byte(1 + r.IntN(255))
				}
			}
		}
	}
}

// randomLimit returns a tolerance: that of a random max_diff (0 to 31,
// mostly), or a bound: negative, the largest that matters (maxLimit) or
// above it.
func randomLimit(r *rand.Rand) int {
	switch r.IntN(10) {
	case 0:
		return []int{-1, -255, math.MinInt}[r.IntN(3)]
	case 1:
		return []int{maxLimit - 1, maxLimit, maxLimit + 1, 1 << 16, 1 << 30, math.MaxInt}[r.IntN(6)]
	case 2:
		return r.IntN(maxLimit + 1)
	}
	return 255 * r.IntN(32)
}

// rowLengths are the row lengths, in pixels, of TestLossyMatchesGo:
// every one up to 300 (a few blocks of every kernel, with every
// remainder), then some longer ones.
var rowLengths = func() []int {
	var ns []int
	for n := range 301 {
		ns = append(ns, n)
	}
	return append(ns, 511, 512, 513, 1023, 1024, 1029, 4099)
}()

// TestLossyMatchesGo runs every kernel on random rows (randomRows) of the
// lengths of rowLengths, at byte offsets 0 to 7 into their buffers (p and
// c at different ones) and with 0 to 3 bytes after the last pixel, which
// must not count, against lossyGo and wantDiff. Rows by guard pages check
// that no kernel reads before or after them.
func TestLossyMatchesGo(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	withKernels(t, func(t *testing.T) {
		for _, n := range rowLengths {
			for off := range 8 {
				limit := randomLimit(r)
				extra := off % 4
				pb := make([]byte, off+4*n+extra+8)
				cb := make([]byte, len(pb)+8)
				co := (off*3 + 1) % 8
				p, c := pb[off:off+4*n+extra], cb[co:co+4*n+extra]
				randomRows(r, p, c, limit)
				for i := 4 * n; i < len(p); i++ {
					p[i], c[i] = 0, 255
				}
				gf, gl := lossyGo(p, c, limit)
				wf, wl := wantDiff(p, c, limit)
				if gf != wf || gl != wl {
					t.Fatalf("%d pixels: lossyGo = %d, %d; want %d, %d", n, gf, gl, wf, wl)
				}
				if f, l := Lossy(p, c, limit); f != wf || l != wl {
					t.Fatalf("%d pixels at offsets %d, %d, limit %d: Lossy = %d, %d; want %d, %d", n, off, co, limit, f, l, wf, wl)
				}
				// c longer than p.
				if f, l := Lossy(p, cb[co:], limit); f != wf || l != wl {
					t.Fatalf("%d pixels, c longer: Lossy = %d, %d; want %d, %d", n, f, l, wf, wl)
				}
			}
			for _, atEnd := range []bool{true, false} {
				p := guardedBytes(t, 4*n, atEnd)
				c := guardedBytes(t, 4*n, atEnd)
				limit := randomLimit(r)
				randomRows(r, p, c, limit)
				wf, wl := wantDiff(p, c, limit)
				if f, l := Lossy(p, c, limit); f != wf || l != wl {
					t.Fatalf("%d pixels by a guard page (at end %v): Lossy = %d, %d; want %d, %d", n, atEnd, f, l, wf, wl)
				}
				// Rows equal but for the alpha of the first pixel, of the
				// last, of both or of none: the scans run up to the
				// pixels next to the guard page, from either side.
				for _, ends := range [][2]bool{{false, false}, {true, false}, {false, true}, {true, true}} {
					copy(c, p)
					if n > 0 && ends[0] {
						c[3]++
					}
					if n > 0 && ends[1] {
						c[4*n-1] += 2
					}
					wf, wl := wantDiff(p, c, 0)
					if f, l := Lossy(p, c, 0); f != wf || l != wl {
						t.Fatalf("%d pixels by a guard page (at end %v), ends %v differ: Lossy = %d, %d; want %d, %d", n, atEnd, ends, f, l, wf, wl)
					}
				}
			}
		}
	})
}

// TestLossyLimits checks the bounds of the tolerance on two rows of 100
// pixels at every kernel: a negative limit makes every pixel differ, and
// every limit from maxLimit on gives maxLimit's result (only the alphas
// count).
func TestLossyLimits(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	p, c := make([]byte, 400), make([]byte, 400)
	for i := range p {
		p[i] = byte(r.IntN(256))
	}
	copy(c, p)
	for i := 0; i < 400; i += 4 {
		c[i] ^= 0xff // red differs by up to 255
	}
	c[4*37+3] ^= 1 // the alpha of pixel 37
	c[4*61+3] ^= 1 // and of pixel 61
	withKernels(t, func(t *testing.T) {
		for _, limit := range []int{-1, -2, math.MinInt} {
			if f, l := Lossy(p, p, limit); f != 0 || l != 99 {
				t.Errorf("limit %d, equal rows: %d, %d; want 0, 99", limit, f, l)
			}
		}
		for _, limit := range []int{maxLimit, maxLimit + 1, 1 << 20, math.MaxInt} {
			if f, l := Lossy(p, c, limit); f != 37 || l != 61 {
				t.Errorf("limit %d: %d, %d; want 37, 61", limit, f, l)
			}
		}
		if f, l := Lossy(p, p, 0); f != -1 || l != -1 {
			t.Errorf("limit 0, equal rows: %d, %d; want -1, -1", f, l)
		}
		if f, l := Lossy(nil, nil, 0); f != -1 || l != -1 {
			t.Errorf("empty rows: %d, %d; want -1, -1", f, l)
		}
	})
}

// TestSetKernelForTest checks the kernel selection that other packages'
// tests use: every name of Kernels selects its kernel and the restore
// function brings back the previous one; other names panic, "avx512"
// among them, as there is no AVX-512 kernel (the AVX2 one serves that
// level).
func TestSetKernelForTest(t *testing.T) {
	names := Kernels()
	if names[0] != "go" {
		t.Fatalf("Kernels() = %v, want go first", names)
	}
	def := kernel()
	if def != names[len(names)-1] {
		t.Fatalf("default kernel %s, want the last of %v", def, names)
	}
	for _, k := range names {
		restore := SetKernelForTest(k)
		if got := kernel(); got != k {
			t.Errorf("SetKernelForTest(%s): kernel %s", k, got)
		}
		restore()
		if got := kernel(); got != def {
			t.Errorf("after restoring %s: kernel %s, want %s", k, got, def)
		}
	}
	for _, name := range []string{"mmx", "avx512"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("SetKernelForTest(%q) did not panic", name)
				}
				if got := kernel(); got != def {
					t.Errorf("after the panic of %s: kernel %s, want %s", name, got, def)
				}
			}()
			SetKernelForTest(name)
		}()
	}
}

// FuzzAnimRowDiffMatchesGo runs every kernel of Lossy on a row made from
// the fuzzer's bytes, the first half the previous canvas and the second
// the current one, with the fuzzer's limit, and compares the result with
// lossyGo's and wantDiff's.
func FuzzAnimRowDiffMatchesGo(f *testing.F) {
	r := rand.New(rand.NewPCG(9, 10))
	for _, n := range []int{1, 4, 7, 8, 15, 16, 17, 33, 64, 100} {
		limit := randomLimit(r)
		b := make([]byte, 8*n)
		randomRows(r, b[:4*n], b[4*n:], limit)
		f.Add(b, limit)
	}
	f.Fuzz(func(t *testing.T, b []byte, limit int) {
		n := len(b) / 8
		p, c := b[:4*n], b[4*n:8*n]
		wf, wl := wantDiff(p, c, limit)
		if gf, gl := lossyGo(p, c, limit); gf != wf || gl != wl {
			t.Fatalf("%d pixels, limit %d: lossyGo = %d, %d; want %d, %d", n, limit, gf, gl, wf, wl)
		}
		forKernels(func(k string) {
			if f, l := Lossy(p, c, limit); f != wf || l != wl {
				t.Fatalf("%s, %d pixels, limit %d: Lossy = %d, %d; want %d, %d", k, n, limit, f, l, wf, wl)
			}
		})
	})
}
