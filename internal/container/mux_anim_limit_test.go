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
	"errors"
	"fmt"
	"math"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestWriteAnimationRIFFLimit checks the limit of the 32-bit RIFF size
// field on animations: the whole file is checked, frames and metadata,
// before anything is written, and sizes that add up past 2^64 do not wrap
// around. The size is checked last: an invalid canvas, loop count, frame
// list or frame wins over a size past the limit, even one that the
// metadata alone, or a frame before the invalid one, makes. The payloads
// are slices longer than their memory, whose bytes WriteAnimation would
// only read after the check (the headers of the bitstreams excepted).
// (The race detector's pointer checks reject such slices, hence the build
// tag.)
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
	// Valid 1×1 lossy frames but for their offset, or their duration.
	odd := frame(lossy[:])
	odd.X = 1
	long := frame(lossy[:])
	long.Duration = -1
	const tooLarge = "payload too large"
	for _, c := range []struct {
		frames []AnimFrame
		m      utils.Metadata
		edit   func(a *Animation) // nil for none
		want   string             // "" for a file of the largest size
	}{
		{frames: []AnimFrame{frame(vp8l(fit))}},
		{frames: []AnimFrame{frame(vp8l(fit + 1))}, want: tooLarge}, // padded to fit + 2
		{frames: []AnimFrame{frame(vp8(fit))}},
		{frames: []AnimFrame{frame(vp8(fit + 2))}, want: tooLarge},
		{frames: []AnimFrame{alph(fit - 8 - 10)}},
		{frames: []AnimFrame{alph(fit - 8 - 9)}, want: tooLarge},
		{frames: []AnimFrame{frame(lossy[:])}, m: utils.Metadata{EXIF: vp8(fit - 8 - 10)}},
		{frames: []AnimFrame{frame(lossy[:])}, m: utils.Metadata{EXIF: vp8(fit - 8 - 9)}, want: tooLarge},
		{frames: []AnimFrame{frame(lossy[:])}, m: utils.Metadata{ICCProfile: vp8(half), XMP: vp8(fit - 10 - 16 - half)}},
		{frames: []AnimFrame{frame(lossy[:])}, m: utils.Metadata{ICCProfile: vp8(half), XMP: vp8(fit - 10 - 16 - half + 1)}, want: tooLarge},
		// Frames whose ANMF chunks fill the file.
		{frames: []AnimFrame{frame(vp8l(half)), frame(vp8l(fit - 32 - half))}},
		{frames: []AnimFrame{frame(vp8l(half)), frame(vp8l(fit - 32 - half + 1))}, want: tooLarge},
		{frames: []AnimFrame{frame(vp8l(math.MaxUint32))}, want: tooLarge},
		// Sizes that add up to 2^64 and more: two chunks of 2^63 + 8 bytes.
		{frames: []AnimFrame{frame(vp8l(math.MaxInt)), frame(vp8l(math.MaxInt))}, want: tooLarge},
		{frames: []AnimFrame{frame(lossy[:])}, m: utils.Metadata{ICCProfile: vp8(math.MaxInt), EXIF: vp8(math.MaxInt), XMP: vp8(math.MaxInt)}, want: tooLarge},
		{frames: []AnimFrame{alph(math.MaxInt - 1), frame(vp8l(math.MaxInt - 1))}, want: tooLarge},
		// The size comes last. Frame 1 alone is past the limit, and
		// frame 2 is invalid.
		{frames: []AnimFrame{frame(vp8l(fit + 1)), odd}, want: "frame 2: odd frame offset"},
		{frames: []AnimFrame{frame(vp8l(math.MaxInt)), odd}, want: "frame 2: odd frame offset"},
		// The metadata alone is past the limit (36 + 8 + 2^32 bytes of
		// WEBP, VP8X, ANIM and EXIF), and so is every other check.
		{frames: []AnimFrame{long}, m: utils.Metadata{EXIF: vp8(math.MaxUint32)}, want: "frame 1: frame duration out of range"},
		{frames: []AnimFrame{odd}, m: utils.Metadata{ICCProfile: vp8(math.MaxInt)}, want: "frame 1: odd frame offset"},
		{frames: []AnimFrame{frame(lossy[:])}, m: utils.Metadata{XMP: vp8(math.MaxUint32)}, edit: func(a *Animation) { a.Width = 0 },
			want: "invalid canvas dimensions"},
		{frames: []AnimFrame{frame(lossy[:])}, m: utils.Metadata{XMP: vp8(math.MaxUint32)}, edit: func(a *Animation) { a.Width, a.Height = 65536, 65536 },
			want: "canvas too large"},
		{frames: []AnimFrame{frame(lossy[:])}, m: utils.Metadata{EXIF: vp8(math.MaxUint32)}, edit: func(a *Animation) { a.LoopCount = 65536 },
			want: "loop count out of range"},
		{m: utils.Metadata{EXIF: vp8(math.MaxUint32)}, want: "animation without frames"},
		// The metadata fills the file but for the frame, which is
		// invalid.
		{frames: []AnimFrame{long}, m: utils.Metadata{EXIF: vp8(fit)}, want: "frame 1: frame duration out of range"},
	} {
		a := &Animation{Width: 1, Height: 1, Frames: c.frames}
		if c.edit != nil {
			c.edit(a)
		}
		var sizes []int
		for _, f := range c.frames {
			sizes = append(sizes, len(f.ALPH), len(f.Image))
		}
		desc := fmt.Sprintf("canvas %dx%d loop %d, frames %v, metadata %d/%d/%d", a.Width, a.Height, a.LoopCount, sizes,
			len(c.m.ICCProfile), len(c.m.EXIF), len(c.m.XMP))
		// The terms add up as AnimationSize, saturated.
		sum := AnimationHeaderSize(&c.m)
		for i := range a.Frames {
			sum = satAdd(sum, AnimFrameChunkSize(&a.Frames[i]))
		}
		if c.want == "" && sum != maxRIFFPayload || c.want == tooLarge && sum <= maxRIFFPayload {
			t.Errorf("%s: AnimationHeaderSize and AnimFrameChunkSize add up to %d, limit %d", desc, sum, maxRIFFPayload)
		}
		n, err := AnimationSize(a, &c.m)
		if c.want == "" {
			if err != nil || uint64(n) != maxRIFFPayload+chunkHeaderSize {
				t.Errorf("AnimationSize(%s) = %d, %v; want %d", desc, n, err, maxRIFFPayload+chunkHeaderSize)
			}
			continue
		}
		want := "VP8_STATUS_INVALID_PARAM: " + c.want
		if err == nil || err.Error() != want || code(err) != utils.Vp8StatusInvalidParam || n != 0 {
			t.Errorf("AnimationSize(%s) = %d, %v; want %q", desc, n, err, want)
		}
		// The writer fails without reading what it is given: the
		// payloads past their memory must not be read.
		var w refuseWriter
		if err := WriteAnimation(context.Background(), &w, a, &c.m); err == nil || err.Error() != want || w.calls != 0 {
			t.Errorf("WriteAnimation(%s): %v after %d Write calls, want %q before any", desc, err, w.calls, want)
		}
	}
}

// refuseWriter counts its Write calls, and fails each of them without
// reading what it is given.
type refuseWriter struct{ calls int }

func (w *refuseWriter) Write(p []byte) (int, error) {
	w.calls++
	return 0, errors.New("refused")
}
