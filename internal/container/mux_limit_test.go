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

package container

import (
	"math"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestWriteExtendedRIFFLimit checks the limit of the 32-bit RIFF size
// field: the whole file is checked, metadata included, before anything is
// written. The metadata payloads are slices longer than their memory,
// whose bytes WriteExtended would only read after the check. (The race
// detector's pointer checks reject such slices, hence the build tag.)
func TestWriteExtendedRIFFLimit(t *testing.T) {
	if math.MaxInt == math.MaxInt32 {
		t.Skip("needs 64-bit lengths")
	}
	var mem [8]byte
	huge := func(n uint64) []byte { return unsafe.Slice(&mem[0], n) }
	s := Still{Width: 1, Height: 1, Image: mem[:]}
	// The largest file: RIFF payload of maxRIFFPayload bytes.
	fit := maxRIFFPayload - (tagSize + chunkHeaderSize + vp8xChunkSize) - chunkDiskSize(len(s.Image)) - chunkHeaderSize
	for _, c := range []struct {
		m    utils.Metadata
		fits bool
	}{
		{utils.Metadata{EXIF: huge(fit)}, true},
		{utils.Metadata{EXIF: huge(fit + 1)}, false}, // padded to fit + 2
		{utils.Metadata{ICCProfile: huge(fit / 2), XMP: huge(fit / 2)}, false},
		{utils.Metadata{ICCProfile: huge(math.MaxUint32)}, false},
	} {
		n, err := ExtendedSize(&s, &c.m)
		if c.fits {
			if err != nil || uint64(n) != maxRIFFPayload+chunkHeaderSize {
				t.Errorf("ExtendedSize(%d/%d/%d) = %d, %v; want %d", len(c.m.ICCProfile), len(c.m.EXIF), len(c.m.XMP), n, err, maxRIFFPayload+chunkHeaderSize)
			}
			continue
		}
		var w failWriter
		err = WriteExtended(&w, &s, &c.m)
		if want := "VP8_STATUS_INVALID_PARAM: payload too large"; err == nil || err.Error() != want {
			t.Errorf("WriteExtended(%d/%d/%d) error = %v, want %q", len(c.m.ICCProfile), len(c.m.EXIF), len(c.m.XMP), err, want)
		}
	}
}
