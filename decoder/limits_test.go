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
	"errors"
	"image"
	"io"
	"math"
	"math/rand/v2"
	"strconv"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// The option and feature types stay comparable, as they were in v2.1.0:
// Limits and LimitError hold scalars only, so Options stays comparable (a
// []byte field once made Encoder incomparable, which apidiff reports as an
// incompatible change: see 72ba2de).
func assertComparable[T comparable]() {}

var (
	_ = assertComparable[Options]
	_ = assertComparable[Limits]
	_ = assertComparable[LimitError]
	_ = assertComparable[utils.BitstreamFeatures]
)

// pieces returns a reader of data without a Len method, which delivers it
// in pieces of 1 to 7 bytes: NewDecoder then reads it as a stream.
func pieces(data []byte) io.Reader {
	return &chunkReader{r: bytes.NewReader(data), rnd: rand.New(rand.NewPCG(1, 2)), max: 7}
}

// limitCtors are the ways of making a Decoder that the limits must not
// tell apart: NewDecoder with an input in memory and with a stream, and
// NewDecoderBytes.
var limitCtors = []struct {
	name string
	new  func(data []byte, o *Options) (*Decoder, error)
}{
	{"NewDecoder(bytes.Reader)", func(data []byte, o *Options) (*Decoder, error) { return NewDecoder(bytes.NewReader(data), o) }},
	{"NewDecoder(stream)", func(data []byte, o *Options) (*Decoder, error) { return NewDecoder(pieces(data), o) }},
	{"NewDecoderBytes", NewDecoderBytes},
}

// TestLimitsEffective checks that Effective replaces each zero field by
// its default and each NoLimit by the largest value of its type, field by
// field, and returns the other values unchanged.
func TestLimitsEffective(t *testing.T) {
	defaults := Limits{MaxPixels: 1 << 28, MaxFrames: 1 << 16, MaxTotalPixels: 1 << 30}
	for _, c := range []struct{ in, want Limits }{
		{Limits{}, defaults},
		{Limits{NoLimit, NoLimit, NoLimit}, Limits{math.MaxInt64, math.MaxInt, math.MaxInt64}},
		{Limits{MaxFrames: 2000}, Limits{1 << 28, 2000, 1 << 30}},
		{Limits{MaxPixels: 4096 * 4096, MaxTotalPixels: NoLimit}, Limits{4096 * 4096, 1 << 16, math.MaxInt64}},
		{Limits{1, 1, 1}, Limits{1, 1, 1}},
		{Limits{1 << 40, math.MaxInt, math.MaxInt64}, Limits{1 << 40, math.MaxInt, math.MaxInt64}},
		// Invalid fields are returned unchanged.
		{Limits{-2, math.MinInt, math.MinInt64}, Limits{-2, math.MinInt, math.MinInt64}},
		{Limits{MaxPixels: -2}, Limits{-2, 1 << 16, 1 << 30}},
	} {
		if got := c.in.Effective(); got != c.want {
			t.Errorf("%+v.Effective() = %+v, want %+v", c.in, got, c.want)
		}
		if got := c.in.Effective().Effective(); got != c.want {
			t.Errorf("%+v.Effective() is not stable: %+v", c.in, got)
		}
	}
	// The stricter of two Limits, field by field, as Effective suggests.
	a, b := Limits{MaxPixels: 4096 * 4096}.Effective(), Limits{MaxFrames: 2000, MaxPixels: NoLimit}.Effective()
	if got := (Limits{min(a.MaxPixels, b.MaxPixels), min(a.MaxFrames, b.MaxFrames), min(a.MaxTotalPixels, b.MaxTotalPixels)}); got != (Limits{4096 * 4096, 2000, 1 << 30}) {
		t.Errorf("stricter of %+v and %+v: %+v", a, b, got)
	}
}

// TestGetConfigLimits checks that GetConfig accepts 0, NoLimit and
// positive values in every field of Limits, and fails with
// VP8_STATUS_INVALID_PARAM, naming the field, for any other negative one.
func TestGetConfigLimits(t *testing.T) {
	type field struct {
		name string
		set  func(*Limits, int64)
	}
	fields := []field{
		{"MaxPixels", func(l *Limits, v int64) { l.MaxPixels = v }},
		{"MaxFrames", func(l *Limits, v int64) { l.MaxFrames = int(v) }},
		{"MaxTotalPixels", func(l *Limits, v int64) { l.MaxTotalPixels = v }},
	}
	for _, f := range fields {
		for _, v := range []int64{0, NoLimit, 1, 1 << 28, math.MaxInt32} {
			o := &Options{Crop: image.Rect(1, 2, 3, 4)}
			f.set(&o.Limits, v)
			c, err := o.GetConfig()
			if err != nil || c == nil || !c.UseCropping {
				t.Errorf("%s = %d: GetConfig = %+v, %v", f.name, v, c, err)
			}
		}
		// -1<<31 is what a 1<<31 truncated to a 32-bit int gives.
		bad := []int64{-2, -1 << 31, math.MinInt32}
		if f.name != "MaxFrames" || math.MaxInt == math.MaxInt64 {
			bad = append(bad, math.MinInt64)
		}
		for _, v := range bad {
			o := &Options{}
			f.set(&o.Limits, v)
			c, err := o.GetConfig()
			if c != nil {
				t.Errorf("%s = %d: config %+v", f.name, v, c)
			}
			code, ok := StatusCode(err)
			if code != utils.Vp8StatusInvalidParam || !ok {
				t.Errorf("%s = %d: %v, StatusCode %v, %v; want VP8_STATUS_INVALID_PARAM", f.name, v, err, code, ok)
				continue
			}
			want := "VP8_STATUS_INVALID_PARAM: invalid Limits." + f.name + " " + strconv.FormatInt(v, 10) +
				" (want 0 for the default, NoLimit, or a positive bound)"
			if err.Error() != want {
				t.Errorf("text %q, want %q", err, want)
			}
		}
	}
	// The first invalid field is named.
	_, err := (&Options{Limits: Limits{MaxPixels: 5, MaxFrames: -3, MaxTotalPixels: -4}}).GetConfig()
	if err == nil || err.Error() != "VP8_STATUS_INVALID_PARAM: invalid Limits.MaxFrames -3 (want 0 for the default, NoLimit, or a positive bound)" {
		t.Errorf("two invalid fields: %v", err)
	}
	if c, err := (*Options)(nil).GetConfig(); c == nil || err != nil {
		t.Errorf("nil Options: %+v, %v", c, err)
	}
}

// TestLimitError checks the text, the sentinel and the status code of a
// *LimitError, alone and inside the error of a decode.
func TestLimitError(t *testing.T) {
	for _, c := range []struct {
		e    *LimitError
		text string
	}{
		{&LimitError{LimitPixels, 4294901760, 1 << 28}, "decoder: input exceeds Limits.MaxPixels (4294901760 > 268435456)"},
		{&LimitError{LimitFrames, 70000, 1 << 16}, "decoder: input exceeds Limits.MaxFrames (70000 > 65536)"},
		{&LimitError{LimitTotalPixels, 1<<30 + 1, 1 << 30}, "decoder: input exceeds Limits.MaxTotalPixels (1073741825 > 1073741824)"},
	} {
		if got := c.e.Error(); got != c.text {
			t.Errorf("text %q, want %q", got, c.text)
		}
		wrapped := &statusError{prefix: "cannot decode picture", err: c.e}
		if got, want := wrapped.Error(), "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: "+c.text; got != want {
			t.Errorf("text %q, want %q", got, want)
		}
		for _, err := range []error{c.e, wrapped} {
			if !errors.Is(err, ErrLimitExceeded) {
				t.Errorf("errors.Is(%v, ErrLimitExceeded) = false", err)
			}
			if errors.Is(err, ErrEmptyInput) || errors.Is(err, io.EOF) {
				t.Errorf("errors.Is(%v) matches another sentinel", err)
			}
			if le, ok := errors.AsType[*LimitError](err); !ok || le != c.e {
				t.Errorf("errors.As(%v) = %v, %v", err, le, ok)
			}
			if code, ok := StatusCode(err); code != utils.Vp8StatusOutOfMemory || !ok {
				t.Errorf("StatusCode(%v) = %v, %v; want VP8_STATUS_OUT_OF_MEMORY", err, code, ok)
			}
			if code := status.CodeOf(err); code != utils.Vp8StatusOutOfMemory {
				t.Errorf("CodeOf(%v) = %v", err, code)
			}
		}
	}
	if ErrLimitExceeded.Error() != "decoder: input exceeds a limit" {
		t.Errorf("ErrLimitExceeded: %q", ErrLimitExceeded)
	}
	if _, ok := StatusCode(ErrLimitExceeded); ok {
		t.Error("ErrLimitExceeded itself carries a status code")
	}
	// Other errors of a decode keep their text.
	if got := (&statusError{prefix: "p", err: status.InvalidParam("x")}).Error(); got != "p: VP8_STATUS_INVALID_PARAM" {
		t.Errorf("text %q", got)
	}
}

// TestNewDecoderLimits checks the constructors with Limits: they apply
// none, but keep the effective ones, alike for both and for any reader
// (as refNewDecoder, NewDecoder of v2.0.3, takes them); and they check
// Limits through GetConfig in the order the README gives: an error of the
// reader, then ErrEmptyInput, then VP8_STATUS_INVALID_PARAM, then the
// errors of the headers, also of a stream refused before its end.
func TestNewDecoderLimits(t *testing.T) {
	lossy := readFile(t, "m4_q75.webp")
	jpg := readFile(t, "logo.jpg")
	broken := bytes.Clone(lossy[:200])
	broken[bytes.Index(broken, []byte{0x9d, 0x01, 0x2a})] = 0 // the VP8 start code
	if _, err := NewDecoderBytes(broken, nil); status.CodeOf(err) != utils.Vp8StatusBitstreamError {
		t.Fatalf("broken header: %v", err)
	}
	valid := []Limits{{}, {MaxPixels: 1}, {NoLimit, NoLimit, NoLimit}, {MaxPixels: 4096 * 4096, MaxFrames: 2000, MaxTotalPixels: 1 << 28}}
	invalid := []Limits{{MaxPixels: -2}, {MaxFrames: -2}, {MaxTotalPixels: math.MinInt64}, {MaxPixels: math.MinInt64, MaxFrames: math.MinInt}}
	for _, l := range append(valid, invalid...) {
		o := &Options{Limits: l}
		_, configErr := o.GetConfig()
		for name, data := range map[string][]byte{"m4_q75.webp": lossy, "logo.jpg": jpg, "broken header": broken, "empty": nil} {
			want, wantErr := refNewDecoder(bytes.NewReader(data), o)
			switch {
			case len(data) == 0:
				if wantErr != ErrEmptyInput {
					t.Fatalf("%s %+v: reference %v", name, l, wantErr)
				}
			case configErr != nil:
				if code, _ := StatusCode(wantErr); code != utils.Vp8StatusInvalidParam {
					t.Fatalf("%s %+v: reference %v, want VP8_STATUS_INVALID_PARAM", name, l, wantErr)
				}
			}
			for _, ctor := range limitCtors {
				d, err := ctor.new(data, o)
				if diff := sameResult(d, err, want, wantErr); diff != "" {
					t.Errorf("%s %+v %s: %s", name, l, ctor.name, diff)
				}
				if err == nil && d.limits != l.Effective() {
					t.Errorf("%s %+v %s: limits %+v", name, l, ctor.name, d.limits)
				}
				if err == ErrEmptyInput || configErr == nil {
					continue
				}
				if err.Error() != configErr.Error() {
					t.Errorf("%s %+v %s: %v, want %v", name, l, ctor.name, err, configErr)
				}
			}
		}
		// An error of the reader comes first.
		errReader := errors.New("connection reset")
		_, err := NewDecoder(io.MultiReader(bytes.NewReader(lossy[:40]), &failReader{r: bytes.NewReader(nil), err: errReader}), o)
		if err != errReader {
			t.Errorf("%+v: reader error: %v", l, err)
		}
	}
}
