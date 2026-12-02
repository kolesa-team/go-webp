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

package webp_test

import (
	"context"
	"fmt"
	"image"
	"os"
	"time"

	"github.com/kolesa-team/go-webp/v2/webp"
)

// Decoding pictures from readers into one reused image, with a time limit
// for each that also stops reading the input once it has passed.
func ExampleDecodeIntoContext() {
	var img *image.NRGBA // nil: the first decode allocates it
	for _, name := range []string{"m4_q75.webp", "100x150_lossy.webp"} {
		f, err := os.Open("../test_data/images/" + name)
		if err != nil {
			panic(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		out, err := webp.DecodeIntoContext(ctx, f, img, nil)
		cancel()
		f.Close()
		if err != nil {
			// errors.Is(err, context.DeadlineExceeded) after 10 s; img
			// keeps its buffer for the next picture.
			panic(err)
		}
		img = out // img itself, or the image allocated for it
		fmt.Println(name, img.Bounds().Size())
	}
	// Output:
	// m4_q75.webp (675,900)
	// 100x150_lossy.webp (100,150)
}
