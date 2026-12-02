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

// Package ctxio hands the context of webp.DecodeContext and
// webp.DecodeIntoContext to decoder.NewDecoder, which reads the whole input
// before decoding, so that the read stops once the context is done. Passing
// the context inside the reader keeps it out of the API of package decoder.
package ctxio

import (
	"context"
	"io"
)

// Reader is R read under Ctx: once Ctx is done, Read returns Ctx.Err()
// instead of calling R.Read. A Read already blocked in R is not
// interrupted.
//
// decoder.NewDecoder unwraps a *Reader: it sizes its buffer from R (so a
// bytes.Reader or a regular file is still read into one allocation), checks
// Ctx itself before each Read of R and reports a cancelled read like a
// cancelled decode. Read is what any other reader of a *Reader gets.
type Reader struct {
	Ctx context.Context
	R   io.Reader
}

// Read implements io.Reader.
func (r *Reader) Read(p []byte) (int, error) {
	if err := r.Ctx.Err(); err != nil {
		return 0, err
	}
	return r.R.Read(p)
}
