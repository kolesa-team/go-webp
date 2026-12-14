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
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/oneshot"
)

// The benchmark and the test below measure Encode alone (NewEncoder is
// outside), for each path of the Encoder: an *image.NRGBA in place, lossy
// (opaque, framed in place, or with alpha, assembled from ALPH and VP8)
// and lossless; an *image.YCbCr and an *image.NYCbCrA with alpha coded
// lossy from their planes; the lossless snapshot of another source and
// its one-shot encode (webp.Encode). They use only the API of v2.1.0, so
// that the file can be copied into a checkout of d5ea480 (v2.1.0) to
// compare the two (see staticEncodeAllocs).

// staticEncodeCase is an Encoder path: a source and its options.
type staticEncodeCase struct {
	name    string
	src     image.Image
	o       *Options
	threads bool // ThreadLevel: helper goroutines, if the budget has them
}

// staticEncodeCases returns the paths of Encode on w x h pictures (smooth
// gradients with some noise, so that the encodes take the time of real
// pictures rather than of noise). At 256x256 the alpha plane of a lossy
// picture is coded on a helper with ThreadLevel.
func staticEncodeCases(tb testing.TB, w, h int) []staticEncodeCase {
	tb.Helper()
	r := image.Rect(0, 0, w, h)
	rnd := rand.New(rand.NewSource(int64(w)))
	opaque := image.NewNRGBA(r)
	withAlpha := image.NewNRGBA(r)
	rgba := image.NewRGBA(r)
	ycc := image.NewYCbCr(r, image.YCbCrSubsampleRatio420)
	nycca := image.NewNYCbCrA(r, image.YCbCrSubsampleRatio420)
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
	lossy := func(threads bool) *Options {
		o, err := NewLossyEncoderOptions(PresetDefault, 75)
		if err != nil {
			tb.Fatal(err)
		}
		o.ThreadLevel = threads
		return o
	}
	lossless, err := NewLosslessEncoderOptions(PresetDefault, 2)
	if err != nil {
		tb.Fatal(err)
	}
	return []staticEncodeCase{
		{"NRGBA-lossy", opaque, lossy(false), false},
		{"NRGBA-alpha-lossy", withAlpha, lossy(false), false},
		{"NRGBA-alpha-lossy-threads", withAlpha, lossy(true), true},
		{"YCbCr-lossy", ycc, lossy(false), false},
		{"NYCbCrA-alpha-lossy", nycca, lossy(false), false},
		{"NYCbCrA-alpha-lossy-threads", nycca, lossy(true), true},
		{"NRGBA-lossless", opaque, lossless, false},
		{"NRGBA-alpha-lossless", withAlpha, lossless, false},
		{"RGBA-lossless-snapshot", rgba, lossless, false},
		{"RGBA-lossless-oneshot", oneshot.Source{Image: rgba}, lossless, false},
	}
}

func BenchmarkStaticEncode(b *testing.B) {
	for _, c := range staticEncodeCases(b, 256, 256) {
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
