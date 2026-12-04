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
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"reflect"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/ctxio"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// countdownCtx is a context that gets cancelled when its Err method has
// been called n times, i.e. after a fixed number of row batches.
type countdownCtx struct {
	context.Context
	cancel context.CancelFunc
	n      atomic.Int64
}

func newCountdown(n int) *countdownCtx {
	ctx, cancel := context.WithCancel(context.Background())
	c := &countdownCtx{Context: ctx, cancel: cancel}
	c.n.Store(int64(n))
	return c
}

func (c *countdownCtx) Err() error {
	if c.n.Add(-1) < 0 {
		c.cancel()
	}
	return c.Context.Err()
}

// waitGoroutines waits until the number of goroutines is back to n (helper
// goroutines may still be returning when the decode does).
func waitGoroutines(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > n && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > n {
		t.Errorf("goroutine leak: %d goroutines, want <= %d", got, n)
	}
	if inUse := workers.InUse(); inUse != 0 {
		t.Errorf("helper slots still taken: workers.InUse() = %d, want 0", inUse)
	}
}

func checkAbort(t *testing.T, err error, want error, msg string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: no error, want %v", msg, want)
	}
	if !errors.Is(err, want) {
		t.Errorf("%s: %v, want an error matching %v", msg, err, want)
	}
	if code := status.CodeOf(err); code != utils.Vp8StatusUserAbort {
		t.Errorf("%s: code %v, want %v", msg, code, utils.Vp8StatusUserAbort)
	}
	if got, wantMsg := err.Error(), "cannot decode picture: VP8_STATUS_USER_ABORT: "+want.Error(); got != wantMsg {
		t.Errorf("%s: error %q, want %q", msg, got, wantMsg)
	}
}

var ctxOptions = []*Options{
	nil,
	{UseThreads: true},
	{Scale: image.Rect(0, 0, 300, 200)},
	{Scale: image.Rect(0, 0, 300, 200), UseThreads: true},
	{Crop: image.Rect(10, 10, 300, 400), Flip: true},
	{AlphaDitheringStrength: 50, UseThreads: true},
}

func TestDecodeContextCancel(t *testing.T) {
	g := runtime.NumGoroutine()
	for _, file := range []string{"m4_q75.webp", "webp-logo-lossy.webp", "webp-logo-lossless.webp"} {
		data := readFile(t, file)
		for _, o := range ctxOptions {
			// Already cancelled, or with an expired deadline.
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err := newDec(t, data, o).DecodeContext(ctx)
			checkAbort(t, err, context.Canceled, file)
			dctx, dcancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			_, err = newDec(t, data, o).DecodeContext(dctx)
			dcancel()
			checkAbort(t, err, context.DeadlineExceeded, file)

			// Cancelled in the middle of the picture.
			for _, n := range []int{1, 2, 5} {
				dst := dirty(1000)
				before := *dst
				img, err := newDec(t, data, o).DecodeIntoContext(newCountdown(n), dst)
				if img != nil {
					t.Errorf("%s %+v cancelled after %d checks: DecodeIntoContext returned an image, want nil", file, o, n)
				}
				checkAbort(t, err, context.Canceled, file)
				if !reflect.DeepEqual(before, *dst) {
					t.Errorf("%s %+v cancelled after %d checks: dst changed", file, o, n)
				}
			}

			// Not cancelled: same result as Decode.
			if testing.Short() && file != "m4_q75.webp" {
				continue
			}
			want := decode(t, data, o)
			got, err := newDec(t, data, o).DecodeContext(newCountdown(1 << 30))
			if err != nil {
				t.Fatalf("%s %+v: DecodeContext: %v", file, o, err)
			}
			if !reflect.DeepEqual(want, got) {
				t.Errorf("%s %+v: DecodeContext differs from Decode", file, o)
			}
			got, err = newDec(t, data, o).DecodeContext(context.Background())
			if err != nil {
				t.Fatalf("%s %+v: DecodeContext(context.Background()): %v", file, o, err)
			}
			if !reflect.DeepEqual(want, got) {
				t.Errorf("%s %+v: DecodeContext(context.Background()) differs from Decode", file, o)
			}
		}
	}
	waitGoroutines(t, g)
}

// BenchmarkDecodeContext is BenchmarkDecode with a cancellable context (the
// cost of the cancellation checks).
func BenchmarkDecodeContext(b *testing.B) {
	for _, file := range []string{"m4_q75.webp", "webp-logo-lossy.webp", "webp-logo-lossless.webp"} {
		data := readFile(b, file)
		b.Run(file, func(b *testing.B) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				d, err := NewDecoder(bytes.NewReader(data), nil)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := d.DecodeContext(ctx); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// TestDecodeContextAlphaHelper cancels lossy+alpha decodes while the alpha
// helper works ahead (tiny bands, every helper budget): the outcome must be
// the sequential one, and the helper must be gone when the call returns.
func TestDecodeContextAlphaHelper(t *testing.T) {
	const w, h = 97, 61
	smallBands(t, 3, w)
	files := alphaFiles(t, w, h)
	g := runtime.NumGoroutine()
	for name, data := range files {
		for _, o := range []*Options{
			{UseThreads: true},
			{UseThreads: true, Crop: image.Rect(0, 10, w, 40), Flip: true},
			{UseThreads: true, Scale: image.Rect(0, 0, 40, 30)},
		} {
			seq := *o
			seq.UseThreads = false
			want := decode(t, data, &seq)
			for _, b := range budgets {
				restore := b.set()
				for _, n := range []int{1, 2, 3} {
					dst := dirty(len(want.Pix))
					before := *dst
					img, err := newDec(t, data, o).DecodeIntoContext(newCountdown(n), dst)
					if img != nil {
						t.Errorf("%s %+v budget %s cancelled after %d checks: DecodeIntoContext returned an image, want nil", name, o, b.name, n)
					}
					checkAbort(t, err, context.Canceled, name)
					if !reflect.DeepEqual(before, *dst) {
						t.Errorf("%s %+v budget %s: dst changed", name, o, b.name)
					}
				}
				got, err := newDec(t, data, o).DecodeIntoContext(newCountdown(1<<30), dirty(len(want.Pix)))
				restore()
				if err != nil {
					t.Fatalf("%s %+v budget %s: DecodeIntoContext: %v", name, o, b.name, err)
				}
				if !reflect.DeepEqual(want, got) {
					t.Fatalf("%s %+v budget %s: DecodeIntoContext differs from the sequential decode", name, o, b.name)
				}
			}
		}
	}
	waitGoroutines(t, g)
}

// TestDecodeContextStopsEarly checks that a cancelled decode does not run to
// the end of the picture: the number of context checks is bounded by the
// batches decoded before the cancellation.
func TestDecodeContextStopsEarly(t *testing.T) {
	for _, file := range []string{"m4_q75.webp", "webp-logo-lossy.webp", "webp-logo-lossless.webp"} {
		data := readFile(t, file)
		for _, o := range []*Options{nil, {UseThreads: true}, {Scale: image.Rect(0, 0, 100, 100)}} {
			full := newCountdown(1 << 30)
			_, err := newDec(t, data, o).DecodeContext(full)
			if err != nil {
				t.Fatalf("%s %+v: DecodeContext: %v", file, o, err)
			}
			checks := (1 << 30) - full.n.Load()

			ctx := newCountdown(3)
			_, err = newDec(t, data, o).DecodeContext(ctx)
			checkAbort(t, err, context.Canceled, file)
			used := 3 - ctx.n.Load()
			if used >= checks/2 {
				t.Errorf("%s %+v: %d of %d checks, want < %d", file, o, used, checks, checks/2)
			}
		}
	}
}

// TestCtxSinkForwardsPremultiplied checks that the cancellable wrapper keeps
// the optional pipeline.PremultipliedSink of the sink it wraps (the lossless
// decoder premultiplies palettes once instead of every pixel when scaling).
func TestCtxSinkForwardsPremultiplied(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl := call{ctx: ctx}

	scaled, _, err := pipeline.NewSink(pipeline.Params{SrcW: 64, SrcH: 32, ScaleW: 16, ScaleH: 8, Premultiply: true})
	if err != nil {
		t.Fatalf("NewSink (scaled): %v", err)
	}
	w := cl.wrap(scaled)
	_, isCtx := w.(*ctxSink)
	if !isCtx {
		t.Fatalf("a cancellable call must wrap the sink: wrap returned %T, want *ctxSink", w)
	}
	ps, ok := w.(pipeline.PremultipliedSink)
	if !ok {
		t.Fatalf("wrapped scaling sink %T is not a pipeline.PremultipliedSink", w)
	}
	if !ps.AcceptPremultiplied() {
		t.Error("scaling sink must accept premultiplied rows through the wrapper")
	}

	direct, _, err := pipeline.NewSink(pipeline.Params{SrcW: 64, SrcH: 32, Premultiply: true})
	if err != nil {
		t.Fatalf("NewSink (direct): %v", err)
	}
	ps, ok = cl.wrap(direct).(pipeline.PremultipliedSink)
	if !ok {
		t.Fatal("wrapped direct sink is not a pipeline.PremultipliedSink")
	}
	if ps.AcceptPremultiplied() {
		t.Error("a sink without the interface must refuse")
	}
}

// TestDecodeContextScalePalette: a cancellable scaled decode of a palette
// lossless picture equals the plain decode, with and without UseThreads.
func TestDecodeContextScalePalette(t *testing.T) {
	data := readFile(t, "webp-logo-lossless.webp")
	for _, o := range []*Options{
		{Scale: image.Rect(0, 0, 300, 200)},
		{Scale: image.Rect(0, 0, 777, 333), UseThreads: true},
		{Scale: image.Rect(0, 0, 400, 300), Crop: image.Rect(100, 50, 2100, 1550), UseThreads: true},
	} {
		want := decode(t, data, o)
		ctx, cancel := context.WithCancel(context.Background())
		got, err := newDec(t, data, o).DecodeContext(ctx)
		cancel()
		if err != nil {
			t.Fatalf("%+v: DecodeContext: %v", o, err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%+v: DecodeContext differs from Decode", o)
		}
	}
}

// doneCtx is a context that is done once finish has been called, with the
// given error (context.DeadlineExceeded without waiting for a deadline).
type doneCtx struct {
	context.Context
	done chan struct{}
	err  error
}

func newDoneCtx() *doneCtx {
	return &doneCtx{Context: context.Background(), done: make(chan struct{})}
}

func (c *doneCtx) Done() <-chan struct{} { return c.done }

func (c *doneCtx) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

func (c *doneCtx) finish(err error) {
	c.err = err
	close(c.done)
}

// finishReader finishes ctx with err once more than after bytes have been
// read from r, in the middle of that Read, and counts the Reads made after
// that one.
type finishReader struct {
	r     io.Reader
	ctx   *doneCtx
	err   error
	after int
	n     int
	late  int
	// lastEOF is set when the Read that finished ctx also returned io.EOF:
	// the input was then read whole without another Read.
	lastEOF bool
}

func (f *finishReader) Read(p []byte) (int, error) {
	if f.ctx.Err() != nil {
		f.late++
	}
	n, err := f.r.Read(p)
	f.n += n
	if f.n > f.after && f.ctx.Err() == nil {
		f.ctx.finish(f.err)
		f.lastEOF = err == io.EOF
	}
	return n, err
}

var (
	errReset = errors.New("connection reset")
	// errNone makes endReader return no error.
	errNone = errors.New("no error")
)

// endReader reads r, cut bytes at most. The Read that reaches cut finishes
// ctx with context.Canceled and returns its bytes with err (ctx.Err() if
// err is nil, no error if it is errNone). It counts the Reads made after
// that one.
type endReader struct {
	r    io.Reader
	ctx  *doneCtx
	cut  int
	err  error
	n    int
	late int
}

func (e *endReader) Read(p []byte) (int, error) {
	if e.ctx.Err() != nil {
		e.late++
		return 0, io.EOF
	}
	n, _ := e.r.Read(p[:min(len(p), e.cut-e.n)])
	e.n += n
	if e.n < e.cut {
		return n, nil
	}
	e.ctx.finish(context.Canceled)
	switch e.err {
	case nil:
		return n, e.ctx.Err()
	case errNone:
		return n, nil
	}
	return n, e.err
}

// lenReader is a Reader with the Len method of l.
type lenReader struct {
	io.Reader
	l interface{ Len() int }
}

func (r lenReader) Len() int { return r.l.Len() }

// TestNewDecoderContextRead checks the read of webp.DecodeContext, which
// passes its context to NewDecoder in a *ctxio.Reader: once the context is
// done, NewDecoder makes no other Read and returns the error of a cancelled
// decode.
func TestNewDecoderContextRead(t *testing.T) {
	data := readFile(t, "webp-logo-lossy.webp")
	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		for _, after := range []int{0, 11, 12, 100, 5000, len(data) - 1} {
			for _, sr := range streamReaders(data, uint64(after)) {
				ctx := newDoneCtx()
				f := &finishReader{r: sr.r, ctx: ctx, err: want, after: after}
				var r io.Reader = f
				if lr, ok := sr.r.(interface{ Len() int }); ok {
					r = lenReader{f, lr}
				}
				d, err := NewDecoder(&ctxio.Reader{Ctx: ctx, R: r}, nil)
				msg := fmt.Sprintf("%s reader, done after %d bytes", sr.kind, after)
				if f.lastEOF {
					// Nothing left to read: the decode checks ctx next.
					if err != nil {
						t.Fatalf("%s: input read whole: %v", msg, err)
					}
					continue
				}
				if d != nil {
					t.Fatalf("%s: got a decoder", msg)
				}
				checkAbort(t, err, want, msg)
				if f.late != 0 {
					t.Errorf("%s: %d Reads after the context was done", msg, f.late)
				}
			}
		}
	}

	// The Read that is cut short by ctx also ends the input: it returns
	// its bytes with io.EOF, io.ErrUnexpectedEOF, an error of its own or
	// the error of ctx, or with no error but bytes that show the input
	// invalid. NewDecoder returns the error of a cancelled decode all the
	// same, or, when the bytes read pass its checks (a cut in the frame
	// data, with io.EOF), a Decoder whose decode returns it.
	broken := bytes.Clone(data[:64])
	copy(broken[12:], "VP8 \x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")
	if _, done, ferr := container.GetFeaturesPrefix(broken[:40]); !done || ferr == nil {
		t.Fatalf("the broken input is not rejected by its first 40 bytes: %v, %v", done, ferr)
	}
	for _, tc := range []struct {
		in  []byte
		cut int
		err error
	}{
		{data, 6, io.EOF}, {data, 6, io.ErrUnexpectedEOF}, {data, 6, errReset}, {data, 6, nil},
		{data, 12, io.EOF}, {data, 12, errReset}, {data, 12, nil},
		{data, 20, io.EOF}, {data, 20, io.ErrUnexpectedEOF}, {data, 20, errReset}, {data, 20, nil},
		{data, 2000, io.EOF}, {data, 2000, errReset}, {data, 2000, nil},
		{broken, 40, errNone},
	} {
		ctx := newDoneCtx()
		e := &endReader{r: bytes.NewReader(tc.in), ctx: ctx, cut: tc.cut, err: tc.err}
		d, err := NewDecoder(&ctxio.Reader{Ctx: ctx, R: e}, nil)
		msg := fmt.Sprintf("%d bytes then %v", tc.cut, tc.err)
		if d != nil {
			if tc.err != io.EOF {
				t.Fatalf("%s: got a decoder", msg)
			}
			_, err = d.DecodeIntoContext(ctx, nil)
		}
		checkAbort(t, err, context.Canceled, msg)
		if e.late != 0 {
			t.Errorf("%s: %d Reads after the context was done", msg, e.late)
		}
	}

	// Already done: nothing is read.
	ctx := newDoneCtx()
	ctx.finish(context.Canceled)
	c := &countReader{r: bytes.NewReader(data)}
	_, err := NewDecoder(&ctxio.Reader{Ctx: ctx, R: c}, nil)
	checkAbort(t, err, context.Canceled, "context done before the read")
	if c.n != 0 {
		t.Errorf("context done before the read: %d bytes read, want 0", c.n)
	}

	// Never done: the same decoder as without a context, from one
	// allocation for a reader of known size.
	live, cancel := context.WithCancel(context.Background())
	defer cancel()
	want := newStreamWant(data)
	if want.err != nil {
		t.Fatal(want.err)
	}
	for _, sr := range streamReaders(data, 2) {
		d, err := NewDecoder(&ctxio.Reader{Ctx: live, R: sr.r}, nil)
		if diff := want.diff(sr, d, err); diff != "" {
			t.Fatalf("%s reader: %s", sr.kind, diff)
		}
		if sr.kind == "known" && cap(d.data) != len(data)+1 {
			t.Errorf("known size: cap %d, want %d (one allocation sized from the reader)", cap(d.data), len(data)+1)
		}
	}
}
