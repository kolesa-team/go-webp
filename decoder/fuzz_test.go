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
	"image"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// FuzzDecode feeds arbitrary files and options through the public decoder:
// it must never panic or hang, whatever the input. Without Crop and Scale,
// a decoded picture has the size GetFeatures (and so DecodeConfig) reports
// (K4), and the poster of an animation is refused exactly when libwebp's
// demuxer refuses the file (with its code) or frame 1 alone fails to
// decode. A large canvas, like a large still picture, must cost little
// through a 16x16 crop.
func FuzzDecode(f *testing.F) {
	files, _ := filepath.Glob("../test_data/images/*.webp")
	files = append(files, "testdata/alpha_bomb_vp8_truncated.webp", "testdata/alpha_truncated_both.webp")
	anim, _ := filepath.Glob(filepath.Join(animDir, "*.webp"))
	if len(anim) == 0 {
		f.Fatalf("no animated fixtures in %s", animDir)
	}
	files = append(append(files, anim...), "../internal/container/testdata/anim.webp")
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil || len(data) > 100<<10 {
			continue
		}
		f.Add(data, uint8(0), uint16(0), uint16(0))
		f.Add(data, uint8(0xff), uint16(0x1234), uint16(0x0505))
	}
	// Animations that container.Parse refuses after VP8X: the canvas
	// limit must come first.
	for _, a := range animParseRefused(3, 2) {
		f.Add(a.data, uint8(0), uint16(0), uint16(0))
	}
	for _, v := range posterVariants(f) {
		f.Add(v.data, uint8(0), uint16(0), uint16(0))
	}
	// Large canvases with a small frame 1, at the origin and far from it.
	tiny := riffChunk("VP8L", vp8lSolid(3, 2))
	f.Add(animFile(4096, 2048, animFrame{0, 0, 3, 2, tiny}), uint8(0), uint16(0), uint16(0))
	f.Add(animFile(8192, 8192, animFrame{8000, 6000, 3, 2, tiny}, animFrame{0, 0, 3, 2, tiny}), uint8(8), uint16(0), uint16(0))
	f.Fuzz(func(t *testing.T, data []byte, flags uint8, crop, scale uint16) {
		o := &Options{
			BypassFiltering:        flags&1 != 0,
			NoFancyUpsampling:      flags&2 != 0,
			UseThreads:             flags&4 != 0,
			Flip:                   flags&8 != 0,
			DitheringStrength:      int(flags>>4) * 7,
			AlphaDitheringStrength: int(flags>>4) * 7,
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
		d, err := NewDecoder(bytes.NewReader(data), o)
		if err != nil {
			return
		}
		feat := d.GetFeatures()
		if px := uint64(feat.Width) * uint64(feat.Height); px > 1<<22 {
			// Large declared frames: only decode a small window (to keep the
			// fuzzer fast) and check that nothing proportional to the full
			// RGBA frame is allocated. The alpha plane (1 byte per pixel)
			// and lossless transform sub-images (< 1 byte per pixel) are
			// legitimately sized by the declared dimensions.
			o.Crop = image.Rectangle{Max: image.Pt(16, 16)}
			o.Scale = image.Rectangle{}
			o.Flip = false
			d, err := NewDecoder(bytes.NewReader(data), o)
			if err != nil {
				return
			}
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			start := time.Now()
			_, _ = d.Decode()
			elapsed := time.Since(start)
			runtime.ReadMemStats(&m1)
			// Only the rows down to the window are decoded, so neither the
			// alpha plane nor the pixels below the window may cost time
			// or memory; the lossless transform and entropy sub-images
			// (at most 3/4 byte per pixel) are sized by the declared
			// dimensions.
			if a, limit := m1.TotalAlloc-m0.TotalAlloc, 64<<20+px; a > limit {
				t.Fatalf("%dx%d frame: decoding a 16x16 window allocated %d bytes (limit %d)", feat.Width, feat.Height, a, limit)
			}
			if elapsed > 5*time.Second {
				t.Fatalf("%dx%d frame: decoding a 16x16 window took %v", feat.Width, feat.Height, elapsed)
			}
			return
		}
		img, err := d.Decode()
		if err == nil && img.Bounds().Empty() {
			t.Fatal("empty image without error")
		}
		if crop == 0 && scale == 0 {
			if err == nil && img.Bounds() != image.Rect(0, 0, feat.Width, feat.Height) {
				t.Fatalf("Decode bounds %v, GetFeatures %dx%d", img.Bounds(), feat.Width, feat.Height)
			}
			if feat.HasAnimation {
				checkPosterVerdict(t, data, o, img, err)
			}
		}

		// MaxPixels at the area of the input changes nothing; one pixel
		// lower gives a *LimitError (K4). The one exception is a truncated
		// still picture: its headers, checked before the limit, keep
		// VP8_STATUS_NOT_ENOUGH_DATA. The canvas of an animation is
		// checked before the rest of the file is parsed.
		if area := int64(feat.Width) * int64(feat.Height); area > 1 {
			lo := *o
			lo.Limits = Limits{MaxPixels: area}
			img2, err2 := newDec(t, data, &lo).Decode()
			if errText(err) != errText(err2) || err == nil && !bytes.Equal(img.(*image.NRGBA).Pix, img2.(*image.NRGBA).Pix) {
				t.Fatalf("MaxPixels at the area: %v, without limit: %v", err2, err)
			}
			lo.Limits.MaxPixels = area - 1
			_, err2 = newDec(t, data, &lo).Decode()
			if le, ok := errors.AsType[*LimitError](err2); ok {
				if *le != (LimitError{LimitPixels, area, area - 1}) {
					t.Fatalf("MaxPixels below the area: %+v", *le)
				}
			} else if code, _ := StatusCode(err2); feat.HasAnimation || code != utils.Vp8StatusNotEnoughData || errText(err) != errText(err2) {
				t.Fatalf("MaxPixels below the area: %v, without limit: %v", err2, err)
			}
		}

		// DecodeInto a dirty buffer that is just large enough must give the
		// same pixels (every output byte is written) and the same error.
		n := 64
		if err == nil {
			n = len(img.(*image.NRGBA).Pix)
		}
		dst := dirty(n)
		got, err2 := newDec(t, data, o).DecodeInto(dst)
		switch {
		case (err == nil) != (err2 == nil):
			t.Fatalf("Decode: %v, DecodeInto: %v", err, err2)
		case err != nil && err.Error() != err2.Error():
			t.Fatalf("Decode: %v, DecodeInto: %v", err, err2)
		case err == nil && !bytes.Equal(img.(*image.NRGBA).Pix, got.Pix):
			t.Fatal("DecodeInto pixels differ from Decode")
		}

		// The Y'CbCr output must not panic either.
		if ycc, err := newDec(t, data, o).DecodeNYCbCrA(); err == nil && ycc.Rect.Empty() {
			t.Fatal("empty Y'CbCr image without error")
		}
	})
}

// checkPosterVerdict checks the poster img, err of the animation data,
// decoded with o (without Crop and Scale) under the default limits: it is
// refused exactly when libwebp's demuxer refuses data, with the same code,
// or when frame 1, decoded as a still picture with the codec options of o,
// fails.
func checkPosterVerdict(t *testing.T, data []byte, o *Options, img image.Image, err error) {
	t.Helper()
	dm, derr := container.DemuxFirst(data, nil)
	if derr != nil {
		if code, _ := StatusCode(err); code != status.CodeOf(derr) {
			t.Fatalf("the demuxer refuses the file (%v), the poster: %v", derr, err)
		}
		return
	}
	fd, ferr := NewDecoderBytes(dm.First.Fragment, &Options{NoFancyUpsampling: o.NoFancyUpsampling, BypassFiltering: o.BypassFiltering})
	if ferr == nil {
		_, ferr = fd.Decode()
	}
	switch {
	case ferr != nil && err == nil:
		t.Fatalf("frame 1 fails alone (%v), the poster does not (%v)", ferr, img.Bounds())
	case ferr == nil && err != nil:
		t.Fatalf("frame 1 decodes alone, the poster fails: %v", err)
	}
}

// errText is the text of err, "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// FuzzNewDecoderStream reads arbitrary inputs as streams of pieces of
// arbitrary sizes, which end with io.EOF or io.ErrUnexpectedEOF: NewDecoder,
// which stops reading at a broken header, must return what reading all of
// the input returns, unless the reader would have failed after that point.
// Whether it stops depends only on the headers and on where the Reads end,
// so the seeds are the first 2 KiB of the files: the fuzzer minimizes each
// new input for up to a minute, in a number of runs that grows with the
// square of its length, and from whole files it ran almost nothing else.
// TestNewDecoderStopsEarly reads the files whole. The animated fixtures
// are seeds too, the crafted ones among them, for the headers of
// animations: VP8X with the animation flag, ANIM and ANMF.
func FuzzNewDecoderStream(f *testing.F) {
	files, _ := filepath.Glob("../test_data/images/*.webp")
	more, _ := filepath.Glob("../internal/container/testdata/*.webp")
	anim, _ := filepath.Glob(filepath.Join(animDir, "*.webp"))
	if len(anim) == 0 {
		f.Fatalf("no animated fixtures in %s", animDir)
	}
	files = append(append(files, more...), anim...)
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		data = data[:min(len(data), 2<<10)]
		f.Add(data, uint64(0), uint16(1), false)
		f.Add(data, uint64(1), uint16(700), true)
	}
	jpg, err := os.ReadFile("../test_data/images/logo.jpg")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(jpg[:1000], uint64(2), uint16(5), false)
	f.Add([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), uint64(3), uint16(3), false)
	f.Add([]byte("RIFF\x10\x00\x00"), uint64(4), uint16(2), true)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64, chunk uint16, unexpectedEOF bool) {
		var r io.Reader = &chunkReader{r: bytes.NewReader(data), rnd: rand.New(rand.NewPCG(seed, 2)), max: 1 + int(chunk)}
		sr := streamReader{kind: "fuzz"}
		if unexpectedEOF {
			sr.fail = &failReader{r: r, err: io.ErrUnexpectedEOF}
			r = sr.fail
		}
		sr.count = &countReader{r: r}
		d, err := NewDecoder(sr.count, nil)
		if diff := newStreamWant(data).diff(sr, d, err); diff != "" {
			t.Fatal(diff)
		}
		if n := sr.count.n; n > len(data) || (err == nil && n != len(data)) {
			t.Fatalf("read %d of %d bytes (error %v)", n, len(data), err)
		}
	})
}

// FuzzNewDecoderBytes decodes arbitrary inputs through NewDecoderBytes,
// which does not copy them, and through NewDecoder: both must return the
// same error, or the same features and then the same pixels or errors from
// Decode, DecodeInto and DecodeNYCbCrA, and from Animation the same as
// NewAnimationDecoder over a stream; and the input must be unchanged
// afterwards, up to its capacity. The seeds include every kind of ALPH
// chunk (an unfiltered raw one is used in place as the alpha plane), and
// leave out the files above 16 KiB, whose minimization would take most of
// the fuzzing time (see FuzzNewDecoderStream); TestNewDecoderBytesDecode
// decodes them.
func FuzzNewDecoderBytes(f *testing.F) {
	files, _ := filepath.Glob("../test_data/images/*.webp")
	more, _ := filepath.Glob("../internal/container/testdata/*.webp")
	files = append(files, more...)
	more, _ = filepath.Glob("testdata/*.webp")
	files = append(files, more...)
	more, _ = filepath.Glob(filepath.Join(animDir, "*.webp"))
	if len(more) == 0 {
		f.Fatalf("no animated fixtures in %s", animDir)
	}
	files = append(files, more...)
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil || len(data) > 16<<10 {
			continue
		}
		f.Add(data, uint8(0))
	}
	for _, data := range alphaFiles(f, 33, 17) {
		f.Add(data, uint8(0))
		f.Add(data, uint8(0xf7))
	}
	f.Fuzz(func(t *testing.T, data []byte, flags uint8) {
		o := &Options{
			UseThreads:             flags&1 != 0,
			Flip:                   flags&2 != 0,
			NoFancyUpsampling:      flags&4 != 0,
			AlphaDitheringStrength: int(flags>>4) * 7,
		}
		in := withSpare(data)
		orig := bytes.Clone(in[:cap(in)])
		want, wantErr := NewDecoder(bytes.NewReader(data), o)
		d, err := NewDecoderBytes(in, o)
		if diff := sameResult(d, err, want, wantErr); diff != "" {
			t.Fatal(diff)
		}
		if err != nil {
			return
		}
		if feat := d.GetFeatures(); uint64(feat.Width)*uint64(feat.Height) > 1<<22 {
			// Large declared frames: decode a 16x16 window only, as in
			// FuzzDecode, without alpha dithering, which needs the whole
			// alpha plane.
			o.Crop = image.Rectangle{Max: image.Pt(16, 16)}
			o.AlphaDitheringStrength = 0
			want = newDec(t, data, o)
			if d, err = NewDecoderBytes(in, o); err != nil {
				t.Fatal(err)
			}
		}
		if diff := decodeEach(d).diff(decodeEach(want)); diff != "" {
			t.Fatal(diff)
		}
		// Animation over the borrowed input: as over a stream, for the
		// first 64 frames of a canvas up to 1M pixels.
		a, err := d.Animation(nil)
		wantA, wantErr := NewAnimationDecoder(bytes.NewReader(data), o)
		if got, want := animOutcome(a, err, 64), animOutcome(wantA, wantErr, 64); got != want {
			t.Fatalf("Animation: %s, over a stream: %s", got, want)
		}
		if !bytes.Equal(in[:cap(in)], orig) {
			t.Fatal("the decode changed its input")
		}
	})
}
