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
	"image"
	"math"
	"math/rand"
	"runtime"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/resample"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// FuzzSinkLimit checks the allocation limit (maxOutputBytes, lowered here to
// at most 8 MiB so that nothing large is ever allocated) on random frame,
// crop and scale sizes, with RGBA rows or announced Y'CbCr(A) planes
// (planes%3 picks Params.YUVPlanes 0, 3 or 4; the rows are fed as RGBA
// either way). NewSink refuses with VP8_STATUS_OUT_OF_MEMORY exactly the
// outputs and rescalers above the limit and with VP8_STATUS_INVALID_PARAM
// the invalid crops and scales, never panics, and allocates nothing near
// the size of a refused output. The images it accepts come out at the
// planned size.
//
// The fuzzer rarely hits an exact boundary on its own, so when the top two
// bits of limit are 1, 2 or 3 the limit is set to the planned need minus 1,
// exactly the need, or the need plus 1.
func FuzzSinkLimit(f *testing.F) {
	f.Add(uint16(99), uint16(49), uint16(0), uint16(0), uint16(0), uint16(0), uint32(300), uint32(200), uint32(1<<20), false, uint8(0))
	f.Add(uint16(16383), uint16(16383), uint16(0), uint16(0), uint16(0), uint16(0), uint32(0), uint32(0), uint32(1<<23), true, uint8(0))
	f.Add(uint16(63), uint16(63), uint16(1), uint16(2), uint16(40), uint16(30), uint32(1<<25), uint32(1), uint32(4096), false, uint8(0))
	f.Add(uint16(200), uint16(100), uint16(10), uint16(10), uint16(50), uint16(50), uint32(0), uint32(4000), uint32(1<<22), false, uint8(0))
	f.Add(uint16(31), uint16(31), uint16(0), uint16(0), uint16(0), uint16(0), uint32(32), uint32(32), uint32(4096), true, uint8(0))
	// Boundaries: refused by the rescaler check alone, output exactly at
	// the limit, rescaler exactly at the limit (40 bytes per column without
	// the AVX-512 VBMI tables), crop to both edges, crop past the bottom by
	// its offset.
	f.Add(uint16(63), uint16(63), uint16(1), uint16(2), uint16(40), uint16(30), uint32(200), uint32(1), uint32(4096), false, uint8(0))
	f.Add(uint16(31), uint16(31), uint16(0), uint16(0), uint16(0), uint16(0), uint32(0), uint32(0), uint32(4095), false, uint8(0))
	f.Add(uint16(9), uint16(9), uint16(0), uint16(0), uint16(0), uint16(0), uint32(100), uint32(1), uint32(3999), false, uint8(0))
	f.Add(uint16(99), uint16(49), uint16(10), uint16(5), uint16(90), uint16(45), uint32(0), uint32(0), uint32(1<<20), true, uint8(0))
	f.Add(uint16(99), uint16(49), uint16(0), uint16(10), uint16(10), uint16(45), uint32(0), uint32(0), uint32(1<<20), false, uint8(0))
	// Aimed at the boundary: need - 1, need, need + 1.
	f.Add(uint16(63), uint16(63), uint16(0), uint16(0), uint16(0), uint16(0), uint32(300), uint32(0), uint32(1<<30), false, uint8(0))
	f.Add(uint16(63), uint16(63), uint16(0), uint16(0), uint16(0), uint16(0), uint32(300), uint32(0), uint32(2<<30), false, uint8(0))
	f.Add(uint16(63), uint16(63), uint16(0), uint16(0), uint16(0), uint16(0), uint32(0), uint32(0), uint32(3<<30), true, uint8(0))
	// Y'CbCr and Y'CbCr with alpha, aimed at the boundary.
	f.Add(uint16(63), uint16(63), uint16(0), uint16(0), uint16(0), uint16(0), uint32(300), uint32(0), uint32(2<<30), false, uint8(1))
	f.Add(uint16(63), uint16(63), uint16(0), uint16(0), uint16(0), uint16(0), uint32(300), uint32(0), uint32(3<<30), true, uint8(2))
	f.Add(uint16(99), uint16(49), uint16(10), uint16(5), uint16(90), uint16(45), uint32(100), uint32(0), uint32(1<<30), false, uint8(2))
	f.Fuzz(func(t *testing.T, w, h, cx, cy, cw, ch uint16, sw, sh, limit uint32, flip bool, planes uint8) {
		defer func(old uint64) { maxOutputBytes = old }(maxOutputBytes)
		p := Params{SrcW: int(w) + 1, SrcH: int(h) + 1, ScaleW: int(sw % (1 << 26)), ScaleH: int(sh % (1 << 26)), Flip: flip, YUVPlanes: [3]int{0, 3, 4}[planes%3]}
		if cw != 0 && ch != 0 {
			p.Crop = image.Rect(int(cx), int(cy), int(cx)+int(cw), int(cy)+int(ch))
		}
		maxOutputBytes = uint64(limit%(8<<20)) + 1
		if aim := int(limit >> 30); aim != 0 {
			if need := sinkNeed(p); need > 1 && need <= 8<<20 {
				maxOutputBytes = need + uint64(aim) - 2
			}
		}

		// The verdict libwebp would give, and the planned output size.
		want, outW, outH := expectSink(p)

		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		s, img, err := NewSink(p)
		runtime.ReadMemStats(&m1)
		if got := status.CodeOf(err); got != want {
			t.Fatalf("NewSink(%+v) with limit %d: %v (%v), want %v", p, maxOutputBytes, got, err, want)
		}
		// Nothing is allocated up front beyond the rescaler state, which
		// the limit bounds; the output image is allocated lazily.
		if a := m1.TotalAlloc - m0.TotalAlloc; a > 2*maxOutputBytes+1<<20 {
			t.Fatalf("NewSink(%+v) with limit %d allocated %d bytes", p, maxOutputBytes, a)
		}
		if err != nil || uint64(p.SrcW)*uint64(p.SrcH) > 1<<16 {
			return
		}
		r := rand.New(rand.NewSource(int64(limit)))
		feed(t, s, randomImage(r, p.SrcW, p.SrcH), 0, r, r.Intn(2) == 0)
		out := img()
		if out == nil {
			t.Fatalf("NewSink(%+v): no output image", p)
		}
		if out.Rect.Dx() != outW || out.Rect.Dy() != outH {
			t.Fatalf("NewSink(%+v): output %v, want %dx%d", p, out.Rect, outW, outH)
		}
	})
}

// expectSink returns the status NewSink must give for p under the current
// maxOutputBytes, and the output size when it accepts p.
func expectSink(p Params) (utils.VP8StatusCode, int, int) {
	crop := image.Rect(0, 0, p.SrcW, p.SrcH)
	if !p.Crop.Empty() {
		if !p.Crop.In(crop) {
			return utils.Vp8StatusInvalidParam, 0, 0
		}
		crop = p.Crop
	}
	w, h := crop.Dx(), crop.Dy()
	if p.ScaleW > 0 || p.ScaleH > 0 {
		var ok bool
		if w, h, ok = resample.ScaledDimensions(w, h, p.ScaleW, p.ScaleH); !ok {
			return utils.Vp8StatusInvalidParam, 0, 0
		}
		if uint64(w)*uint64(h)*4 > maxOutputBytes || rescalerBytes(w, p.YUVPlanes) > maxOutputBytes {
			return utils.Vp8StatusOutOfMemory, 0, 0
		}
		return utils.Vp8StatusOk, w, h
	}
	if uint64(w)*uint64(h)*4 > maxOutputBytes {
		return utils.Vp8StatusOutOfMemory, 0, 0
	}
	return utils.Vp8StatusOk, w, h
}

// sinkNeed returns the bytes NewSink needs under the limit for p (its
// output image, or the rescaler state when that is larger), or 0 when p is
// invalid.
func sinkNeed(p Params) uint64 {
	defer func(old uint64) { maxOutputBytes = old }(maxOutputBytes)
	maxOutputBytes = math.MaxUint64
	code, w, h := expectSink(p)
	if code != utils.Vp8StatusOk {
		return 0
	}
	need := uint64(w) * uint64(h) * 4
	if p.ScaleW > 0 || p.ScaleH > 0 {
		need = max(need, rescalerBytes(w, p.YUVPlanes))
	}
	return need
}
