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
	"context"
	"image"
	"io"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/internal/ctxio"
)

// DecodeInto decodes a picture from r into dst, reusing the memory of
// dst.Pix when it is large enough, and returns dst (a new image when dst is
// nil). See decoder.Decoder.DecodeInto for the exact semantics. r is read
// by decoder.NewDecoder, which copies an input already in memory: to
// decode a []byte without that copy, use decoder.NewDecoderBytes and its
// DecodeInto method.
//
// Like Decode, DecodeInto fails with an error that wraps a
// *decoder.LimitError, before allocating or writing pixels, when the area of
// the input exceeds options.Limits.MaxPixels; DecodeConfig still reports
// that size. For an animated file it returns the poster, as Decode does.
func DecodeInto(r io.Reader, dst *image.NRGBA, options *decoder.Options) (*image.NRGBA, error) {
	dec, err := decoder.NewDecoder(r, options)
	if err != nil {
		return nil, err
	}
	return dec.DecodeInto(dst)
}

// DecodeIntoContext is DecodeInto with cancellation, as DecodeContext is
// Decode with cancellation. It returns ctx.Err() itself when ctx is already
// done. Then ctx is checked before each Read of r and between batches of
// output rows: once it is done, DecodeIntoContext returns the error of a
// cancelled decode, without reading r any further. The fields of dst are
// then unchanged, as after every error of DecodeInto. A Read already
// blocked in r is not interrupted: see DecodeContext for how to bound it.
// For an animated file it returns the poster, as Decode does.
func DecodeIntoContext(ctx context.Context, r io.Reader, dst *image.NRGBA, options *decoder.Options) (*image.NRGBA, error) {
	dec, err := newDecoderContext(ctx, r, options)
	if err != nil {
		return nil, err
	}
	return dec.DecodeIntoContext(ctx, dst)
}

// DecodeContext is Decode with cancellation. It returns ctx.Err() itself
// when ctx is already done. Then ctx is checked before each Read of r and
// between batches of output rows: once it is done, DecodeContext returns the
// error of a cancelled decode (see decoder.Decoder.DecodeContext), without
// reading r any further. Like Decode, it fails with an error that wraps a
// *decoder.LimitError, before allocating pixels, when the area of the input
// exceeds options.Limits.MaxPixels, and returns the poster of an animated
// file.
//
// A Read already blocked in r is not interrupted: with a client that stops
// sending, DecodeContext returns only when that Read does. Bound the read at
// its source too, for example with http.ResponseController.SetReadDeadline
// for a request body in an http.Handler, or with a request made with ctx
// (http.NewRequestWithContext) for a response body.
func DecodeContext(ctx context.Context, r io.Reader, options *decoder.Options) (image.Image, error) {
	dec, err := newDecoderContext(ctx, r, options)
	if err != nil {
		return nil, err
	}
	return dec.DecodeContext(ctx)
}

// newDecoderContext is decoder.NewDecoder reading r under ctx, for
// DecodeContext and DecodeIntoContext.
func newDecoderContext(ctx context.Context, r io.Reader, options *decoder.Options) (*decoder.Decoder, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ctx.Done() != nil {
		r = &ctxio.Reader{Ctx: ctx, R: r}
	}
	return decoder.NewDecoder(r, options)
}
