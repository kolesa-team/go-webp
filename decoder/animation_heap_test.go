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
	"io"
	"runtime"
	"runtime/metrics"
	"strconv"
	"sync"
	"testing"
	"time"
)

// vp8lTransformed returns the VP8L bitstream of a w x h picture that
// takes the largest working memory of the lossless decoder for its size,
// and decodes at no cost in bits: a predictor and a cross-colour
// transform on tiles of 4 pixels and subtract green, a colour cache of
// 1024 entries, and meta Huffman codes on tiles of 4 pixels. Each of the
// three sub-images is w*h/16 pixels (64 MiB at 16384x16384); every code
// has one symbol, so the bitstream is 26 bytes.
func vp8lTransformed(w, h int) []byte {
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

	bw.put(1, 1) // predictor, tiles of 4, mode 13
	bw.put(0, 2)
	bw.put(0, 3)
	bw.put(0, 1)
	codes(0, 0, 13, 0)
	bw.put(1, 1) // cross-colour, tiles of 4
	bw.put(1, 2)
	bw.put(0, 3)
	bw.put(0, 1)
	codes(0, 5, 7, 3)
	bw.put(1, 1) // subtract green
	bw.put(2, 2)
	bw.put(0, 1) // no more transforms

	bw.put(1, 1) // colour cache of 2^10
	bw.put(10, 4)
	bw.put(1, 1) // meta Huffman codes, tiles of 4
	bw.put(0, 3)
	bw.put(0, 1) // the entropy image: one group
	codes(0, 0, 0, 0)
	codes(255, 40, 128, 200)
	return bw.b
}

// animTransformed returns an animation of n frames of vp8lTransformed on
// the whole side x side canvas, without blending: each frame is a key
// frame, decoded into the canvas.
func animTransformed(side, n int) []byte {
	frame := []byte{0, 0, 0, 0, 0, 0, byte(side - 1), byte((side - 1) >> 8), 0, byte(side - 1), byte((side - 1) >> 8), 0, 100, 0, 0, 2}
	frame = append(frame, riffChunk("VP8L", vp8lTransformed(side, side))...)
	chunks := [][]byte{vp8xChunk(0x02, side, side), riffChunk("ANIM", make([]byte, 6))}
	for range n {
		chunks = append(chunks, riffChunk("ANMF", frame))
	}
	return riffFile(chunks...)
}

// heapPeak calls f and returns the peak of the heap (live and dead
// objects not yet freed) above its level before the call, sampled every
// half millisecond, and the bytes that f allocated.
func heapPeak(f func()) (peak, allocated uint64) {
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/heap/allocs:bytes"}}
	read := func() (uint64, uint64) {
		metrics.Read(samples)
		return samples[0].Value.Uint64(), samples[1].Value.Uint64()
	}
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
// largest canvas of the default limits, 16384x16384, through 4 frames of
// lossless pictures with the largest sub-images (vp8lTransformed): the
// decoder keeps the working memory of the lossless decoder from frame to
// frame, so the peak stays under the canvas and 256 MB, where a decoder
// that allocated it for each frame would pile up its garbage (1.89 GB).
// It needs a 64-bit heap of 2 GB, and runs without -short and without
// the race detector (8 s).
func TestAnimationHeapPeak(t *testing.T) {
	if testing.Short() || raceEnabled || strconv.IntSize != 64 || runtime.GOARCH == "wasm" {
		t.Skip("decodes 4 frames of 16384x16384 on a 1 GiB canvas")
	}
	const side, frames = 16384, 4
	const canvas = 4 * side * side
	data := animTransformed(side, frames)
	var got []uint32
	start := time.Now()
	peak, allocated := heapPeak(func() {
		a, err := NewAnimationDecoder(bytes.NewReader(data), nil)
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
			// A sample of the pixels: the frames are the same.
			got = append(got, uint32(img.Pix[0])|uint32(img.Pix[len(img.Pix)/2+5])<<8|uint32(img.Pix[len(img.Pix)-2])<<16)
		}
	})
	t.Logf("%d bytes of file, %d frames of %dx%d in %v: heap peak canvas + %.1f MB, %.1f MB allocated beyond the canvas",
		len(data), frames, side, side, time.Since(start).Round(time.Millisecond),
		float64(int64(peak)-canvas)/1e6, float64(int64(allocated)-canvas)/1e6)
	if len(got) != frames {
		t.Fatalf("%d frames", len(got))
	}
	for _, v := range got {
		if v != got[0] {
			t.Fatalf("the frames differ: %x", got)
		}
	}
	if limit := uint64(canvas + 256<<20); peak > limit {
		t.Errorf("heap peak %d bytes (canvas + %d MB), over canvas + 256 MiB", peak, (int64(peak)-canvas)>>20)
	}
}
