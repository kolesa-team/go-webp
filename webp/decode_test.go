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

package webp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// oddSizes are picture sizes that are not multiples of the 16x16 macroblock
// (and single rows or columns).
var oddSizes = [][2]int{{1, 1}, {1, 37}, {37, 1}, {17, 33}, {33, 18}, {130, 3}}

// encodedSynth returns synthetic pictures of the given size encoded lossy,
// lossy with alpha and lossless.
func encodedSynth(t *testing.T, w, h int) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	lossless, err := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	if err != nil {
		t.Fatalf("NewLosslessEncoderOptions: %v", err)
	}
	lossy, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	if err != nil {
		t.Fatalf("NewLossyEncoderOptions: %v", err)
	}
	for _, s := range synthImages(w, h) {
		for name, o := range map[string]*encoder.Options{"lossy": lossy, "lossless": lossless} {
			buf := &bytes.Buffer{}
			if err := Encode(buf, s.img, o); err != nil {
				t.Fatalf("Encode(%s %s %dx%d): %v", s.name, name, w, h, err)
			}
			out[fmt.Sprintf("%s-%s-%dx%d", s.name, name, w, h)] = buf.Bytes()
		}
	}
	return out
}

// decodeOptionsFor returns option sets valid for a w x h picture.
func decodeOptionsFor(w, h int) []*decoder.Options {
	opts := []*decoder.Options{
		nil,
		{Flip: true},
		{UseThreads: true, NoFancyUpsampling: true},
		{Scale: image.Rect(0, 0, 2*w+1, h)},
		{Scale: image.Rect(0, 0, (w+1)/2, (h+2)/3), Flip: true},
	}
	if w > 2 && h > 2 {
		opts = append(opts,
			&decoder.Options{Crop: image.Rect(1, 1, w-2, h-2)},
			&decoder.Options{Crop: image.Rect(1, 1, w-1, h-1), Flip: true, AlphaDitheringStrength: 50},
			&decoder.Options{Crop: image.Rect(0, 1, w, h-1), Scale: image.Rect(0, 0, w, 2*h)},
		)
	}
	return opts
}

// TestDecodeIntoOddSizes compares DecodeInto with a dirty, reused buffer
// against Decode for odd picture sizes and all sinks.
func TestDecodeIntoOddSizes(t *testing.T) {
	sizes := oddSizes
	if testing.Short() {
		sizes = sizes[:4]
	}
	dst := &image.NRGBA{Pix: bytes.Repeat([]byte{0xa5, 0x5a, 0x33}, 20000)}
	for _, sz := range sizes {
		for name, data := range encodedSynth(t, sz[0], sz[1]) {
			for _, o := range decodeOptionsFor(sz[0], sz[1]) {
				want, err := Decode(bytes.NewReader(data), o)
				if err != nil {
					t.Fatalf("Decode(%s %+v): %v", name, o, err)
				}
				got, err := DecodeInto(bytes.NewReader(data), dst, o)
				if err != nil {
					t.Fatalf("DecodeInto(%s %+v): %v", name, o, err)
				}
				if got != dst {
					t.Fatalf("DecodeInto(%s %+v) returned %p, want dst %p", name, o, got, dst)
				}
				if !reflect.DeepEqual(want, got) {
					t.Fatalf("DecodeInto(%s %+v) = %v (len(Pix) %d), differs from Decode = %v", name, o, got.Rect, len(got.Pix), want.Bounds())
				}
				if c := cap(got.Pix); c != 60000 {
					t.Fatalf("%s %+v: cap(Pix) = %d, want 60000: buffer not reused", name, o, c)
				}
			}
		}
	}
}

func TestDecodeContext(t *testing.T) {
	data, err := os.ReadFile("../test_data/images/m4_q75.webp")
	if err != nil {
		t.Fatal(err)
	}
	want, err := Decode(bytes.NewReader(data), nil)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	got, err := DecodeContext(context.Background(), bytes.NewReader(data), nil)
	if err != nil {
		t.Fatalf("DecodeContext: %v", err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("DecodeContext = %v, differs from Decode = %v", got.Bounds(), want.Bounds())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &countingReader{r: bytes.NewReader(data)}
	_, err = DecodeContext(ctx, r, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DecodeContext(canceled) error = %v, want %v", err, context.Canceled)
	}
	if r.n != 0 {
		t.Fatalf("DecodeContext(canceled) read %d bytes, want 0: the reader must not be read once cancelled", r.n)
	}

	dctx, dcancel := context.WithTimeout(context.Background(), -time.Second)
	defer dcancel()
	dec, err := decoder.NewDecoder(bytes.NewReader(data), &decoder.Options{UseThreads: true})
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	dst := &image.NRGBA{}
	_, err = dec.DecodeIntoContext(dctx, dst)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("DecodeIntoContext(expired) error = %v, want %v", err, context.DeadlineExceeded)
	}
	if !reflect.DeepEqual(&image.NRGBA{}, dst) {
		t.Fatalf("DecodeIntoContext(expired) changed dst: Rect %v, Stride %d, len(Pix) %d, want a zero image.NRGBA", dst.Rect, dst.Stride, len(dst.Pix))
	}
	img, err := dec.DecodeIntoContext(context.Background(), dst)
	if err != nil {
		t.Fatalf("DecodeIntoContext: %v", err)
	}
	if img != dst {
		t.Fatalf("DecodeIntoContext returned %p, want dst %p", img, dst)
	}
	if !reflect.DeepEqual(want, img) {
		t.Fatalf("DecodeIntoContext = %v (len(Pix) %d), differs from Decode = %v", img.Rect, len(img.Pix), want.Bounds())
	}
}

// slowReader is a stream: it returns at most chunk bytes per Read, after
// sleeping delay, and calls after (if not nil) with the bytes read so far.
type slowReader struct {
	r     io.Reader
	chunk int
	delay time.Duration
	after func(n int)
	n     int
	reads int
}

func (s *slowReader) Read(p []byte) (int, error) {
	time.Sleep(s.delay)
	if len(p) > s.chunk {
		p = p[:s.chunk]
	}
	n, err := s.r.Read(p)
	s.n += n
	s.reads++
	if s.after != nil {
		s.after(s.n)
	}
	return n, err
}

// decodePastDeadline calls decode with a 20 ms deadline and data as a
// stream of 512-byte chunks, 2 ms apart (at least 230 ms for m4_q75.webp),
// so that the deadline passes while the input trickles in. A goroutine that
// stalls for 20 ms before the first Read (under load, in a garbage
// collection, on wasm) finds the deadline already passed, and decode then
// rightly returns ctx.Err() itself without reading; such an attempt tests
// nothing, so it is retried, up to 5 times.
func decodePastDeadline(data []byte, decode func(context.Context, io.Reader) error) (*slowReader, error) {
	for try := 1; ; try++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		s := &slowReader{r: bytes.NewReader(data), chunk: 512, delay: 2 * time.Millisecond}
		err := decode(ctx, s)
		cancel()
		// The bare ctx error, not wrapped like that of a cancelled decode.
		early := s.reads == 0 && err == context.DeadlineExceeded
		if !early || try == 5 {
			return s, err
		}
	}
}

// TestDecodeContextRead checks that DecodeContext stops reading r once ctx
// is done: it used to read and buffer the rest of r first, however long
// that took.
func TestDecodeContextRead(t *testing.T) {
	data, err := os.ReadFile("../test_data/images/m4_q75.webp")
	if err != nil {
		t.Fatal(err)
	}

	// Cancelled during the first Read: no other Read, and no buffer for the
	// rest of the input (it used to read all of it into a 64 KB buffer).
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &slowReader{r: bytes.NewReader(data), chunk: 12, after: func(int) { cancel() }}
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	img, err := DecodeContext(ctx, s, nil)
	runtime.ReadMemStats(&m1)
	if a := m1.TotalAlloc - m0.TotalAlloc; a > 16<<10 {
		t.Errorf("DecodeContext cancelled while reading allocated %d bytes, want <= %d", a, 16<<10)
	}
	if img != nil || !errors.Is(err, context.Canceled) || status.CodeOf(err) != utils.Vp8StatusUserAbort {
		t.Fatalf("DecodeContext cancelled while reading = %v, %v; want a cancelled decode", img, err)
	}
	if want := "cannot decode picture: VP8_STATUS_USER_ABORT: context canceled"; err.Error() != want {
		t.Errorf("DecodeContext cancelled while reading: error %q, want %q (that of a decode cancelled later)", err, want)
	}
	if s.reads != 1 {
		t.Errorf("DecodeContext cancelled while reading: %d Reads, want 1", s.reads)
	}

	// A deadline that passes while the input trickles in.
	start := time.Now()
	s, err = decodePastDeadline(data, func(ctx context.Context, r io.Reader) error {
		_, err := DecodeContext(ctx, r, nil)
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) || status.CodeOf(err) != utils.Vp8StatusUserAbort {
		t.Fatalf("DecodeContext past its deadline: %v, want a decode cancelled by its deadline", err)
	}
	if s.n >= len(data)/2 {
		t.Errorf("DecodeContext past its deadline read %d of %d bytes in %v, want it to stop at the deadline", s.n, len(data), time.Since(start))
	}

	// Not cancelled: the same picture as Decode.
	want, err := Decode(bytes.NewReader(data), nil)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	got, err := DecodeContext(ctx, &slowReader{r: bytes.NewReader(data), chunk: 1000}, nil)
	if err != nil {
		t.Fatalf("DecodeContext of a stream: %v", err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("DecodeContext of a stream differs from Decode")
	}

	// Not WebP: rejected after its 12-byte header, with the error of the
	// whole input.
	jpg, err := os.ReadFile("../test_data/images/source.jpg")
	if err != nil {
		t.Fatal(err)
	}
	_, wantErr := Decode(bytes.NewReader(jpg), nil)
	for _, ctx := range []context.Context{context.Background(), ctx} {
		c := &countingReader{r: bytes.NewReader(jpg)}
		_, err = DecodeContext(ctx, c, nil)
		if wantErr == nil || err == nil || err.Error() != wantErr.Error() {
			t.Fatalf("DecodeContext(JPEG) error %v, want %v", err, wantErr)
		}
		if c.n != 12 {
			t.Errorf("DecodeContext(JPEG) read %d of %d bytes, want 12", c.n, len(jpg))
		}
	}
}

// decodeCorpus returns the test pictures, small synthetic ones (lossy,
// lossy with alpha, lossless), animations (frame 1 on the whole canvas or
// not, lossy and lossless), truncated and corrupted copies of them, and
// inputs that are not WebP, by name. derived reports the copies.
func decodeCorpus(t *testing.T) (in map[string][]byte, derived map[string]bool) {
	t.Helper()
	in, derived = map[string][]byte{}, map[string]bool{}
	files, err := filepath.Glob("../test_data/images/*")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, "../internal/container/testdata/anim.webp",
		"../decoder/testdata/anim/mux_wide_lossy.webp", "../decoder/testdata/anim/seq_lossless_exact.webp",
		"../decoder/testdata/anim/mux_keyframe_full.webp", "../decoder/testdata/anim/mux_odd_offsets.webp")
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		in[filepath.Base(name)] = data
	}
	for name, data := range encodedSynth(t, 37, 21) {
		in[name] = data
	}
	for name, data := range maps.Clone(in) {
		if !strings.HasSuffix(name, ".webp") && !strings.Contains(name, "-") || len(data) == 0 {
			continue
		}
		for _, n := range []int{1, 11, 12, 13, 20, 30, 40, 64, len(data) / 4, len(data) / 2, len(data) - 1} {
			if n > 0 && n < len(data) {
				in[fmt.Sprintf("%s[:%d]", name, n)] = data[:n]
			}
		}
		for off := 0; off < min(len(data), 48); off += 3 {
			m := bytes.Clone(data)
			m[off] ^= 0x10
			in[fmt.Sprintf("%s^%d", name, off)] = m
		}
	}
	for name := range in {
		derived[name] = strings.ContainsAny(name, "[^")
	}
	return in, derived
}

// TestDecodeIntoContext checks that DecodeIntoContext with a context that
// is not done returns what DecodeInto returns, the same pixels or the same
// error, from readers of known and of unknown size, and that it reuses dst
// like DecodeInto (and leaves its fields unchanged on errors).
func TestDecodeIntoContext(t *testing.T) {
	live, cancel := context.WithCancel(context.Background())
	defer cancel()
	in, derived := decodeCorpus(t)
	for name, data := range in {
		opts := []*decoder.Options{nil}
		if f, err := GetFeatures(bytes.NewReader(data)); err == nil && !derived[name] && f.Width*f.Height <= 1<<20 {
			opts = decodeOptionsFor(f.Width, f.Height)
		}
		for _, o := range opts {
			wantDst := &image.NRGBA{Pix: make([]byte, 0, 1<<16)}
			want, wantErr := DecodeInto(bytes.NewReader(data), wantDst, o)
			for _, c := range []struct {
				kind string
				ctx  context.Context
				r    func() io.Reader
			}{
				{"background, known size", context.Background(), func() io.Reader { return bytes.NewReader(data) }},
				{"cancellable, known size", live, func() io.Reader { return bytes.NewReader(data) }},
				{"cancellable, stream", live, func() io.Reader { return &slowReader{r: bytes.NewReader(data), chunk: 1000} }},
			} {
				if derived[name] && c.kind != "cancellable, stream" {
					continue
				}
				dst := &image.NRGBA{Pix: make([]byte, 0, 1<<16), Stride: 3, Rect: image.Rect(1, 2, 3, 4)}
				before := *dst
				got, err := DecodeIntoContext(c.ctx, c.r(), dst, o)
				msg := fmt.Sprintf("%s %+v, %s", name, o, c.kind)
				switch {
				case (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error():
					t.Fatalf("%s: error %v, want %v", msg, err, wantErr)
				case status.CodeOf(err) != status.CodeOf(wantErr):
					t.Fatalf("%s: status %v, want %v", msg, status.CodeOf(err), status.CodeOf(wantErr))
				case err != nil && (got != nil || !reflect.DeepEqual(before, *dst)):
					t.Fatalf("%s: on error got %v and dst %v/%d, want nil and dst unchanged", msg, got, dst.Rect, dst.Stride)
				case err != nil:
				case got != dst || cap(got.Pix) != cap(want.Pix):
					t.Fatalf("%s: dst not reused like by DecodeInto", msg)
				case got.Rect != want.Rect || got.Stride != want.Stride || !bytes.Equal(got.Pix, want.Pix):
					t.Fatalf("%s: pixels differ from DecodeInto", msg)
				}
			}
		}
	}
}

// countdownCtx is a context that is cancelled by the n+1-th call of its
// Err method, so that a decode sees it done at its n+1-th check.
type countdownCtx struct {
	context.Context
	cancel context.CancelFunc
	n      atomic.Int64
}

func newCountdown(n int64) *countdownCtx {
	ctx, cancel := context.WithCancel(context.Background())
	c := &countdownCtx{Context: ctx, cancel: cancel}
	c.n.Store(n)
	return c
}

func (c *countdownCtx) Err() error {
	if c.n.Add(-1) < 0 {
		c.cancel()
	}
	return c.Context.Err()
}

// lateReader counts the Reads made once ctx is done (ctx is the context
// inside a countdownCtx, whose Err does not count as a check), and records
// whether r has reported io.EOF.
type lateReader struct {
	r    io.Reader
	ctx  context.Context
	late int
	eof  bool
}

func (l *lateReader) Read(p []byte) (int, error) {
	if l.ctx.Err() != nil {
		l.late++
	}
	n, err := l.r.Read(p)
	l.eof = l.eof || err == io.EOF
	return n, err
}

// TestDecodeIntoContextCancel cancels DecodeIntoContext at each of the
// points where it checks ctx in turn: before anything, before each Read of
// r and between batches of output rows, the same points as DecodeContext.
// The first check returns context.Canceled itself, every later one the
// error of a cancelled decode, which DecodeContext cancelled at the same
// point returns too; r is not read any further, and the fields of dst are
// unchanged.
func TestDecodeIntoContextCancel(t *testing.T) {
	synth := encodedSynth(t, 70, 50)
	inputs := []struct {
		name   string
		data   []byte
		stream bool
	}{
		{"m4_q75.webp", readTestFile(t, "m4_q75.webp"), true},
		{"100x150_lossless.webp", readTestFile(t, "100x150_lossless.webp"), false},
		{"alpha-lossy-70x50", synth["alpha-lossy-70x50"], true},
		{"palette-lossless-70x50", synth["palette-lossless-70x50"], true},
	}
	for _, in := range inputs {
		newReader := func(ctx *countdownCtx) *lateReader {
			var r io.Reader = bytes.NewReader(in.data)
			if in.stream {
				r = &slowReader{r: r, chunk: 4096}
			}
			return &lateReader{r: r, ctx: ctx.Context}
		}
		// The number of checks of a whole decode.
		all, all2 := newCountdown(math.MaxInt64), newCountdown(math.MaxInt64)
		if _, err := DecodeIntoContext(all, newReader(all), nil, nil); err != nil {
			t.Fatalf("%s: %v", in.name, err)
		}
		if _, err := DecodeContext(all2, newReader(all2), nil); err != nil {
			t.Fatalf("%s: %v", in.name, err)
		}
		checks := math.MaxInt64 - all.n.Load()
		if c2 := math.MaxInt64 - all2.n.Load(); checks != c2 {
			t.Fatalf("%s: DecodeIntoContext checks ctx %d times, DecodeContext %d times", in.name, checks, c2)
		}
		for k := int64(0); k <= checks; k++ {
			ctx := newCountdown(k)
			r := newReader(ctx)
			dst := &image.NRGBA{Pix: make([]byte, 0, 1<<16), Stride: 3, Rect: image.Rect(1, 2, 3, 4)}
			before := *dst
			got, err := DecodeIntoContext(ctx, r, dst, nil)
			msg := fmt.Sprintf("%s cancelled at check %d of %d", in.name, k+1, checks)
			if k == checks {
				if err != nil || got != dst {
					t.Fatalf("%s: %v, want a whole decode into dst", msg, err)
				}
				continue
			}
			ctx2 := newCountdown(k)
			_, err2 := DecodeContext(ctx2, newReader(ctx2), nil)
			switch {
			case got != nil || !reflect.DeepEqual(before, *dst):
				t.Fatalf("%s: got %v and dst %v/%d, want nil and dst unchanged", msg, got, dst.Rect, dst.Stride)
			case k == 0 && err != context.Canceled:
				t.Fatalf("%s: error %v, want context.Canceled itself", msg, err)
			case k > 0 && (!errors.Is(err, context.Canceled) || status.CodeOf(err) != utils.Vp8StatusUserAbort ||
				err.Error() != "cannot decode picture: VP8_STATUS_USER_ABORT: context canceled"):
				t.Fatalf("%s: error %v, want that of a cancelled decode", msg, err)
			case err2 == nil || err2.Error() != err.Error():
				t.Fatalf("%s: error %v, DecodeContext cancelled at the same point %v", msg, err, err2)
			case r.late != 0:
				t.Fatalf("%s: %d Reads after the cancellation", msg, r.late)
			case k == checks-1 && !r.eof:
				t.Fatalf("%s: the last check came before the end of the input, want it between batches of rows", msg)
			}
		}
	}
}

func readTestFile(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("../test_data/images/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestDecodeIntoContextRead checks, like TestDecodeContextRead, that
// DecodeIntoContext stops reading r once ctx is done, and that it rejects
// an input that is not WebP after its 12-byte header.
func TestDecodeIntoContextRead(t *testing.T) {
	data := readTestFile(t, "m4_q75.webp")
	dst := &image.NRGBA{Pix: make([]byte, 0, 675*900*4)}

	// Cancelled during the first Read: no other Read, and no buffer for the
	// rest of the input.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &slowReader{r: bytes.NewReader(data), chunk: 12, after: func(int) { cancel() }}
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	img, err := DecodeIntoContext(ctx, s, dst, nil)
	runtime.ReadMemStats(&m1)
	if a := m1.TotalAlloc - m0.TotalAlloc; a > 16<<10 {
		t.Errorf("DecodeIntoContext cancelled while reading allocated %d bytes, want <= %d", a, 16<<10)
	}
	if img != nil || !errors.Is(err, context.Canceled) || status.CodeOf(err) != utils.Vp8StatusUserAbort {
		t.Fatalf("DecodeIntoContext cancelled while reading = %v, %v; want a cancelled decode", img, err)
	}
	if s.reads != 1 {
		t.Errorf("DecodeIntoContext cancelled while reading: %d Reads, want 1", s.reads)
	}
	if dst.Rect != (image.Rectangle{}) || len(dst.Pix) != 0 {
		t.Errorf("DecodeIntoContext cancelled while reading changed dst")
	}

	// A deadline that passes while the input trickles in.
	s, err = decodePastDeadline(data, func(ctx context.Context, r io.Reader) error {
		_, err := DecodeIntoContext(ctx, r, dst, nil)
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) || status.CodeOf(err) != utils.Vp8StatusUserAbort {
		t.Fatalf("DecodeIntoContext past its deadline: %v, want a decode cancelled by its deadline", err)
	}
	if s.n >= len(data)/2 {
		t.Errorf("DecodeIntoContext past its deadline read %d of %d bytes, want it to stop at the deadline", s.n, len(data))
	}

	// Not WebP: rejected after its 12-byte header, with the error of the
	// whole input.
	jpg := readTestFile(t, "source.jpg")
	_, wantErr := DecodeInto(bytes.NewReader(jpg), dst, nil)
	live, cancelLive := context.WithCancel(context.Background())
	defer cancelLive()
	c := &countingReader{r: bytes.NewReader(jpg)}
	_, err = DecodeIntoContext(live, c, dst, nil)
	if wantErr == nil || err == nil || err.Error() != wantErr.Error() {
		t.Fatalf("DecodeIntoContext(JPEG) error %v, want %v", err, wantErr)
	}
	if c.n != 12 {
		t.Errorf("DecodeIntoContext(JPEG) read %d of %d bytes, want 12", c.n, len(jpg))
	}
}
