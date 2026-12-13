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
	"image"
	"io"
	"runtime"
	"runtime/metrics"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/bufpool"
)

// vp8lLayout returns the VP8L bitstream of a w x h picture with the
// transforms and coding tools of layout, in its order:
//   - "pred": a predictor on tiles of 4 pixels (mode 13);
//   - "cross": a cross-colour transform on tiles of 4 pixels;
//   - "green": subtract green;
//   - "pal256": colour indexing with 256 colours;
//   - "cache": a colour cache of 1024 entries;
//   - "meta": meta Huffman codes on tiles of 4 pixels.
//
// The sub-images of "pred", "cross" and "meta" are ceil(w/4)*ceil(h/4)
// pixels each (16M pixels, 64 MiB, at 16384x16384), those of "pal256"
// 256 pixels; every code has one symbol, so the bitstream takes a few
// dozen bytes and its pixels cost no bits. The header takes 5 bytes
// exactly: without them, the stream is that of a lossless alpha plane.
func vp8lLayout(w, h int, layout ...string) []byte {
	var bw bitWriter
	bw.put(0x2f, 8)
	bw.put(uint32(w-1), 14)
	bw.put(uint32(h-1), 14)
	bw.put(0, 1) // alpha hint
	bw.put(0, 3) // version

	// one writes a simple code of one symbol.
	one := func(v uint32) {
		bw.put(1, 1)
		bw.put(0, 1)
		if v < 2 {
			bw.put(0, 1)
			bw.put(v, 1)
		} else {
			bw.put(1, 1)
			bw.put(v, 8)
		}
	}
	codes := func(a, r, g, b uint32) { one(g); one(r); one(b); one(a); one(0) }

	cache, meta := false, false
	for _, step := range layout {
		switch step {
		case "pred":
			bw.put(1, 1)
			bw.put(0, 2)
			bw.put(0, 3) // tiles of 4
			bw.put(0, 1) // no colour cache
			codes(0, 0, 13, 0)
		case "cross":
			bw.put(1, 1)
			bw.put(1, 2)
			bw.put(0, 3)
			bw.put(0, 1)
			codes(0, 5, 7, 3)
		case "green":
			bw.put(1, 1)
			bw.put(2, 2)
		case "pal256":
			bw.put(1, 1)
			bw.put(3, 2)
			bw.put(255, 8)
			bw.put(0, 1)
			codes(1, 3, 5, 7) // each colour adds (1, 3, 5, 7) to the previous one
		case "cache":
			cache = true
		case "meta":
			meta = true
		default:
			panic(step)
		}
	}
	bw.put(0, 1) // no more transforms
	if cache {
		bw.put(1, 1) // colour cache of 2^10
		bw.put(10, 4)
	} else {
		bw.put(0, 1)
	}
	if meta {
		bw.put(1, 1) // meta Huffman codes, tiles of 4
		bw.put(0, 3)
		bw.put(0, 1) // the entropy image: no colour cache, one group
		codes(0, 0, 0, 0)
	} else {
		bw.put(0, 1)
	}
	codes(255, 40, 128, 200)
	return bw.b
}

// vp8lTransformed returns the VP8L bitstream of a w x h picture with
// three sub-images of ceil(w/4)*ceil(h/4) pixels (vp8lLayout): a
// predictor, a cross-colour transform, subtract green, a colour cache and
// meta Huffman codes. It is 26 bytes.
func vp8lTransformed(w, h int) []byte {
	return vp8lLayout(w, h, "pred", "cross", "green", "cache", "meta")
}

// animWholeFrames returns an animation of side x side key frames on the
// whole canvas, without blending, each decoded into the canvas, from
// their image chunks (a VP8L chunk, or ALPH and VP8 chunks).
func animWholeFrames(side int, alpha bool, frames ...[]byte) []byte {
	flags := uint32(0x02)
	if alpha {
		flags |= 0x10
	}
	chunks := [][]byte{vp8xChunk(flags, side, side), riffChunk("ANIM", make([]byte, 6))}
	for _, f := range frames {
		hdr := []byte{0, 0, 0, 0, 0, 0, byte(side - 1), byte((side - 1) >> 8), 0, byte(side - 1), byte((side - 1) >> 8), 0, 100, 0, 0, 2}
		chunks = append(chunks, riffChunk("ANMF", append(hdr, f...)))
	}
	return riffFile(chunks...)
}

// animLayouts returns an animation of side x side VP8L key frames, one
// for each layout (vp8lLayout).
func animLayouts(side int, layouts ...[]string) []byte {
	frames := make([][]byte, len(layouts))
	for i, l := range layouts {
		frames[i] = riffChunk("VP8L", vp8lLayout(side, side, l...))
	}
	return animWholeFrames(side, false, frames...)
}

// animTransformed returns an animation of n frames of vp8lTransformed on
// the whole side x side canvas, without blending: each frame is a key
// frame, decoded into the canvas.
func animTransformed(side, n int) []byte {
	layouts := make([][]string, n)
	for i := range layouts {
		layouts[i] = []string{"pred", "cross", "green", "cache", "meta"}
	}
	return animLayouts(side, layouts...)
}

// animLossyAlpha returns an animation of n key frames of side x side,
// each a gray lossy picture (encoded once) with an alpha plane coded
// losslessly with the transforms and coding tools of layout (vp8lLayout
// without its header; with a predictor, a cross-colour transform and meta
// Huffman codes, the working memory of its alpha decoder is that of a
// lossless frame of the same size). With levels its ALPH header claims
// quantized levels, so that alpha dithering keeps the whole plane.
func animLossyAlpha(t testing.TB, side, n int, levels bool, layout ...string) []byte {
	img := image.NewYCbCr(image.Rect(0, 0, side, side), image.YCbCrSubsampleRatio420)
	for _, p := range [][]byte{img.Y, img.Cb, img.Cr} {
		for i := range p {
			p[i] = 128
		}
	}
	o, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 10)
	if err != nil {
		t.Fatal(err)
	}
	o.Method = 0
	var buf bytes.Buffer
	if err := encodeTo(&buf, img, o); err != nil {
		t.Fatal(err)
	}
	vp8 := stillImageChunks(buf.Bytes())
	if string(vp8[:4]) != "VP8 " {
		t.Fatalf("the encoder wrote %q", vp8[:4])
	}
	hdr := byte(1) // lossless
	if levels {
		hdr |= 0x10
	}
	alph := append([]byte{hdr}, vp8lLayout(side, side, layout...)[5:]...)
	frame := append(riffChunk("ALPH", alph), vp8...)
	frames := make([][]byte, n)
	for i := range frames {
		frames[i] = frame
	}
	return animWholeFrames(side, true, frames...)
}

// heapPeak calls f and returns the peak of the heap (live and dead
// objects not yet freed) above its level before the call, sampled every
// half millisecond, and the bytes that f allocated. The buffer pools are
// emptied first, so that what they release during f does not hide what
// f allocates.
func heapPeak(f func()) (peak, allocated uint64) {
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/heap/allocs:bytes"}}
	read := func() (uint64, uint64) {
		metrics.Read(samples)
		return samples[0].Value.Uint64(), samples[1].Value.Uint64()
	}
	bufpool.Trim()
	runtime.GC()
	runtime.GC()
	base, alloc0 := read()
	var high uint64
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(500 * time.Microsecond)
		defer tick.Stop()
		for {
			if h, _ := read(); h > high {
				high = h
			}
			select {
			case <-done:
				return
			case <-tick.C:
			}
		}
	})
	f()
	close(done)
	wg.Wait()
	h, alloc1 := read()
	return max(high, h) - base, alloc1 - alloc0
}

// TestAnimationHeapPeak checks the heap of an AnimationDecoder on the
// largest canvases of the default limits, through 4 frames that need
// the largest working memory of the lossless decoder for their size,
// three sub-images of 16M pixels: the decoder keeps that memory from
// frame to frame, so the peak stays under the canvas and 256 MiB, where a
// decoder that allocated it for each frame would pile up its garbage
// (1.89 GB). The cases:
//   - "transforms": 4 frames of vp8lTransformed at 16384x16384;
//   - "palette": 4 frames with a colour-indexing transform after the
//     predictor and the cross-colour transform, whose palettes a list of
//     arena chunks growing by doubling placed first, which pushed the
//     sub-images into a third, larger chunk (canvas + 478 MB);
//   - "order": 4 frames of different layouts, the small ones first,
//     which such an arena kept growing (canvas + 478 MB);
//   - "lossy+alpha": 4 lossy frames of 16383x16383 with an alpha plane
//     coded losslessly with the same transforms, whose working memory
//     came from the pool of package vp8l (canvas + 816 MB);
//   - "lossy+alpha, dithered": 4 lossy frames of 16383x16383 with an
//     alpha plane coded losslessly with subtract green and quantized,
//     decoded with alpha dithering, which needs the whole plane (256
//     MiB): it is kept from frame to frame (canvas + 282 MB), where a
//     plane for each frame piled up its garbage and that of the bands it
//     grows from (canvas + 1100 MB). The bound is the canvas, the plane
//     and 32 MiB.
//
// It needs a 64-bit heap of 2 GB, and runs without -short and without
// the race detector (about 40 s).
func TestAnimationHeapPeak(t *testing.T) {
	if testing.Short() || raceEnabled || strconv.IntSize != 64 || runtime.GOARCH == "wasm" {
		t.Skip("decodes frames of 16384x16384 on a 1 GiB canvas")
	}
	const side = 16384
	for _, c := range []struct {
		name  string
		side  int
		data  func() []byte
		same  bool // the frames are the same
		o     *Options
		plane uint64 // the alpha plane that the decoder keeps
	}{
		{"transforms", side, func() []byte { return animTransformed(side, 4) }, true, nil, 0},
		{"palette", side, func() []byte {
			l := []string{"pred", "cross", "pal256", "meta"}
			return animLayouts(side, l, l, l, l)
		}, true, nil, 0},
		{"order", side, func() []byte {
			return animLayouts(side, []string{"pred"}, []string{"pred", "cross"},
				[]string{"pal256", "pred", "cross", "meta"}, []string{"pred", "cross", "pal256", "meta"})
		}, false, nil, 0},
		{"lossy+alpha", side - 1, func() []byte { return animLossyAlpha(t, side-1, 4, false, "pred", "cross", "meta") }, true, nil, 0},
		{"lossy+alpha, dithered", side - 1, func() []byte { return animLossyAlpha(t, side-1, 4, true, "green") }, true,
			&Options{AlphaDitheringStrength: 100}, (side - 1) * (side - 1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			canvas := int64(4 * c.side * c.side)
			data := c.data()
			var got []uint32
			start := time.Now()
			peak, allocated := heapPeak(func() {
				a, err := NewAnimationDecoder(bytes.NewReader(data), c.o)
				if err != nil {
					t.Fatal(err)
				}
				for {
					img, _, err := a.Next()
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Fatal(err)
					}
					// A sample of the pixels.
					got = append(got, uint32(img.Pix[0])|uint32(img.Pix[len(img.Pix)/2+5])<<8|uint32(img.Pix[len(img.Pix)-2])<<16)
				}
			})
			t.Logf("%d bytes of file, 4 frames of %dx%d in %v: heap peak canvas + %.1f MB, %.1f MB allocated beyond the canvas",
				len(data), c.side, c.side, time.Since(start).Round(time.Millisecond),
				float64(int64(peak)-canvas)/1e6, float64(int64(allocated)-canvas)/1e6)
			if len(got) != 4 {
				t.Fatalf("%d frames", len(got))
			}
			for _, v := range got {
				if c.same && v != got[0] {
					t.Fatalf("the frames differ: %x", got)
				}
			}
			limit := uint64(canvas + 256<<20)
			if c.plane > 0 {
				limit = uint64(canvas) + c.plane + 32<<20
			}
			if peak > limit {
				t.Errorf("heap peak %d bytes (canvas + %d MiB), over %d (canvas + %d MiB)", peak, (int64(peak)-canvas)>>20, limit, (int64(limit)-canvas)>>20)
			}
		})
	}
}
