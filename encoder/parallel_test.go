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
	"errors"
	"fmt"
	"image"
	"math/rand"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
)

// alphaImage returns a w x h picture whose alpha plane mixes transparent,
// opaque, gradient and noisy areas.
func alphaImage(w, h int, seed int64) *image.NRGBA {
	rnd := rand.New(rand.NewSource(seed))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			p := img.Pix[y*img.Stride+4*x:][:4:4]
			p[0], p[1], p[2] = uint8(x*3+y), uint8(y*5), uint8(rnd.Intn(32)+x)
			switch (x/8 + y/8) % 4 {
			case 0:
				p[3] = 0
			case 1:
				p[3] = 255
			case 2:
				p[3] = uint8(x + y)
			default:
				p[3] = uint8(rnd.Intn(256))
			}
		}
	}
	return img
}

// encodeBytes runs NewEncoder and Encode.
func encodeBytes(t testing.TB, img image.Image, o *Options) []byte {
	t.Helper()
	e, err := NewEncoder(img, o)
	if err != nil {
		t.Fatalf("NewEncoder: %v", err)
	}
	defer e.Release()
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return buf.Bytes()
}

// budgets are the helper budgets the threaded paths are tested with:
// one helper, several helpers, and none available (Spawn returns nil).
var budgets = []string{"1", "8", "exhausted"}

// withBudget runs f with the process-wide helper budget set up as mode.
func withBudget(t testing.TB, mode string, f func()) {
	t.Helper()
	switch mode {
	case "1", "8":
		n := 1
		if mode == "8" {
			n = 8
		}
		prev := workers.SetLimitForTest(n)
		defer workers.SetLimitForTest(prev)
	case "exhausted":
		prev := workers.SetLimitForTest(1)
		defer workers.SetLimitForTest(prev)
		block := make(chan struct{})
		task := workers.Spawn(func() error { <-block; return nil })
		if task == nil {
			t.Fatal("workers.Spawn = nil with a helper slot free, want a task")
		}
		defer func() {
			close(block)
			if err := task.Wait(); err != nil {
				t.Fatalf("Wait for the blocking task: %v", err)
			}
		}()
		if extra := workers.Spawn(func() error { return nil }); extra != nil {
			t.Fatal("the budget must be exhausted: workers.Spawn returned a task, want nil")
		}
	default:
		t.Fatalf("unknown budget %q", mode)
	}
	f()
}

// onHelperGoroutine reports whether the caller runs on a helper goroutine
// started by workers.Spawn.
func onHelperGoroutine() bool {
	buf := make([]byte, 64<<10)
	n := runtime.Stack(buf, false)
	return bytes.Contains(buf[:n], []byte("internal/workers.(*Task).run"))
}

// numGoroutine is runtime.NumGoroutine without the goroutine that the
// js/wasm runtime starts, and keeps, to wait for events from JavaScript.
func numGoroutine() int {
	n := runtime.NumGoroutine()
	if runtime.GOOS != "js" {
		return n
	}
	buf := make([]byte, 1<<20)
	return n - bytes.Count(buf[:runtime.Stack(buf, true)], []byte("\nruntime.handleEvent()"))
}

// checkNoLeak fails if the number of goroutines does not come back to its
// value at the start of the test.
func checkNoLeak(t *testing.T) {
	t.Helper()
	before := numGoroutine()
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		for numGoroutine() > before {
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<20)
				t.Fatalf("goroutine leak: %d > %d\n%s", numGoroutine(), before, buf[:runtime.Stack(buf, true)])
			}
			time.Sleep(time.Millisecond)
		}
		if n := workers.InUse(); n != 0 {
			t.Fatalf("helper slots still taken: workers.InUse() = %d, want 0", n)
		}
	})
}

// TestParallelAlphaIdentical checks that coding the alpha plane on a helper
// goroutine (ThreadLevel) gives the same bytes as the sequential path, for
// any helper budget, and that the helper is used exactly when expected.
func TestParallelAlphaIdentical(t *testing.T) {
	checkNoLeak(t)
	var onHelper atomic.Bool
	alphaEncode = func(src alphaSource, c *Config, interrupt func() bool, gates alphaGates) ([]byte, error) {
		if onHelperGoroutine() {
			onHelper.Store(true)
		}
		return encodeAlpha(src, c, interrupt, gates)
	}
	defer func() { alphaEncode = encodeAlpha }()

	// 255x255 is just below minParallelAlphaPixels.
	sizes := [][2]int{{257, 257}, {16383, 5}, {5, 16383}, {255, 255}}
	variants := []struct {
		name string
		mut  func(o *Options)
	}{
		{"default", func(o *Options) {}},
		{"m0", func(o *Options) { o.Method = 0 }},
		{"best filter", func(o *Options) { o.AlphaFiltering = 2 }},
		{"no filter q50", func(o *Options) { o.AlphaFiltering = 0; o.alphaQuality = 50 }},
		{"exact sharp", func(o *Options) { o.Exact = 1; o.UseSharpYuv = true }},
		{"raw alpha", func(o *Options) { o.AlphaCompression = 0 }},
		{"m6", func(o *Options) { o.Method = 6 }}, // slow alpha: first size only
	}
	if testing.Short() {
		sizes = sizes[:2]
		variants = variants[:3]
	}
	for i, size := range sizes {
		img := alphaImage(size[0], size[1], int64(size[0]))
		for _, v := range variants {
			if v.name == "m6" && i > 0 {
				continue
			}
			o, err := NewLossyEncoderOptions(PresetDefault, 75)
			if err != nil {
				t.Fatalf("NewLossyEncoderOptions: %v", err)
			}
			v.mut(o)
			onHelper.Store(false)
			want := encodeBytes(t, img, o)
			if onHelper.Load() {
				t.Fatalf("%dx%d/%s: the sequential encode coded the alpha plane on a helper", size[0], size[1], v.name)
			}
			o.ThreadLevel = true
			for _, b := range budgets {
				name := fmt.Sprintf("%dx%d/%s/budget %s", size[0], size[1], v.name, b)
				onHelper.Store(false)
				withBudget(t, b, func() {
					if got := encodeBytes(t, img, o); !bytes.Equal(got, want) {
						t.Fatalf("%s: ThreadLevel output differs from the sequential one (%d bytes, want %d)", name, len(got), len(want))
					}
				})
				expect := b != "exhausted" && size[0]*size[1] >= minParallelAlphaPixels && o.AlphaCompression == 1
				if got := onHelper.Load(); got != expect {
					t.Fatalf("%s: alpha coded on a helper = %v, want %v", name, got, expect)
				}
				if n := workers.InUse(); n != 0 {
					t.Fatalf("%s: workers.InUse() = %d, want 0", name, n)
				}
			}
		}
	}
}

func lossyAlphaEncoder(t *testing.T, threads bool) *Encoder {
	t.Helper()
	o, err := NewLossyEncoderOptions(PresetDefault, 75)
	if err != nil {
		t.Fatalf("NewLossyEncoderOptions: %v", err)
	}
	o.ThreadLevel = threads
	e, err := NewEncoder(alphaImage(300, 260, 1), o)
	if err != nil {
		t.Fatalf("NewEncoder: %v", err)
	}
	return e
}

// stoppableAlpha is an alpha encoder hook that runs until it is told to
// stop through its interrupt hook (or 10 s pass), then returns
// errAlphaInterrupted. started is closed when it starts, returned when it
// returns.
func stoppableAlpha(started, returned chan struct{}) func(alphaSource, *Config, func() bool, alphaGates) ([]byte, error) {
	return func(_ alphaSource, _ *Config, interrupt func() bool, _ alphaGates) ([]byte, error) {
		defer close(returned)
		close(started)
		for deadline := time.Now().Add(10 * time.Second); !interrupt(); {
			if time.Now().After(deadline) {
				return nil, errors.New("the alpha helper was not stopped")
			}
			time.Sleep(time.Millisecond)
		}
		return nil, errAlphaInterrupted
	}
}

func restoreHooks() {
	alphaEncode = encodeAlpha
	vp8Encode = vp8enc.EncodeWithHeadroom
}

// TestParallelAlphaVP8Error checks that a failing VP8 frame stops the alpha
// helper, joins it and reports the VP8 error.
func TestParallelAlphaVP8Error(t *testing.T) {
	checkNoLeak(t)
	defer restoreHooks()
	errVP8 := errors.New("vp8 failure")
	started, returned := make(chan struct{}), make(chan struct{})
	alphaEncode = stoppableAlpha(started, returned)
	vp8Encode = func(*vp8enc.Picture, *vp8enc.Config, int) ([]byte, error) {
		<-started
		return nil, errVP8
	}
	e := lossyAlphaEncoder(t, true)
	defer e.Release()
	withBudget(t, "1", func() {
		var cw countWriter
		err := e.Encode(&cw)
		if !errors.Is(err, errVP8) {
			t.Fatalf("Encode = %v, want an error wrapping %v", err, errVP8)
		}
		if err == nil || err.Error() != "cannot encode webppicture" {
			t.Fatalf("Encode = %v, want %q", err, "cannot encode webppicture")
		}
		if cw.calls != 0 {
			t.Fatalf("%d Write calls, want 0", cw.calls)
		}
	})
	select {
	case <-returned:
	default:
		t.Fatal("Encode returned before the alpha helper")
	}
}

// TestParallelAlphaErrorPrecedence checks that, as in the sequential order
// (alpha plane first), an alpha error takes precedence over a VP8 error,
// whatever the helper budget.
func TestParallelAlphaErrorPrecedence(t *testing.T) {
	checkNoLeak(t)
	defer restoreHooks()
	errAlpha, errVP8 := errors.New("alpha failure"), errors.New("vp8 failure")
	for _, tc := range []struct {
		alphaErr, vp8Err, want error
	}{
		{errAlpha, nil, errAlpha},
		{nil, errVP8, errVP8},
		{errAlpha, errVP8, errAlpha},
	} {
		alphaEncode = func(src alphaSource, c *Config, interrupt func() bool, gates alphaGates) ([]byte, error) {
			if tc.alphaErr != nil {
				return nil, tc.alphaErr
			}
			return encodeAlpha(src, c, interrupt, gates)
		}
		vp8Encode = func(pic *vp8enc.Picture, cfg *vp8enc.Config, headroom int) ([]byte, error) {
			if tc.vp8Err != nil {
				return nil, tc.vp8Err
			}
			return vp8enc.EncodeWithHeadroom(pic, cfg, headroom)
		}
		for _, threads := range []bool{false, true} {
			for _, b := range budgets {
				withBudget(t, b, func() {
					e := lossyAlphaEncoder(t, threads)
					defer e.Release()
					if err := e.Encode(&bytes.Buffer{}); !errors.Is(err, tc.want) {
						t.Fatalf("threads %v budget %s: Encode = %v, want an error wrapping %v", threads, b, err, tc.want)
					}
				})
			}
		}
	}
}

// TestParallelAlphaPanics checks that a panic of the alpha helper surfaces
// on the caller, and that a panic of the VP8 frame still joins the helper.
func TestParallelAlphaPanics(t *testing.T) {
	checkNoLeak(t)
	defer restoreHooks()

	t.Run("alpha helper", func(t *testing.T) {
		alphaEncode = func(alphaSource, *Config, func() bool, alphaGates) ([]byte, error) { panic("alpha boom") }
		defer restoreHooks()
		withBudget(t, "1", func() {
			e := lossyAlphaEncoder(t, true)
			defer e.Release()
			v := recoverValue(func() { e.Encode(&bytes.Buffer{}) })
			pe, ok := v.(*workers.PanicError)
			if !ok {
				t.Fatalf("recovered %T %v, want a *workers.PanicError", v, v)
			}
			if pe.Value != "alpha boom" {
				t.Fatalf("PanicError.Value = %v (%T), want %q", pe.Value, pe.Value, "alpha boom")
			}
		})
		withBudget(t, "exhausted", func() {
			e := lossyAlphaEncoder(t, true)
			defer e.Release()
			if v := recoverValue(func() { e.Encode(&bytes.Buffer{}) }); v != "alpha boom" {
				t.Fatalf("recovered %v (%T), want %q", v, v, "alpha boom")
			}
		})
		if n := workers.InUse(); n != 0 {
			t.Fatalf("workers.InUse() = %d, want 0", n)
		}
	})

	t.Run("vp8 frame", func(t *testing.T) {
		started, returned := make(chan struct{}), make(chan struct{})
		alphaEncode = stoppableAlpha(started, returned)
		vp8Encode = func(*vp8enc.Picture, *vp8enc.Config, int) ([]byte, error) {
			<-started
			panic("vp8 boom")
		}
		defer restoreHooks()
		withBudget(t, "1", func() {
			e := lossyAlphaEncoder(t, true)
			defer e.Release()
			if v := recoverValue(func() { e.Encode(&bytes.Buffer{}) }); v != "vp8 boom" {
				t.Fatalf("recovered %v (%T), want %q", v, v, "vp8 boom")
			}
		})
		select {
		case <-returned:
		default:
			t.Fatal("the panic left the alpha helper running")
		}
		if n := workers.InUse(); n != 0 {
			t.Fatalf("workers.InUse() = %d, want 0", n)
		}
	})
}

func recoverValue(f func()) (v any) {
	defer func() { v = recover() }()
	f()
	return nil
}
