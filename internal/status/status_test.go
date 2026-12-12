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

package status

import (
	"errors"
	"fmt"
	"testing"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// coded is an error of another package that carries a code: Lookup and
// CodeOf find it through Coder.
type coded struct{ code utils.VP8StatusCode }

func (c coded) Error() string                   { return "coded" }
func (c coded) StatusCode() utils.VP8StatusCode { return c.code }

// multi wraps several errors, like the decoder's abortError.
type multi []error

func (m multi) Error() string   { return "multi" }
func (m multi) Unwrap() []error { return m }

func TestErrorText(t *testing.T) {
	cause := errors.New("cause")
	for _, c := range []struct {
		err  error
		want string
	}{
		{New(utils.Vp8StatusBitstreamError, ""), "VP8_STATUS_BITSTREAM_ERROR"},
		{NotEnoughData("short"), "VP8_STATUS_NOT_ENOUGH_DATA: short"},
		{Wrap(utils.Vp8StatusBitstreamError, "could not decode alpha data", cause), "VP8_STATUS_BITSTREAM_ERROR: could not decode alpha data: cause"},
		{&Error{Code: utils.Vp8StatusUserAbort, Err: cause}, "VP8_STATUS_USER_ABORT: cause"},
	} {
		if got := c.err.Error(); got != c.want {
			t.Errorf("Error() = %q, want %q", got, c.want)
		}
	}
}

func TestUnwrap(t *testing.T) {
	cause := errors.New("cause")
	err := Wrap(utils.Vp8StatusBitstreamError, "msg", cause)
	if errors.Unwrap(err) != cause || !errors.Is(err, cause) {
		t.Errorf("Wrap does not unwrap to its cause")
	}
	if errors.Unwrap(Bitstream("msg")) != nil {
		t.Errorf("an *Error without a cause unwraps to something")
	}
	var se *Error
	if !errors.As(fmt.Errorf("outer: %w", err), &se) || se.StatusCode() != utils.Vp8StatusBitstreamError {
		t.Errorf("errors.As does not find the *Error, or StatusCode is wrong")
	}
}

func TestLookup(t *testing.T) {
	plain := errors.New("plain")
	for _, c := range []struct {
		name string
		err  error
		code utils.VP8StatusCode
		ok   bool
		of   utils.VP8StatusCode // CodeOf
	}{
		{"nil", nil, utils.Vp8StatusOk, false, utils.Vp8StatusOk},
		{"plain", plain, utils.Vp8StatusOk, false, utils.Vp8StatusBitstreamError},
		{"*Error", InvalidParam("x"), utils.Vp8StatusInvalidParam, true, utils.Vp8StatusInvalidParam},
		{"wrapped *Error", fmt.Errorf("a: %w", Unsupported("x")), utils.Vp8StatusUnsupportedFeature, true, utils.Vp8StatusUnsupportedFeature},
		{"other package", coded{utils.Vp8StatusOutOfMemory}, utils.Vp8StatusOutOfMemory, true, utils.Vp8StatusOutOfMemory},
		{"wrapped other package", fmt.Errorf("a: %w", coded{utils.Vp8StatusSuspended}), utils.Vp8StatusSuspended, true, utils.Vp8StatusSuspended},
		{"joined", errors.Join(plain, coded{utils.Vp8StatusNotEnoughData}), utils.Vp8StatusNotEnoughData, true, utils.Vp8StatusNotEnoughData},
		{"multi", multi{plain, New(utils.Vp8StatusUserAbort, "")}, utils.Vp8StatusUserAbort, true, utils.Vp8StatusUserAbort},
		// The first error with a code decides: the outer one.
		{"outer first", Wrap(utils.Vp8StatusBitstreamError, "x", coded{utils.Vp8StatusOutOfMemory}), utils.Vp8StatusBitstreamError, true, utils.Vp8StatusBitstreamError},
		{"depth first", multi{fmt.Errorf("a: %w", coded{utils.Vp8StatusInvalidParam}), coded{utils.Vp8StatusOutOfMemory}}, utils.Vp8StatusInvalidParam, true, utils.Vp8StatusInvalidParam},
		{"cause of a plain error", fmt.Errorf("a: %w", Wrap(utils.Vp8StatusNotEnoughData, "", plain)), utils.Vp8StatusNotEnoughData, true, utils.Vp8StatusNotEnoughData},
	} {
		code, ok := Lookup(c.err)
		if code != c.code || ok != c.ok {
			t.Errorf("%s: Lookup = %v, %v; want %v, %v", c.name, code, ok, c.code, c.ok)
		}
		if of := CodeOf(c.err); of != c.of {
			t.Errorf("%s: CodeOf = %v, want %v", c.name, of, c.of)
		}
	}
}
