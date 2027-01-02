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
	"io"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/ctxio"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// suspended is an error of another package with a code.
type suspended struct{}

func (suspended) Error() string                   { return "suspended" }
func (suspended) StatusCode() utils.VP8StatusCode { return utils.Vp8StatusSuspended }

// TestStatusCode checks StatusCode on the decoder's errors and on errors of
// other packages, and that the text of statusError shows the code that
// StatusCode reports, whatever it wraps.
func TestStatusCode(t *testing.T) {
	plain := errors.New("plain")
	for _, c := range []struct {
		name string
		err  error
		code utils.VP8StatusCode
		ok   bool
		text string
	}{
		{"nil", nil, utils.Vp8StatusOk, false, ""},
		{"reader error", plain, utils.Vp8StatusOk, false, "plain"},
		{"ErrEmptyInput", ErrEmptyInput, utils.Vp8StatusNotEnoughData, true, "data is empty"},
		{"wrapped ErrEmptyInput", fmt.Errorf("upload: %w", ErrEmptyInput), utils.Vp8StatusNotEnoughData, true, "upload: data is empty"},
		{"status.Error", status.Bitstream("x"), utils.Vp8StatusBitstreamError, true, "VP8_STATUS_BITSTREAM_ERROR: x"},
		{"other package", fmt.Errorf("a: %w", suspended{}), utils.Vp8StatusSuspended, true, "a: suspended"},
		// statusError: its text and StatusCode agree, also for an error
		// with a code that is not a *status.Error (v2.1.0 printed
		// BITSTREAM_ERROR for those) and for one without a code.
		{"statusError of status.Error", &statusError{"cannot decode picture", status.Unsupported("x")}, utils.Vp8StatusUnsupportedFeature, true, "cannot decode picture: VP8_STATUS_UNSUPPORTED_FEATURE"},
		{"statusError of ErrEmptyInput", &statusError{"cannot decode picture", ErrEmptyInput}, utils.Vp8StatusNotEnoughData, true, "cannot decode picture: VP8_STATUS_NOT_ENOUGH_DATA"},
		{"statusError of another package", &statusError{"cannot decode picture", suspended{}}, utils.Vp8StatusSuspended, true, "cannot decode picture: VP8_STATUS_SUSPENDED"},
		{"statusError without a code", &statusError{"cannot decode picture", plain}, utils.Vp8StatusBitstreamError, true, "cannot decode picture: VP8_STATUS_BITSTREAM_ERROR"},
		{"statusError of abortError", &statusError{"cannot decode picture", canceled(canceledCtx())}, utils.Vp8StatusUserAbort, true, "cannot decode picture: VP8_STATUS_USER_ABORT: context canceled"},
		{"abortError", canceled(canceledCtx()), utils.Vp8StatusUserAbort, true, "context canceled"},
	} {
		code, ok := StatusCode(c.err)
		if code != c.code || ok != c.ok {
			t.Errorf("%s: StatusCode = %v, %v; want %v, %v", c.name, code, ok, c.code, c.ok)
		}
		if c.err != nil && c.err.Error() != c.text {
			t.Errorf("%s: text %q, want %q", c.name, c.err.Error(), c.text)
		}
	}
}

func canceledCtx() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// TestErrEmptyInput checks that both constructors return ErrEmptyInput for
// an empty input, also under a context (webp.DecodeContext), and not an
// error of the headers, which an empty input lacks. Its order against the
// options (ErrEmptyInput first, then VP8_STATUS_INVALID_PARAM from
// Options.GetConfig) is not tested: GetConfig cannot fail yet, so the
// options passed here are valid ones.
func TestErrEmptyInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for name, f := range map[string]func() error{
		"NewDecoder":            func() error { _, err := NewDecoder(bytes.NewReader(nil), nil); return err },
		"NewDecoder, stream":    func() error { _, err := NewDecoder(io.MultiReader(), &Options{}); return err },
		"NewDecoder, ctx":       func() error { _, err := NewDecoder(&ctxio.Reader{Ctx: ctx, R: io.MultiReader()}, nil); return err },
		"NewDecoderBytes(nil)":  func() error { _, err := NewDecoderBytes(nil, nil); return err },
		"NewDecoderBytes empty": func() error { _, err := NewDecoderBytes([]byte{}, &Options{Flip: true}); return err },
	} {
		err := f()
		if err != ErrEmptyInput {
			t.Errorf("%s: error %v, want ErrEmptyInput", name, err)
		}
		if !errors.Is(err, ErrEmptyInput) {
			t.Errorf("%s: errors.Is(err, ErrEmptyInput) = false", name)
		}
	}
	// Cancelled while reading an empty input: the cancellation wins.
	r := &ctxio.Reader{Ctx: ctx, R: &cancelOnRead{cancel: cancel}}
	_, err := NewDecoder(r, nil)
	if code, ok := StatusCode(err); code != utils.Vp8StatusUserAbort || !ok || !errors.Is(err, context.Canceled) || errors.Is(err, ErrEmptyInput) {
		t.Errorf("cancelled empty input: error %v, StatusCode %v, %v; want VP8_STATUS_USER_ABORT matching context.Canceled", err, code, ok)
	}
}

// cancelOnRead cancels, then reports the end of the input.
type cancelOnRead struct{ cancel func() }

func (c *cancelOnRead) Read([]byte) (int, error) {
	c.cancel()
	return 0, io.EOF
}
