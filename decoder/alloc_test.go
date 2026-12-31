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

package decoder

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"os"
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/resample"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// riffFile wraps chunks into a RIFF/WEBP container.
func riffFile(chunks ...[]byte) []byte {
	n := 4
	for _, c := range chunks {
		n += len(c)
	}
	b := []byte("RIFF")
	b = binary.LittleEndian.AppendUint32(b, uint32(n))
	b = append(b, "WEBP"...)
	for _, c := range chunks {
		b = append(b, c...)
	}
	return b
}

func riffChunk(tag string, p []byte) []byte {
	b := []byte(tag)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(p)))
	b = append(b, p...)
	if len(p)&1 != 0 {
		b = append(b, 0)
	}
	return b
}

// vp8Frame returns a key frame header for a w x h frame with the given first
// partition length, followed by payload.
func vp8Frame(w, h, partLen int, payload []byte) []byte {
	bits := uint32(1<<4 | partLen<<5)
	p := []byte{byte(bits), byte(bits >> 8), byte(bits >> 16), 0x9d, 0x01, 0x2a, byte(w), byte(w >> 8), byte(h), byte(h >> 8)}
	return append(p, payload...)
}

func vp8lFrame(w, h int, payload []byte) []byte {
	p := []byte{0x2f}
	p = binary.LittleEndian.AppendUint32(p, uint32(w-1)|uint32(h-1)<<14)
	return append(p, payload...)
}

// TestTinyInputHugeFrame checks that tiny broken files declaring a huge
// frame fail without allocating the output image or the alpha plane:
// like libwebp, the bitstream must be validated first.
func TestTinyInputHugeFrame(t *testing.T) {
	const W = 16383
	cases := map[string][]byte{
		"vp8 zeros":       riffFile(riffChunk("VP8 ", vp8Frame(W, W, 20, make([]byte, 30)))),
		"vp8 ff":          riffFile(riffChunk("VP8 ", vp8Frame(W, W, 20, bytes.Repeat([]byte{0xff}, 30)))),
		"vp8l one byte":   riffFile(riffChunk("VP8L", vp8lFrame(16384, 16384, []byte{0}))),
		"vp8l zero bytes": riffFile(riffChunk("VP8L", vp8lFrame(16384, 16384, make([]byte, 8)))),
	}
	for _, name := range []string{"huge_lossy_patched.webp", "huge_lossless_patched.webp", "huge_alpha.webp"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		cases[name] = data
	}
	for name, data := range cases {
		for _, threads := range []bool{false, true} {
			runtime.GC()
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			d, err := NewDecoder(bytes.NewReader(data), &Options{UseThreads: threads})
			if err == nil {
				_, err = d.Decode()
			}
			runtime.ReadMemStats(&m1)
			if err == nil {
				t.Errorf("%s: decoded without error", name)
			}
			if a := m1.TotalAlloc - m0.TotalAlloc; a > 16<<20 {
				t.Errorf("%s (threads=%v): allocated %d MB, want < 16 MB", name, threads, a>>20)
			}
		}
	}
}

// TestAlphaDecodedWithVP8Rows checks that the alpha plane is decoded only
// as far as the VP8 frame goes, like libwebp's VP8DecompressAlphaRows.
// alpha_bomb_vp8_truncated.webp (552 bytes) declares a 16383x16383 frame
// whose VP8 data ends after the first macroblock row, with an ALPH stream
// whose pixels cost no bits at all: decoding the whole alpha plane first
// would take hundreds of milliseconds and allocate hundreds of megabytes.
// alpha_truncated_both.webp has both streams truncated: the VP8 error
// comes first, as in libwebp (dwebp reports NOT_ENOUGH_DATA).
func TestAlphaDecodedWithVP8Rows(t *testing.T) {
	for _, name := range []string{"alpha_bomb_vp8_truncated.webp", "alpha_truncated_both.webp"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		opts := []*Options{
			{Crop: image.Rect(0, 0, 16, 16)},
			{Crop: image.Rect(0, 0, 16, 16), UseThreads: true},
			{Scale: image.Rect(0, 0, 64, 64)},
			{Crop: image.Rect(0, 0, 64, 64), AlphaDitheringStrength: 50},
		}
		for _, o := range opts {
			runtime.GC()
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			d, err := NewDecoder(bytes.NewReader(data), o)
			if err == nil {
				_, err = d.Decode()
			}
			runtime.ReadMemStats(&m1)
			if code := status.CodeOf(err); code != utils.Vp8StatusNotEnoughData {
				t.Errorf("%s %+v: got %v (%v), want VP8_STATUS_NOT_ENOUGH_DATA", name, *o, code, err)
			}
			if a := m1.TotalAlloc - m0.TotalAlloc; a > 32<<20 {
				t.Errorf("%s %+v: allocated %d MB, want < 32 MB", name, *o, a>>20)
			}
		}
		// Without crop or scaling the (lazily allocated) output frame is
		// legitimately big; only check the status, for both modes.
		for _, threads := range []bool{false, true} {
			d, err := NewDecoder(bytes.NewReader(data), &Options{UseThreads: threads})
			if err == nil {
				_, err = d.Decode()
			}
			if code := status.CodeOf(err); code != utils.Vp8StatusNotEnoughData {
				t.Errorf("%s threads=%v: got %v, want VP8_STATUS_NOT_ENOUGH_DATA", name, threads, code)
			}
			// Reclaim the 1 GB frame now: on 32-bit targets the next GC
			// goal (twice the live heap seen while it was being filled)
			// would otherwise exceed the address space.
			runtime.GC()
		}
	}
}

// TestHugeScaleOutOfMemory checks that a Scale whose output (or rescaler
// state) exceeds libwebp's WEBP_MAX_ALLOCABLE_MEMORY fails with
// VP8_STATUS_OUT_OF_MEMORY before allocating anything, on 64-bit and on
// 32-bit targets (where it used to overflow an int and panic). The last
// scale of each file fits the limit by libwebp's count of the rescaler
// state (36 bytes per column), but not by the Go buffers' (at least 40
// bytes per column for RGBA rows, 92 for Y'CbCr planes, 108 with alpha):
// it is refused before the buffers are allocated too, on 32-bit targets
// as well as on 64-bit ones, where they would take 18 to 57 GB.
func TestHugeScaleOutOfMemory(t *testing.T) {
	for _, tc := range []struct {
		file string
		last image.Point
	}{
		{"100x150_lossy.webp", image.Pt(1<<28, 1)}, // Y'CbCr and alpha
		{"m4_q75.webp", image.Pt(1<<28, 1)},        // Y'CbCr
		{"100x150_lossless.webp", image.Pt(450_000_000, 1)},
	} {
		data := readFile(t, tc.file)
		for _, scale := range []image.Point{{1 << 29, 1}, {1 << 20, 1 << 20}, {1<<30 - 1, 1}, tc.last} {
			d, err := NewDecoder(bytes.NewReader(data), &Options{Scale: image.Rectangle{Max: scale}})
			if err != nil {
				t.Fatal(err)
			}
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			_, err = d.Decode()
			runtime.ReadMemStats(&m1)
			if status.CodeOf(err) != utils.Vp8StatusOutOfMemory {
				t.Errorf("%s scale %v: got %v, want VP8_STATUS_OUT_OF_MEMORY", tc.file, scale, err)
			}
			if a := m1.TotalAlloc - m0.TotalAlloc; a > 1<<20 {
				t.Errorf("%s scale %v: %d bytes allocated before the refusal", tc.file, scale, a)
			}
		}
	}
}

// TestScaleCountsTheDecodedPlanes checks that a Scale counts against the
// allocation limit the rescalers of the rows the picture is decoded to:
// RGBA rows for a lossless picture; for a lossy one, besides the RGBA
// rescaler, 3 Y'CbCr planes when it is opaque and 4 when it has an ALPH
// chunk. With the limit at exactly those buffers the picture decodes;
// one byte below, it is refused with VP8_STATUS_OUT_OF_MEMORY before the
// RGBA rescaler (at least 40 bytes per column) is allocated, so the
// decoder announces the right number of planes to NewSink. Animation
// gives the still picture the same verdict, with the same error, before
// its first frame, through every constructor.
func TestScaleCountsTheDecodedPlanes(t *testing.T) {
	const w = 1 << 17
	for _, tc := range []struct {
		file   string
		planes int
	}{
		{"100x150_lossless.webp", 0},
		{"m4_q75.webp", 3},
		{"100x150_lossy.webp", 4},
	} {
		// As internal/pipeline counts them (rescalerBytes): the RGBA
		// rescaler's work buffer and, for planes, their rescalers' work
		// buffer and 4 output rows.
		need := resample.BufferBytes(w, 4)
		if tc.planes > 0 {
			need += uint64(tc.planes)*resample.BufferBytes(w, 1) + 4*w
		}
		data := readFile(t, tc.file)
		for _, limit := range []uint64{need - 1, need} {
			o := &Options{Scale: image.Rect(0, 0, w, 1)}
			d, err := NewDecoder(bytes.NewReader(data), o)
			if err != nil {
				t.Fatal(err)
			}
			var img image.Image
			// Two collections empty the pool of rescaler work buffers,
			// which could otherwise hold the RGBA one.
			runtime.GC()
			runtime.GC()
			a := allocatedBytes(func() {
				defer pipeline.SetMaxOutputBytesForTest(pipeline.SetMaxOutputBytesForTest(limit))
				img, err = d.Decode()
			})
			for _, c := range animCtors {
				var an *AnimationDecoder
				var aerr error
				func() {
					defer pipeline.SetMaxOutputBytesForTest(pipeline.SetMaxOutputBytesForTest(limit))
					an, aerr = c.make(data, o)
				}()
				if fmt.Sprint(aerr) != fmt.Sprint(err) || status.CodeOf(aerr) != status.CodeOf(err) {
					t.Errorf("%s scale %dx1, limit %d, %s: %v, Decode %v", tc.file, w, limit, c.name, aerr, err)
				}
				if an != nil {
					an.Release()
				}
			}
			if limit == need {
				if err != nil {
					t.Errorf("%s scale %dx1, limit %d (the rescalers' buffers): %v", tc.file, w, limit, err)
				} else if img.Bounds() != image.Rect(0, 0, w, 1) {
					t.Errorf("%s scale %dx1: got a %v image", tc.file, w, img.Bounds())
				}
				continue
			}
			if status.CodeOf(err) != utils.Vp8StatusOutOfMemory {
				t.Errorf("%s scale %dx1, limit %d (one byte below the rescalers' buffers): got %v, want VP8_STATUS_OUT_OF_MEMORY", tc.file, w, limit, err)
			}
			if a > 1<<20 {
				t.Errorf("%s scale %dx1, limit %d: %d bytes allocated before the refusal", tc.file, w, limit, a)
			}
		}
	}
}

// allocatedBytes returns the bytes the runtime counts as allocated while
// f runs, with the garbage collector off: a collection started by large
// buffers could allocate on its own.
func allocatedBytes(f func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	f()
	runtime.ReadMemStats(&m1)
	return m1.TotalAlloc - m0.TotalAlloc
}
