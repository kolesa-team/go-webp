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

// Package oneshot marks the source picture of a one-shot encode, so that
// package encoder can skip the snapshot it otherwise takes, without a
// change to its exported API.
package oneshot

import "image"

// Source wraps the picture of a one-shot encode: webp.Encode and
// webp.EncodeContext pass the source of a lossless encode to
// encoder.NewEncoder as a Source, call Encode or EncodeContext once and
// then Release. Nothing can encode that Encoder again, or reach the
// picture between NewEncoder and the encode, which run within one call:
// the encoder may read the picture while it encodes instead of copying it
// in NewEncoder. (A caller that changes the picture while webp.Encode
// runs races with the copy too.)
type Source struct{ image.Image }
