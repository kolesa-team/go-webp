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
	"image"
	"io"
	"math"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// lenWriter counts the bytes it is given, without reading them.
type lenWriter struct{ n uint64 }

func (w *lenWriter) Write(p []byte) (int, error) {
	w.n += uint64(len(p))
	return len(p), nil
}

// TestAnimationEncoderRIFFLimit checks that AddFrame keeps the file within
// animRIFFLimit as it goes (design §6.2): a frame, or a filler frame, that
// would take the animation past it fails with VP8_STATUS_OUT_OF_MEMORY,
// sticky, and changes nothing; an animation at the limit is kept and
// encoded, to a file of the largest size. The metadata counts. The limits
// are the platform's and the 32-bit one, which the test sets on 64-bit
// platforms. The frames' payloads are slices longer than their memory,
// returned by a hook on the frame encoder, of which nothing reads more
// than the header of the bitstream. (The race detector's pointer checks
// reject such slices, hence the build tag.)
func TestAnimationEncoderRIFFLimit(t *testing.T) {
	defer func(f func(*image.NRGBA, *Config, func() bool) (payload, error)) { animEncodeFrame = f }(animEncodeFrame)
	defer func(l uint64) { animRIFFLimit = l }(animRIFFLimit)
	o, _ := NewLosslessEncoderOptions(PresetDefault, 0)
	o.Metadata = &utils.Metadata{EXIF: []byte("Exif\x00\x00 exif data")}
	// Two 2x2 frames that differ everywhere: each is kept whole.
	fs := [2]*image.NRGBA{image.NewNRGBA(image.Rect(0, 0, 2, 2)), image.NewNRGBA(image.Rect(0, 0, 2, 2))}
	for i := range fs[0].Pix {
		fs[0].Pix[i], fs[1].Pix[i] = 0xff, byte(10*(i%4)+5)|3
	}
	// sizes are the lengths of the payloads that the next encodes give;
	// huge gives an image and an ALPH chunk of math.MaxInt bytes each,
	// whose chunks add up past 2^64 bytes.
	const huge = math.MaxUint64
	var sizes []uint64
	animEncodeFrame = func(img *image.NRGBA, c *Config, interrupt func() bool) (payload, error) {
		p, err := encodeFrame(img, c, interrupt)
		if err != nil {
			return p, err
		}
		if len(sizes) == 0 {
			t.Fatal("an encode the test did not expect")
		}
		mem := new([64]byte)
		if copy(mem[:], p.image()) != len(p.image()) {
			t.Fatalf("a payload of %d bytes", len(p.image()))
		}
		n := sizes[0]
		sizes = sizes[1:]
		if n == huge {
			return payload{buf: unsafe.Slice(&mem[0], math.MaxInt), alph: unsafe.Slice(&mem[0], math.MaxInt)}, nil
		}
		return payload{buf: unsafe.Slice(&mem[0], n)}, nil
	}
	// frameBytes is the size of the ANMF chunk of a payload of n bytes.
	frameBytes := func(n uint64) uint64 { return 8 + 16 + 8 + (n+1)&^1 }
	const filler = 8 + 16 + 8 + 8 // ANMF with the 8-byte VP8L payload

	limits := []uint64{animRIFFLimit}
	if animRIFFLimit != 1<<31-1<<16 {
		limits = append(limits, 1<<31-1<<16)
	}
	for _, limit := range limits {
		animRIFFLimit = limit
		name := "limit " + strconv.FormatUint(limit, 10)
		newEncoder := func() *AnimationEncoder {
			e, err := NewAnimationEncoder(2, 2, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(e.Release)
			return e
		}
		add := func(e *AnimationEncoder, i int, d time.Duration, size ...uint64) error {
			sizes = size
			err := e.AddFrame(fs[i], d)
			if len(sizes) != 0 {
				t.Fatalf("%s: %d encodes, want %d", name, len(size)-len(sizes), len(size))
			}
			return err
		}
		wantTooLarge := func(what string, e *AnimationEncoder, err error, frames int, riff uint64) {
			t.Helper()
			want := "encoder: frame " + strconv.Itoa(e.added) + ": VP8_STATUS_OUT_OF_MEMORY: animation too large (its file would exceed " +
				strconv.FormatUint(limit+8, 10) + " bytes)"
			if code, ok := status.Lookup(err); err == nil || err.Error() != want || !ok || code != utils.Vp8StatusOutOfMemory {
				t.Fatalf("%s, %s: %v, want %q", name, what, err, want)
			}
			if len(e.frames) != frames || e.riff != riff {
				t.Errorf("%s, %s: %d frames of %d bytes after the error, want %d of %d", name, what, len(e.frames), e.riff, frames, riff)
			}
			// Sticky, without another encode.
			if err2 := add(e, 0, time.Millisecond); err2 != err {
				t.Errorf("%s, %s: AddFrame after the error: %v", name, what, err2)
			}
			if err2 := e.Encode(io.Discard); err2 != err {
				t.Errorf("%s, %s: Encode after the error: %v", name, what, err2)
			}
		}
		wantFile := func(what string, e *AnimationEncoder, frames int) {
			t.Helper()
			if len(e.frames) != frames || e.riff != limit {
				t.Fatalf("%s, %s: %d frames of %d bytes, want %d of %d", name, what, len(e.frames), e.riff, frames, limit)
			}
			checkAnimSize(t, e)
			var w lenWriter
			if err := e.Encode(&w); err != nil || w.n != limit+8 {
				t.Errorf("%s, %s: Encode wrote %d bytes, %v; want %d", name, what, w.n, err, limit+8)
			}
		}

		head := newEncoder().riff
		n1 := (limit / 2) &^ 1
		n2 := limit - head - frameBytes(n1) - frameBytes(0) // fills the file
		for _, c := range []struct {
			name string
			last uint64 // the second frame's payload
		}{
			{"at the limit", n2},
			// The smallest excess: chunks are padded to even sizes.
			{"2 bytes past it", n2 + 1},
			// A size check that adds the frame's size to the file's
			// before it compares wraps around here.
			{"chunks past 2^64 bytes", huge},
		} {
			e := newEncoder()
			if err := add(e, 0, time.Millisecond, n1); err != nil {
				t.Fatalf("%s, %s: first frame: %v", name, c.name, err)
			}
			err := add(e, 1, time.Millisecond, c.last)
			if c.last == n2 {
				if err != nil {
					t.Fatalf("%s, %s: %v", name, c.name, err)
				}
				// Not a byte more, nor a filler.
				err := add(e, 0, time.Millisecond, 0)
				wantTooLarge("a frame after a full file", e, err, 2, limit)
				e = newEncoder()
				add(e, 0, time.Millisecond, n1)
				add(e, 1, time.Millisecond, c.last)
				wantFile(c.name, e, 2)
				continue
			}
			wantTooLarge(c.name, e, err, 1, head+frameBytes(n1))
		}

		// A filler frame (16777215 ms + 1 ms) that fills the file, and one
		// past it.
		for _, room := range []uint64{filler, filler - 2} {
			e := newEncoder()
			add(e, 0, time.Millisecond, n1)
			if err := add(e, 1, maxFrameDuration*time.Millisecond, n2-room); err != nil {
				t.Fatal(err)
			}
			err := add(e, 1, time.Millisecond)
			if room == filler {
				if err != nil {
					t.Fatalf("%s, filler at the limit: %v", name, err)
				}
				wantFile("filler at the limit", e, 3)
				continue
			}
			wantTooLarge("filler past the limit", e, err, 2, limit-room)
			if d := e.frames[1].Duration; d != maxFrameDuration {
				t.Errorf("%s, filler past the limit: the last frame lasts %d ms, want %d", name, d, maxFrameDuration)
			}
		}
	}
}
