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

package container

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// parseIntoFiles returns the WebP files of the repository's test data:
// stills of every kind, broken ones, and animations.
func parseIntoFiles(t testing.TB) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	for _, pattern := range []string{
		"testdata/*.webp",
		"../../test_data/images/*.webp",
		"../../decoder/testdata/*.webp",
		"../../decoder/testdata/anim/*.webp",
		"../vp8/testdata/*.webp",
		"../vp8l/testdata/*/*.webp",
	} {
		m, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range m {
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			files[name] = b
		}
	}
	if len(files) < 100 {
		t.Fatalf("only %d files", len(files))
	}
	return files
}

// dirtyImage returns an Image with every field set, as an Image reused
// from the parse of another file would be.
func dirtyImage() Image {
	junk := []byte("junk")
	return Image{
		Features:  Features{Width: 9, Height: 9, HasAlpha: true, HasAnimation: true, Format: utils.FormatLossless},
		VP8:       junk,
		VP8L:      junk[1:],
		ChunkSize: 4,
		ALPH:      junk[2:],
	}
}

// sameSlice reports whether a and b are the same slice of the same
// memory: same pointer, length and capacity, and both nil or neither.
func sameSlice(a, b []byte) bool {
	return (a == nil) == (b == nil) && unsafe.SliceData(a) == unsafe.SliceData(b) && len(a) == len(b) && cap(a) == cap(b)
}

// checkParseInto checks that ParseInto into a dirty Image gives what
// Parse gives: the same Image, with slices of the same memory, or the
// same error and the zero Image.
func checkParseInto(t *testing.T, data []byte) {
	t.Helper()
	want, werr := Parse(data)
	img := dirtyImage()
	err := ParseInto(data, &img)
	switch {
	case (err == nil) != (werr == nil) || err != nil && err.Error() != werr.Error():
		t.Fatalf("ParseInto: error %v, Parse: %v", err, werr)
	case err != nil:
		if !reflect.DeepEqual(img, Image{}) {
			t.Fatalf("ParseInto failed (%v) and left %+v", err, img)
		}
	case img.Features != want.Features || img.ChunkSize != want.ChunkSize ||
		!sameSlice(img.VP8, want.VP8) || !sameSlice(img.VP8L, want.VP8L) || !sameSlice(img.ALPH, want.ALPH):
		t.Fatalf("ParseInto = %+v, Parse = %+v", img, *want)
	}
}

// TestParseInto checks ParseInto against Parse on the test files, on
// every prefix of the small ones (all the ways parsing can stop short), on
// their payloads parsed as raw bitstreams, and on the corrupted files of
// TestErrors.
func TestParseInto(t *testing.T) {
	for name, data := range parseIntoFiles(t) {
		t.Run(filepath.Base(name), func(t *testing.T) {
			checkParseInto(t, data)
			if img, err := Parse(data); err == nil && !img.HasAnimation {
				checkParseInto(t, img.Chunk())
			}
			if len(data) <= 4<<10 {
				for n := range len(data) {
					checkParseInto(t, data[:n])
				}
			}
		})
	}
	lossy := readFixture(t, "grad_17x33_q70.webp")
	ext := readFixture(t, "grada_17x33_q70.webp")
	for _, data := range [][]byte{
		nil,
		mutate(lossy, func(c []byte) []byte { c[8] = 'X'; return c }),
		mutate(lossy, func(c []byte) []byte { c[23] = 0; return c }),
		mutate(ext, func(c []byte) []byte { c[16] = 11; return c }),
		mutate(ext, func(c []byte) []byte { c[24]++; return c }),
		ext[30:], // ALPH + VP8 without RIFF
		ext[12:], // VP8X without RIFF
	} {
		checkParseInto(t, data)
	}
}

// TestParseIntoAllocs checks that ParseInto parses the still pictures of
// the test files without allocating.
func TestParseIntoAllocs(t *testing.T) {
	n := 0
	for name, data := range parseIntoFiles(t) {
		img, err := Parse(data)
		if err != nil || img.HasAnimation {
			continue
		}
		if a := testing.AllocsPerRun(10, func() { _ = ParseInto(data, img) }); a != 0 {
			t.Errorf("%s: ParseInto made %v allocations, want 0", name, a)
		}
		n++
	}
	if n < 60 {
		t.Errorf("only %d stills", n)
	}
}
