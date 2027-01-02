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
	"context"
	"image"
	"testing"

	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestEncodeMetadata checks that Encode and EncodeContext, whose lossless
// encode of a picture other than an *image.NRGBA takes no snapshot, write
// Options.Metadata as an Encoder does, and that a Metadata without a chunk
// changes no byte.
func TestEncodeMetadata(t *testing.T) {
	gray := image.NewGray(image.Rect(1, 2, 30, 21))
	for i := range gray.Pix {
		gray.Pix[i] = byte(i * 7)
	}
	nrgba := image.NewNRGBA(gray.Rect)
	for i := range nrgba.Pix {
		nrgba.Pix[i] = byte(i * 5)
	}
	lossy, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	if err != nil {
		t.Fatal(err)
	}
	lossless, err := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(src image.Image, o *encoder.Options) (one, ctx, enc []byte) {
		t.Helper()
		var a, b, c bytes.Buffer
		if err := Encode(&a, src, o); err != nil {
			t.Fatalf("Encode: %v", err)
		}
		if err := EncodeContext(context.Background(), &b, src, o); err != nil {
			t.Fatalf("EncodeContext: %v", err)
		}
		e, err := encoder.NewEncoder(src, o)
		if err != nil {
			t.Fatalf("NewEncoder: %v", err)
		}
		defer e.Release()
		if err := e.Encode(&c); err != nil {
			t.Fatalf("Encoder.Encode: %v", err)
		}
		return a.Bytes(), b.Bytes(), c.Bytes()
	}
	m := &utils.Metadata{ICCProfile: []byte("icc"), EXIF: []byte("exif"), XMP: []byte("<xmp/>")}
	for _, src := range []image.Image{gray, nrgba} {
		for _, o := range []*encoder.Options{lossy, lossless} {
			plain, _, _ := encode(src, o)
			for _, meta := range []*utils.Metadata{{}, m} {
				om := *o
				om.Metadata = meta
				one, ctx, enc := encode(src, &om)
				if !bytes.Equal(one, enc) || !bytes.Equal(ctx, enc) {
					t.Errorf("%T lossless=%v, %d bytes of metadata: Encode and EncodeContext differ from Encoder.Encode",
						src, o.Lossless, len(meta.ICCProfile)+len(meta.EXIF)+len(meta.XMP))
				}
				if meta == m {
					if !bytes.Contains(one, []byte("EXIF\x04\x00\x00\x00exif")) || len(one) <= len(plain) {
						t.Errorf("%T lossless=%v: Encode wrote no metadata", src, o.Lossless)
					}
				} else if !bytes.Equal(one, plain) {
					t.Errorf("%T lossless=%v: a Metadata without a chunk changes the file", src, o.Lossless)
				}
			}
		}
	}
}
