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
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// animFuzzLimits are the limits of FuzzAnimDecode, those of libwebp
// 1.6.0's fuzzers (tests/fuzzer/fuzz_utils.h): a canvas of at most
// kFuzzPxLimit = 2^20 pixels, and 4 times that composited in all.
// MaxFrames keeps its default (1<<16), so that the whole frame table is
// walked: a small one would stop most animations in the demuxer.
var animFuzzLimits = Limits{MaxPixels: 1 << 20, MaxTotalPixels: 4 << 20}

// animFuzzFrames is the most frames FuzzAnimDecode decodes of a file:
// kFuzzFrameLimit, the GetNext calls of libwebp's animation_api_fuzzer.
const animFuzzFrames = 3

// FuzzAnimDecode decodes arbitrary files through the public API, as
// libwebp's animation_api_fuzzer does: Animation over NewDecoderBytes, with
// codec options and a Crop, Scale and Flip taken from its arguments (as in
// FuzzDecode) and the limits animFuzzLimits, then Next up to
// animFuzzFrames times. It must never panic or hang, and (checkAnimFuzz):
//   - every error carries a status code, and a *LimitError names a limit
//     that the file exceeds, with the limit set as its Max;
//   - what is accepted stays inside the limits: the canvas, the number of
//     frames, the frames times the larger of the canvas and the output;
//   - each frame has the size of Info, its FrameInfo the index and start
//     that follow the frames before it and a rectangle inside the canvas;
//     io.EOF comes after FrameCount frames, and an error, of the frame
//     where it happened, comes again from the next call;
//   - NewAnimationDecoder over a stream of small reads gives the same
//     errors, Info, Metadata and frames;
//   - when Animation accepts the file, Decode with the same options gives
//     the first frame, or fails with the code of its error (K3); when it
//     refuses a still picture, Decode refuses it with the same error (the
//     options here never have an incomplete Crop or Scale, which only
//     Animation refuses).
//
// The seeds are the files of the package's tests (the animated fixtures
// also with options), the rows of the demuxer's verdict table
// (internal/container/testdata/demux), the 84-byte and 844-byte bombs
// (refused by MaxPixels under these limits), the canvas of the largest
// size the limits accept, with 2 frames and with 5 frames that cover it
// (refused by MaxTotalPixels), the variants of the poster tests, and a
// lossy still picture 13 pixels wide with a Crop of 1x1 at (13, 0), past
// its edge until Decode rounds the corner down to 12.
func FuzzAnimDecode(f *testing.F) {
	variants := 0
	for _, g := range []struct {
		glob    string
		options bool // each file also with Flip, threads, dithering, Crop and Scale
	}{
		{filepath.Join(animDir, "*.webp"), true},
		{"../test_data/images/*.webp", false},
		{"testdata/*.webp", false},
		{"../internal/container/testdata/*.webp", false},
		{"../internal/container/testdata/demux/*.webp", false},
	} {
		names, _ := filepath.Glob(g.glob)
		if len(names) == 0 {
			f.Fatalf("no seeds in %s", g.glob)
		}
		for _, name := range names {
			data, err := os.ReadFile(name)
			if err != nil {
				f.Fatal(err)
			}
			if len(data) > 16<<10 {
				continue // see FuzzNewDecoderBytes
			}
			f.Add(data, uint8(0), uint16(0), uint16(0))
			if g.options {
				f.Add(data, uint8(0xfd), uint16(0x9a31), uint16(0x2f40))
				variants++
			}
		}
	}
	if variants == 0 {
		f.Fatalf("no seed with options in %s", animDir)
	}
	f.Add(animFuzzLimitSeed(f, animBomb(65536, 65535), LimitPixels), uint8(0), uint16(0), uint16(0))
	f.Add(animFuzzLimitSeed(f, animBomb844(f), LimitPixels), uint8(0), uint16(0), uint16(0))
	tiny := riffChunk("VP8L", vp8lSolid(3, 2))
	f.Add(animFile(1024, 1024, animFrame{1000, 1000, 3, 2, tiny}, animFrame{0, 0, 3, 2, tiny}), uint8(8), uint16(0), uint16(0))
	whole := animFrame{0, 0, 1024, 1024, riffChunk("VP8L", vp8lClear(1024, 1024))}
	f.Add(animFuzzLimitSeed(f, animFile(1024, 1024, whole, whole, whole, whole, whole), LimitTotalPixels), uint8(0), uint16(0), uint16(0))
	for _, a := range animParseRefused(3, 2) {
		f.Add(a.data, uint8(0), uint16(0), uint16(0))
	}
	for _, v := range posterVariants(f) {
		f.Add(v.data, uint8(0), uint16(0), uint16(0))
	}
	gray := image.NewNRGBA(image.Rect(0, 0, 13, 9))
	for i := range gray.Pix {
		gray.Pix[i] = byte(i * 7)
		if i%4 == 3 {
			gray.Pix[i] = 255
		}
	}
	f.Add(riffFile(posterFrameChunks(f, gray, false)), uint8(0), uint16(0x000d), uint16(0))
	f.Fuzz(func(t *testing.T, data []byte, flags uint8, crop, scale uint16) {
		o := &Options{
			BypassFiltering:        flags&1 != 0,
			NoFancyUpsampling:      flags&2 != 0,
			UseThreads:             flags&4 != 0,
			Flip:                   flags&8 != 0,
			DitheringStrength:      int(flags>>4) * 7,
			AlphaDitheringStrength: int(flags>>4) * 7,
			Limits:                 animFuzzLimits,
		}
		if crop != 0 {
			o.Crop = image.Rectangle{
				Min: image.Pt(int(crop&0xf), int(crop>>4&0xf)),
				Max: image.Pt(int(crop>>8&0xf)+1, int(crop>>12)+1),
			}
		}
		if scale != 0 {
			o.Scale = image.Rectangle{Max: image.Pt(int(scale&0xff)+1, int(scale>>8)+1)}
		}
		d, err := NewDecoderBytes(data, nil)
		var a *AnimationDecoder
		if err == nil {
			a, err = d.Animation(o)
		}
		got, first, firstErr := checkAnimFuzz(t, a, err, o)
		sa, serr := NewAnimationDecoder(pieces(data), o)
		if want, _, _ := checkAnimFuzz(t, sa, serr, o); got != want {
			t.Fatalf("over NewDecoderBytes: %s\nover a stream: %s", got, want)
		}
		if err != nil {
			if d != nil && !d.GetFeatures().HasAnimation {
				if _, derr := newDec(t, data, o).Decode(); derr == nil || derr.Error() != err.Error() {
					t.Fatalf("Animation refuses the still picture with %v, Decode: %v", err, derr)
				}
			}
			return
		}
		img, derr := newDec(t, data, o).Decode()
		switch {
		case firstErr != nil:
			if derr == nil || status.CodeOf(derr) != status.CodeOf(firstErr) {
				t.Fatalf("the first frame fails with %v, Decode: %v", firstErr, derr)
			}
		case derr != nil:
			t.Fatalf("Decode: %v; the first frame decodes", derr)
		default:
			if p := img.(*image.NRGBA); p.Rect != first.Rect || !bytes.Equal(p.Pix[:len(first.Pix)], first.Pix) {
				t.Fatalf("Decode's image (%v) is not the first frame (%v)", p.Rect, first.Rect)
			}
		}
	})
}

// animFuzzLimitSeed returns data, a seed of FuzzAnimDecode, after
// checking that Animation and NewAnimationDecoder refuse it under
// animFuzzLimits with a *LimitError for the limit want: the seeds, which
// go test runs, must reach the checks of checkAnimFuzzError for MaxPixels
// and for MaxTotalPixels (MaxFrames needs more than 64K frames, too large
// a seed).
func animFuzzLimitSeed(f *testing.F, data []byte, want Limit) []byte {
	f.Helper()
	o := &Options{Limits: animFuzzLimits}
	d, err := NewDecoderBytes(data, nil)
	if err != nil {
		f.Fatal(err)
	}
	_, err = d.Animation(o)
	_, serr := NewAnimationDecoder(bytes.NewReader(data), o)
	for _, err := range []error{err, serr} {
		if le, ok := errors.AsType[*LimitError](err); !ok || le.Limit != want {
			f.Fatalf("a seed for %s: %v", want, err)
		}
	}
	return data
}

// checkAnimFuzz checks a and err, from Animation or NewAnimationDecoder
// with o, as FuzzAnimDecode says, decoding at most animFuzzFrames frames.
// It returns what they give (as animOutcome writes it), a copy of the
// first frame and the error of the first Next.
func checkAnimFuzz(t *testing.T, a *AnimationDecoder, err error, o *Options) (string, *image.NRGBA, error) {
	t.Helper()
	if err != nil {
		if a != nil {
			t.Fatalf("an AnimationDecoder with the error %v", err)
		}
		checkAnimFuzzError(t, err, o)
		return animOutcome(nil, err, 0), nil, err
	}
	defer a.Release()
	info := a.Info()
	lim := o.Limits.Effective()
	canvas := int64(info.CanvasWidth) * int64(info.CanvasHeight)
	out := int64(info.Width) * int64(info.Height)
	switch {
	case info.Width <= 0 || info.Height <= 0 || canvas <= 0 || info.FrameCount < 1:
		t.Fatalf("Info %+v", info)
	case canvas > lim.MaxPixels:
		t.Fatalf("Info %+v: a canvas above MaxPixels %d", info, lim.MaxPixels)
	case info.FrameCount > lim.MaxFrames:
		t.Fatalf("Info %+v: more frames than MaxFrames %d", info, lim.MaxFrames)
	case a.comp != nil && int64(info.FrameCount)*max(canvas, out) > lim.MaxTotalPixels:
		t.Fatalf("Info %+v: more pixels than MaxTotalPixels %d", info, lim.MaxTotalPixels)
	case a.comp == nil && info.FrameCount != 1:
		t.Fatalf("Info %+v of a still picture", info)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%+v %+v", info, a.Metadata())
	var first *image.NRGBA
	var firstErr error
	var start time.Duration
	calls := animFuzzFrames
	if info.FrameCount <= animFuzzFrames {
		calls = info.FrameCount + 1 // and io.EOF
	}
	for k := range calls {
		img, fi, err := a.Next()
		if err != nil {
			if k == 0 {
				firstErr = err
			}
			if img != nil || fi != (FrameInfo{}) {
				t.Fatalf("frame %d: an image or a FrameInfo with %v", k, err)
			}
			if _, _, again := a.Next(); again != err {
				t.Fatalf("frame %d: Next after %v: %v", k, err, again)
			}
			if err == io.EOF {
				if k != info.FrameCount {
					t.Fatalf("io.EOF after %d of %d frames", k, info.FrameCount)
				}
			} else {
				checkAnimFuzzError(t, err, o)
				if prefix := fmt.Sprintf("decoder: frame %d: ", k); !strings.HasPrefix(err.Error(), prefix) {
					t.Fatalf("frame %d: %v, want an error that starts with %q", k, err, prefix)
				}
			}
			fmt.Fprintf(&b, " %q", err)
			break
		}
		if k >= info.FrameCount {
			t.Fatalf("frame %d of %d", k, info.FrameCount)
		}
		if img.Rect != image.Rect(0, 0, info.Width, info.Height) || img.Stride != 4*info.Width {
			t.Fatalf("frame %d: bounds %v stride %d; Info %+v", k, img.Rect, img.Stride, info)
		}
		if fi.Index != k || fi.Start != start || fi.Duration < 0 || fi.Rect.Empty() ||
			!fi.Rect.In(image.Rect(0, 0, info.CanvasWidth, info.CanvasHeight)) {
			t.Fatalf("frame %d: %+v after %v; Info %+v", k, fi, start, info)
		}
		start += fi.Duration
		pix := img.Pix[:4*info.Width*info.Height]
		if k == 0 {
			first = &image.NRGBA{Pix: bytes.Clone(pix), Stride: img.Stride, Rect: img.Rect}
		}
		fmt.Fprintf(&b, " %+v %s", fi, animSHA256(pix))
	}
	return b.String(), first, firstErr
}

// checkAnimFuzzError requires err, an error of Animation or Next with o, to
// carry a status code, and a *LimitError to name a limit of o exceeded,
// with that limit as its Max.
func checkAnimFuzzError(t *testing.T, err error, o *Options) {
	t.Helper()
	if code, ok := StatusCode(err); !ok || code == utils.Vp8StatusOk {
		t.Fatalf("%v: no status code", err)
	}
	if !errors.Is(err, ErrLimitExceeded) {
		return
	}
	le, ok := errors.AsType[*LimitError](err)
	if !ok {
		t.Fatalf("%v: ErrLimitExceeded without a *LimitError", err)
	}
	lim := o.Limits.Effective()
	max := map[Limit]int64{LimitPixels: lim.MaxPixels, LimitFrames: int64(lim.MaxFrames), LimitTotalPixels: lim.MaxTotalPixels}[le.Limit]
	if le.Max != max || le.Value <= le.Max {
		t.Fatalf("%v: %+v, with the limit at %d", err, *le, max)
	}
}
