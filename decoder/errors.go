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
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// ErrEmptyInput is returned for an empty input by NewDecoder and
// NewDecoderBytes (and so by NewAnimationDecoder and the webp decode
// functions), webp.DecodeConfig and webp.GetFeatures (since v2.3.0). Its
// text is "data is empty", as before; its status is
// VP8_STATUS_NOT_ENOUGH_DATA.
var ErrEmptyInput error = emptyInputError{}

// emptyInputError is the type of ErrEmptyInput: v1's text, with the status
// libwebp reports for an empty input.
type emptyInputError struct{}

func (emptyInputError) Error() string { return "data is empty" }

func (emptyInputError) StatusCode() utils.VP8StatusCode { return utils.Vp8StatusNotEnoughData }

// StatusCode returns the libwebp status code carried by err or by an error
// it wraps, and whether there is one (since v2.3.0). Errors of the reader
// (for example a network failure) carry none: ok is false.
//
// An error carries a code when it has a method
//
//	StatusCode() utils.VP8StatusCode
//
// and StatusCode returns the code of the first such error in err's tree, in
// the order errors.As walks it. The decoder's errors whose text shows a
// VP8_STATUS_ name ("cannot decode picture: VP8_STATUS_BITSTREAM_ERROR")
// carry that code, and ErrEmptyInput carries VP8_STATUS_NOT_ENOUGH_DATA.
// Neither the errors of the reader nor ctx.Err() itself, which
// webp.DecodeContext and webp.DecodeIntoContext return when ctx is done
// before they are called, carry one. For nil, StatusCode returns
// VP8_STATUS_OK and false.
func StatusCode(err error) (code utils.VP8StatusCode, ok bool) {
	return status.Lookup(err)
}
