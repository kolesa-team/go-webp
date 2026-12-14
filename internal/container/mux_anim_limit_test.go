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
	"context"
	"fmt"
	"math"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestWriteAnimationRIFFLimit checks the limit of the 32-bit RIFF size
// field on animations: the whole file is checked, frames and metadata,
// before anything is written, and sizes that add up past 2^64 do not wrap
// around. The payloads are slices longer than their memory, whose bytes
// WriteAnimation would only read after the check (the headers of the
// bitstreams excepted). (The race detector's pointer checks reject such
// slices, hence the build tag.)
func TestWriteAnimationRIFFLimit(t *testing.T) {
	if math.MaxInt == math.MaxInt32 {
		t.Skip("needs 64-bit lengths")
	}
	lossless := [8]byte(dmxVP8L1) // 1×1
	lossy := [10]byte(vp8Of(1, 1))
	vp8l := func(n uint64) []byte { return unsafe.Slice(&lossless[0], n) }
	vp8 := func(n uint64) []byte { return unsafe.Slice(&lossy[0], n) }
	frame := func(img []byte) AnimFrame {
		return AnimFrame{Width: 1, Height: 1, Lossless: &img[0] == &lossless[0], Image: img}
	}
	// The largest payload of a 1-frame animation without metadata, whose
	// RIFF payload is WEBP, VP8X, ANIM, ANMF and the image chunk.
	fit := maxRIFFPayload - (tagSize + chunkHeaderSize + vp8xChunkSize + chunkHeaderSize + animChunkSize) -
		(chunkHeaderSize + anmfHeaderSize) - chunkHeaderSize
	half := (fit / 2) &^ 1
	alph := func(n uint64) AnimFrame {
		f := frame(lossy[:])
		f.ALPH = vp8(n)
		return f
	}
	for _, c := range []struct {
		frames []AnimFrame
		m      utils.Metadata
		fits   bool
	}{
		{[]AnimFrame{frame(vp8l(fit))}, utils.Metadata{}, true},
		{[]AnimFrame{frame(vp8l(fit + 1))}, utils.Metadata{}, false}, // padded to fit + 2
		{[]AnimFrame{frame(vp8(fit))}, utils.Metadata{}, true},
		{[]AnimFrame{frame(vp8(fit + 2))}, utils.Metadata{}, false},
		{[]AnimFrame{alph(fit - 8 - 10)}, utils.Metadata{}, true},
		{[]AnimFrame{alph(fit - 8 - 9)}, utils.Metadata{}, false},
		{[]AnimFrame{frame(lossy[:])}, utils.Metadata{EXIF: vp8(fit - 8 - 10)}, true},
		{[]AnimFrame{frame(lossy[:])}, utils.Metadata{EXIF: vp8(fit - 8 - 9)}, false},
		{[]AnimFrame{frame(lossy[:])}, utils.Metadata{ICCProfile: vp8(half), XMP: vp8(fit - 10 - 16 - half)}, true},
		{[]AnimFrame{frame(lossy[:])}, utils.Metadata{ICCProfile: vp8(half), XMP: vp8(fit - 10 - 16 - half + 1)}, false},
		// Frames whose ANMF chunks fill the file.
		{[]AnimFrame{frame(vp8l(half)), frame(vp8l(fit - 32 - half))}, utils.Metadata{}, true},
		{[]AnimFrame{frame(vp8l(half)), frame(vp8l(fit - 32 - half + 1))}, utils.Metadata{}, false},
		{[]AnimFrame{frame(vp8l(math.MaxUint32))}, utils.Metadata{}, false},
		// Sizes that add up to 2^64 and more: two chunks of 2^63 + 8 bytes.
		{[]AnimFrame{frame(vp8l(math.MaxInt)), frame(vp8l(math.MaxInt))}, utils.Metadata{}, false},
		{[]AnimFrame{frame(lossy[:])}, utils.Metadata{ICCProfile: vp8(math.MaxInt), EXIF: vp8(math.MaxInt), XMP: vp8(math.MaxInt)}, false},
		{[]AnimFrame{alph(math.MaxInt - 1), frame(vp8l(math.MaxInt - 1))}, utils.Metadata{}, false},
	} {
		a := &Animation{Width: 1, Height: 1, Frames: c.frames}
		var sizes []int
		for _, f := range c.frames {
			sizes = append(sizes, len(f.ALPH), len(f.Image))
		}
		desc := fmt.Sprintf("frames %v, metadata %d/%d/%d", sizes, len(c.m.ICCProfile), len(c.m.EXIF), len(c.m.XMP))
		n, err := AnimationSize(a, &c.m)
		if c.fits {
			if err != nil || uint64(n) != maxRIFFPayload+chunkHeaderSize {
				t.Errorf("AnimationSize(%s) = %d, %v; want %d", desc, n, err, maxRIFFPayload+chunkHeaderSize)
			}
			continue
		}
		want := "VP8_STATUS_INVALID_PARAM: payload too large"
		if err == nil || err.Error() != want {
			t.Errorf("AnimationSize(%s) error = %v, want %q", desc, err, want)
		}
		var w failWriter
		if err := WriteAnimation(context.Background(), &w, a, &c.m); err == nil || err.Error() != want {
			t.Errorf("WriteAnimation(%s) error = %v, want %q", desc, err, want)
		}
	}
}
