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

package resample

import (
	"math"
	"reflect"
	"runtime"
	"runtime/debug"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// bufferConfig is a kernel configuration whose buffer sizes the tests
// check (see SetLevelForTest).
type bufferConfig struct {
	name  string
	level cpuinfo.Level
	vbmi  bool
}

// bufferConfigs are every x86 level, and the AVX512 one without and with
// VBMI, whatever the CPU: only Init runs, which builds the kernel tables
// without running a kernel. SetLevelForTest ignores them on other builds,
// which have a single configuration.
var bufferConfigs = []bufferConfig{
	{"go", cpuinfo.Go, false},
	{"sse41", cpuinfo.SSE41, false},
	{"avx2", cpuinfo.AVX2, false},
	{"avx512-novbmi", cpuinfo.AVX512, false},
	{"avx512-vbmi", cpuinfo.AVX512, true},
}

// forEachBufferConfig runs f as a subtest in every configuration of
// bufferConfigs.
func forEachBufferConfig(t *testing.T, f func(t *testing.T, cfg bufferConfig)) {
	t.Helper()
	for _, cfg := range bufferConfigs {
		t.Run(cfg.name, func(t *testing.T) { cfg.run(func() { f(t, cfg) }) })
	}
}

// run runs f with the level of cfg forced, and restores the level when f
// returns or ends its goroutine (as t.Fatal does): left forced to a level
// the CPU lacks, it would make the next tests of the package run kernels
// the CPU cannot execute.
func (cfg bufferConfig) run(f func()) {
	defer SetLevelForTest(cfg.level, cfg.vbmi)()
	f()
}

// TestBufferConfigRestoresLevel checks that bufferConfig.run restores the
// kernel level in every configuration, also when f ends its goroutine
// with runtime.Goexit, as t.Fatal does. The level shows in the sizes of
// the work buffers (the AVX-512 VBMI tables, on amd64).
func TestBufferConfigRestoresLevel(t *testing.T) {
	sizes := func() [2]uint64 { return [2]uint64{BufferBytes(1, 4), BufferBytes(17, 1)} }
	want := sizes()
	forced := map[string][2]uint64{}
	for _, cfg := range bufferConfigs {
		for _, exit := range []bool{false, true} {
			done := make(chan struct{})
			go func() {
				defer close(done)
				cfg.run(func() {
					forced[cfg.name] = sizes()
					if exit {
						runtime.Goexit()
					}
				})
			}()
			<-done
			if got := sizes(); got != want {
				t.Errorf("%s (runtime.Goexit %v): after run the buffers take %v bytes, want %v as before", cfg.name, exit, got, want)
			}
		}
	}
	// On amd64 with assembly, the VBMI configuration differs; other
	// builds have a single level.
	t.Logf("buffer sizes per configuration: %v", forced)
}

// bufferWidths are destination widths from 1 to the largest Init accepts,
// around the record sizes (4 and 8 pixels) and where BufferSize overflows
// a 32-bit int.
var bufferWidths = []int{
	1, 2, 3, 4, 5, 7, 8, 9, 15, 16, 17, 31, 32, 33, 1000, 1<<16 + 1,
	1<<20 + 3, 1<<27 - 1, 1 << 27, 1<<27 + 5, 53685452, 1 << 28, 1<<29 + 7,
	math.MaxInt32/2 - 1, math.MaxInt32 / 2,
}

// TestBufferBytes checks BufferBytes against the sizes written out from
// the code of each build (wantArchCells), in every kernel configuration,
// up to the largest width Init accepts, and BufferSize against it where
// it fits an int. It also pins the bytes per destination pixel that the
// limit of internal/pipeline relies on: 40 to 48 (plus 536) for 4
// channels, 16 to 40 (plus 72) for 1.
func TestBufferBytes(t *testing.T) {
	forEachBufferConfig(t, func(t *testing.T, cfg bufferConfig) {
		for c := 1; c <= 4; c++ {
			for _, w := range bufferWidths {
				uw, uc := uint64(w), uint64(c)
				want := 4 * (2*uw*uc + 2*uw + wantArchCells(uw, uc, cfg))
				if got := BufferBytes(w, c); got != want {
					t.Errorf("%s: BufferBytes(%d, %d) = %d, want %d", cfg.name, w, c, got, want)
				}
				if want/4 <= math.MaxInt {
					if got := BufferSize(w, c); uint64(got) != want/4 {
						t.Errorf("%s: BufferSize(%d, %d) = %d, want %d", cfg.name, w, c, got, want/4)
					}
				}
				lo, hi := 8*uw*uc+8*uw, 8*uw*uc+8*uw
				switch c {
				case 1:
					hi += 24*uw + 72
				case 4:
					hi += 8*uw + 536
				}
				if want < lo || want > hi {
					t.Errorf("%s: BufferBytes(%d, %d) = %d, want %d to %d", cfg.name, w, c, want, lo, hi)
				}
			}
		}
	})
}

// bufferGeometries are rescaler geometries (source width, destination
// width, channels) that pick every kind of kernel and record table.
var bufferGeometries = []struct{ sw, dw, c int }{
	{64, 16, 4},   // spans of 4: AVX2 windows, AVX-512 VBMI records
	{160, 11, 4},  // spans of up to 16
	{1000, 10, 4}, // spans of 100: SSE4.1, NEON
	{6000, 5, 4},  // spans of 1200: Go
	{7, 100, 4},   // expansion
	{33, 33, 4},   // same width
	{1 << 16, 1<<14 + 1, 4},
	{100, 21, 1}, // spans of up to 5: shrink1P, TBL16
	{240, 17, 1}, // spans of up to 15: shrink1S
	{4000, 9, 1}, // spans of 445
	{20, 77, 1},  // expansion
	{1 << 16, 1<<13 + 3, 1},
	{50, 7, 3}, {9, 30, 2}, {1, 1, 4}, {3, 2, 1},
}

// TestInitAllocatesBufferBytes checks, in every kernel configuration, that
// what Init allocates when it is given no work buffer is exactly
// BufferBytes: one buffer of that size (two allocations with New's
// Rescaler), which holds every record table the selected kernel uses.
// Given a buffer of BufferSize cells, it allocates nothing.
func TestInitAllocatesBufferBytes(t *testing.T) {
	forEachBufferConfig(t, func(t *testing.T, cfg bufferConfig) {
		for _, g := range bufferGeometries {
			r, err := New(g.sw, 3, g.dw, 2, g.c)
			if err != nil {
				t.Fatalf("%s: New(%d, 3, %d, 2, %d): %v", cfg.name, g.sw, g.dw, g.c, err)
			}
			want := BufferBytes(g.dw, g.c)
			if got := 4 * uint64(cap(r.work)); got != want {
				t.Errorf("%s: %d -> %d, %d channels: work buffer of %d bytes, want %d", cfg.name, g.sw, g.dw, g.c, got, want)
			}
			checkTablesInside(t, cfg.name, r)
			if n := allocsNoGC(func() { New(g.sw, 3, g.dw, 2, g.c) }); n != 2 {
				t.Errorf("%s: New(%d, 3, %d, 2, %d) makes %v allocations, want 2 (the Rescaler and its work buffer)", cfg.name, g.sw, g.dw, g.c, n)
			}
			work := make([]uint32, BufferSize(g.dw, g.c))
			if n := allocsNoGC(func() { r.Init(g.sw, 3, g.dw, 2, g.c, work) }); n != 0 {
				t.Errorf("%s: Init(%d, 3, %d, 2, %d) with a work buffer of BufferSize cells makes %v allocations, want 0", cfg.name, g.sw, g.dw, g.c, n)
			}
			if unsafe.SliceData(r.work) != unsafe.SliceData(work) {
				t.Errorf("%s: Init(%d, 3, %d, 2, %d) did not use the work buffer of BufferSize cells", cfg.name, g.sw, g.dw, g.c)
			}
			checkTablesInside(t, cfg.name, r)
		}
	})
}

// allocsNoGC is testing.AllocsPerRun with the garbage collector off: a
// collection started by the large buffers could allocate on its own.
func allocsNoGC(f func()) float64 {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	return testing.AllocsPerRun(5, f)
}

// checkTablesInside checks that every slice of r's kernel state (the
// record tables) lies in r's work buffer.
func checkTablesInside(t *testing.T, name string, r *Rescaler) {
	t.Helper()
	lo := uintptr(unsafe.Pointer(unsafe.SliceData(r.work)))
	hi := lo + 4*uintptr(cap(r.work))
	v := reflect.ValueOf(&r.arch).Elem()
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.Kind() != reflect.Slice || f.Len() == 0 {
			continue
		}
		p, n := f.Pointer(), uintptr(f.Cap())*f.Type().Elem().Size()
		if p < lo || p+n > hi {
			t.Errorf("%s: %d -> %d, %d channels: arch.%s [%#x, %#x) is outside the work buffer [%#x, %#x)",
				name, r.srcWidth, r.dstWidth, r.numChannels, v.Type().Field(i).Name, p, p+n, lo, hi)
		}
	}
}
