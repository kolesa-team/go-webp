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

package encoder_test

import (
	"fmt"
	"image"
	"io"
	"runtime"
	"runtime/debug"

	"github.com/kolesa-team/go-webp/v2/encoder"
)

// A program that bounds its memory sets the budget once, in its main
// function, before it starts encoding.
func ExampleSetBufferLimit() {
	prev := encoder.SetBufferLimit(64 << 20) // keep at most 64 MiB between encodes
	fmt.Println(encoder.BufferLimit()>>20, "MiB")

	encoder.SetBufferLimit(prev) // back to the default (prev is -1) for the other examples
	// Output: 64 MiB
}

// When its image work stops, a server can drop the buffers that the
// encoders keep, instead of waiting for them to stay unused for 15 s.
func ExampleReleaseBuffers() {
	img := image.NewNRGBA(image.Rect(0, 0, 640, 480))
	e, err := encoder.NewEncoder(img, nil) // lossy, quality 75
	if err != nil {
		panic(err)
	}
	if err := e.Encode(io.Discard); err != nil {
		panic(err)
	}
	e.Release()
	fmt.Println("kept for the next encodes:", encoder.RetainedBuffers() > 0)

	encoder.ReleaseBuffers()
	// Collect them, and what the encoders recycle through sync.Pools, which
	// takes two collections, then return the memory to the OS now.
	runtime.GC()
	debug.FreeOSMemory()
	fmt.Println("kept after ReleaseBuffers:", encoder.RetainedBuffers())
	// Output:
	// kept for the next encodes: true
	// kept after ReleaseBuffers: 0
}
