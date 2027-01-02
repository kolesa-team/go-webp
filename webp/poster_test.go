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

package webp

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"path/filepath"
	"testing"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestDecodePoster checks the poster of an animated file through the
// functions of package webp and image.Decode: each returns what
// decoder.Decoder.Decode returns (the poster or the same error), from a
// reader of known size and from a stream. decoder.TestDecodePoster checks
// the posters themselves against libwebp's WebPAnimDecoder.
func TestDecodePoster(t *testing.T) {
	files, _ := filepath.Glob("../decoder/testdata/anim/*.webp")
	if len(files) == 0 {
		t.Fatal("no animated fixtures in ../decoder/testdata/anim")
	}
	files = append(files, "../internal/container/testdata/anim.webp")
	posters := 0
	for _, name := range files {
		data := readPath(t, name)
		base := filepath.Base(name)
		d, err := decoder.NewDecoderBytes(data, nil)
		if err != nil {
			t.Fatalf("%s: %v", base, err)
		}
		want, wantErr := d.Decode()
		if wantErr == nil && d.GetFeatures().HasAnimation {
			posters++
		}
		same := func(how string, img image.Image, err error) {
			t.Helper()
			switch {
			case (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error():
				t.Errorf("%s %s: %v, want %v", base, how, err, wantErr)
			case err != nil:
			case img.Bounds() != want.Bounds() || !bytes.Equal(img.(*image.NRGBA).Pix, want.(*image.NRGBA).Pix):
				t.Errorf("%s %s: %v, pixels differ from decoder.Decode (%v)", base, how, img.Bounds(), want.Bounds())
			}
		}
		for kind, r := range map[string]func() io.Reader{
			"known size": func() io.Reader { return bytes.NewReader(data) },
			"stream":     func() io.Reader { return newStream(data) },
		} {
			img, err := Decode(r(), nil)
			same("Decode, "+kind, img, err)
			img, err = DecodeContext(context.Background(), r(), nil)
			same("DecodeContext, "+kind, img, err)
			dst := &image.NRGBA{Pix: bytes.Repeat([]byte{0xa5}, 1<<16)}
			into, err := DecodeInto(r(), dst, nil)
			same("DecodeInto, "+kind, into, err)
			if err == nil && into != dst {
				t.Errorf("%s DecodeInto, %s: dst not reused", base, kind)
			}
			dst = &image.NRGBA{Pix: bytes.Repeat([]byte{0x5a}, 1<<16)}
			into, err = DecodeIntoContext(context.Background(), r(), dst, nil)
			same("DecodeIntoContext, "+kind, into, err)
		}
		img, format, err := image.Decode(bytes.NewReader(data))
		same("image.Decode", img, err)
		if err == nil && format != "webp" {
			t.Errorf("%s: image.Decode format %q", base, format)
		}
	}
	if posters < 20 {
		t.Errorf("%d posters decoded, want the 20 or more accepted animations", posters)
	}
}

// TestDecodePosterCancel cancels webp.DecodeIntoContext on a poster at
// each of its checks of the context, through a context cancelled at its
// n-th check: before the call it returns ctx.Err() itself, then the
// error of a cancelled decode (VP8_STATUS_USER_ABORT, errors.Is
// context.Canceled), with the fields of a warm dst unchanged.
func TestDecodePosterCancel(t *testing.T) {
	data := readPath(t, "../decoder/testdata/anim/mux_wide_lossy.webp")
	want, err := Decode(bytes.NewReader(data), nil)
	if err != nil {
		t.Fatal(err)
	}
	// The checks before the poster: those of newDecoderContext alone.
	const many = 1 << 30
	rc := newCountdown(many)
	if _, err := newDecoderContext(rc, bytes.NewReader(data), nil); err != nil {
		t.Fatal(err)
	}
	read := int(many - rc.n.Load())
	aborted := 0
	for n := int64(0); ; n++ {
		dst := &image.NRGBA{Pix: bytes.Repeat([]byte{0xa5}, 1<<16), Stride: 3, Rect: image.Rect(1, 2, 3, 4)}
		before := *dst
		ctx := newCountdown(n)
		img, err := DecodeIntoContext(ctx, bytes.NewReader(data), dst, nil)
		if err == nil {
			if !bytes.Equal(img.Pix, want.(*image.NRGBA).Pix) {
				t.Fatalf("check %d: not the poster", n)
			}
			break
		}
		code, _ := StatusCode(err)
		switch {
		case n == 0 && err != context.Canceled:
			t.Fatalf("done before the call: %v, want ctx.Err() itself", err)
		case n > 0 && (code != utils.Vp8StatusUserAbort || !errors.Is(err, context.Canceled)):
			t.Fatalf("cancelled at check %d: %v", n, err)
		case img != nil || dst.Rect != before.Rect || dst.Stride != before.Stride || len(dst.Pix) != len(before.Pix):
			t.Fatalf("cancelled at check %d: dst changed", n)
		}
		if n > 0 {
			aborted++
		}
	}
	// All checks but the one before the call: those of the read, and 8 of
	// the poster: its start, after the allocation, 2 while it clears the
	// 96 rows of the 160x96 output in dst (every 64 rows) and 4 batches of
	// the 64 rows of frame 1 (the 2 ANMF chunks take no check).
	if want := read - 1 + 8; aborted != want {
		t.Errorf("%d checks of the context after the first, want %d (%d while reading)", aborted, want, read)
	}
}

// TestContractK4Bounds checks contract K4 on the whole corpus (the still
// goldens, the files of the decoders' tests and the animated fixtures):
// for every input that Decode accepts, DecodeConfig (from a reader of
// known size and from a stream), image.DecodeConfig and GetFeatures report
// the bounds of Decode without Crop and Scale, the canvas of an animation.
// FuzzDecode checks the same of every input it accepts, and the limits
// part of K4 is TestContractK10Limits's.
func TestContractK4Bounds(t *testing.T) {
	var files []string
	for _, pattern := range []string{
		"../test_data/images/*.webp", "../decoder/testdata/*.webp", "../decoder/testdata/anim/*.webp",
		"../internal/container/testdata/*.webp", "../internal/vp8/testdata/*.webp", "../internal/vp8l/testdata/*/*.webp",
	} {
		m, _ := filepath.Glob(pattern)
		if len(m) == 0 {
			t.Fatalf("no files match %s", pattern)
		}
		files = append(files, m...)
	}
	decoded, animated := 0, 0
	for _, name := range files {
		data := readPath(t, name)
		if f, err := GetFeatures(bytes.NewReader(data)); err != nil || testing.Short() && f.Width*f.Height > 1<<20 {
			continue
		}
		img, err := Decode(bytes.NewReader(data), nil)
		if err != nil {
			continue
		}
		decoded++
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		if img.Bounds().Min != (image.Point{}) {
			t.Errorf("%s: Decode bounds %v", name, img.Bounds())
		}
		for kind, r := range map[string]func() io.Reader{
			"known size": func() io.Reader { return bytes.NewReader(data) },
			"stream":     func() io.Reader { return newStream(data) },
		} {
			if c, err := DecodeConfig(r(), nil); err != nil || c.Width != w || c.Height != h {
				t.Errorf("%s DecodeConfig, %s: %dx%d, %v, want %dx%d", name, kind, c.Width, c.Height, err, w, h)
			}
			f, err := GetFeatures(r())
			if err != nil || f.Width != w || f.Height != h {
				t.Errorf("%s GetFeatures, %s: %dx%d, %v, want %dx%d", name, kind, f.Width, f.Height, err, w, h)
			}
			if f.HasAnimation && kind == "stream" {
				animated++
			}
		}
		if c, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && (format != "webp" || c.Width != w || c.Height != h) {
			t.Errorf("%s image.DecodeConfig: %dx%d %q, want %dx%d", name, c.Width, c.Height, format, w, h)
		}
	}
	if decoded < 80 || animated < 20 {
		t.Errorf("%d pictures decoded, %d of them animated", decoded, animated)
	}
}
