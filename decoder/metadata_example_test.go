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

package decoder_test

import (
	"fmt"
	"os"

	"github.com/kolesa-team/go-webp/v2/decoder"
)

// Reading the ICC profile, EXIF and XMP of a picture, for example to keep
// them when it is resized and encoded again. The slices are copies: they
// stay valid when the input buffer is reused.
func ExampleDecoder_Metadata() {
	data, err := os.ReadFile("testdata/webpmux_lossy.webp")
	if err != nil {
		panic(err)
	}
	dec, err := decoder.NewDecoderBytes(data, nil)
	if err != nil {
		panic(err)
	}
	m := dec.Metadata()
	clear(data) // the next picture may be read into data
	fmt.Printf("ICC profile: %d bytes, class %q\n", len(m.ICCProfile), m.ICCProfile[12:16])
	fmt.Printf("EXIF: %d bytes, byte order %q\n", len(m.EXIF), m.EXIF[:2])
	fmt.Printf("XMP: %d bytes\n", len(m.XMP))
	// Output:
	// ICC profile: 557 bytes, class "mntr"
	// EXIF: 26 bytes, byte order "II"
	// XMP: 321 bytes
}
