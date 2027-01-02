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

// Package status carries libwebp-compatible VP8 status codes through Go errors,
// so the public API can keep reporting e.g. "VP8_STATUS_BITSTREAM_ERROR".
package status

import (
	"errors"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// Error is an error tagged with a libwebp VP8StatusCode.
type Error struct {
	Code utils.VP8StatusCode
	Msg  string
	// Err is the cause, if any: Error appends its text, Unwrap returns it.
	Err error
}

func (e *Error) Error() string {
	s := e.Code.String()
	if e.Msg != "" {
		s += ": " + e.Msg
	}
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

// StatusCode returns e.Code: *Error implements Coder.
func (e *Error) StatusCode() utils.VP8StatusCode { return e.Code }

// Unwrap returns the cause, e.Err.
func (e *Error) Unwrap() error { return e.Err }

// New returns an *Error with the given code and message.
func New(code utils.VP8StatusCode, msg string) error {
	return &Error{Code: code, Msg: msg}
}

// Wrap returns an *Error with the given code and message whose cause is
// err: its text is "<code>: <msg>: <err>", and errors.Is and errors.As see
// err through it.
func Wrap(code utils.VP8StatusCode, msg string, err error) error {
	return &Error{Code: code, Msg: msg, Err: err}
}

// Bitstream is shorthand for New(utils.Vp8StatusBitstreamError, msg).
func Bitstream(msg string) error { return New(utils.Vp8StatusBitstreamError, msg) }

// NotEnoughData is shorthand for New(utils.Vp8StatusNotEnoughData, msg).
func NotEnoughData(msg string) error { return New(utils.Vp8StatusNotEnoughData, msg) }

// Unsupported is shorthand for New(utils.Vp8StatusUnsupportedFeature, msg).
func Unsupported(msg string) error { return New(utils.Vp8StatusUnsupportedFeature, msg) }

// InvalidParam is shorthand for New(utils.Vp8StatusInvalidParam, msg).
func InvalidParam(msg string) error { return New(utils.Vp8StatusInvalidParam, msg) }

// Coder is implemented by the errors that carry a libwebp status code:
// *Error, the decoder's errors that wrap one, and public errors such as
// decoder.ErrEmptyInput. The method set is all that matters: an error of
// another package, a caller's own included, carries a code when it has a
// StatusCode method of this signature.
type Coder interface {
	error
	StatusCode() utils.VP8StatusCode
}

// Lookup returns the status code of the first error in err's tree (err
// itself, then what it wraps, depth first, as errors.As walks it) that
// implements Coder, and whether there is one. Errors without a code, such
// as the errors of a reader, give false.
func Lookup(err error) (code utils.VP8StatusCode, ok bool) {
	c, ok := errors.AsType[Coder](err)
	if !ok {
		return utils.Vp8StatusOk, false
	}
	return c.StatusCode(), true
}

// CodeOf returns the status code of err: Vp8StatusOk for nil, the code
// Lookup finds (also when wrapped), and Vp8StatusBitstreamError for an error
// without a code.
func CodeOf(err error) utils.VP8StatusCode {
	if err == nil {
		return utils.Vp8StatusOk
	}
	if code, ok := Lookup(err); ok {
		return code
	}
	return utils.Vp8StatusBitstreamError
}
