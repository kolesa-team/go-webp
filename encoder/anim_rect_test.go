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

package encoder

import (
	"bufio"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/rowdiff"
)

// The rectangles of the animation encoder are checked against libwebp
// 1.6.0's WebPAnimEncoderRefineRect: anim_rect_interop_test.go runs the
// cases below, and the frame sequences of anim_seq_test.go, through
// testdata/anim/refine_rect.c and compares; refineVectorsPath holds what
// libwebp returned, which the tests here compare the port with without
// libwebp.

// refineVectorsPath is the file of libwebp's results.
const refineVectorsPath = "testdata/anim/refine_rect_vectors.txt"

// refineCase is a call of WebPAnimEncoderRefineRect: two w x h RGBA
// canvases, the comparison and the rectangle to refine.
type refineCase struct {
	w, h       int
	prev, curr []byte
	lossless   bool
	quality    float32
	r          animRect
}

// line returns the line of the case for refine_rect -batch, which the
// pixels of prev and curr follow.
func (c *refineCase) line() string {
	l := 0
	if c.lossless {
		l = 1
	}
	return fmt.Sprintf("%d %d %d %08x %d %d %d %d\n", c.w, c.h, l, math.Float32bits(c.quality), c.r.x, c.r.y, c.r.w, c.r.h)
}

// refineRect is the port's WebPAnimEncoderRefineRect: the rectangle
// clipped to the canvas as the C function clips it, then minimized and
// snapped to even offsets.
func refineRect(c *refineCase) animRect { return refineRectWith(c, qualityToMaxDiff) }

// fusedMaxDiff is QualityToMaxDiff as libwebp computes it when its
// compiler fuses 31*(1-val) + 1*val into a multiply-add (see
// qualityToMaxDiff).
func fusedMaxDiff(quality float32) int {
	val := math.Pow(float64(quality)/100, 0.5)
	return int(math.FMA(31, 1-val, val) + 0.5)
}

// refineRectWith is refineRect with the max_diff of maxDiff.
func refineRectWith(c *refineCase, maxDiff func(float32) int) animRect {
	clip := func(v, lo, hi int) int { return max(lo, min(v, hi)) }
	right := clip(c.r.x+c.r.w, 0, c.w)
	left := clip(c.r.x, 0, c.w-1)
	bottom := clip(c.r.y+c.r.h, 0, c.h)
	top := clip(c.r.y, 0, c.h-1)
	r := animRect{x: left, y: top, w: clip(right-left, 0, c.w-left), h: clip(bottom-top, 0, c.h-top)}
	md := 0
	if !c.lossless {
		md = maxDiff(c.quality)
	}
	prev := canvasView{pix: c.prev, stride: 4 * c.w}
	curr := canvasView{pix: c.curr, stride: 4 * c.w}
	return snapToEvenOffsets(minimizeChangeRect(prev, curr, r, c.lossless, md))
}

// maxDiffHalves returns the float32 qualities nearest to those where
// max_diff = 31 - 30*sqrt(q/100) is k + 0.5 for k in [1, 30], where
// QualityToMaxDiff rounds one way or the other, with the two floats on
// each side.
func maxDiffHalves() []float32 {
	var qs []float32
	for k := 1; k <= 30; k++ {
		val := (31 - (float64(k) + 0.5)) / 30
		q := float32(100 * val * val)
		lo := math.Nextafter32(math.Nextafter32(q, 0), 0)
		for v, i := lo, 0; i < 5; v, i = math.Nextafter32(v, 101), i+1 {
			qs = append(qs, v)
		}
	}
	return qs
}

// probeCase returns the lossy case whose result tells the max_diff of
// quality: on a 68x1 opaque gray canvas, column 2k of curr is k brighter
// in red than prev (k in [1, 33]), so the columns that differ more than
// max_diff, and so the rectangle, start at column 2*(max_diff+1).
func probeCase(quality float32) refineCase {
	const w = 68
	prev := make([]byte, 4*w)
	for i := range w {
		copy(prev[4*i:], []byte{100, 100, 100, 255})
	}
	curr := append([]byte(nil), prev...)
	for k := 1; k <= 33; k++ {
		curr[4*2*k] = byte(100 + k)
	}
	return refineCase{w: w, h: 1, prev: prev, curr: curr, quality: quality, r: animRect{w: w, h: 1}}
}

// probeMaxDiff returns the max_diff that the result r of a probeCase
// tells.
func probeMaxDiff(r animRect) int { return r.x/2 - 1 }

// probeQualities returns the qualities of the probe cases, which come
// first in refineCases: every quality from 0 to 100 in steps of 0.25, then
// those of maxDiffHalves.
func probeQualities() []float32 {
	var qs []float32
	for i := 0; i <= 400; i++ {
		qs = append(qs, float32(i)/4)
	}
	return append(qs, maxDiffHalves()...)
}

// refineCases returns the cases of the vectors: the probes of max_diff
// (probeQualities), then random canvases with the changes that the search
// must get right (none, sparse pixels, borders, blocks, odd offsets, the
// whole canvas, colors under alpha 0, alpha off by one, differences at
// the lossy tolerance and one over it), with a rectangle that covers the
// canvas, part of it, or goes past it. It returns the same cases on every
// run.
func refineCases() []refineCase {
	var cs []refineCase
	for _, q := range probeQualities() {
		cs = append(cs, probeCase(q))
	}
	rng := rand.New(rand.NewPCG(0x52454649, 0x4e455245))
	for range 3000 {
		w, h := 1+rng.IntN(40), 1+rng.IntN(40)
		cs = append(cs, randomRefineCase(rng, w, h, true))
	}
	// A few larger canvases, of odd sizes, searched whole.
	for _, s := range [][2]int{{301, 199}, {64, 256}, {255, 3}, {3, 255}} {
		for range 6 {
			cs = append(cs, randomRefineCase(rng, s[0], s[1], false))
		}
	}
	return cs
}

// randomQuality returns a quality for a random case: often a multiple of
// 0.25, sometimes next to a half of max_diff, sometimes any float.
func randomQuality(rng *rand.Rand) float32 {
	switch rng.IntN(4) {
	case 0:
		h := maxDiffHalves()
		return h[rng.IntN(len(h))]
	case 1:
		return rng.Float32() * 100
	}
	return float32(rng.IntN(401)) / 4
}

// randomCanvas fills p (w x h RGBA) with one of a few kinds of content.
func randomCanvas(rng *rand.Rand, p []byte, w, h int) {
	switch rng.IntN(4) {
	case 0: // flat
		alpha := [3]byte{0, 255, byte(rng.IntN(256))}
		c := [4]byte{byte(rng.IntN(256)), byte(rng.IntN(256)), byte(rng.IntN(256)), alpha[rng.IntN(3)]}
		for i := 0; i < len(p); i += 4 {
			copy(p[i:], c[:])
		}
	case 1: // noise
		for i := range p {
			p[i] = byte(rng.IntN(256))
		}
	case 2: // gradient, opaque
		for y := range h {
			for x := range w {
				copy(p[4*(y*w+x):], []byte{byte(x * 7), byte(y * 5), byte(x + y), 255})
			}
		}
	default: // transparent, colors under alpha 0
		for i := 0; i < len(p); i += 4 {
			p[i], p[i+1], p[i+2], p[i+3] = byte(rng.IntN(256)), byte(rng.IntN(256)), byte(rng.IntN(256)), 0
		}
	}
}

// randomRefineCase returns a random w x h case; its rectangle is the
// canvas unless anyRect is set.
func randomRefineCase(rng *rand.Rand, w, h int, anyRect bool) refineCase {
	c := refineCase{w: w, h: h, prev: make([]byte, 4*w*h), lossless: rng.IntN(2) == 0, quality: randomQuality(rng)}
	randomCanvas(rng, c.prev, w, h)
	c.curr = append([]byte(nil), c.prev...)
	changeCanvas(rng, &c)
	c.r = animRect{w: w, h: h}
	if anyRect {
		c.r = randomRect(rng, w, h)
	}
	return c
}

// randomRect returns a rectangle for a w x h canvas: the canvas, a part of
// it, or one that goes past it, which RefineRect clips; never one that
// clips to nothing (libwebp asserts on that).
func randomRect(rng *rand.Rand, w, h int) animRect {
	switch rng.IntN(10) {
	case 0, 1:
		x, y := rng.IntN(w), rng.IntN(h)
		return animRect{x: x, y: y, w: 1 + rng.IntN(w-x), h: 1 + rng.IntN(h-y)}
	case 2, 3:
		for {
			r := animRect{x: rng.IntN(2*w+1) - w, y: rng.IntN(2*h+1) - h, w: 1 + rng.IntN(2*w), h: 1 + rng.IntN(2*h)}
			clip := func(v, lo, hi int) int { return max(lo, min(v, hi)) }
			left, top := clip(r.x, 0, w-1), clip(r.y, 0, h-1)
			if clip(r.x+r.w, 0, w)-left > 0 && clip(r.y+r.h, 0, h)-top > 0 {
				return r
			}
		}
	}
	return animRect{w: w, h: h}
}

// changeCanvas changes c.curr (and c.prev where the change needs it) in one
// of the ways the search must handle.
func changeCanvas(rng *rand.Rand, c *refineCase) {
	w, h := c.w, c.h
	at := func(x, y int) int { return 4 * (y*w + x) }
	maxDiff := qualityToMaxDiff(c.quality)
	switch rng.IntN(10) {
	case 0: // no change
	case 1: // sparse pixels
		for range 1 + rng.IntN(4) {
			c.curr[at(rng.IntN(w), rng.IntN(h))+rng.IntN(4)] ^= byte(1 + rng.IntN(255))
		}
	case 2: // the borders
		for range 1 + rng.IntN(3) {
			x, y := rng.IntN(w), rng.IntN(h)
			switch rng.IntN(4) {
			case 0:
				x = 0
			case 1:
				x = w - 1
			case 2:
				y = 0
			default:
				y = h - 1
			}
			c.curr[at(x, y)+rng.IntN(4)] ^= byte(1 + rng.IntN(255))
		}
	case 3: // a block
		x0, y0 := rng.IntN(w), rng.IntN(h)
		x1, y1 := x0+1+rng.IntN(w-x0), y0+1+rng.IntN(h-y0)
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				for i := range 4 {
					c.curr[at(x, y)+i] = byte(rng.IntN(256))
				}
			}
		}
	case 4: // one pixel at odd coordinates
		if x, y := rng.IntN(w)|1, rng.IntN(h)|1; x < w && y < h {
			c.curr[at(x, y)] ^= 0x80
		}
	case 5: // the whole canvas
		for i := range c.curr {
			c.curr[i] = byte(rng.IntN(256))
		}
	case 6: // colors under alpha 0: a difference for lossless only
		for range 1 + rng.IntN(6) {
			i := at(rng.IntN(w), rng.IntN(h))
			c.prev[i+3], c.curr[i+3] = 0, 0
			c.curr[i+rng.IntN(3)] ^= byte(1 + rng.IntN(255))
		}
	case 7: // alpha off by one
		i := at(rng.IntN(w), rng.IntN(h)) + 3
		if c.curr[i] == 255 {
			c.curr[i]--
		} else {
			c.curr[i]++
		}
	default: // color differences at the lossy tolerance or one over it
		for range 1 + rng.IntN(w*h) {
			i := at(rng.IntN(w), rng.IntN(h))
			a := int(c.curr[i+3])
			if a == 0 {
				a = 1 + rng.IntN(255)
				c.prev[i+3], c.curr[i+3] = byte(a), byte(a)
			}
			d := maxDiff*255/a + rng.IntN(2)
			ch := i + rng.IntN(3)
			if v := int(c.curr[ch]); v+d <= 255 {
				c.curr[ch] = byte(v + d)
			} else if v-d >= 0 {
				c.curr[ch] = byte(v - d)
			}
		}
	}
}

// refineVectors is the content of refineVectorsPath.
type refineVectors struct {
	// inputs is the FNV-64a hash of the lines and pixels of the cases, as
	// refine_rect -batch reads them.
	inputs uint64
	// rects are libwebp's results of the cases of refineCases.
	rects []animRect
	// seqs are libwebp's rectangles of the frames of the sequences of
	// animSeqs, by name: one per frame, empty if the frame is merged.
	seqs map[string][]animRect
}

// casesHash returns the FNV-64a hash of what refine_rect -batch reads for
// cs.
func casesHash(cs []refineCase) uint64 {
	f := fnv.New64a()
	for i := range cs {
		f.Write([]byte(cs[i].line()))
		f.Write(cs[i].prev)
		f.Write(cs[i].curr)
	}
	return f.Sum64()
}

func formatRect(r animRect) string { return fmt.Sprintf("%d %d %d %d", r.x, r.y, r.w, r.h) }

func parseRect(s string) (animRect, error) {
	var r animRect
	_, err := fmt.Sscanf(s, "%d %d %d %d", &r.x, &r.y, &r.w, &r.h)
	return r, err
}

// readRefineVectors reads refineVectorsPath. Its lines are
//
//	inputs HASH
//	case I X Y W H
//	seq NAME X Y W H; X Y W H; -; ...
//
// with a "-" for a merged frame.
func readRefineVectors(t *testing.T) *refineVectors {
	t.Helper()
	f, err := os.Open(refineVectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	v := &refineVectors{seqs: map[string][]animRect{}}
	s := bufio.NewScanner(f)
	for n := 1; s.Scan(); n++ {
		kind, rest, _ := strings.Cut(s.Text(), " ")
		switch kind {
		case "inputs":
			_, err = fmt.Sscanf(rest, "%x", &v.inputs)
		case "case":
			var i int
			var r animRect
			_, err = fmt.Sscanf(rest, "%d %d %d %d %d", &i, &r.x, &r.y, &r.w, &r.h)
			if err == nil && i != len(v.rects) {
				err = fmt.Errorf("case %d out of order", i)
			}
			v.rects = append(v.rects, r)
		case "seq":
			name, list, _ := strings.Cut(rest, " ")
			var rs []animRect
			for f := range strings.SplitSeq(list, "; ") {
				var r animRect
				if f != "-" {
					if r, err = parseRect(f); err != nil {
						break
					}
				}
				rs = append(rs, r)
			}
			v.seqs[name] = rs
		default:
			err = fmt.Errorf("unknown line")
		}
		if err != nil {
			t.Fatalf("%s:%d: %v", refineVectorsPath, n, err)
		}
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	return v
}

// writeRefineVectors writes v to refineVectorsPath, with the sequences in
// the order of animSeqs.
func writeRefineVectors(t *testing.T, v *refineVectors) {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "inputs %016x\n", v.inputs)
	for i, r := range v.rects {
		fmt.Fprintf(&b, "case %d %s\n", i, formatRect(r))
	}
	for _, sq := range animSeqs() {
		var fs []string
		for _, r := range v.seqs[sq.name] {
			if r.empty() {
				fs = append(fs, "-")
			} else {
				fs = append(fs, formatRect(r))
			}
		}
		fmt.Fprintf(&b, "seq %s %s\n", sq.name, strings.Join(fs, "; "))
	}
	if err := os.WriteFile(refineVectorsPath, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRefineRectVectors compares the port's RefineRect with libwebp's
// results on every case of refineCases.
func TestRefineRectVectors(t *testing.T) {
	v := readRefineVectors(t)
	cs := refineCases()
	if got := casesHash(cs); got != v.inputs {
		t.Fatalf("the cases hash to %016x, the vectors were made from %016x: refineCases changed; regenerate the vectors (see anim_rect_interop_test.go)", got, v.inputs)
	}
	if len(v.rects) != len(cs) {
		t.Fatalf("%d vectors for %d cases", len(v.rects), len(cs))
	}
	for i := range cs {
		if got := refineRect(&cs[i]); got != v.rects[i] {
			t.Errorf("case %d (%s): rect %s, libwebp %s", i, strings.TrimSpace(cs[i].line()), formatRect(got), formatRect(v.rects[i]))
		}
	}
}

// TestQualityToMaxDiff compares qualityToMaxDiff with libwebp's
// QualityToMaxDiff, which the probe cases of the vectors tell, from
// quality 0 to 100 in steps of 0.25 and next to each half of max_diff.
func TestQualityToMaxDiff(t *testing.T) {
	v := readRefineVectors(t)
	qs := probeQualities()
	if len(v.rects) < len(qs) {
		t.Fatalf("%d vectors for %d probes", len(v.rects), len(qs))
	}
	seen := map[int]bool{}
	for i, q := range qs {
		want := probeMaxDiff(v.rects[i])
		if got := qualityToMaxDiff(q); got != want {
			t.Errorf("qualityToMaxDiff(%v (%08x)) = %d, libwebp %d", q, math.Float32bits(q), got, want)
		}
		seen[want] = true
	}
	// Every max_diff from 1 to 31 is reached, and the halves are where
	// it changes.
	for d := 1; d <= 31; d++ {
		if !seen[d] {
			t.Errorf("no quality gives max_diff %d", d)
		}
	}
	for _, c := range []struct {
		q    float32
		want int
	}{{0, 31}, {100, 1}, {75, 5}, {50, 10}} {
		if got := qualityToMaxDiff(c.q); got != c.want {
			t.Errorf("qualityToMaxDiff(%v) = %d, want %d", c.q, got, c.want)
		}
	}
}

// TestCandidateSize checks that a candidate's size is that of the file of
// its frame alone, as libwebp's PickBestCandidate compares them (the size
// of WebPEncode's output): Encoder's file of the same picture.
func TestCandidateSize(t *testing.T) {
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 75)
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 3)
	for _, alpha := range []bool{false, true} {
		for _, o := range []*Options{lossy, lossless} {
			for _, size := range [][2]int{{1, 1}, {17, 9}, {64, 48}} {
				img := frameCanvas(size[0], size[1], alpha, int64(size[0]))
				c, err := o.GetConfig()
				if err != nil {
					t.Fatal(err)
				}
				p, err := encodeFrame(img, c, nil)
				if err != nil {
					t.Fatal(err)
				}
				cand := candidate{rect: animRect{w: size[0], h: size[1]}, lossless: o.Lossless, p: p}
				if got, want := cand.size(), int64(len(encodeReleased(t, img, o))); got != want {
					t.Errorf("%dx%d alpha=%v lossless=%v: size %d, the file has %d bytes", size[0], size[1], alpha, o.Lossless, got, want)
				}
			}
		}
	}
}

// TestPickBest checks that pickBest keeps the smallest candidate, the
// first of those of the same size.
func TestPickBest(t *testing.T) {
	c := func(image, alph int) candidate {
		p := payload{buf: make([]byte, 3+image), headroom: 3}
		if alph > 0 {
			p.alph = make([]byte, alph)
		}
		return candidate{p: p}
	}
	for _, tc := range []struct {
		cands []candidate
		want  int
	}{
		{[]candidate{c(10, 0)}, 0},
		{[]candidate{c(10, 0), c(9, 0)}, 0},           // padded: the same size
		{[]candidate{c(10, 0), c(8, 0)}, 1},           // smaller
		{[]candidate{c(10, 0), c(1, 1), c(30, 0)}, 0}, // the ALPH chunk counts
		{[]candidate{c(40, 0), c(1, 1), c(1, 2)}, 1},
	} {
		if got := pickBest(tc.cands); got != tc.want {
			t.Errorf("pickBest = %d, want %d", got, tc.want)
		}
	}
}

// TestRowDiff checks losslessDiff and rowdiff.Lossy, the row compares of
// minimizeChangeRect, against their definitions pixel by pixel (bytes
// equal; pixelsAreSimilar), with the kernel of rowdiff in use, on
// random rows of 1 to 40 pixels whose pixels differ, if at all, by a
// little in a channel or by one in alpha, with random tolerances.
func TestRowDiff(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 3))
	want := func(p, c []byte, same func(p, c []byte) bool) (int, int) {
		first, last := -1, -1
		for i := 0; i < len(p); i += 4 {
			if !same(p[i:i+4], c[i:i+4]) {
				if first < 0 {
					first = i / 4
				}
				last = i / 4
			}
		}
		return first, last
	}
	for range 20000 {
		n := 1 + rng.IntN(40)
		p := make([]byte, 4*n)
		for i := range p {
			p[i] = byte(rng.IntN(256))
			if i%4 == 3 && rng.IntN(2) == 0 {
				p[i] = []byte{0, 1, 254, 255}[rng.IntN(4)]
			}
		}
		// c is p with up to 3 changes, as long as the row is, in a
		// slice with room after it.
		c := append(append([]byte(nil), p...), 1, 2, 3, 4)[:len(p)]
		for range rng.IntN(4) {
			i := rng.IntN(len(c))
			switch rng.IntN(3) {
			case 0:
				c[i] += byte(1 + rng.IntN(255))
			case 1:
				c[i] += byte(1 + rng.IntN(8))
			default:
				c[i|3]++
			}
		}
		limit := 255 * rng.IntN(32)
		lf, ll := losslessDiff(p, c, limit)
		if wf, wl := want(p, c, func(p, c []byte) bool { return string(p) == string(c) }); lf != wf || ll != wl {
			t.Fatalf("losslessDiff(%v, %v) = %d, %d; want %d, %d", p, c, lf, ll, wf, wl)
		}
		f, l := rowdiff.Lossy(p, c, limit)
		if wf, wl := want(p, c, func(p, c []byte) bool { return pixelsAreSimilar(p, c, limit) }); f != wf || l != wl {
			t.Fatalf("rowdiff.Lossy(%v, %v, %d) = %d, %d; want %d, %d", p, c, limit, f, l, wf, wl)
		}
	}
}
