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

package ctxio

import (
	"bytes"
	"context"
	"io"
	"testing"
)

func TestReader(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	src := bytes.NewReader([]byte("0123456789"))
	r := &Reader{Ctx: ctx, R: src}
	p := make([]byte, 4)
	if n, err := r.Read(p); n != 4 || err != nil || string(p) != "0123" {
		t.Fatalf("Read = %d, %v (%q), want 4, nil (\"0123\")", n, err, p[:n])
	}
	cancel()
	if n, err := r.Read(p); n != 0 || err != context.Canceled {
		t.Fatalf("Read after cancel = %d, %v, want 0, context.Canceled", n, err)
	}
	if src.Len() != 6 {
		t.Fatalf("Read after cancel read the underlying reader: %d bytes left, want 6", src.Len())
	}
	rest, err := io.ReadAll(&Reader{Ctx: context.Background(), R: src})
	if err != nil || string(rest) != "456789" {
		t.Fatalf("ReadAll = %q, %v, want \"456789\", nil", rest, err)
	}
}
