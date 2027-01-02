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

package vp8enc_test

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"testing"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
	"github.com/kolesa-team/go-webp/v2/utils"
	"github.com/kolesa-team/go-webp/v2/webp"
)

// TestEncodeTooManyTokensStatusCode checks what a caller of the public API
// sees when a lossy encode fails with ErrTooManyTokens, the failure of a
// valid picture that carries a code (it takes a picture close to the
// maximum size, with noise-like content, at a high quality, and several
// GiB; here the token limit is lowered instead). The encoder keeps v1's
// text, "cannot encode webppicture", which shows no code, and unwraps to
// ErrTooManyTokens: webp.StatusCode and decoder.StatusCode report its
// VP8_STATUS_OUT_OF_MEMORY, which the README's classification table
// explains as not the decoder's allocation cap.
func TestEncodeTooManyTokensStatusCode(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(8 * x), uint8(8 * y), uint8(x ^ y), 255})
		}
	}
	entries := []struct {
		name   string
		encode func() error
	}{
		{"webp.Encode", func() error { return webp.Encode(io.Discard, img, nil) }},
		{"webp.EncodeContext", func() error {
			return webp.EncodeContext(context.Background(), io.Discard, img, nil)
		}},
		{"Encoder.Encode", func() error {
			e, err := encoder.NewEncoder(img, nil)
			if err != nil {
				return err
			}
			defer e.Release()
			return e.Encode(io.Discard)
		}},
	}
	for _, c := range entries {
		if err := c.encode(); err != nil {
			t.Fatalf("%s with the default token limit: %v", c.name, err)
		}
	}
	vp8enc.SetMaxTokensForTest(t, 0)
	for _, c := range entries {
		err := c.encode()
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		if got, want := err.Error(), "cannot encode webppicture"; got != want {
			t.Errorf("%s: text %q, want %q", c.name, got, want)
		}
		if !errors.Is(err, vp8enc.ErrTooManyTokens) {
			t.Errorf("%s: %v does not unwrap to ErrTooManyTokens", c.name, err)
		}
		if code, ok := webp.StatusCode(err); code != utils.Vp8StatusOutOfMemory || !ok {
			t.Errorf("%s: webp.StatusCode = %v, %v; want VP8_STATUS_OUT_OF_MEMORY, true", c.name, code, ok)
		}
		if code, ok := decoder.StatusCode(err); code != utils.Vp8StatusOutOfMemory || !ok {
			t.Errorf("%s: decoder.StatusCode = %v, %v; want VP8_STATUS_OUT_OF_MEMORY, true", c.name, code, ok)
		}
	}
}
