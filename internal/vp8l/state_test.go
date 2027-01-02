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

package vp8l

import (
	"crypto/sha256"
	"encoding/hex"
	"image"
	"slices"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
)

// TestSubImageRoles checks the buffers of the sub-images: each role has
// its own, which a request of that role takes whole (no other sub-image
// shares it); after reset, requests of the same sizes or smaller take
// the same memory, without allocating; a larger request makes a new
// buffer for its role alone; trimSub keeps the buffers, in the order of
// the roles, while they fit in its limit.
func TestSubImageRoles(t *testing.T) {
	d := new(decoder)
	d.reset()
	sizes := [numSubRoles]int{3000, 2000, 256, 256, 5000}
	var first [numSubRoles][]uint32
	for r, n := range sizes {
		first[r] = d.allocSub(r, n)
		if len(first[r]) != n || cap(first[r]) != n {
			t.Fatalf("role %d: len %d cap %d, want %d", r, len(first[r]), cap(first[r]), n)
		}
		for j := range first[r] {
			first[r][j] = uint32(r)
		}
	}
	for r := range first {
		for _, v := range first[r] {
			if v != uint32(r) {
				t.Fatalf("sub-image of role %d overwritten", r)
			}
		}
	}
	if n := testing.AllocsPerRun(10, func() {
		d.reset()
		for r, n := range sizes {
			if p := d.allocSub(r, n-r); &p[0] != &first[r][0] || len(p) != n-r {
				t.Fatalf("role %d: moved after reset, or %d pixels", r, len(p))
			}
		}
	}); n != 0 {
		t.Errorf("%v allocations after reset", n)
	}
	if p := d.allocSub(subEntropy, 5001); &p[0] == &first[subEntropy][0] || len(p) != 5001 {
		t.Fatal("a larger entropy image in the old buffer")
	}
	for r := range subEntropy {
		if &d.sub[r][:1][0] != &first[r][0] {
			t.Fatalf("role %d moved for a larger entropy image", r)
		}
	}

	caps := func() []int {
		var c []int
		for _, b := range d.sub {
			c = append(c, cap(b))
		}
		return c
	}
	d.trimSub(3000 + 2000 + 256 + 256 + 5000)
	if got, want := caps(), []int{3000, 2000, 256, 256, 0}; !slices.Equal(got, want) {
		t.Fatalf("trimmed to %v, want %v", got, want)
	}
	d.trimSub(1023)
	if got, want := caps(), []int{0, 0, 256, 256, 0}; !slices.Equal(got, want) {
		t.Fatalf("trimmed to %v, want %v", got, want)
	}
}

// layoutStream returns the VP8L bitstream of a w x h picture with the
// transforms and coding tools of layout, in its order: "pred" (a
// predictor on tiles of 4 pixels), "cross" (a cross-colour transform on
// tiles of 4 pixels), "green" (subtract green), "pal256" and "pal16"
// (colour indexing of 256 or 16 colours), then "cache" (a colour cache of
// 1024 entries) and "meta" (meta Huffman codes on tiles of 4 pixels).
// Every code has one symbol, so the stream takes a few dozen bytes.
func layoutStream(w, h int, layout ...string) []byte {
	var b []byte
	nbit := uint(0)
	put := func(v uint32, n uint) {
		for i := range n {
			if nbit%8 == 0 {
				b = append(b, 0)
			}
			b[len(b)-1] |= byte(v>>i&1) << (nbit % 8)
			nbit++
		}
	}
	one := func(v uint32) { // a simple code of one symbol
		put(1, 1)
		put(0, 1)
		if v < 2 {
			put(0, 1)
			put(v, 1)
		} else {
			put(1, 1)
			put(v, 8)
		}
	}
	codes := func(a, r, g, bl uint32) { one(g); one(r); one(bl); one(a); one(0) }
	put(signature, 8)
	put(uint32(w-1), 14)
	put(uint32(h-1), 14)
	put(1, 1) // alpha hint
	put(0, 3) // version
	cache, meta := false, false
	for _, step := range layout {
		switch step {
		case "pred", "cross":
			put(1, 1)
			if step == "pred" {
				put(predictorTransform, 2)
			} else {
				put(crossColorTransform, 2)
			}
			put(0, 3) // tiles of 4
			put(0, 1) // no colour cache
			codes(0, 5, 11, 3)
		case "green":
			put(1, 1)
			put(subtractGreenTransform, 2)
		case "pal256", "pal16":
			n := uint32(256)
			if step == "pal16" {
				n = 16
			}
			put(1, 1)
			put(colorIndexingTransform, 2)
			put(n-1, 8)
			put(0, 1)
			codes(17, 3, 5, 7)
		case "cache":
			cache = true
		case "meta":
			meta = true
		default:
			panic(step)
		}
	}
	put(0, 1) // no more transforms
	if cache {
		put(1, 1)
		put(10, 4)
	} else {
		put(0, 1)
	}
	if meta {
		put(1, 1)
		put(0, 3) // tiles of 4
		put(0, 1) // no colour cache
		codes(0, 0, 0, 0)
	} else {
		put(0, 1)
	}
	codes(200, 40, 9, 70)
	return b
}

// TestStateLayouts decodes pictures of different layouts, and alpha
// planes of the same layouts (NewAlphaDecoderState), one after the other
// with one State, the small sub-images first and the large ones last,
// which a list of arena chunks growing by doubling held at 7 times the
// largest sub-image: every picture and plane is the one a decode of its
// own gives, every decode works in the same memory, and the State never
// holds more than MaxWorkingMemory of the size, its sub-images never more
// than 3 tiles of 4 pixels per 16 pixels and 512 pixels of palette,
// whatever the order.
func TestStateLayouts(t *testing.T) {
	const w, h = 1000, 600
	layouts := [][]string{
		{"pred"},
		{"pred", "cross"},
		{"pal256", "pred", "cross", "meta"},
		{"pred", "cross", "pal256", "meta"},
		{"pal16", "pred", "cross", "green", "cache", "meta"},
		{"pal16"}, // the 8-bit path of alpha planes
		{"green", "pred"},
		{"pred", "cross", "green", "cache", "meta"},
	}
	order := append(slices.Clone(layouts), layouts...)
	slices.Reverse(order[len(layouts):])
	tiles := ((w + 3) / 4) * ((h + 3) / 4)
	var s State
	var kept *decoder
	var kept1 AlphaDecoder // the decoder of the planes decoded with Init
	check := func(what string, layout []string, k int) {
		t.Helper()
		d := s.d
		if kept != nil && d != kept {
			t.Fatalf("%s %v (decode %d): new working memory", what, layout, k)
		}
		kept = d
		sub := 0
		for _, b := range d.sub {
			sub += cap(b)
		}
		if sub > 3*tiles+512 {
			t.Fatalf("%s %v (decode %d): sub-images of %d pixels, over %d", what, layout, k, sub, 3*tiles+512)
		}
		if total := 4*uint64(sub+cap(d.argb)+cap(d.rows)) + uint64(cap(d.ib)); total > MaxWorkingMemory(w, h) {
			t.Fatalf("%s %v (decode %d): %d bytes, over MaxWorkingMemory %d", what, layout, k, total, MaxWorkingMemory(w, h))
		}
		if d.sink != nil || d.br.data != nil || d.alpha != nil {
			t.Fatalf("%s %v (decode %d): the State refers to the input or the sink", what, layout, k)
		}
	}
	for k, layout := range order {
		data := layoutStream(w, h, layout...)
		want := image.NewNRGBA(image.Rect(0, 0, w, h))
		must(t, Decode(data, pipeline.NewDirect(want)), layout)
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		must(t, DecodeWithOptions(data, pipeline.NewDirect(img), &Options{UseThreads: k%2 == 1, State: &s}), layout)
		if !slices.Equal(img.Pix, want.Pix) {
			t.Fatalf("%v (decode %d): differs from a decode without State", layout, k)
		}
		check("picture", layout, k)

		wantPlane := make([]byte, w*h)
		must(t, DecodeAlpha(data[5:], w, h, wantPlane), layout)
		a := &kept1
		if k%2 == 0 {
			var err error
			a, err = NewAlphaDecoderState(data[5:], w, h, &s)
			must(t, err, layout)
		} else {
			must(t, a.Init(data[5:], w, h, &s), layout)
		}
		plane := make([]byte, w*h)
		must(t, a.DecodeRows(plane, h/3), layout)
		must(t, a.DecodeRows(plane, h), layout)
		a.Close()
		if !slices.Equal(plane, wantPlane) {
			t.Fatalf("%v (alpha %d): differs from a decode without State", layout, k)
		}
		check("alpha plane", layout, k)
	}
	// A header that fails leaves the State as it was, and Init the
	// AlphaDecoder closed.
	if _, err := NewAlphaDecoderState([]byte{0xff, 0xff}, w, h, &s); err == nil {
		t.Fatal("a broken alpha header passed")
	}
	check("broken alpha plane", nil, len(order))
	// Init closes the decoder that a still holds.
	pred := layoutStream(w, h, "pred")[5:]
	must(t, kept1.Init(pred, w, h, &s), nil)
	must(t, kept1.DecodeRows(make([]byte, w*h), 7), nil)
	must(t, kept1.Init(pred, w, h, &s), nil)
	if kept1.Rows() != 0 {
		t.Fatalf("Init kept %d rows of the previous plane", kept1.Rows())
	}
	if err := kept1.Init([]byte{0xff, 0xff}, w, h, &s); err == nil {
		t.Fatal("a broken alpha header passed Init")
	}
	if kept1.d != nil || kept1.DecodeRows(make([]byte, w*h), 1) == nil {
		t.Fatal("an AlphaDecoder whose Init failed is not closed")
	}
	check("broken alpha plane of Init", nil, len(order)+1)
}

// TestMaxWorkingMemory checks the bound of the working memory against the
// buffers of the largest decodes: a picture small enough to be decoded
// whole, and a 16384 x 16384 one, where the window of the decoded pixels
// slides.
func TestMaxWorkingMemory(t *testing.T) {
	for _, c := range []struct {
		w, h int
		want uint64
	}{
		{1, 1, 4*(1+17+3+512) + 1},
		{0, 0, 4 * 512},
		{100, 30, 4*(3000+1700+3*25*8+512) + 3000},
		{16384, 16384, 5*(maxPlaneDist+maxPlaneDist/2+18*16384+2*maxCopyLength) + 4*(17*16384+3*4096*4096+512)},
		{16384, 1, 5*16384 + 4*(17*16384+3*4096+512)},
	} {
		if got := MaxWorkingMemory(c.w, c.h); got != c.want {
			t.Errorf("MaxWorkingMemory(%d, %d) = %d, want %d", c.w, c.h, got, c.want)
		}
	}
}

// TestState decodes the lossless fixtures one after the other, in two
// orders, with and without threads, all with one State: every picture
// comes out as with a decode of its own, every decode works in the same
// memory, and between decodes the State refers neither to the input nor
// to the sink. Release empties it, and it works again.
func TestState(t *testing.T) {
	names := make([]string, 0, len(losslessFixtures))
	for name := range losslessFixtures {
		names = append(names, name)
	}
	slices.Sort(names)
	order := append(slices.Clone(names), names...)
	slices.Reverse(order[len(names):])
	var s State
	var kept *decoder
	for k, name := range order {
		payload := findChunk(readFixture(t, "lossless", name), "VP8L")
		w, h, _, err := DecodeHeader(payload)
		must(t, err)
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		must(t, DecodeWithOptions(payload, pipeline.NewDirect(img), &Options{UseThreads: k%2 == 1, State: &s}), name)
		sum := sha256.Sum256(img.Pix)
		if hex.EncodeToString(sum[:]) != losslessFixtures[name] {
			t.Fatalf("%s (decode %d): differs", name, k)
		}
		d := s.d
		if d == nil {
			t.Fatal("no decoder in the State")
		}
		if kept != nil && d != kept {
			t.Fatalf("%s (decode %d): new working memory", name, k)
		}
		kept = d
		if d.sink != nil || d.br.data != nil || d.alpha != nil || d.buf != nil || d.async != nil {
			t.Fatalf("%s: the State refers to the input or the sink", name)
		}
		for i := range d.transforms {
			if d.transforms[i].data != nil {
				t.Fatalf("%s: the State keeps transform %d", name, i)
			}
		}
		for i := range d.groups {
			if g := &d.groups[i]; g.packed != nil || slices.ContainsFunc(g.trees[:], func(t []huffCode) bool { return t != nil }) {
				t.Fatalf("%s: the State keeps Huffman group %d", name, i)
			}
		}
		if k == len(names) {
			s.Release()
			if s.d != nil {
				t.Fatal("Release kept the decoder")
			}
			kept = nil
		}
	}
}
