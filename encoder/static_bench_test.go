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
	"io"
	"math/rand"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/oneshot"
	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
)

// The benchmark and the test below measure Encode alone (NewEncoder is
// outside), for each path of the Encoder: an *image.NRGBA in place, lossy
// (opaque, framed in place, or with alpha, assembled from ALPH and VP8)
// and lossless; an *image.YCbCr and an *image.NYCbCrA with alpha coded
// lossy from their planes; the lossless snapshot of another source and
// its one-shot encode (webp.Encode). The benchmark also times the
// ThreadLevel paths on pictures whose coding passes split among helpers
// (staticSplitCases). They use only what v2.1.0 has (its API,
// internal/oneshot and vp8enc.WavefrontHelpers), so that the file can be
// copied into a checkout of d5ea480 (v2.1.0) to compare the two (see
// staticEncodeAllocs).

// staticEncodeCase is an Encoder path: a source and its options.
type staticEncodeCase struct {
	name    string
	src     image.Image
	o       *Options
	threads bool // ThreadLevel: helper goroutines, if the budget has them
}

// staticSources are the pictures of the cases: smooth gradients with some
// noise, so that the encodes take the time of real pictures rather than
// of noise, opaque or with blocks of transparent and translucent pixels.
type staticSources struct {
	opaque, withAlpha *image.NRGBA
	rgba              *image.RGBA // opaque
	ycc               *image.YCbCr
	nycca             *image.NYCbCrA // with alpha
}

// newStaticSources returns the w x h staticSources.
func newStaticSources(w, h int) staticSources {
	r := image.Rect(0, 0, w, h)
	rnd := rand.New(rand.NewSource(int64(w)))
	s := staticSources{
		opaque:    image.NewNRGBA(r),
		withAlpha: image.NewNRGBA(r),
		rgba:      image.NewRGBA(r),
		ycc:       image.NewYCbCr(r, image.YCbCrSubsampleRatio420),
		nycca:     image.NewNYCbCrA(r, image.YCbCrSubsampleRatio420),
	}
	opaque, withAlpha, rgba, ycc, nycca := s.opaque, s.withAlpha, s.rgba, s.ycc, s.nycca
	for y := range h {
		for x := range w {
			i := y*opaque.Stride + 4*x
			p := opaque.Pix[i : i+4 : i+4]
			p[0] = uint8((x + y + rnd.Intn(8)) / 2)
			p[1] = uint8((2*x + rnd.Intn(8)) / 3)
			p[2] = uint8((3*y + rnd.Intn(8)) / 4)
			p[3] = 0xff
			a := withAlpha.Pix[i : i+4 : i+4]
			copy(a, p)
			switch (x/8*7 + y/8*3) % 5 {
			case 0:
				a[3] = 0
			case 1:
				a[3] = uint8(64 + x%128)
			}
			copy(rgba.Pix[i:i+4], p) // opaque: premultiplied = non-premultiplied
			ycc.Y[ycc.YOffset(x, y)] = p[0]
			nycca.Y[nycca.YOffset(x, y)] = p[0]
			nycca.A[nycca.AOffset(x, y)] = a[3]
			ci := ycc.COffset(x, y)
			ycc.Cb[ci], ycc.Cr[ci] = 96+p[1]/4, 160-p[2]/4
			nycca.Cb[ci], nycca.Cr[ci] = 96+p[1]/4, 160-p[2]/4
		}
	}
	return s
}

// staticOptions returns the lossy (quality 75) or lossless (level 2)
// options of the cases, with or without ThreadLevel.
func staticOptions(tb testing.TB, lossless, threads bool) *Options {
	tb.Helper()
	var o *Options
	var err error
	if lossless {
		o, err = NewLosslessEncoderOptions(PresetDefault, 2)
	} else {
		o, err = NewLossyEncoderOptions(PresetDefault, 75)
	}
	if err != nil {
		tb.Fatal(err)
	}
	o.ThreadLevel = threads
	return o
}

// staticEncodeCases returns the paths of Encode on w x h pictures. At
// 256x256 the alpha plane of a lossy picture is coded on a helper with
// ThreadLevel, which does nothing else there (see staticSplitCases).
func staticEncodeCases(tb testing.TB, w, h int) []staticEncodeCase {
	tb.Helper()
	s := newStaticSources(w, h)
	lossy := func(threads bool) *Options { return staticOptions(tb, false, threads) }
	lossless := staticOptions(tb, true, false)
	return []staticEncodeCase{
		{"NRGBA-lossy", s.opaque, lossy(false), false},
		{"NRGBA-alpha-lossy", s.withAlpha, lossy(false), false},
		{"NRGBA-alpha-lossy-threads", s.withAlpha, lossy(true), true},
		{"YCbCr-lossy", s.ycc, lossy(false), false},
		{"NYCbCrA-alpha-lossy", s.nycca, lossy(false), false},
		{"NYCbCrA-alpha-lossy-threads", s.nycca, lossy(true), true},
		{"NRGBA-lossless", s.opaque, lossless, false},
		{"NRGBA-alpha-lossless", s.withAlpha, lossless, false},
		{"RGBA-lossless-snapshot", s.rgba, lossless, false},
		{"RGBA-lossless-oneshot", oneshot.Source{Image: s.rgba}, lossless, false},
	}
}

// staticSplitCases returns the ThreadLevel paths of Encode on pictures
// large enough for their coding passes to split among helper goroutines,
// if the budget has them free (see TestStaticSplitCases): lossy at
// 704x480 (1320 macroblocks: the analysis in 6 bands, the frame coded as
// a wavefront at method 4, the alpha plane on a helper alongside, which
// leaves the frame the helpers of its passes), lossless at 520x512
// (266240 pixels, at least the 1<<18 of the encoder's parallel stages).
// Their names end in the size.
func staticSplitCases(tb testing.TB) []staticEncodeCase {
	tb.Helper()
	l, ll := newStaticSources(704, 480), newStaticSources(520, 512)
	lossy, lossless := staticOptions(tb, false, true), staticOptions(tb, true, true)
	return []staticEncodeCase{
		{"NRGBA-lossy-threads-704x480", l.opaque, lossy, true},
		{"NRGBA-alpha-lossy-threads-704x480", l.withAlpha, lossy, true},
		{"YCbCr-lossy-threads-704x480", l.ycc, lossy, true},
		{"NYCbCrA-alpha-lossy-threads-704x480", l.nycca, lossy, true},
		{"NRGBA-lossless-threads-520x512", ll.opaque, lossless, true},
		{"RGBA-lossless-oneshot-threads-520x512", oneshot.Source{Image: ll.rgba}, lossless, true},
	}
}

// TestStaticSplitCases checks that the pictures of staticSplitCases are
// large enough for ThreadLevel to split their coding passes, given
// helpers: a lossy frame is coded as a wavefront with at least one helper
// after an analysis in two bands or more (of minBandMBs = 192 macroblocks
// in internal/vp8enc), a lossless encode has the 1<<18 pixels or more
// (minParallelPixels in internal/vp8lenc) of its parallel stages. The
// wavefront helpers are counted at GOMAXPROCS 8, except on wasm, where
// GOMAXPROCS is always 1 and a wavefront has no helper.
func TestStaticSplitCases(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(8))
	wavefront := runtime.GOMAXPROCS(0) >= 2
	if !wavefront {
		if runtime.GOARCH != "wasm" {
			t.Fatalf("GOMAXPROCS = %d after GOMAXPROCS(8)", runtime.GOMAXPROCS(0))
		}
		t.Log("wasm runs on one thread: GOMAXPROCS is always 1, so the wavefront helpers are not counted")
	}
	for _, c := range staticSplitCases(t) {
		b := c.src.Bounds()
		if !c.threads || !c.o.ThreadLevel {
			t.Errorf("%s: no ThreadLevel", c.name)
		}
		if !strings.HasSuffix(c.name, fmt.Sprintf("-%dx%d", b.Dx(), b.Dy())) {
			t.Errorf("%s: the name does not end in the size %dx%d", c.name, b.Dx(), b.Dy())
		}
		cfg, err := c.o.GetConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Lossless {
			if n := b.Dx() * b.Dy(); n < 1<<18 {
				t.Errorf("%s: %d pixels, the lossless stages split from %d", c.name, n, 1<<18)
			}
			continue
		}
		if mbs := ((b.Dx() + 15) >> 4) * ((b.Dy() + 15) >> 4); mbs/192 < 2 {
			t.Errorf("%s: %d macroblocks, one analysis band", c.name, mbs)
		}
		if !wavefront {
			continue
		}
		if n := vp8enc.WavefrontHelpers(b.Dx(), b.Dy(), &vp8enc.Config{Method: cfg.Method, ThreadLevel: true}); n < 1 {
			t.Errorf("%s: vp8enc.WavefrontHelpers = %d, want 1 or more", c.name, n)
		}
	}
}

func BenchmarkStaticEncode(b *testing.B) {
	cases := staticEncodeCases(b, 256, 256)
	cases = append(cases, staticSplitCases(b)...)
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			e, err := NewEncoder(c.src, c.o)
			if err != nil {
				b.Fatal(err)
			}
			defer e.Release()
			b.ReportAllocs()
			for b.Loop() {
				if err := e.Encode(io.Discard); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// staticEncodeAllocs holds, for each case of staticEncodeCases(64, 48)
// without ThreadLevel in turn, the allocations of an Encode at v2.1.0
// (d5ea480) and the bytes they take (see TestStaticEncodeAllocs).
var staticEncodeAllocs = []struct{ allocs, bytes uint64 }{
	{3, 384},    // NRGBA-lossy
	{23, 21072}, // NRGBA-alpha-lossy
	{2, 272},    // YCbCr-lossy
	{22, 20944}, // NYCbCrA-alpha-lossy
	{10, 20600}, // NRGBA-lossless
	{9, 20488},  // NRGBA-alpha-lossless
	{10, 20600}, // RGBA-lossless-snapshot
	{10, 20600}, // RGBA-lossless-oneshot
}

// TestStaticEncodeAllocs checks that Encode makes no more allocations, of
// no more bytes, than at v2.1.0 on each of its paths (which moved to
// encodePayload in v2.3.0). The counts are those of a steady state, where
// only the output and what the pools do not hold are allocated: the garbage
// collector is off while the test measures, so that the pools keep their
// buffers, and GOMAXPROCS is 1, so that the goroutine never finds the
// pools of another P (the fewest of three measures are taken all the
// same). ThreadLevel is left out: what it allocates depends on the helper
// budget. Set ENCODER_PRINT_ALLOCS to print the counts.
func TestStaticEncodeAllocs(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random under the race detector")
	}
	if runtime.GOARCH == "wasm" || strconv.IntSize == 32 {
		t.Skip("measured on 64-bit platforms")
	}
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	type count struct{ allocs, bytes uint64 }
	var got []count
	var names []string
	for _, c := range staticEncodeCases(t, 64, 48) {
		if c.threads {
			continue
		}
		e, err := NewEncoder(c.src, c.o)
		if err != nil {
			t.Fatal(err)
		}
		encode := func() {
			if err := e.Encode(io.Discard); err != nil {
				t.Fatal(err)
			}
		}
		encode() // fills the pools
		var n count
		for i := range 3 {
			const runs = 4
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			for range runs {
				encode()
			}
			runtime.ReadMemStats(&m1)
			m := count{(m1.Mallocs - m0.Mallocs) / runs, (m1.TotalAlloc - m0.TotalAlloc) / runs}
			if i == 0 || m.allocs < n.allocs {
				n.allocs = m.allocs
			}
			if i == 0 || m.bytes < n.bytes {
				n.bytes = m.bytes
			}
		}
		e.Release()
		got = append(got, n)
		names = append(names, c.name)
	}
	if os.Getenv("ENCODER_PRINT_ALLOCS") != "" {
		for i, n := range got {
			fmt.Printf("\t{%d, %d}, // %s\n", n.allocs, n.bytes, names[i])
		}
	}
	if len(got) != len(staticEncodeAllocs) {
		t.Fatalf("%d cases, %d reference counts", len(got), len(staticEncodeAllocs))
	}
	for i, n := range got {
		if want := staticEncodeAllocs[i]; n.allocs > want.allocs || n.bytes > want.bytes {
			t.Errorf("%s: Encode makes %d allocations of %d bytes, %d of %d bytes at v2.1.0",
				names[i], n.allocs, n.bytes, want.allocs, want.bytes)
		}
	}
}
