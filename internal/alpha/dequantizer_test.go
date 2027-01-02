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

package alpha

import (
	"bytes"
	"math/rand"
	"runtime"
	"runtime/debug"
	"testing"
)

// TestDequantizer checks that a Dequantizer gives the output of
// Dequantize on planes of different sizes and strengths (its scratch rows
// grow and shrink back to a prefix), keeps its memory, and then smooths a
// plane without allocating even after a collection has emptied the pool
// of Dequantize (which then allocates its scratch rows again). Release
// gives the memory back to the pool, where the first call of the next
// Dequantizer finds it.
func TestDequantizer(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	var q Dequantizer
	var kept *smoother
	for i, c := range []struct{ w, h, stride, strength int }{
		{64, 48, 70, 100}, {300, 20, 300, 50}, {7, 9, 7, 100}, {300, 30, 301, 25}, {5, 5, 5, 0}, {64, 48, 64, 75},
	} {
		p := make([]byte, (c.h-1)*c.stride+c.w)
		for j := range p {
			p[j] = byte(r.Intn(5) * 60)
		}
		want := append([]byte(nil), p...)
		if err := Dequantize(want, c.w, c.h, c.stride, c.strength); err != nil {
			t.Fatal(err)
		}
		if err := q.Dequantize(p, c.w, c.h, c.stride, c.strength); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(p, want) {
			t.Fatalf("plane %d (%dx%d, strength %d): the output of the Dequantizer differs", i, c.w, c.h, c.strength)
		}
		if kept == nil {
			kept = q.sm
		} else if q.sm != kept {
			t.Fatalf("plane %d: the Dequantizer changed its memory", i)
		}
	}
	if err := q.Dequantize(nil, 4, 4, 4, 100); err == nil {
		t.Error("a Dequantizer smoothed a missing plane")
	}

	if raceEnabled {
		return // allocation counts are not meaningful under the race detector
	}
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	p := make([]byte, 300*30)
	for j := range p {
		p[j] = byte(r.Intn(5) * 60)
	}
	measure := func(f func([]byte, int, int, int, int) error) uint64 {
		if err := f(p, 300, 30, 300, 100); err != nil { // warm up
			t.Fatal(err)
		}
		runtime.GC()
		runtime.GC() // a pooled smoother survives one collection in the victim cache
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		if err := f(p, 300, 30, 300, 100); err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&b)
		return b.TotalAlloc - a.TotalAlloc
	}
	pooled, own := measure(Dequantize), measure(q.Dequantize)
	// Another goroutine of the process (the testing package's) may
	// allocate meanwhile, a few bytes, or more (5096 bytes once on a
	// Windows runner of GitHub's): take the least of a few calls.
	for i := 0; i < 4 && own > 64; i++ {
		own = min(own, measure(q.Dequantize))
	}
	t.Logf("after a collection: %d bytes with the pool, %d with a Dequantizer", pooled, own)
	if own > 64 {
		t.Errorf("a warm Dequantizer allocates %d bytes", own)
	}
	if pooled < 4<<10 {
		t.Errorf("Dequantize allocates %d bytes after a collection: the test no longer measures the pool", pooled)
	}

	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1)) // one per-P pool
	runtime.GC()
	runtime.GC() // the pool is empty
	sm := q.sm
	q.Release()
	if q.sm != nil {
		t.Fatal("Release kept the memory")
	}
	var next Dequantizer
	if err := next.Dequantize(p, 300, 30, 300, 100); err != nil {
		t.Fatal(err)
	}
	if next.sm != sm {
		t.Error("a new Dequantizer did not take the released memory from the pool")
	}
}
