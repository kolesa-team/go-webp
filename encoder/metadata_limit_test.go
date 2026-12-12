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

//go:build !race

package encoder

import (
	"errors"
	"math"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestMetadataTooLarge checks that NewEncoder fails, before it copies
// anything, for metadata that no file can hold: over the RIFF size limit,
// or, on 32-bit platforms, over math.MaxInt bytes. There, slices that
// alias each other can have lengths that add up to a negative int, which
// made hasChunk drop the metadata without an error, or wrap around to a
// small one, which made the copy panic. The slices are longer than their
// memory, so a copy would read past it. (The race detector's pointer
// checks reject such slices, hence the build tag.)
func TestMetadataTooLarge(t *testing.T) {
	var mem [8]byte
	huge := func(n uint64) []byte { return unsafe.Slice(&mem[0], n) }
	// limit is the size of the largest file: the RIFF size limit, or
	// math.MaxInt bytes on 32-bit platforms.
	limit := min(math.MaxUint32-1, uint64(math.MaxInt))
	third := limit/3 + 1                   // 32-bit: the lengths add up to a negative int
	big := min(uint64(math.MaxInt), 1<<33) // 32-bit: big+big+10 wraps around to 8
	for _, c := range []struct {
		name string
		m    utils.Metadata
	}{
		{"negative", utils.Metadata{ICCProfile: huge(third), EXIF: huge(third), XMP: huge(third)}},
		{"wrapping", utils.Metadata{ICCProfile: huge(big), EXIF: huge(big), XMP: huge(10)}},
		{"one chunk", utils.Metadata{EXIF: huge(limit)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if !hasChunk(&c.m) {
				t.Error("hasChunk = false")
			}
			for _, s := range metadataSources(t) {
				o := lossyOrLossless(t, s.lossless)
				o.Metadata = &c.m
				e, err := NewEncoder(s.src, o)
				const want = "VP8_STATUS_INVALID_PARAM: payload too large"
				if e != nil || err == nil || err.Error() != "cannot encode webppicture" ||
					errors.Unwrap(err) == nil || errors.Unwrap(err).Error() != want {
					t.Errorf("%s: NewEncoder = %v, %v; want an error that unwraps to %q", s.name, e, err, want)
				}
				// README, "Telling errors apart": an encode failed, with the
				// code of its cause.
				if code, ok := status.Lookup(err); code != utils.Vp8StatusInvalidParam || !ok {
					t.Errorf("%s: StatusCode = %v, %v; want VP8_STATUS_INVALID_PARAM", s.name, code, ok)
				}
			}
		})
	}
}
