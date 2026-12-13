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

// TestArenaChunks checks the arena of the sub-images: a sub-image takes
// the first chunk with room for it, or a new one at least twice as large
// as the last; the earlier sub-images stay where they are; after reset,
// the same requests take the same memory, without allocating; trimArena
// keeps the first chunks up to its limit.
func TestArenaChunks(t *testing.T) {
	d := new(decoder)
	d.reset()
	sizes := []int{1000, 5000, 3000, 100, 9000, 1}
	first := make([][]uint32, len(sizes))
	for i, n := range sizes {
		first[i] = d.allocArena(n)
		if len(first[i]) != n || cap(first[i]) != n {
			t.Fatalf("sub-image %d: len %d cap %d, want %d", i, len(first[i]), cap(first[i]), n)
		}
		for j := range first[i] {
			first[i][j] = uint32(i)
		}
	}
	for i := range first {
		for _, v := range first[i] {
			if v != uint32(i) {
				t.Fatalf("sub-image %d overwritten", i)
			}
		}
	}
	caps := func() []int {
		var c []int
		for _, a := range d.arena {
			c = append(c, cap(a))
		}
		return c
	}
	if got, want := caps(), []int{1024, 5000, 10000, 20000}; !slices.Equal(got, want) {
		t.Fatalf("chunks %v, want %v", got, want)
	}
	if n := testing.AllocsPerRun(10, func() {
		d.reset()
		for i, n := range sizes {
			if p := d.allocArena(n); &p[0] != &first[i][0] {
				t.Fatalf("sub-image %d moved after reset", i)
			}
		}
	}); n != 0 {
		t.Errorf("%v allocations after reset", n)
	}

	d.trimArena(1024 + 5000 + 10000)
	if got, want := caps(), []int{1024, 5000, 10000}; !slices.Equal(got, want) {
		t.Fatalf("trimmed to %v, want %v", got, want)
	}
	d.trimArena(1023)
	if len(d.arena) != 0 {
		t.Fatalf("trimmed to %v", caps())
	}
}

// TestState decodes the lossless fixtures one after the other, in two
// orders, with and without threads, all with one State: every picture
// comes out as with a decode of its own, and between decodes the State
// refers neither to the input nor to the sink. Release empties it, and it
// works again.
func TestState(t *testing.T) {
	names := make([]string, 0, len(losslessFixtures))
	for name := range losslessFixtures {
		names = append(names, name)
	}
	slices.Sort(names)
	order := append(slices.Clone(names), names...)
	slices.Reverse(order[len(names):])
	var s State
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
		}
	}
}
