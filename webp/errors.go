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
	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// ErrEmptyInput is decoder.ErrEmptyInput (since v2.3.0), the error of the
// decode functions, DecodeConfig and GetFeatures for an empty input. Its
// text is "data is empty"; its status is VP8_STATUS_NOT_ENOUGH_DATA.
var ErrEmptyInput = decoder.ErrEmptyInput

// ErrLimitExceeded is decoder.ErrLimitExceeded (since v2.3.0), matched
// (errors.Is) by the error of a decode function whose input exceeds
// Options.Limits.MaxPixels, which wraps a *decoder.LimitError (find it with
// errors.As, not with a type assertion). The status of that error is
// VP8_STATUS_OUT_OF_MEMORY, as for the allocation cap: test
// errors.Is(err, ErrLimitExceeded) first, and do not retry the same input.
var ErrLimitExceeded = decoder.ErrLimitExceeded

// StatusCode is decoder.StatusCode (since v2.3.0): it returns the libwebp
// status code carried by err or by an error it wraps, and whether there is
// one. Errors of the reader (for example a network failure) carry none: ok
// is false.
func StatusCode(err error) (code utils.VP8StatusCode, ok bool) {
	return decoder.StatusCode(err)
}
