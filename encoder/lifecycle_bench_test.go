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
	"fmt"
	"image"
	"image/color/palette"
	"math"
	"math/rand"
	"runtime/debug"
	"runtime/metrics"
	"sync"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/internal/bufpool"
)

// The benchmarks below time each step of an Encoder's life on its own, on
// synthetic pictures (no test files, so that a cross-compiled test binary
// runs anywhere): taking the snapshot in NewEncoder for each kind of
// source, Release, and Encoders that are never released. v1 has no
// snapshot pools and no Release, so these steps are measured alone rather
// than against v1; Encode is measured by the README's benchmarks on real
// pictures.
//
// Every benchmark starts from empty pools and a collected heap
// (freshPools) and runs with GOGC=100, no memory limit and the default
// pool budget whatever the environment says (pinGC), so that results
// compare across machines.

var lifecycleSizes = []image.Point{{256, 256}, {1920, 1080}}

type lifecycleSource struct {
	name string
	src  image.Image
	o    *Options
	copy bool // NewEncoder copies or converts the pixels
}

// lifecycleSources returns the source kinds NewEncoder handles differently,
// with the options that select their path: an *image.NRGBA is used in
// place, an *image.YCbCr encoded lossy goes straight to YUV, every other
// source is converted into a pooled NRGBA snapshot. The pictures are
// smooth gradients with some noise, at the origin, as decoders return
// them (an *image.RGBA opaque, as png.Decode gives for RGB files). The last
// two rows are the slow cases: an *image.RGBA with translucent pixels
// (each one unpremultiplied) and an *image.YCbCr whose origin is odd (the
// generic chroma path).
func lifecycleSources(b *testing.B, w, h int) []lifecycleSource {
	oo := lossyLossless(b)
	lossy, lossless := oo[0], oo[1]
	r := image.Rect(0, 0, w, h)
	rnd := rand.New(rand.NewSource(1))
	px := func(x, y, c int) uint8 { return uint8((x*(c+1) + y*(3-c) + rnd.Intn(16)) / 4) }

	nrgba := image.NewNRGBA(r)
	rgba := image.NewRGBA(r)
	translucent := image.NewRGBA(r)
	gray := image.NewGray(r)
	pal := image.NewPaletted(r, palette.WebSafe)
	for y := range h {
		for x := range w {
			i := y*nrgba.Stride + 4*x
			for c := range 3 {
				nrgba.Pix[i+c] = px(x, y, c)
			}
			nrgba.Pix[i+3] = 255
			copy(rgba.Pix[i:i+4], nrgba.Pix[i:i+4])
			a := uint8(rnd.Intn(256))
			for c := range 3 {
				translucent.Pix[i+c] = uint8(uint16(nrgba.Pix[i+c]) * uint16(a) / 255)
			}
			translucent.Pix[i+3] = a
			gray.Pix[y*gray.Stride+x] = px(x, y, 1)
			pal.Pix[y*pal.Stride+x] = px(x, y, 2) % uint8(len(palette.WebSafe))
		}
	}
	return []lifecycleSource{
		{"NRGBA", nrgba, lossy, false},
		{"RGBA", rgba, lossy, true},
		{"Gray", gray, lossy, true},
		{"YCbCr-lossy", smoothYCbCr(r, px), lossy, true},
		{"YCbCr-lossless", smoothYCbCr(r, px), lossless, true},
		{"Paletted", pal, lossy, true},
		{"RGBA-translucent", translucent, lossy, true},
		{"YCbCr-lossy-odd-origin", smoothYCbCr(r.Add(image.Pt(3, 1)), px), lossy, true},
	}
}

func smoothYCbCr(r image.Rectangle, px func(x, y, c int) uint8) *image.YCbCr {
	m := image.NewYCbCr(r, image.YCbCrSubsampleRatio420)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			m.Y[m.YOffset(x, y)] = px(x, y, 0)
			ci := m.COffset(x, y)
			m.Cb[ci], m.Cr[ci] = 96+px(x, y, 1)/4, 160-px(x, y, 2)/4
		}
	}
	return m
}

func BenchmarkLifecycle(b *testing.B) {
	defer pinGC()()
	for _, sz := range lifecycleSizes {
		for _, c := range lifecycleSources(b, sz.X, sz.Y) {
			name := fmt.Sprintf("%dx%d/%s", sz.X, sz.Y, c.name)
			var bytes int64 // copied or converted per NewEncoder
			if c.copy {
				bytes = int64(4 * sz.X * sz.Y)
			}

			// NewEncoder and Release back to back: the snapshot (copy or
			// conversion) with its storage reused from the pools.
			b.Run(name+"/NewEncoder+Release", func(b *testing.B) {
				freshPools()
				warm(b, c)
				b.ReportAllocs()
				b.SetBytes(bytes)
				for b.Loop() {
					e, err := NewEncoder(c.src, c.o)
					if err != nil {
						b.Fatal(err)
					}
					e.Release()
				}
			})

			// Release alone, reported as release-ns/op: it hands the
			// snapshot back to the pools. It is timed inside
			// the loop (with StopTimer around NewEncoder, b.N would grow to
			// fit the short Release into the benchmark time), less the
			// cost of reading the clock, measured on the next read. The
			// ns/op of this row includes NewEncoder and the clock reads:
			// the pair is NewEncoder+Release.
			b.Run(name+"/Release", func(b *testing.B) {
				freshPools()
				warm(b, c)
				var d time.Duration
				n := 0
				for b.Loop() {
					e, err := NewEncoder(c.src, c.o)
					if err != nil {
						b.Fatal(err)
					}
					t0 := time.Now()
					e.Release()
					t1 := time.Now()
					t2 := time.Now()
					d += t1.Sub(t0) - t2.Sub(t1)
					n++
				}
				b.ReportMetric(float64(d.Nanoseconds())/float64(n), "release-ns/op")
			})

			// NewEncoder without Release, as code written for v1 does: every
			// snapshot is allocated and later collected like any other
			// memory. peak-heap-MiB is the largest heap seen above the start
			// (up to v2.0.2, whose safety net handed dropped snapshots back
			// to the pools, it grew by GiBs within a second).
			b.Run(name+"/NewEncoder-unreleased", func(b *testing.B) {
				freshPools()
				b.ReportAllocs()
				b.SetBytes(bytes)
				peak := heapPeak()
				for b.Loop() {
					if _, err := NewEncoder(c.src, c.o); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(peak()/(1<<20), "peak-heap-MiB")
			})
		}
	}
}

// warm makes and releases one Encoder of c, so that the pools hold its
// snapshot storage and B/op does not depend on the number of iterations.
func warm(b *testing.B, c lifecycleSource) {
	e, err := NewEncoder(c.src, c.o)
	if err != nil {
		b.Fatal(err)
	}
	e.Release()
}

// pinGC sets GOGC=100, no memory limit and the default pool budget for the
// benchmarks, whatever the environment says, and returns the function that
// restores the settings.
func pinGC() func() {
	gc := debug.SetGCPercent(100)
	mem := debug.SetMemoryLimit(math.MaxInt64)
	pool := bufpool.SetLimit(bufpool.DefaultLimit)
	return func() {
		bufpool.SetLimit(pool)
		debug.SetMemoryLimit(mem)
		debug.SetGCPercent(gc)
	}
}

// freshPools empties the pools and collects the heap, returning the memory
// to the OS, which also resets the collector's heap goal: buffers kept from
// a previous benchmark, or a heap goal it raised, would change the next
// one's allocations and collections.
func freshPools() {
	bufpool.Trim()
	debug.FreeOSMemory()
}

// heapPeak samples the bytes of heap objects (live and not yet swept) every
// millisecond until the returned function is called, which gives the
// largest value seen above the first sample.
func heapPeak() func() float64 {
	sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	read := func() uint64 {
		metrics.Read(sample)
		return sample[0].Value.Uint64()
	}
	base := read()
	var (
		mu   sync.Mutex
		peak = base
		stop = make(chan struct{})
		done = make(chan struct{})
	)
	go func() {
		defer close(done)
		t := time.NewTicker(time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				v := read()
				mu.Lock()
				peak = max(peak, v)
				mu.Unlock()
			}
		}
	}()
	return func() float64 {
		close(stop)
		<-done
		v := read()
		mu.Lock()
		defer mu.Unlock()
		return float64(max(peak, v) - base)
	}
}
