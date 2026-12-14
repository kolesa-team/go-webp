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
	"reflect"
	"runtime"
	"runtime/debug"
	"sync"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/alpha"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/internal/vp8"
	"github.com/kolesa-team/go-webp/v2/internal/vp8l"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
)

// TestAnimationCodecState decodes animations whose frames of 1024x320
// cover the canvas without blending, lossy, with an alpha plane coded
// losslessly, raw and filtered, or quantized, in turn, without threads
// (the alpha rows in a ring, a whole plane to dither), and with helper
// goroutines that decode the VP8 rows and the alpha plane (a plane): every
// frame equals Decode of the frame alone with the same options, the
// codecState keeps the same lossy decoder, lossless decoder, alpha rows
// and helper requests from the first frame of each kind on, keeps
// nothing of a frame after it, and is empty after the last frame.
func TestAnimationCodecState(t *testing.T) {
	const w, h, frames = codecStateW, codecStateH, 9
	kinds := codecStateKinds(t)
	chunks := make([]animFrame, frames)
	for k := range chunks {
		chunks[k] = animFrame{0, 0, w, h, kinds[k%len(kinds)]}
	}
	data := animWholeFramesWH(w, h, chunks)
	for _, c := range []struct {
		name    string
		o       Options
		helpers bool
	}{
		{"sequential", Options{}, false},
		{"sequential, dithering", Options{DitheringStrength: 50, AlphaDitheringStrength: 80}, false},
		{"helpers", Options{UseThreads: true}, true},
		{"helpers, dithering", Options{UseThreads: true, DitheringStrength: 100, AlphaDitheringStrength: 100}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.helpers {
				defer workers.SetLimitForTest(workers.SetLimitForTest(4))
			}
			a, err := NewAnimationDecoder(bytes.NewReader(data), &c.o)
			if err != nil {
				t.Fatal(err)
			}
			st := &a.codecs
			var lossy, lossless any
			var rows *byte
			var reqs *int
			for k := range frames {
				started := workers.Started()
				img, _, err := a.Next()
				if err != nil {
					t.Fatalf("frame %d: %v", k, err)
				}
				kind := k % len(kinds)
				want := decodeStill(t, w, h, kinds[kind], &c.o)
				if !bytes.Equal(img.Pix, want.Pix) {
					t.Fatalf("frame %d (kind %d) differs from the frame decoded alone", k, kind)
				}
				if c.helpers && workers.Started() == started {
					t.Fatalf("frame %d: no helper goroutine started", k)
				}
				if k == frames-1 {
					break
				}
				msg := fmt.Sprintf("frame %d (kind %d)", k, kind)
				same(t, msg+": lossy decoder", &lossy, vp8.StateDecoderForTest(&st.lossy), k > 0)
				if k > 0 { // from the first lossless alpha plane on
					same(t, msg+": lossless decoder", &lossless, vp8l.StateDecoderForTest(&st.lossless), k > 1)
				}
				if kind > 0 {
					p := &st.alpha.buf[:1][0]
					if rows != nil && k >= len(kinds) && p != rows {
						t.Fatalf("%s: new alpha rows", msg)
					}
					rows = p
				}
				if c.helpers && kind > 0 {
					if cap(st.alpha.hp.reqs) == 0 {
						t.Fatalf("%s: no helper requests kept", msg)
					}
					p := &st.alpha.hp.reqs[:1][0]
					if reqs != nil && p != reqs {
						t.Fatalf("%s: new helper requests", msg)
					}
					reqs = p
				}
				if !reflect.ValueOf(&st.alpha.la).Elem().IsZero() || st.alpha.hp.task != nil || st.alpha.hp.pub != nil || !reflect.ValueOf(&st.alpha.dec).Elem().IsZero() {
					t.Fatalf("%s: the alpha decoder keeps the frame", msg)
				}
			}
			if !reflect.ValueOf(st).Elem().IsZero() {
				t.Error("the working memory is kept after the last frame")
			}
		})
	}
}

// The size of the frames of TestAnimationCodecState and
// TestAnimationReuseThreads: large enough for the UseThreads pipeline of
// the VP8 decoder (two batches of macroblock rows) and for the helper
// goroutine of the alpha plane (minHelperPixels).
const codecStateW, codecStateH = 1024, 320

// codecStateFrames holds the result of codecStateKinds, encoded once per
// test binary (0.6 s under the race detector).
var codecStateFrames struct {
	once  sync.Once
	kinds [][]byte
}

// codecStateKinds returns the chunks of four frames of codecStateW x
// codecStateH: lossy, lossy with an alpha plane coded losslessly, raw and
// horizontally filtered, and quantized (levels), in that order. The
// chunks are shared: the caller must not change them.
func codecStateKinds(t testing.TB) [][]byte {
	codecStateFrames.once.Do(func() {
		const w, h = codecStateW, codecStateH
		pic := func(k int) *image.NRGBA { return lossyAlphaPicture(w, h, k) }
		opaque := pic(0)
		for i := 3; i < len(opaque.Pix); i += 4 {
			opaque.Pix[i] = 255
		}
		codecStateFrames.kinds = [][]byte{
			posterFrameChunks(t, opaque, false),
			lossyAlphaChunks(t, pic(1), 1, 1, false),
			rawAlphaChunks(t, pic(2), alpha.FilterHorizontal),
			lossyAlphaChunks(t, pic(3), 1, 0, true),
		}
	})
	if codecStateFrames.kinds == nil {
		t.Fatal("the frames of codecStateKinds could not be encoded")
	}
	return codecStateFrames.kinds
}

// TestAnimationReuseThreads is TestAnimationReuse with helper goroutines:
// frames of codecStateW x codecStateH with UseThreads, on one P with a
// budget of 4 helpers, so that every measured frame runs the UseThreads
// pipeline of the VP8 decoder (one helper at least) and, for an alpha
// plane coded losslessly or raw, the helper goroutine of the alpha plane
// (one more; a plane of levels with alpha dithering is decoded on the
// decoding goroutine). The codecState keeps the memory of the threads
// too: the pipeline state of the VP8 decoder (its batch ring and emitter
// caches, about 845 KB here) and the state of the alpha helper (its
// requests and its goroutine function). What a frame still allocates,
// with the collector off or after two collections, is the
// synchronization of the VP8 pipeline (its channels, the Spawn task and
// closures): 7 allocations and about 500 bytes per lossy frame, and 3
// more for the Spawn of the alpha helper. A decoder that dropped the
// pipeline state would allocate 845 KB per frame, one that made the
// function of the alpha helper again one more allocation. The last frame
// is not counted (see TestAnimationReuse). Under the race detector the
// bound is 128 KiB and allocations are not counted.
func TestAnimationReuseThreads(t *testing.T) {
	const w, h, frames = codecStateW, codecStateH, 6
	kinds := codecStateKinds(t)
	whole := func(chunks []byte) []byte {
		fs := make([]animFrame, frames)
		for k := range fs {
			fs[k] = animFrame{0, 0, w, h, chunks}
		}
		return animWholeFramesWH(w, h, fs)
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	// The allocations of the two collections before a frame.
	var g0, g1 runtime.MemStats
	runtime.ReadMemStats(&g0)
	for range frames {
		runtime.GC()
		runtime.GC()
	}
	runtime.ReadMemStats(&g1)
	gcAllocs := float64(g1.Mallocs-g0.Mallocs) / frames
	for _, c := range []struct {
		name    string
		data    []byte
		o       Options
		helpers int64   // helper goroutines started by each frame, at least
		allocs  float64 // allocations per frame, at most
	}{
		{"lossy, dithering", whole(kinds[0]), Options{DitheringStrength: 50}, 1, 7},
		{"lossy+alpha", whole(kinds[1]), Options{}, 2, 10},
		{"lossy+alpha raw, filtered", whole(kinds[2]), Options{}, 2, 10},
		{"lossy+alpha levels, alpha dithering", whole(kinds[3]), Options{AlphaDitheringStrength: 60}, 1, 7},
	} {
		for _, collect := range []bool{false, true} {
			c.o.UseThreads = true
			a, err := NewAnimationDecoder(bytes.NewReader(c.data), &c.o)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := a.Next(); err != nil {
				t.Fatalf("%s: frame 0: %v", c.name, err)
			}
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			for k := 1; k < frames; k++ {
				if k == frames-1 {
					runtime.ReadMemStats(&m1)
				}
				if collect {
					runtime.GC()
					runtime.GC() // what a pool keeps survives one collection
				}
				started := workers.Started()
				if _, _, err := a.Next(); err != nil {
					t.Fatalf("%s: frame %d: %v", c.name, k, err)
				}
				if n := workers.Started() - started; n < c.helpers {
					t.Fatalf("%s: frame %d started %d helper goroutines, want %d at least", c.name, k, n, c.helpers)
				}
			}
			n := uint64(frames - 2)
			perFrame, allocs := (m1.TotalAlloc-m0.TotalAlloc)/n, float64(m1.Mallocs-m0.Mallocs)/float64(n)
			mode := "collector off"
			if collect {
				mode = "collections"
				allocs -= gcAllocs
			}
			t.Logf("%s, %s: %d bytes, %.1f allocations per frame", c.name, mode, perFrame, allocs)
			limit := uint64(4 << 10)
			if raceEnabled {
				limit = 128 << 10
			}
			if perFrame > limit {
				t.Errorf("%s, %s: %d bytes per frame after the first, over %d", c.name, mode, perFrame, limit)
			}
			if !raceEnabled && allocs > c.allocs+0.5 {
				t.Errorf("%s, %s: %.1f allocations per frame after the first, over %v", c.name, mode, allocs, c.allocs)
			}
		}
	}
}

// TestAnimationAlphaInitError decodes a frame whose lossless alpha
// stream cannot be set up, after a frame whose alpha decoder the
// codecState keeps: Next fails with the status of Decode of the frame
// alone, and the codecState is dropped.
func TestAnimationAlphaInitError(t *testing.T) {
	const w, h = 64, 48
	good := lossyAlphaChunks(t, lossyAlphaPicture(w, h, 1), 1, 0, false)
	if string(good[:4]) != "ALPH" {
		t.Fatalf("the encoder wrote %q", good[:4])
	}
	n := int(binary.LittleEndian.Uint32(good[4:]))
	// The header byte and one byte of the lossless stream.
	bad := append(riffChunk("ALPH", good[8:10]), good[8+n+n&1:]...)
	d, err := NewDecoderBytes(riffFile(append(vp8xChunk(0x10, w, h), bad...)), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, want := d.Decode()
	if want == nil {
		t.Fatal("Decode of the broken frame succeeded")
	}
	a, err := NewAnimationDecoder(bytes.NewReader(animWholeFramesWH(w, h, []animFrame{{0, 0, w, h, good}, {0, 0, w, h, bad}})), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Next(); err != nil {
		t.Fatal(err)
	}
	if a.codecs.lossless == (vp8l.State{}) {
		t.Fatal("no lossless working memory kept after the first frame")
	}
	_, _, err = a.Next()
	if err == nil || status.CodeOf(err) != status.CodeOf(want) {
		t.Fatalf("frame 1: %v, want the status of %v", err, want)
	}
	if !reflect.ValueOf(&a.codecs).Elem().IsZero() {
		t.Error("the working memory is kept after the error")
	}
}

// TestCodecStateRelease checks that the buffer of alpha rows of a
// codecState comes from planePool, the first time, and that release gives
// it back, where drop (after a panic) does not, that a buffer made larger
// than the pooled one never goes to the pool, and that release gives the
// scratch rows of alpha dithering back to the pool of package alpha.
func TestCodecStateRelease(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops what it is given at random under the race detector")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1)) // one per-P pool
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	empty := func() {
		runtime.GC()
		runtime.GC()
	}
	empty()
	pooled := make([]byte, 1000)
	planePool.Put(&pooled)
	var st codecState
	a := &st.alpha.la
	*a = lazyAlpha{w: 10, h: 10, st: &st}
	if b := a.take(500); &b[0] != &pooled[0] || st.alpha.pp == nil {
		t.Fatal("the first buffer of a codecState does not come from planePool")
	}
	st.release()
	if p, _ := planePool.Get().(*[]byte); p == nil || &(*p)[0] != &pooled[0] {
		t.Fatal("release did not give the buffer back to planePool")
	}
	if !reflect.ValueOf(&st).Elem().IsZero() {
		t.Fatal("release kept memory")
	}

	planePool.Put(&pooled)
	*a = lazyAlpha{w: 10, h: 10, st: &st}
	a.take(500)
	st.drop()
	if p, _ := planePool.Get().(*[]byte); p != nil {
		t.Fatal("drop gave the buffer to planePool")
	}

	empty()
	planePool.Put(&pooled)
	*a = lazyAlpha{w: 100, h: 100, st: &st}
	a.take(500)
	if b := a.take(5000); &b[0] == &pooled[0] || st.alpha.pp != nil {
		t.Fatal("a larger buffer is still the pooled one")
	}
	st.release()
	if p, _ := planePool.Get().(*[]byte); p != nil {
		t.Fatal("release gave a buffer made by the codecState to planePool")
	}

	// The pool of package alpha is empty: the Dequantizer of st takes its
	// scratch rows from it and makes them, and release gives them back, so
	// that the next plane dithered without a codecState finds them there
	// (11 KB at this width).
	empty()
	const pw, ph = 300, 30
	plane := make([]byte, pw*ph)
	for i := range plane {
		plane[i] = byte(i % 5 * 60)
	}
	if err := st.alpha.dq.Dequantize(plane, pw, ph, pw, 100); err != nil {
		t.Fatal(err)
	}
	st.release()
	if !reflect.ValueOf(&st).Elem().IsZero() {
		t.Fatal("release kept memory")
	}
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	if err := alpha.Dequantize(plane, pw, ph, pw, 100); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&m1)
	// Another goroutine of the process (the testing package's) may
	// allocate a few bytes meanwhile.
	if n := m1.TotalAlloc - m0.TotalAlloc; n > 64 {
		t.Errorf("release did not give the scratch rows of alpha dithering to the pool: the next Dequantize allocates %d bytes", n)
	}
}

// TestLazyAlphaGrowKept checks the growth of a plane larger than
// maxPooledPlane in the buffer of a codecState: a kept buffer large
// enough for the next band, or for the plane, is used in place, a larger
// one replaces it, and the rows decoded so far stay at the start of the
// plane in each case.
func TestLazyAlphaGrowKept(t *testing.T) {
	const w, h = 4096, 8192 // 32 MiB
	band := minAlphaBand / w
	if w*h <= maxPooledPlane || 2*band >= h {
		t.Fatal("the plane does not grow in bands")
	}
	for _, c := range []struct {
		name      string
		kept      int  // capacity of the kept buffer
		firstKept bool // the first band is in the kept buffer
	}{
		{"none", 0, false},
		{"band", 2 * band * w, true},
		{"plane", w * h, true},
	} {
		var st codecState
		if c.kept > 0 {
			st.alpha.buf = make([]byte, c.kept)
		}
		kept := st.alpha.buf
		a := &st.alpha.la
		*a = lazyAlpha{w: w, h: h, st: &st}
		a.grow(1)
		first := band
		if c.kept >= w*h {
			first = h
		}
		if len(a.buf) != first*w || &a.buf[0] != &st.alpha.buf[0] {
			t.Fatalf("%s: first band of %d bytes, not %d at the start of the kept buffer", c.name, len(a.buf), first*w)
		}
		inKept := func() bool { return kept != nil && &a.buf[0] == &kept[0] }
		if inKept() != c.firstKept {
			t.Errorf("%s: first band in the kept buffer: %v, want %v", c.name, !c.firstKept, c.firstKept)
		}
		for i := range band * w {
			a.buf[i] = byte(i*7 + i>>12)
		}
		a.rows = band
		a.grow(band + 1)
		if len(a.buf) != h*w || &a.buf[0] != &st.alpha.buf[0] {
			t.Fatalf("%s: plane of %d bytes, not %d at the start of the kept buffer", c.name, len(a.buf), h*w)
		}
		for i := range band * w {
			if a.buf[i] != byte(i*7+i>>12) {
				t.Fatalf("%s: byte %d of the decoded rows changed", c.name, i)
			}
		}
		if inKept() != (c.kept >= w*h) {
			t.Errorf("%s: plane in the kept buffer: %v", c.name, c.kept < w*h)
		}
	}
}

// same checks that the value v of what (a kept decoder) is not nil and,
// if check, is *kept; it then stores v in *kept.
func same(t *testing.T, what string, kept *any, v any, check bool) {
	t.Helper()
	if v == nil {
		t.Fatalf("%s: none", what)
	}
	if check && *kept != nil && v != *kept {
		t.Fatalf("%s: new memory", what)
	}
	*kept = v
}

// animWholeFramesWH is animWholeFrames for a w x h canvas: frames that
// cover it without blending.
func animWholeFramesWH(w, h int, frames []animFrame) []byte {
	chunks := [][]byte{vp8xChunk(0x02|0x10, w, h), riffChunk("ANIM", make([]byte, 6))}
	for _, f := range frames {
		hdr := []byte{0, 0, 0, 0, 0, 0, byte(f.w - 1), byte((f.w - 1) >> 8), 0, byte(f.h - 1), byte((f.h - 1) >> 8), 0, 100, 0, 0, 2}
		chunks = append(chunks, riffChunk("ANMF", append(hdr, f.chunks...)))
	}
	return riffFile(chunks...)
}

// decodeStill decodes the chunks of a w x h frame as a still picture.
func decodeStill(t *testing.T, w, h int, chunks []byte, o *Options) *image.NRGBA {
	t.Helper()
	d, err := NewDecoderBytes(riffFile(append(vp8xChunk(0x10, w, h), chunks...)), o)
	if err != nil {
		t.Fatal(err)
	}
	img, err := d.Decode()
	if err != nil {
		t.Fatal(err)
	}
	return img.(*image.NRGBA)
}
