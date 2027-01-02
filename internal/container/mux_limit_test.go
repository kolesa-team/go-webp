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
	"fmt"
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

// TestCheckMetadata checks that CheckMetadata fails exactly when the
// metadata leave no room for the smallest picture: at the RIFF size limit
// on 64-bit platforms, and at math.MaxInt bytes on 32-bit ones, where
// slices that alias each other can have lengths that add up to more than
// math.MaxInt (to a negative int, or wrapping around to a small one). It
// then returns the error of ExtendedSize, which every picture gets.
func TestCheckMetadata(t *testing.T) {
	var mem [8]byte
	huge := func(n uint64) []byte { return unsafe.Slice(&mem[0], n) }
	// limit is the size of the largest file (even, as every chunk is),
	// and room what the smallest picture (VP8X and a 1-byte image) leaves
	// of it to the payloads and the headers of the metadata chunks but one.
	limit := min(maxRIFFPayload+chunkHeaderSize, uint64(math.MaxInt)) &^ 1
	room := limit - (riffHeaderSize + chunkHeaderSize + vp8xChunkSize) - chunkDiskSize(1) - chunkHeaderSize
	fit := room &^ 1     // the largest payload of one chunk
	a := (room / 2) &^ 1 // two chunks: a and b fill the room
	b := (room - chunkHeaderSize - a) &^ 1
	third := limit/3 + 1                   // 32-bit: the lengths add up to a negative int
	big := min(uint64(math.MaxInt), 1<<33) // 32-bit: big+big+10 wraps around to 8
	for _, c := range []struct {
		m    utils.Metadata
		fits bool
	}{
		{utils.Metadata{}, true},
		{utils.Metadata{EXIF: huge(fit)}, true},
		{utils.Metadata{EXIF: huge(fit + 1)}, false}, // padded to fit + 2
		{utils.Metadata{ICCProfile: huge(a), XMP: huge(b)}, true},
		{utils.Metadata{ICCProfile: huge(a), XMP: huge(b + 2)}, false},
		{utils.Metadata{ICCProfile: huge(third), EXIF: huge(third), XMP: huge(third)}, false},
		{utils.Metadata{ICCProfile: huge(big), EXIF: huge(big), XMP: huge(10)}, false},
	} {
		sizes := fmt.Sprintf("%d/%d/%d", len(c.m.ICCProfile), len(c.m.EXIF), len(c.m.XMP))
		err := CheckMetadata(&c.m)
		if c.fits {
			if err != nil {
				t.Errorf("CheckMetadata(%s) = %v, want nil", sizes, err)
			}
			// The smallest picture fits, the file filling the limit.
			n, err := ExtendedSize(&Still{Width: 1, Height: 1, Image: mem[:1]}, &c.m)
			empty := len(c.m.ICCProfile) == 0 && len(c.m.EXIF) == 0 && len(c.m.XMP) == 0
			if !empty && (err != nil || uint64(n) != limit) {
				t.Errorf("ExtendedSize(smallest, %s) = %d, %v; want %d", sizes, n, err, limit)
			}
			continue
		}
		if want := "VP8_STATUS_INVALID_PARAM: payload too large"; err == nil || err.Error() != want {
			t.Errorf("CheckMetadata(%s) = %v, want %q", sizes, err, want)
		}
		for _, s := range []Still{
			{Width: 1, Height: 1, Image: mem[:1]},
			{Width: 1, Height: 1, Image: mem[:], ALPH: mem[:3]},
			{Width: 16383, Height: 16383, Lossless: true, Image: mem[:]},
		} {
			if _, serr := ExtendedSize(&s, &c.m); serr == nil || serr.Error() != err.Error() {
				t.Errorf("ExtendedSize(%d bytes, %s) error = %v, want %v", len(s.Image), sizes, serr, err)
			}
		}
	}
}
