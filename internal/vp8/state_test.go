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

package vp8

import (
	"bytes"
	"image"
	"runtime"
	"runtime/debug"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
)

// TestStateReuse decodes pictures of different sizes with different
// options through one State and checks that every output matches a decode
// without a State, that the State keeps one decoder throughout, and that
// the decoder holds no reference to the input, the alpha plane or the sink
// between two decodes.
func TestStateReuse(t *testing.T) {
	type pic struct {
		name  string
		opts  Options
		crop  *image.Rectangle
		alpha bool
	}
	crop := image.Rect(7, 5, 120, 61)
	pics := []pic{
		{name: "mix_250x199_o4.webp"},
		{name: "mix_1x1_o0.webp", opts: Options{DitheringStrength: 100}},
		{name: "noise_1000x1_o2.webp", opts: Options{UseThreads: true}},
		{name: "grad_129x65_o7.webp", opts: Options{NoFancyUpsampling: true}, crop: &crop},
		{name: "mix_250x199_o4.webp", opts: Options{UseThreads: true, DitheringStrength: 50}},
		{name: "mix_1x300_o6.webp", opts: Options{BypassFiltering: true}},
		{name: "alpha_64x48_a.webp", alpha: true},
		{name: "mix_250x199_o4.webp", opts: Options{UseThreads: true}, crop: &crop},
	}
	decodeOne := func(p pic, s *State) []byte {
		t.Helper()
		data := loadVP8(t, p.name)
		w, h, err := DecodeHeader(data)
		if err != nil {
			t.Fatal(err)
		}
		r := image.Rect(0, 0, w, h)
		if p.crop != nil {
			r = *p.crop
		}
		var alpha []byte
		if p.alpha {
			alpha = make([]byte, w*h)
			for i := range alpha {
				alpha[i] = byte(i * 7)
			}
		}
		img := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
		o := p.opts
		o.State = s
		if p.crop != nil {
			err = DecodeRegion(data, alpha, &o, r, pipeline.NewDirect(img))
		} else {
			err = Decode(data, alpha, &o, pipeline.NewDirect(img))
		}
		if err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		return img.Pix
	}
	var s State
	if StateDecoderForTest(&s) != nil {
		t.Fatal("the zero State holds a decoder")
	}
	var kept any
	for round := range 2 {
		for i, p := range pics {
			want := decodeOne(p, nil)
			if got := decodeOne(p, &s); !bytes.Equal(got, want) {
				t.Fatalf("round %d picture %d (%s): the output with a State differs", round, i, p.name)
			}
			d := s.d
			if d == nil {
				t.Fatalf("round %d picture %d: the State holds no decoder", round, i)
			}
			if kept == nil {
				kept = StateDecoderForTest(&s)
			} else if StateDecoderForTest(&s) != kept {
				t.Fatalf("round %d picture %d: the State changed its decoder", round, i)
			}
			if d.sink != nil || d.ysink != nil || d.alpha != nil || d.alphaFn != nil || d.br.buf != nil {
				t.Fatalf("round %d picture %d: the kept decoder refers to the input or the sink", round, i)
			}
			for j := range d.parts {
				if d.parts[j].buf != nil {
					t.Fatalf("round %d picture %d: the kept decoder refers to partition %d", round, i, j)
				}
			}
		}
	}
	s.Release()
	if StateDecoderForTest(&s) != nil {
		t.Fatal("Release kept the decoder")
	}
	if got, want := decodeOne(pics[0], &s), decodeOne(pics[0], nil); !bytes.Equal(got, want) {
		t.Fatal("the output after Release differs")
	}
}

// TestStateErrors checks that a decode that fails keeps the State usable
// and that one that panics leaves it empty, with and without the helper
// goroutines of UseThreads (batches of 2 macroblock rows, so that the
// picture of 13 rows runs the pipeline).
func TestStateErrors(t *testing.T) {
	data := loadVP8(t, "mix_250x199_o4.webp")
	setBatch(t, 32)
	setBudget(t, 4, false)
	var s State
	if err := Decode(data[:len(data)/2], nil, &Options{State: &s}, pipeline.NewDirect(image.NewNRGBA(image.Rect(0, 0, 250, 199)))); err == nil {
		t.Fatal("a truncated picture decoded")
	}
	if s.d == nil {
		t.Fatal("a failed decode dropped the decoder")
	}
	for _, threads := range []bool{false, true} {
		started := workers.Started()
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("the sink panic did not reach the caller")
				}
			}()
			sink := newTraceSink(250, 199)
			sink.panicAt = 2
			_ = Decode(data, nil, &Options{State: &s, UseThreads: threads}, sink)
		}()
		if threads && workers.Started() == started {
			t.Fatal("the threaded decode started no helper goroutine")
		}
		if s.d != nil {
			t.Fatalf("threads %v: a decode that panicked left its decoder in the State", threads)
		}
		want, err := decodeImage(data, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeImage(data, nil, &Options{State: &s})
		if err != nil || !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("threads %v: the State does not decode after a panic: %v", threads, err)
		}
	}
}

// TestStateAllocs checks that a decode with a warm State allocates nothing
// even when a collection has emptied the package pool since the last
// decode, which a decode without a State pays with its whole working
// memory. With UseThreads (batches of 2 macroblock rows, a budget of 4
// helpers, one P), the State also keeps the state of the pipeline (its
// batch ring and the caches of the emitter, about 90 KB here): what a
// decode still allocates is the synchronization of the pipeline, its
// channels and the Spawn tasks, about 1 KB.
func TestStateAllocs(t *testing.T) {
	if raceEnabled {
		t.Skip("allocation counts are not meaningful under the race detector")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	setBatch(t, 32)
	setBudget(t, 4, false)
	data := loadVP8(t, "mix_250x199_o4.webp")
	img := image.NewNRGBA(image.Rect(0, 0, 250, 199))
	sink := pipeline.NewDirect(img)
	measure := func(o *Options) (allocs, bytes uint64, helpers int64) {
		if err := Decode(data, nil, o, sink); err != nil { // warm up
			t.Fatal(err)
		}
		runtime.GC()
		runtime.GC() // a pooled decoder survives one collection in the victim cache
		var a, b runtime.MemStats
		started := workers.Started()
		runtime.ReadMemStats(&a)
		if err := Decode(data, nil, o, sink); err != nil {
			t.Fatal(err)
		}
		runtime.ReadMemStats(&b)
		return b.Mallocs - a.Mallocs, b.TotalAlloc - a.TotalAlloc, workers.Started() - started
	}
	pooledAllocs, pooledBytes, _ := measure(nil)
	var s State
	allocs, bytes, _ := measure(&Options{State: &s})
	t.Logf("after a collection: %d allocs, %d bytes without a State; %d allocs, %d bytes with one",
		pooledAllocs, pooledBytes, allocs, bytes)
	if allocs > 1 || bytes > 64 {
		t.Errorf("a decode with a warm State allocates %d times, %d bytes", allocs, bytes)
	}
	if pooledBytes < 16<<10 {
		t.Errorf("a decode without a State after a collection allocates %d bytes: the test no longer measures the pool", pooledBytes)
	}

	pooledAllocs, pooledBytes, _ = measure(&Options{UseThreads: true})
	var st State
	allocs, bytes, helpers := measure(&Options{State: &st, UseThreads: true})
	t.Logf("UseThreads, after a collection: %d allocs, %d bytes without a State; %d allocs, %d bytes, %d helpers with one",
		pooledAllocs, pooledBytes, allocs, bytes, helpers)
	if helpers == 0 {
		t.Fatal("the threaded decode started no helper goroutine")
	}
	if bytes > 4<<10 {
		t.Errorf("a threaded decode with a warm State allocates %d times, %d bytes", allocs, bytes)
	}
	if pooledBytes < 32<<10 {
		t.Errorf("a threaded decode without a State after a collection allocates %d bytes: the test no longer measures the pool", pooledBytes)
	}
}

// TestStatePool checks that an empty State takes its decoder from the
// package pool and that Release gives it back, so that States that live
// for a few decodes each (the animations of a loop) still reuse warm
// memory: the first decode of the next State allocates nothing.
func TestStatePool(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops what it is given at random under the race detector")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1)) // one per-P pool
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	data := loadVP8(t, "mix_250x199_o4.webp")
	sink := pipeline.NewDirect(image.NewNRGBA(image.Rect(0, 0, 250, 199)))
	var s1 State
	if err := Decode(data, nil, &Options{State: &s1}, sink); err != nil {
		t.Fatal(err)
	}
	d1 := s1.d
	s1.Release()
	if s1.d != nil {
		t.Fatal("Release kept the decoder")
	}
	var s2 State
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	if err := Decode(data, nil, &Options{State: &s2}, sink); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&b)
	if s2.d != d1 {
		t.Error("a new State did not take the released decoder from the pool")
	}
	if n := b.Mallocs - a.Mallocs; n > 1 {
		t.Errorf("the first decode of a new State allocates %d times after a Release", n)
	}
}
