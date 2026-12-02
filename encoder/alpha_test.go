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
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand"
	"os"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
)

// The candidate filters of encodeAlpha are coded two at a time with
// ThreadLevel (alphaCandidates, codePair). These tests check that the
// output is the sequential one, that the second goroutine is used exactly
// when expected, and that failures, panics and interruptions of either
// candidate stop the other one and leave no helper behind.

type alphaPicture struct {
	name string
	img  *image.NRGBA
}

// loadAlphaLogo decodes the 3000x2000 transparent logo (97 alpha values,
// mostly fully transparent or opaque).
func loadAlphaLogo(t testing.TB) *image.NRGBA {
	t.Helper()
	data, err := os.ReadFile("../test_data/images/webp-logo-lossless.webp")
	if err != nil {
		t.Fatal(err)
	}
	d, err := decoder.NewDecoder(bytes.NewReader(data), &decoder.Options{})
	if err != nil {
		t.Fatal(err)
	}
	img, err := d.Decode()
	if err != nil {
		t.Fatal(err)
	}
	return img.(*image.NRGBA)
}

// alphaMask returns a w x h picture with noisy colors and the given alpha.
func alphaMask(w, h int, seed int64, alpha func(x, y int) uint8) *image.NRGBA {
	rnd := rand.New(rand.NewSource(seed))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			p := img.Pix[y*img.Stride+4*x:][:4:4]
			p[0], p[1], p[2], p[3] = uint8(x+rnd.Intn(8)), uint8(y), uint8(x^y), alpha(x, y)
		}
	}
	return img
}

// alphaPictures returns pictures whose alpha planes take the various
// candidate paths of the fast filtering at methods 2 and 4: one candidate
// (none: few values, or smooth and noisy planes whose estimated filter is
// none), two (the estimated filter and none), below
// minParallelAlphaPixels, and at least 256K pixels (where the lossless
// encoder splits its stages among helpers too).
func alphaPictures(t testing.TB) []alphaPicture {
	t.Helper()
	logo := loadAlphaLogo(t)
	pics := []alphaPicture{
		// A crop with a non-zero origin (92 values; gradient and none).
		{"logo crop", logo.SubImage(image.Rect(1500, 200, 1500+560, 200+480)).(*image.NRGBA)},
		{"disc", alphaMask(600, 450, 1, func(x, y int) uint8 {
			// An anti-aliased disc: 0 outside, 255 inside, a ramp between.
			d := (x-300)*(x-300) + (y-225)*(y-225)
			switch {
			case d < 150*150:
				return 255
			case d > 190*190:
				return 0
			}
			return uint8(255 * (190*190 - d) / (190*190 - 150*150))
		})},
		{"text", alphaMask(530, 500, 2, func(x, y int) uint8 {
			// Binary glyph-like blocks.
			if (x/7*3+y/11*5)%4 == 0 && y%11 < 8 {
				return 255
			}
			return 0
		})},
		{"gradient", alphaMask(512, 512, 3, func(x, y int) uint8 { return uint8(x / 2) })},
		{"stripes", alphaPairImage()}, // vertical and none
		{"radial", alphaMask(300, 260, 4, func(x, y int) uint8 { return uint8((x*x + y*y) / 300) })},
		{"mixed", alphaImage(300, 260, 5)},
		{"small", alphaMask(200, 150, 6, func(x, y int) uint8 { return uint8(x + y) })},
	}
	if !testing.Short() {
		pics = append(pics, alphaPicture{"logo", logo})
	}
	return pics
}

// alphaVariants are the option sets of TestAlphaPairIdentical.
var alphaVariants = []struct {
	name string
	mut  func(o *Options)
}{
	{"m4", func(o *Options) {}},
	{"m2", func(o *Options) { o.Method = 2 }},
	{"best filter", func(o *Options) { o.AlphaFiltering = 2 }},
	{"q80", func(o *Options) { o.alphaQuality = 80 }}, // 96 levels
	{"m6", func(o *Options) { o.Method = 6 }},
	{"raw", func(o *Options) { o.AlphaCompression = 0 }},
}

// TestAlphaPairIdentical checks that lossy+alpha encodes with ThreadLevel
// are byte-identical to sequential ones for every helper budget.
func TestAlphaPairIdentical(t *testing.T) {
	checkNoLeak(t)
	for _, pic := range alphaPictures(t) {
		n := pic.img.Rect.Dx() * pic.img.Rect.Dy()
		for _, v := range alphaVariants {
			switch {
			case v.name == "m6" && (testing.Short() || pic.name != "stripes" && pic.name != "small"):
				// The brute-force alpha level of method 6 (AlphaQuality
				// 100) takes about a second per candidate here.
				continue
			case pic.name == "logo" && v.name != "m4" && v.name != "best filter":
				continue
			case testing.Short() && n >= 1<<18 && v.name != "m4":
				continue
			}
			o, err := NewLossyEncoderOptions(PresetDefault, 75)
			if err != nil {
				t.Fatal(err)
			}
			v.mut(o)
			want := encodeBytes(t, pic.img, o)
			o.ThreadLevel = true
			for _, b := range budgets {
				withBudget(t, b, func() {
					if got := encodeBytes(t, pic.img, o); !bytes.Equal(got, want) {
						t.Fatalf("%s/%s/budget %s: ThreadLevel output differs from the sequential one (%d bytes, want %d)",
							pic.name, v.name, b, len(got), len(want))
					}
				})
				if n := workers.InUse(); n != 0 {
					t.Fatalf("%s/%s/budget %s: workers.InUse() = %d, want 0", pic.name, v.name, b, n)
				}
			}
		}
	}
}

// goroutineID returns the id of the calling goroutine.
func goroutineID() string {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	return string(bytes.Fields(buf[:n])[1]) // "goroutine 123 [running]:"
}

// candidateLog records which goroutine coded which candidate filter.
type candidateLog struct {
	mu sync.Mutex
	g  map[int]string // filter -> goroutine id
}

// hook returns an alphaCandidateHook that records the candidates. If
// rendezvous is set, the first two candidates wait (up to 10 s) for each
// other, so that a second goroutine, when there is one, takes the second
// candidate whatever the scheduling.
func (l *candidateLog) hook(rendezvous bool) func(int, func() bool) error {
	l.g = map[int]string{}
	var arrived atomic.Int32
	return func(f int, _ func() bool) error {
		l.mu.Lock()
		l.g[f] = goroutineID()
		l.mu.Unlock()
		if rendezvous && arrived.Add(1) <= 2 {
			for deadline := time.Now().Add(10 * time.Second); arrived.Load() < 2; time.Sleep(50 * time.Microsecond) {
				if time.Now().After(deadline) {
					return errors.New("the second candidate was not coded concurrently")
				}
			}
		}
		return nil
	}
}

// goroutines returns the number of candidates and of goroutines that coded
// them.
func (l *candidateLog) goroutines() (candidates, goroutines int) {
	seen := map[string]bool{}
	for _, g := range l.g {
		seen[g] = true
	}
	return len(l.g), len(seen)
}

// TestAlphaPairHelper checks when encodeAlpha codes its candidates on two
// goroutines: with ThreadLevel, compressed alpha, more than one candidate,
// below the brute-force level, a picture size in [minParallelAlphaPixels,
// maxAlphaPairPixels] and a free helper slot, and only then; the output is
// the sequential one.
func TestAlphaPairHelper(t *testing.T) {
	checkNoLeak(t)
	defer func() { alphaCandidateHook = nil }()
	stripes := alphaMask(512, 300, 1, func(x, y int) uint8 { return uint8(x * 37) }) // vertical and none
	text := alphaMask(400, 300, 2, func(x, y int) uint8 { return uint8(255 * ((x / 9) & 1)) })
	small := alphaMask(255, 255, 3, func(x, y int) uint8 { return uint8(x * 37) })
	for _, tc := range []struct {
		name       string
		img        *image.NRGBA
		mut        func(o *Options)
		candidates int
		budget     string
		pairMax    int
		pair       bool
	}{
		{"two candidates", stripes, func(o *Options) {}, 2, "8", maxAlphaPairPixels, true},
		// The only slot goes to the pair (encodeAlpha runs on the caller).
		{"two candidates, budget of one", stripes, func(o *Options) {}, 2, "1", maxAlphaPairPixels, true},
		{"four candidates", stripes, func(o *Options) { o.AlphaFiltering = 2 }, 4, "8", maxAlphaPairPixels, true},
		{"m0", stripes, func(o *Options) { o.Method = 0 }, 2, "8", maxAlphaPairPixels, true},
		{"q80", stripes, func(o *Options) { o.alphaQuality = 80 }, 2, "8", maxAlphaPairPixels, true},
		{"budget exhausted", stripes, func(o *Options) {}, 2, "exhausted", maxAlphaPairPixels, false},
		{"above maxAlphaPairPixels", stripes, func(o *Options) {}, 2, "8", 512*300 - 1, false},
		{"at maxAlphaPairPixels", stripes, func(o *Options) {}, 2, "8", 512 * 300, true},
		{"below minParallelAlphaPixels", small, func(o *Options) { o.AlphaFiltering = 2 }, 4, "8", maxAlphaPairPixels, false},
		{"one candidate", text, func(o *Options) { o.Method = 2 }, 1, "8", maxAlphaPairPixels, false},
		{"no ThreadLevel", stripes, func(o *Options) { o.ThreadLevel = false }, 2, "8", maxAlphaPairPixels, false},
		// As the lossless encoder, the alpha plane ignores ThreadLevel.
		{"LowMemory", stripes, func(o *Options) { o.LowMemory = true }, 2, "8", maxAlphaPairPixels, false},
		// The lossless encoder codes two configurations at a time instead.
		{"m6 (brute force)", stripes, func(o *Options) { o.Method = 6 }, 2, "8", maxAlphaPairPixels, false},
		{"m6 q80", stripes, func(o *Options) { o.Method = 6; o.alphaQuality = 80 }, 2, "8", maxAlphaPairPixels, true},
	} {
		o, err := NewLossyEncoderOptions(PresetDefault, 75)
		if err != nil {
			t.Fatal(err)
		}
		o.ThreadLevel = true
		tc.mut(o)
		c, err := o.GetConfig()
		if err != nil {
			t.Fatal(err)
		}
		seq := *c
		seq.ThreadLevel = false
		want, err := encodeAlpha(nrgbaAlpha(tc.img), &seq, nil, alphaGates{})
		if err != nil {
			t.Fatalf("%s: sequential encodeAlpha: %v", tc.name, err)
		}
		var log candidateLog
		alphaCandidateHook = log.hook(tc.pair)
		saved := maxAlphaPairPixels
		maxAlphaPairPixels = tc.pairMax
		withBudget(t, tc.budget, func() {
			got, err := encodeAlpha(nrgbaAlpha(tc.img), c, nil, alphaGates{})
			if err != nil {
				t.Fatalf("%s: encodeAlpha: %v", tc.name, err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("%s: output differs from the sequential one (%d bytes, want %d)", tc.name, len(got), len(want))
			}
		})
		maxAlphaPairPixels = saved
		alphaCandidateHook = nil
		cands, gs := log.goroutines()
		if cands != tc.candidates {
			t.Fatalf("%s: %d candidates coded, want %d", tc.name, cands, tc.candidates)
		}
		if wantGs := map[bool]int{false: 1, true: 2}[tc.pair]; gs != wantGs {
			t.Fatalf("%s: candidates coded on %d goroutines, want %d", tc.name, gs, wantGs)
		}
		if n := workers.InUse(); n != 0 {
			t.Fatalf("%s: workers.InUse() = %d, want 0", tc.name, n)
		}
	}
}

// pairConfig returns the Config of a lossy encode with ThreadLevel, under
// which the alpha plane of alphaPairImage has two candidate filters.
func pairConfig(t *testing.T) *Config {
	t.Helper()
	o, err := NewLossyEncoderOptions(PresetDefault, 75)
	if err != nil {
		t.Fatal(err)
	}
	o.ThreadLevel = true
	c, err := o.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// alphaPairImage returns a 400x300 picture with vertical alpha stripes of
// 256 values, whose candidate filters are vertical and none at every
// method.
func alphaPairImage() *image.NRGBA {
	return alphaMask(400, 300, 7, func(x, y int) uint8 { return uint8(x * 37) })
}

// pairHook returns an alphaCandidateHook for the first two candidates,
// run on the test goroutine (the caller of encodeAlpha) and on the pair's
// helper: once both have started, the one on the helper (onHelper) or on
// the caller (!onHelper) runs fail, and the other one waits for its
// interrupt hook, records that it saw it in stopped and returns
// errAlphaInterrupted. returned is closed when the waiting one returns.
func pairHook(onHelper bool, fail func() error, stopped *atomic.Bool, returned chan struct{}) func(int, func() bool) error {
	var arrived atomic.Int32
	return func(_ int, interrupt func() bool) error {
		arrived.Add(1)
		for deadline := time.Now().Add(10 * time.Second); arrived.Load() < 2; time.Sleep(50 * time.Microsecond) {
			if time.Now().After(deadline) {
				return errors.New("the candidates were not coded concurrently")
			}
		}
		if onHelperGoroutine() == onHelper {
			return fail()
		}
		defer close(returned)
		for deadline := time.Now().Add(10 * time.Second); interrupt == nil || !interrupt(); time.Sleep(50 * time.Microsecond) {
			if time.Now().After(deadline) {
				return errors.New("the candidate was not stopped")
			}
		}
		stopped.Store(true)
		return errAlphaInterrupted
	}
}

// TestAlphaPairFailure checks that an error of either candidate stops the
// other one and is the error encodeAlpha reports.
func TestAlphaPairFailure(t *testing.T) {
	checkNoLeak(t)
	defer func() { alphaCandidateHook = nil }()
	img, c := alphaPairImage(), pairConfig(t)
	errCandidate := errors.New("candidate failure")
	for _, onHelper := range []bool{true, false} {
		var stopped atomic.Bool
		returned := make(chan struct{})
		alphaCandidateHook = pairHook(onHelper, func() error { return errCandidate }, &stopped, returned)
		withBudget(t, "8", func() {
			if _, err := encodeAlpha(nrgbaAlpha(img), c, nil, alphaGates{}); err != errCandidate {
				t.Fatalf("failure on the helper %v: encodeAlpha = %v, want %v", onHelper, err, errCandidate)
			}
		})
		if !stopped.Load() {
			t.Fatalf("failure on the helper %v: the other candidate was not stopped", onHelper)
		}
		if n := workers.InUse(); n != 0 {
			t.Fatalf("failure on the helper %v: workers.InUse() = %d, want 0", onHelper, n)
		}
	}
}

// TestAlphaPairPanics checks that a panic of either candidate stops the
// other one, which has returned when the panic reaches the caller of
// encodeAlpha: as a *workers.PanicError from the helper, as is from the
// caller's own candidate.
func TestAlphaPairPanics(t *testing.T) {
	checkNoLeak(t)
	defer func() { alphaCandidateHook = nil }()
	img, c := alphaPairImage(), pairConfig(t)
	for _, onHelper := range []bool{true, false} {
		var stopped atomic.Bool
		returned := make(chan struct{})
		alphaCandidateHook = pairHook(onHelper, func() error { panic("candidate boom") }, &stopped, returned)
		withBudget(t, "8", func() {
			v := recoverValue(func() { encodeAlpha(nrgbaAlpha(img), c, nil, alphaGates{}) })
			select {
			case <-returned:
			default:
				t.Fatalf("panic on the helper %v: the panic reached the caller before the other candidate returned", onHelper)
			}
			if onHelper {
				pe, ok := v.(*workers.PanicError)
				if !ok || pe.Value != "candidate boom" {
					t.Fatalf("panic on the helper: recovered %T %v, want a *workers.PanicError of %q", v, v, "candidate boom")
				}
			} else if v != "candidate boom" {
				t.Fatalf("panic on the caller: recovered %T %v, want %q", v, v, "candidate boom")
			}
		})
		if !stopped.Load() {
			t.Fatalf("panic on the helper %v: the other candidate was not stopped", onHelper)
		}
		if n := workers.InUse(); n != 0 {
			t.Fatalf("panic on the helper %v: workers.InUse() = %d, want 0", onHelper, n)
		}
	}
}

// TestAlphaPairInterrupt checks that the interrupt hook of encodeAlpha
// reaches both candidates in flight, between and within the lossless
// encodes.
func TestAlphaPairInterrupt(t *testing.T) {
	checkNoLeak(t)
	defer func() { alphaCandidateHook = nil }()
	img, c := alphaPairImage(), pairConfig(t)

	// Both candidates wait for the interruption.
	var arrived, stopped atomic.Int32
	var fired atomic.Bool
	alphaCandidateHook = func(_ int, interrupt func() bool) error {
		if arrived.Add(1) == 2 {
			fired.Store(true)
		}
		for deadline := time.Now().Add(10 * time.Second); !interrupt(); time.Sleep(50 * time.Microsecond) {
			if time.Now().After(deadline) {
				return errors.New("the candidate was not stopped")
			}
		}
		stopped.Add(1)
		return errAlphaInterrupted
	}
	withBudget(t, "8", func() {
		if _, err := encodeAlpha(nrgbaAlpha(img), c, fired.Load, alphaGates{}); !interrupted(err) {
			t.Fatalf("encodeAlpha = %v, want an interruption", err)
		}
	})
	if n := stopped.Load(); n != 2 {
		t.Fatalf("%d candidates saw the interruption, want 2", n)
	}
	alphaCandidateHook = nil

	// Interrupted at each poll (the polls of both goroutines are counted
	// together, so the point where they stop varies), also on a plane of
	// 256K pixels or more, whose lossless encodes split their stages among
	// helpers too.
	large := alphaMask(700, 400, 9, func(x, y int) uint8 { return uint8(x * 37) })
	for _, img := range []*image.NRGBA{img, large} {
		var polls atomic.Int64
		want, err := encodeAlpha(nrgbaAlpha(img), c, func() bool { polls.Add(1); return false }, alphaGates{})
		if err != nil {
			t.Fatal(err)
		}
		seq := *c
		seq.ThreadLevel = false
		if ref, _ := encodeAlpha(nrgbaAlpha(img), &seq, nil, alphaGates{}); !bytes.Equal(want, ref) {
			t.Fatal("a silent interrupt hook changed the output")
		}
		total := polls.Load()
		for _, k := range pollPoints(total) {
			var p atomic.Int64
			withBudget(t, "8", func() {
				if _, err := encodeAlpha(nrgbaAlpha(img), c, func() bool { return p.Add(1) >= k }, alphaGates{}); !interrupted(err) {
					t.Fatalf("%dx%d: interrupted at poll %d of %d: encodeAlpha = %v, want an interruption",
						img.Rect.Dx(), img.Rect.Dy(), k, total, err)
				}
			})
			if extra := p.Load() - k; extra > 32 {
				t.Fatalf("%dx%d: interrupted at poll %d: polled %d more times", img.Rect.Dx(), img.Rect.Dy(), k, extra)
			}
		}
	}
}

// TestAlphaPairCancel cancels lossy+alpha encodes with ThreadLevel while
// both candidates of the alpha plane are in flight: EncodeContext returns
// ctx.Err(), writes nothing, and both candidates have stopped.
func TestAlphaPairCancel(t *testing.T) {
	checkNoLeak(t)
	defer func() { alphaCandidateHook = nil }()
	o, err := NewLossyEncoderOptions(PresetDefault, 75)
	if err != nil {
		t.Fatal(err)
	}
	o.ThreadLevel = true
	e, err := NewEncoder(alphaPairImage(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Release()
	// With one slot, taken by the alpha helper, the candidates are coded
	// one after the other; with 32 the pair always finds a free slot (the
	// VP8 frame takes at most 7).
	for _, limit := range []int{32, 1} {
		ctx, cancel := context.WithCancel(context.Background())
		var arrived, stopped atomic.Int32
		pair := limit > 1
		alphaCandidateHook = func(_ int, interrupt func() bool) error {
			if n := arrived.Add(1); n == 2 || !pair {
				cancel()
			}
			for deadline := time.Now().Add(10 * time.Second); !interrupt(); time.Sleep(50 * time.Microsecond) {
				if time.Now().After(deadline) {
					return errors.New("the candidate was not stopped")
				}
			}
			stopped.Add(1)
			return errAlphaInterrupted
		}
		prev := workers.SetLimitForTest(limit)
		var cw countWriter
		err := e.EncodeContext(ctx, &cw)
		workers.SetLimitForTest(prev)
		if !reflect.DeepEqual(err, context.Canceled) {
			t.Fatalf("budget %d: EncodeContext = %v, want %v", limit, err, context.Canceled)
		}
		if cw.calls != 0 {
			t.Fatalf("budget %d: %d Write calls, want 0", limit, cw.calls)
		}
		cancel()
		want := int32(1)
		if pair {
			want = 2
		}
		if n := stopped.Load(); n != want {
			t.Fatalf("budget %d: %d candidates saw the cancellation, want %d", limit, n, want)
		}
		if n := workers.InUse(); n != 0 {
			t.Fatalf("budget %d: workers.InUse() = %d, want 0", limit, n)
		}
	}
	alphaCandidateHook = nil

	// Canceled at polls spread over the encode (counted together for the
	// VP8 frame, the alpha helper and the pair, so the point where each
	// stops varies from run to run).
	want := encodeBytes(t, alphaPairImage(), o)
	never := newPollCtx(0)
	var got bytes.Buffer
	if err := e.EncodeContext(never, &got); err != nil || !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("EncodeContext = %v, output equal %v, want the Encode output", err, bytes.Equal(got.Bytes(), want))
	}
	canceled := 0
	for _, k := range pollPoints(never.polls.Load()) {
		var cw countWriter
		err := e.EncodeContext(newPollCtx(k), &cw)
		if err == nil {
			continue // fewer polls this time: finished before the k-th
		}
		if !reflect.DeepEqual(err, context.Canceled) {
			t.Fatalf("poll %d: EncodeContext = %v, want %v", k, err, context.Canceled)
		}
		if cw.calls != 0 {
			t.Fatalf("poll %d: %d Write calls, want 0", k, cw.calls)
		}
		canceled++
	}
	if canceled == 0 {
		t.Fatal("no encode was canceled")
	}
}

// TestAlphaPairConcurrent runs lossy+alpha encodes with ThreadLevel from
// several goroutines sharing a small budget (run with -race): the pairs,
// the alpha helpers and the VP8 helpers compete for the slots.
func TestAlphaPairConcurrent(t *testing.T) {
	checkNoLeak(t)
	defer workers.SetLimitForTest(workers.SetLimitForTest(3))
	imgs := []*image.NRGBA{alphaPairImage(), alphaImage(300, 260, 8)}
	opts := make([]*Options, 2)
	for i := range opts {
		o, err := NewLossyEncoderOptions(PresetDefault, 75)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			o.AlphaFiltering = 2
		}
		opts[i] = o
	}
	want := map[string][]byte{}
	for i, img := range imgs {
		for k, o := range opts {
			want[fmt.Sprint(i, k)] = encodeBytes(t, img, o)
		}
	}
	const goroutines = 4
	errs := make(chan error, goroutines*len(want))
	for g := 0; g < goroutines; g++ {
		go func() {
			for i, img := range imgs {
				for k, o := range opts {
					o := *o
					o.ThreadLevel = true
					var err error
					e, err := NewEncoder(img, &o)
					if err == nil {
						var buf bytes.Buffer
						if err = e.Encode(&buf); err == nil && !bytes.Equal(buf.Bytes(), want[fmt.Sprint(i, k)]) {
							err = fmt.Errorf("picture %d options %d: concurrent ThreadLevel output differs", i, k)
						}
						e.Release()
					}
					errs <- err
				}
			}
		}()
	}
	for range goroutines * len(want) {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

// TestAlphaFrameGates checks the gates of an alpha plane coded alongside a
// VP8 frame (alphaTask.gates): until the frame is coded, a helper of the
// alpha plane starts only when the slots left free after it cover those
// the frame does not hold yet, all of them for the stage helpers and
// pairFrameHelpers of them for the second goroutine of a pair.
func TestAlphaFrameGates(t *testing.T) {
	checkNoLeak(t)
	defer workers.SetLimitForTest(workers.SetLimitForTest(8))
	if g := new(alphaTask).gates(0); g.pair != nil || g.stage != nil || g.starter != nil {
		t.Fatal("gates(0) are not nil: a frame without helpers holds nothing back")
	}
	for _, tc := range []struct {
		frameHelpers, inUse, held int
		coded                     bool
		pair, stage               bool
	}{
		// 8 slots, one of them taken by the alpha plane's helper.
		{frameHelpers: 2, inUse: 1, pair: true, stage: true},
		{frameHelpers: 6, inUse: 1, pair: true, stage: true},
		{frameHelpers: 7, inUse: 1, pair: true, stage: false},
		{frameHelpers: 7, inUse: 3, pair: true, stage: false},
		{frameHelpers: 7, inUse: 4, pair: false, stage: false},
		{frameHelpers: 3, inUse: 4, pair: true, stage: true},
		{frameHelpers: 3, inUse: 5, pair: false, stage: false},
		// The frame's pass holds some of its helpers already (counted in
		// inUse).
		{frameHelpers: 7, inUse: 7, held: 6, pair: true, stage: false},
		{frameHelpers: 7, inUse: 7, held: 7, pair: true, stage: true},
		{frameHelpers: 7, inUse: 8, held: 7, pair: false, stage: false},
		// Once the frame is coded, any free slot.
		{frameHelpers: 7, inUse: 7, coded: true, pair: true, stage: true},
	} {
		block := make(chan struct{})
		var tasks []*workers.Task
		for range tc.inUse {
			task := workers.Spawn(func() error { <-block; return nil })
			if task == nil {
				t.Fatal("workers.Spawn = nil within the budget")
			}
			tasks = append(tasks, task)
		}
		at := new(alphaTask)
		g := at.gates(tc.frameHelpers)
		at.passHelpers.Store(int32(tc.held))
		at.frameCoded.Store(tc.coded)
		if pair, stage := g.pair(), g.stage(); pair != tc.pair || stage != tc.stage {
			t.Errorf("%d frame helpers, %d of 8 slots in use, %d held by the pass, frame coded %v: pair %v stage %v, want %v %v",
				tc.frameHelpers, tc.inUse, tc.held, tc.coded, pair, stage, tc.pair, tc.stage)
		}
		close(block)
		for _, task := range tasks {
			task.Wait()
		}
	}
}

// TestAlphaPairLateStart checks that the second goroutine of a pair that
// its gate held back starts at a poll of the caller's candidate once the
// gate opens, or when the gates' starter is called, and that the output is
// the sequential one; a gate that never opens leaves every candidate to
// the caller.
func TestAlphaPairLateStart(t *testing.T) {
	checkNoLeak(t)
	defer func() { alphaCandidateHook = nil }()
	img, c := alphaPairImage(), pairConfig(t)
	seq := *c
	seq.ThreadLevel = false
	want, err := encodeAlpha(nrgbaAlpha(img), &seq, nil, alphaGates{})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"poll", "starter", "closed"} {
		var open atomic.Bool
		var starter atomic.Pointer[func()]
		gates := alphaGates{pair: open.Load}
		if mode == "starter" {
			gates.starter = &starter
		}
		var log candidateLog
		record := log.hook(false)
		second := make(chan struct{})
		var arrived atomic.Int32
		alphaCandidateHook = func(f int, interrupt func() bool) error {
			record(f, interrupt)
			if arrived.Add(1) != 1 {
				close(second)
				return nil
			}
			if mode == "closed" {
				return nil
			}
			// The first candidate (on the caller) opens the gate, then
			// waits for the second one to start on the helper.
			open.Store(true)
			if mode == "starter" {
				if start := starter.Load(); start == nil {
					return errors.New("no starter while the helper may start")
				} else {
					(*start)()
				}
			}
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Microsecond) {
				if mode == "poll" {
					interrupt()
				}
				select {
				case <-second:
					return nil
				default:
				}
				if time.Now().After(deadline) {
					return errors.New("the second candidate did not start")
				}
			}
		}
		withBudget(t, "8", func() {
			got, err := encodeAlpha(nrgbaAlpha(img), c, nil, gates)
			if err != nil {
				t.Fatalf("%s: encodeAlpha: %v", mode, err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("%s: output differs from the sequential one", mode)
			}
		})
		alphaCandidateHook = nil
		if _, gs := log.goroutines(); gs != map[bool]int{true: 1, false: 2}[mode == "closed"] {
			t.Fatalf("%s: candidates coded on %d goroutines", mode, gs)
		}
		if mode == "starter" && starter.Load() != nil {
			t.Fatal("the starter outlives codePair")
		}
		if n := workers.InUse(); n != 0 {
			t.Fatalf("%s: workers.InUse() = %d, want 0", mode, n)
		}
	}
}

// TestAlphaPairWaitsForFrame encodes a transparent picture whose VP8 frame
// takes d helpers with ThreadLevel (3 with the vector kernels, 6 with the
// Go ones): when the slots left after the alpha plane's helper are no more
// than min(d, pairFrameHelpers), the second goroutine of the alpha pair
// starts only once the frame is coded, leaving them to the frame; with
// d+2 slots it starts at once. Either way the frame reports the helpers its
// passes hold (vp8enc.Config.PassHelpers). The alpha plane of an
// *image.NYCbCrA, coded from its snapshot (see alphaSource), takes the same
// path.
func TestAlphaPairWaitsForFrame(t *testing.T) {
	if runtime.GOARCH == "wasm" {
		t.Skip("wasm runs on one thread: GOMAXPROCS is always 1")
	}
	checkNoLeak(t)
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(8))
	defer func() { alphaCandidateHook = nil }()
	img := alphaMask(960, 640, 10, func(x, y int) uint8 { return uint8(x * 37) }) // vertical and none
	nycca := image.NewNYCbCrA(img.Rect, image.YCbCrSubsampleRatio420)
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			nycca.Y[nycca.YOffset(x, y)] = uint8(x + y)
			nycca.Cb[nycca.COffset(x, y)] = uint8(x)
			nycca.Cr[nycca.COffset(x, y)] = uint8(y)
			nycca.A[nycca.AOffset(x, y)] = img.Pix[img.PixOffset(x, y)+3]
		}
	}
	o, err := NewLossyEncoderOptions(PresetDefault, 75)
	if err != nil {
		t.Fatal(err)
	}
	o.ThreadLevel = true
	c, err := o.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg := vp8enc.Config{Method: c.Method, ThreadLevel: true}
	d := vp8enc.WavefrontHelpers(960, 640, &cfg)
	if d < 1 {
		t.Fatalf("vp8enc.WavefrontHelpers = %d, want 1 or more", d)
	}
	saved := vp8Encode
	defer func() { vp8Encode = saved }()
	lateLimit := min(d, pairFrameHelpers) + 1
	for _, src := range []struct {
		name string
		img  image.Image
	}{{"NRGBA", img}, {"NYCbCrA", nycca}} {
		vp8Encode = saved
		o.ThreadLevel = false
		want := encodeBytes(t, src.img, o)
		o.ThreadLevel = true
		for _, limit := range []int{lateLimit, d + 2} {
			late := limit == lateLimit
			var frameCoded atomic.Bool
			coded := make(chan struct{})
			second := make(chan struct{})
			var firstG, secondG string
			var secondAfterFrame bool
			var hookErr atomic.Pointer[error]
			wait := func(ch chan struct{}, what string) bool {
				select {
				case <-ch:
					return true
				case <-time.After(10 * time.Second):
					err := fmt.Errorf("timed out waiting for %s", what)
					hookErr.CompareAndSwap(nil, &err)
					return false
				}
			}
			var passHelpers bool
			vp8Encode = func(pic *vp8enc.Picture, cfg *vp8enc.Config, headroom int) ([]byte, error) {
				// The frame reports the helpers its passes hold to the
				// alpha plane's gates.
				passHelpers = cfg.PassHelpers != nil
				if !late {
					wait(second, "the second candidate before the frame")
				}
				b, err := saved(pic, cfg, headroom)
				frameCoded.Store(true)
				close(coded)
				return b, err
			}
			var arrived atomic.Int32
			alphaCandidateHook = func(f int, _ func() bool) error {
				if arrived.Add(1) == 1 {
					firstG = goroutineID()
					if late {
						wait(coded, "the frame")
					}
					wait(second, "the second candidate")
					return nil
				}
				secondG = goroutineID()
				secondAfterFrame = frameCoded.Load()
				close(second)
				return nil
			}
			prev := workers.SetLimitForTest(limit)
			got := encodeBytes(t, src.img, o)
			workers.SetLimitForTest(prev)
			alphaCandidateHook = nil
			if p := hookErr.Load(); p != nil {
				t.Fatalf("%s, %d slots: %v", src.name, limit, *p)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("%s, %d slots: ThreadLevel output differs from the sequential one", src.name, limit)
			}
			if !passHelpers {
				t.Fatalf("%s, %d slots: the VP8 frame was coded without Config.PassHelpers", src.name, limit)
			}
			if firstG == secondG {
				t.Fatalf("%s, %d slots: both candidates coded on one goroutine", src.name, limit)
			}
			if secondAfterFrame != late {
				t.Fatalf("%s, %d slots: second candidate started after the frame was coded: %v, want %v", src.name, limit, secondAfterFrame, late)
			}
			if n := workers.InUse(); n != 0 {
				t.Fatalf("%s, %d slots: workers.InUse() = %d, want 0", src.name, limit, n)
			}
		}
	}
}

// alphaPatchPhoto returns source.jpg (960x1280) with the alpha of a
// 400x400 corner taken from the logo's anti-aliased edges (candidate
// filters gradient and none): its VP8 frame takes longer than its alpha
// plane on a small budget.
func alphaPatchPhoto(b testing.TB, logo *image.NRGBA) *image.NRGBA {
	b.Helper()
	f, err := os.Open("../test_data/images/source.jpg")
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	src, err := jpeg.Decode(f)
	if err != nil {
		b.Fatal(err)
	}
	img := toNRGBA(src)
	for y := 0; y < 400; y++ {
		for x := 0; x < 400; x++ {
			img.Pix[img.PixOffset(x, y)+3] = logo.Pix[logo.PixOffset(800+x, 600+y)+3]
		}
	}
	return img
}

// BenchmarkAlphaThreads encodes transparent pictures (lossy q75 m4) with
// ThreadLevel: a photo with a transparent patch, whose VP8 frame is the
// longer part on 3-4 processors, and the 3000x2000 logo, bound by its alpha
// plane. Run it with -cpu 3,4,8 to see how the alpha plane shares the
// budget with the frame.
func BenchmarkAlphaThreads(b *testing.B) {
	logo := loadAlphaLogo(b)
	for _, pic := range []alphaPicture{{"photo-patch", alphaPatchPhoto(b, logo)}, {"logo", logo}} {
		b.Run(pic.name, func(b *testing.B) {
			o, err := NewLossyEncoderOptions(PresetDefault, 75)
			if err != nil {
				b.Fatal(err)
			}
			o.ThreadLevel = true
			e, err := NewEncoder(pic.img, o)
			if err != nil {
				b.Fatal(err)
			}
			defer e.Release()
			var cw countWriter
			for b.Loop() {
				if err := e.Encode(&cw); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
