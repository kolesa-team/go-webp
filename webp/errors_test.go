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
	"errors"
	"testing"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestErrEmptyInput checks that webp re-exports decoder's sentinel and
// that it keeps v1's text.
func TestErrEmptyInput(t *testing.T) {
	if ErrEmptyInput != decoder.ErrEmptyInput {
		t.Fatal("webp.ErrEmptyInput is not decoder.ErrEmptyInput")
	}
	if got, want := ErrEmptyInput.Error(), "data is empty"; got != want {
		t.Errorf("text %q, want %q", got, want)
	}
	if code, ok := StatusCode(nil); code != utils.Vp8StatusOk || ok {
		t.Errorf("StatusCode(nil) = %v, %v; want VP8_STATUS_OK, false", code, ok)
	}
	_, err := GetFeatures(bytes.NewReader(nil))
	if code, ok := StatusCode(err); err != ErrEmptyInput || code != utils.Vp8StatusNotEnoughData || !ok {
		t.Errorf("GetFeatures(empty): %v, StatusCode %v, %v; want ErrEmptyInput, VP8_STATUS_NOT_ENOUGH_DATA", err, code, ok)
	}
	_, err = GetFeatures(bytes.NewReader([]byte("RIFF\x10\x00\x00\x00WEBP")))
	if code, ok := StatusCode(err); code != utils.Vp8StatusNotEnoughData || !ok || errors.Is(err, ErrEmptyInput) {
		t.Errorf("GetFeatures(RIFF header): %v, StatusCode %v, %v; want VP8_STATUS_NOT_ENOUGH_DATA", err, code, ok)
	}
}
