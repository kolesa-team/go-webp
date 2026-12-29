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
	"bytes"
	"image"
	"io"
	"math"
	"runtime"
	"runtime/debug"
	"sync"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/bufpool"
)

// The tests below change the budget of the whole process. Other tests of
// the package depend on the bytes kept (TestUnreleasedHeapBounded,
// TestPooledNRGBAAnySize, TestReleaseHandsBackSnapshot, the lifecycle
// benchmarks); none runs in parallel, and each test here restores the
// budget it found.

// freshBuffers empties the pools, with the default budget, and restores
// the budget after the test.
func freshBuffers(t *testing.T) {
	t.Helper()
	prev := SetBufferLimit(-1)
	ReleaseBuffers()
	t.Cleanup(func() {
		SetBufferLimit(prev)
		ReleaseBuffers()
	})
}

// encodeReleased encodes src with o, releases the Encoder and returns the
// file.
func encodeReleased(t testing.TB, src image.Image, o *Options) []byte {
	t.Helper()
	e, err := NewEncoder(src, o)
	if err != nil {
		t.Fatalf("NewEncoder: %v", err)
	}
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	e.Release()
	return buf.Bytes()
}

// TestSetBufferLimit checks what SetBufferLimit returns, and the budget
// that BufferLimit reports: one set explicitly, or the default, which any
// negative value restores and which follows the Go memory limit.
func TestSetBufferLimit(t *testing.T) {
	// Restore the memory limit, then the default computed from it (not from
	// the limit set below, which the pools would keep for up to a second).
	defer func(ml int64) {
		debug.SetMemoryLimit(ml)
		SetBufferLimit(-1)
	}(debug.SetMemoryLimit(math.MaxInt64))
	if prev := SetBufferLimit(64 << 20); prev != -1 {
		t.Fatalf("SetBufferLimit returned %d with the default in effect, want -1", prev)
	}
	if l := BufferLimit(); l != 64<<20 {
		t.Fatalf("BufferLimit = %d after SetBufferLimit(64 MiB)", l)
	}
	if prev := SetBufferLimit(0); prev != 64<<20 {
		t.Fatalf("SetBufferLimit returned %d, want the previous budget, 64 MiB", prev)
	}
	if l := BufferLimit(); l != 0 {
		t.Fatalf("BufferLimit = %d after SetBufferLimit(0)", l)
	}
	if prev := SetBufferLimit(-7); prev != 0 {
		t.Fatalf("SetBufferLimit returned %d, want the previous budget, 0", prev)
	}
	if l := BufferLimit(); l != bufpool.DefaultLimit {
		t.Fatalf("BufferLimit = %d with the default and no memory limit, want %d", l, int64(bufpool.DefaultLimit))
	}
	SetBufferLimit(SetBufferLimit(1 << 20))
	if prev := SetBufferLimit(5 << 20); prev != -1 {
		t.Fatalf("SetBufferLimit(SetBufferLimit(n)) left %d, want the default (-1)", prev)
	}
	SetBufferLimit(SetBufferLimit(1 << 20))
	if l := BufferLimit(); l != 5<<20 {
		t.Fatalf("SetBufferLimit(SetBufferLimit(n)) left a budget of %d, want 5 MiB", l)
	}
	// The default is an eighth of the memory limit when that is lower:
	// SetBufferLimit(-1) computes it at once (the encoders would after a
	// second).
	debug.SetMemoryLimit(256 << 20)
	SetBufferLimit(-1)
	if l := BufferLimit(); l != 32<<20 {
		t.Fatalf("BufferLimit = %d with a memory limit of 256 MiB, want 32 MiB", l)
	}
}

// TestRetainedBuffers checks that RetainedBuffers counts the working set
// an encode leaves for the next ones, and the snapshot Encoder.Release
// hands back, and that ReleaseBuffers drops them all.
func TestRetainedBuffers(t *testing.T) {
	freshBuffers(t)
	const w, h = 256, 256
	src := sourceImages(w, h, 3)[1] // *image.RGBA: NewEncoder takes a snapshot
	for _, o := range lossyLossless(t) {
		if r := RetainedBuffers(); r != 0 {
			t.Fatalf("lossless=%v: RetainedBuffers = %d after ReleaseBuffers", o.Lossless, r)
		}
		e, err := NewEncoder(src, o)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Encode(io.Discard); err != nil {
			t.Fatal(err)
		}
		encoded := RetainedBuffers()
		if encoded <= 0 {
			t.Errorf("lossless=%v: RetainedBuffers = %d after an encode, want its working set", o.Lossless, encoded)
		}
		e.Release()
		if r := RetainedBuffers(); r < encoded+4*w*h {
			t.Errorf("lossless=%v: RetainedBuffers = %d after Release, want at least %d + the snapshot (%d)",
				o.Lossless, r, encoded, 4*w*h)
		}
		ReleaseBuffers()
		if r := RetainedBuffers(); r != 0 {
			t.Fatalf("lossless=%v: RetainedBuffers = %d after ReleaseBuffers", o.Lossless, r)
		}
	}
}

// TestReleaseWithinBudget checks that Release hands the snapshot back
// within the budget only: with the budget full, the snapshot is dropped.
func TestReleaseWithinBudget(t *testing.T) {
	freshBuffers(t)
	src := sourceImages(256, 256, 3)[1] // *image.RGBA: NewEncoder takes a snapshot
	for _, o := range lossyLossless(t) {
		e, err := NewEncoder(src, o)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Encode(io.Discard); err != nil {
			t.Fatal(err)
		}
		kept := RetainedBuffers()
		SetBufferLimit(kept) // full: nothing more fits
		released := snapshotsReleased.Load()
		e.Release()
		if n := snapshotsReleased.Load() - released; n != 1 {
			t.Fatalf("lossless=%v: Release handed back %d snapshots, want 1", o.Lossless, n)
		}
		if r := RetainedBuffers(); r != kept {
			t.Errorf("lossless=%v: RetainedBuffers = %d after Release with a full budget of %d", o.Lossless, r, kept)
		}
		SetBufferLimit(-1)
		ReleaseBuffers()
	}
}

// TestBufferLimitZero checks that with a budget of 0 nothing is kept
// between encodes, for every kind of source, lossy and lossless, and that
// the files are those of the default budget.
func TestBufferLimitZero(t *testing.T) {
	freshBuffers(t)
	opts, srcs := lossyLossless(t), sourceImages(64, 48, 5)
	var want [][]byte
	for _, o := range opts {
		for _, src := range srcs {
			want = append(want, encodeReleased(t, src, o))
		}
	}
	if RetainedBuffers() == 0 {
		t.Fatal("nothing kept with the default budget")
	}
	SetBufferLimit(0)
	if r := RetainedBuffers(); r != 0 {
		t.Fatalf("RetainedBuffers = %d after SetBufferLimit(0)", r)
	}
	k := 0
	for _, o := range opts {
		for _, src := range srcs {
			e, err := NewEncoder(src, o)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := e.Encode(&buf); err != nil {
				t.Fatal(err)
			}
			if r := RetainedBuffers(); r != 0 {
				t.Errorf("%T, lossless=%v: RetainedBuffers = %d after an encode with a budget of 0", src, o.Lossless, r)
			}
			e.Release()
			if r := RetainedBuffers(); r != 0 {
				t.Errorf("%T, lossless=%v: RetainedBuffers = %d after Release with a budget of 0", src, o.Lossless, r)
			}
			if !bytes.Equal(buf.Bytes(), want[k]) {
				t.Errorf("%T, lossless=%v: the file differs from the one encoded with the default budget", src, o.Lossless)
			}
			k++
		}
	}
}

// TestBufferLimitLowered checks that a budget lowered below the bytes kept
// drops all of them, while one that still holds them keeps them.
func TestBufferLimitLowered(t *testing.T) {
	freshBuffers(t)
	for _, o := range lossyLossless(t) {
		encodeReleased(t, sourceImages(256, 256, 4)[1], o)
	}
	kept := RetainedBuffers()
	if kept == 0 {
		t.Fatal("nothing kept with the default budget")
	}
	SetBufferLimit(kept)
	if r := RetainedBuffers(); r != kept {
		t.Fatalf("RetainedBuffers = %d with a budget of exactly the %d bytes kept", r, kept)
	}
	SetBufferLimit(kept - 1)
	if r := RetainedBuffers(); r != 0 {
		t.Fatalf("RetainedBuffers = %d after the budget went below the %d bytes kept", r, kept)
	}
}

// TestBufferControlsDuringEncodes changes the budget and releases the
// buffers while goroutines encode: the files do not change, and once the
// encodes and the changes have returned, the bytes kept are within the
// budget.
func TestBufferControlsDuringEncodes(t *testing.T) {
	freshBuffers(t)
	opts, srcs := lossyLossless(t), sourceImages(48, 40, 6)
	srcs = []image.Image{srcs[0], srcs[1], srcs[4]} // NRGBA in place, RGBA and NYCbCrA snapshots
	var want [][]byte
	for _, o := range opts {
		for _, src := range srcs {
			want = append(want, encodeReleased(t, src, o))
		}
	}
	rounds := 10
	if testing.Short() || raceEnabled {
		rounds = 3
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range rounds {
				k := 0
				for _, o := range opts {
					for _, src := range srcs {
						e, err := NewEncoder(src, o)
						if err != nil {
							t.Error(err)
							return
						}
						var buf bytes.Buffer
						err = e.Encode(&buf)
						e.Release()
						if err != nil {
							t.Error(err)
							return
						}
						if !bytes.Equal(buf.Bytes(), want[k]) {
							t.Errorf("%T, lossless=%v: the file changed while the budget changed", src, o.Lossless)
							return
						}
						k++
					}
				}
			}
		})
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	limits := []int64{0, 64 << 10, -1, 1 << 20}
	for i := 0; ; i++ {
		select {
		case <-done:
			if r, l := RetainedBuffers(), BufferLimit(); r > l {
				t.Fatalf("RetainedBuffers = %d above the budget of %d once the encodes returned", r, l)
			}
			return
		default:
		}
		SetBufferLimit(limits[i%len(limits)])
		if i%3 == 0 {
			ReleaseBuffers()
		}
		runtime.Gosched()
	}
}
