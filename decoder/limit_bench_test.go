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

package decoder

import (
	"bytes"
	"image"
	"math"
	"math/rand"
	"runtime/debug"
	"testing"

	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// BenchmarkScaleRefused times the refusal of a Scale whose output is above
// the allocation limit (70000x70000 needs about 18 GiB, above the limit on
// every target): parsing the headers and the size check, nothing decoded or
// allocated for the output. Decode/64x64 is the same small picture decoded
// at its own size, for scale. The picture is synthetic, so that a
// cross-compiled test binary runs anywhere.
func BenchmarkScaleRefused(b *testing.B) {
	// GOGC=100 and no memory limit, whatever the environment says, as in
	// the encoder's BenchmarkLifecycle.
	defer debug.SetGCPercent(debug.SetGCPercent(100))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	rand.New(rand.NewSource(1)).Read(img.Pix)
	o, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	if err != nil {
		b.Fatal(err)
	}
	e, err := encoder.NewEncoder(img, o)
	if err != nil {
		b.Fatal(err)
	}
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		b.Fatal(err)
	}
	e.Release()
	data := buf.Bytes()

	b.Run("Decode/64x64", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			d, err := NewDecoder(bytes.NewReader(data), nil)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := d.Decode(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Scale-70000x70000-refused", func(b *testing.B) {
		b.ReportAllocs()
		opts := &Options{Scale: image.Rect(0, 0, 70000, 70000)}
		for b.Loop() {
			d, err := NewDecoder(bytes.NewReader(data), opts)
			if err != nil {
				b.Fatal(err)
			}
			_, err = d.Decode()
			if c := status.CodeOf(err); c != utils.Vp8StatusOutOfMemory {
				b.Fatalf("Decode with Scale 70000x70000: %v, want VP8_STATUS_OUT_OF_MEMORY", err)
			}
		}
	})
}
