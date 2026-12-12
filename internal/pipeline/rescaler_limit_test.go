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

package pipeline

import (
	"fmt"
	"math"
	"runtime"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
	"github.com/kolesa-team/go-webp/v2/internal/resample"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// rescalerConfigs are the kernel configurations whose rescaler buffers
// the tests measure: every x86 level, and the AVX512 one without and with
// VBMI, whatever the CPU (see resample.SetLevelForTest: the tests only
// initialize rescalers, which builds the kernel tables without running a
// kernel). Other builds have a single configuration and ignore the level.
var rescalerConfigs = []struct {
	name  string
	level cpuinfo.Level
	vbmi  bool
}{
	{"go", cpuinfo.Go, false},
	{"sse41", cpuinfo.SSE41, false},
	{"avx2", cpuinfo.AVX2, false},
	{"avx512-novbmi", cpuinfo.AVX512, false},
	{"avx512-vbmi", cpuinfo.AVX512, true},
}

// forEachRescalerConfig runs f in every configuration of rescalerConfigs.
func forEachRescalerConfig(t *testing.T, f func(t *testing.T, name string)) {
	for _, cfg := range rescalerConfigs {
		restore := resample.SetLevelForTest(cfg.level, cfg.vbmi)
		f(t, cfg.name)
		restore()
	}
}

// pathName names the rows a sink gets: RGBA, or Y'CbCr(A) planes.
func pathName(planes int) string {
	switch planes {
	case 3:
		return "Y'CbCr"
	case 4:
		return "Y'CbCrA"
	}
	return "RGBA"
}

// initPlanes makes the scaling sink s set up its plane rescalers for
// planes planes, as on the first CommitYUV, without importing a row (no
// kernel runs).
func initPlanes(s Sink, planes int) error {
	var a []byte
	if planes == 4 {
		a = []byte{}
	}
	return s.(YUVSink).CommitYUV(0, 0, nil, 0, nil, nil, 0, a, 0)
}

// rescalerGeometries are scales (source and destination sizes) that pick
// every kind of kernel and record table of the 4- and 1-channel
// rescalers: shrinking by spans of up to 8, 16 and 511 pixels and more,
// expanding, keeping the width, around the record sizes and wide.
var rescalerGeometries = []struct{ sw, sh, dw, dh int }{
	{64, 8, 16, 2}, {160, 8, 11, 3}, {1000, 4, 10, 1}, {6000, 2, 5, 1},
	{7, 3, 100, 9}, {33, 5, 33, 5}, {100, 10, 24, 1}, {240, 7, 17, 7},
	{20, 3, 77, 2}, {1, 1, 1, 1}, {9, 9, 3, 2}, {50, 2, 8, 1},
	{1 << 16, 2, 1<<14 + 1, 1}, {5, 2, 1<<16 + 3, 1},
}

// TestRescalerBytesMatchesBuffers checks that rescalerBytes, which
// checkRescalerSize compares with the limit, is never below what a scaling
// sink allocates for its rescalers, and is exactly that with an empty
// pool (except where the RGBA work buffer can hold the planes' one, which
// is then not allocated): in every kernel configuration (with and without the AVX-512 VBMI
// tables, whatever the CPU), on the RGBA and the Y'CbCr(A) paths, the
// planes announced or not. The buffers are measured twice: as the
// capacities of the buffers the sink holds (the RGBA work buffer from
// NewSink, then the planes' work buffer and output rows from the first
// CommitYUV), and as the bytes the runtime counts as allocated meanwhile,
// which may exceed them only by the sink's own small objects and the
// rounding of the allocator (at most 32 KiB in all).
func TestRescalerBytesMatchesBuffers(t *testing.T) {
	forEachRescalerConfig(t, func(t *testing.T, name string) {
		// Process-wide tables (those of the AVX-512 VBMI shrink) are
		// built once, by the first rescaler that needs them.
		if _, _, err := NewSink(Params{SrcW: 64, SrcH: 2, ScaleW: 16, ScaleH: 1}); err != nil {
			t.Fatal(err)
		}
		for _, planes := range []int{0, 3, 4} {
			for _, announce := range []bool{false, true} {
				if planes == 0 && announce {
					continue
				}
				for _, g := range rescalerGeometries {
					p := Params{SrcW: g.sw, SrcH: g.sh, ScaleW: g.dw, ScaleH: g.dh}
					if announce {
						p.YUVPlanes = planes
					}
					what := fmt.Sprintf("%s, %s (announced %v), %dx%d -> %dx%d", name, pathName(planes), announce, g.sw, g.sh, g.dw, g.dh)
					want := rescalerBytes(g.dw, planes)

					// Two collections empty the work buffer pool.
					runtime.GC()
					runtime.GC()
					var m0, m1 runtime.MemStats
					runtime.ReadMemStats(&m0)
					s, _, err := NewSink(p)
					if err != nil {
						t.Fatalf("%s: NewSink: %v", what, err)
					}
					ss := s.(*scaleSink)
					rgba := *ss.work
					if planes > 0 {
						if err := initPlanes(s, planes); err != nil {
							t.Fatalf("%s: CommitYUV: %v", what, err)
						}
					}
					runtime.ReadMemStats(&m1)

					got := 4 * uint64(cap(rgba))
					tight := want
					if planes > 0 {
						q := &ss.yuv
						got += uint64(cap(q.rowY) + cap(q.rowU) + cap(q.rowV) + cap(q.rowA))
						if yuv := *ss.work; unsafe.SliceData(yuv) != unsafe.SliceData(rgba) {
							got += 4 * uint64(cap(yuv))
						} else {
							// The RGBA work buffer holds the planes' one:
							// only with the VBMI tables (512 bytes for any
							// width), for the narrowest scales.
							tight -= uint64(planes) * resample.BufferBytes(g.dw, 1)
							if cap(rgba) <= 10*g.dw {
								t.Errorf("%s: the planes reuse an RGBA work buffer without the VBMI tables", what)
							}
						}
					}
					if got > want {
						t.Errorf("%s: the rescalers take %d bytes, rescalerBytes = %d", what, got, want)
					} else if got != tight {
						t.Errorf("%s: the rescalers take %d bytes with an empty pool, rescalerBytes = %d (want %d)", what, got, want, tight)
					}
					if a := m1.TotalAlloc - m0.TotalAlloc; a < got || a > got+32<<10 {
						t.Errorf("%s: %d bytes allocated, want %d plus at most 32 KiB", what, a, got)
					}
				}
			}
		}
	})
}

// TestRescalerLimitBoundary checks, in every kernel configuration and on
// both paths, that checkRescalerSize accepts the rescalers of exactly the
// limit and refuses one more column with VP8_STATUS_OUT_OF_MEMORY before
// allocating them: in NewSink when the planes are announced (or for RGBA
// rows), else in the first CommitYUV, which then allocates nothing and
// keeps refusing.
func TestRescalerLimitBoundary(t *testing.T) {
	defer func(old uint64) { maxOutputBytes = old }(maxOutputBytes)
	forEachRescalerConfig(t, func(t *testing.T, name string) {
		for _, planes := range []int{0, 3, 4} {
			for _, w := range []int{1, 9, 100, 1001} {
				what := fmt.Sprintf("%s, %s, %d columns", name, pathName(planes), w)
				maxOutputBytes = rescalerBytes(w, planes)
				p := Params{SrcW: 64, SrcH: 64, ScaleW: w, ScaleH: 1, YUVPlanes: planes}
				s, _, err := NewSink(p)
				if err == nil && planes > 0 {
					err = initPlanes(s, planes)
				}
				if err != nil {
					t.Errorf("%s: rescalers of exactly the limit: %v", what, err)
				}
				p.ScaleW++
				if _, _, err := NewSink(p); status.CodeOf(err) != utils.Vp8StatusOutOfMemory {
					t.Errorf("%s: NewSink with one more column: %v, want %v", what, err, utils.Vp8StatusOutOfMemory)
				}
				if planes == 0 {
					continue
				}
				p.YUVPlanes = 0
				s, _, err = NewSink(p)
				if err != nil {
					t.Fatalf("%s: NewSink with one more column, planes not announced: %v", what, err)
				}
				ss := s.(*scaleSink)
				rgba := *ss.work
				for i := 0; i < 2; i++ {
					var m0, m1 runtime.MemStats
					runtime.ReadMemStats(&m0)
					err := initPlanes(s, planes)
					runtime.ReadMemStats(&m1)
					if status.CodeOf(err) != utils.Vp8StatusOutOfMemory {
						t.Errorf("%s: CommitYUV with one more column, planes not announced: %v, want %v", what, err, utils.Vp8StatusOutOfMemory)
					}
					if a := m1.TotalAlloc - m0.TotalAlloc; a > 1<<10 {
						t.Errorf("%s: the refused CommitYUV allocated %d bytes", what, a)
					}
					if q := &ss.yuv; q.init || q.rowY != nil || unsafe.SliceData(*ss.work) != unsafe.SliceData(rgba) {
						t.Errorf("%s: the refused CommitYUV set up the planes", what)
					}
				}
			}
		}
	})
}

// TestRescalerBytesBounds checks rescalerBytes up to the widest scale
// (math.MaxInt32/2 columns): it never overflows, it grows with the width,
// and it is at least libwebp's 36 bytes per column, which the check
// counted before, so that no scale it refused is accepted now. At the
// real limits (16 GiB on 64-bit targets, 2 GiB - 64 KiB on 32-bit ones
// and on wasm) it logs the widest scales accepted; libwebp's count
// accepted up to 477218588 and 59650503 columns.
func TestRescalerBytesBounds(t *testing.T) {
	defer func(old uint64) { maxOutputBytes = old }(maxOutputBytes)
	widths := []int{1, 2, 7, 8, 1000, 1 << 20, 10526558, 53685452, 1<<27 + 5, 1 << 28, 1<<29 + 7, math.MaxInt32/2 - 1, math.MaxInt32 / 2}
	forEachRescalerConfig(t, func(t *testing.T, name string) {
		accepted := name + ": widest scales accepted under 16 GiB / 2 GiB - 64 KiB:"
		for _, planes := range []int{0, 3, 4} {
			prev := uint64(0)
			for _, w := range widths {
				n := rescalerBytes(w, planes)
				// At most 48 bytes per column for RGBA (VBMI tables),
				// 40 per plane and 4 for the rows, plus the record
				// tables' rounding.
				hi := 48*uint64(w) + 536 + uint64(planes)*(40*uint64(w)+72) + 4*uint64(w)
				if n <= prev || n < 36*uint64(w) || n > hi {
					t.Errorf("%s, %s: rescalerBytes(%d) = %d, want above %d, at least %d and at most %d", name, pathName(planes), w, n, prev, 36*uint64(w), hi)
				}
				prev = n
			}
			for _, limit := range []uint64{1 << 34, 1<<31 - 1<<16} {
				maxOutputBytes = limit
				// The widest scale accepted: checkRescalerSize grows
				// monotonically with the width.
				lo, hi := 0, math.MaxInt32/2+1
				for hi-lo > 1 {
					if mid := lo + (hi-lo)/2; checkRescalerSize(mid, planes) == nil {
						lo = mid
					} else {
						hi = mid
					}
				}
				if lo >= math.MaxInt32/2 || rescalerBytes(lo, planes) > limit || rescalerBytes(lo+1, planes) <= limit ||
					status.CodeOf(checkRescalerSize(lo+1, planes)) != utils.Vp8StatusOutOfMemory {
					t.Errorf("%s, %s, limit %d: widest scale accepted %d (rescalerBytes %d)", name, pathName(planes), limit, lo, rescalerBytes(lo, planes))
				}
				if limit == 1<<34 {
					accepted += fmt.Sprintf(" %s %d", pathName(planes), lo)
				} else {
					accepted += fmt.Sprintf(" / %d (%.1f bytes per column);", lo, float64(rescalerBytes(lo, planes))/float64(lo))
				}
			}
		}
		t.Log(accepted)
	})
}
