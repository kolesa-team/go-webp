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

//go:build interop

package webp

import (
	"bytes"
	"image"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestInteropMetadata checks the files the Encoder writes with Metadata
// against libwebp's muxer: each is byte for byte what webpmux -set icc,
// -set exif and -set xmp make of the file the same Encoder writes without
// Metadata (one -set per run: webpmux takes one), webpmux -get gives back
// the chunks, webpinfo finds no error, and dwebp decodes the same pixels
// as from the file without metadata. The pictures are lossless with and
// without alpha, lossy with alpha (VP8X, ALPH, VP8) and lossy without.
func TestInteropMetadata(t *testing.T) {
	webpmux := tool(t, "WEBPMUX", "webpmux")
	webpinfo := tool(t, "WEBPINFO", "webpinfo")
	dir := t.TempDir()
	rnd := rand.New(rand.NewSource(1))
	payload := func(n int, prefix string) []byte {
		p := make([]byte, n)
		rnd.Read(p)
		copy(p, prefix)
		return p
	}
	icc := payload(3145, "\x00\x00\x0c\x48LINO") // odd sizes: padding
	exif := payload(1000, "Exif\x00\x00II*\x00")
	xmp := []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><x:xmpmeta xmlns:x="adobe:ns:meta/"/>`)

	opaque := image.NewNRGBA(image.Rect(0, 0, 61, 37))
	rnd.Read(opaque.Pix)
	for i := 3; i < len(opaque.Pix); i += 4 {
		opaque.Pix[i] = 0xff
	}
	alpha := image.NewNRGBA(opaque.Rect)
	rnd.Read(alpha.Pix)
	lossy, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	if err != nil {
		t.Fatal(err)
	}
	lossless, err := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	if err != nil {
		t.Fatal(err)
	}

	mux := func(args ...string) []byte {
		t.Helper()
		out := filepath.Join(dir, "mux.out")
		msg, err := exec.Command(webpmux, append(args, "-o", out)...).CombinedOutput()
		if err != nil {
			t.Fatalf("webpmux %v: %v: %s", args, err, msg)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	write := func(name string, b []byte) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	for _, c := range []struct {
		name string
		src  *image.NRGBA
		o    *encoder.Options
		head string // the first chunk of the file without metadata
	}{
		{"VP8L with alpha", alpha, lossless, "VP8L"},
		{"VP8L", opaque, lossless, "VP8L"},
		{"VP8X+ALPH+VP8", alpha, lossy, "VP8X"},
		{"VP8", opaque, lossy, "VP8 "},
	} {
		plain := encodeWith(t, c.src, c.o)
		if got := string(plain[12:16]); got != c.head {
			t.Fatalf("%s: the file without metadata starts with %q, want %q", c.name, got, c.head)
		}
		want := dwebp(t, dir, plain)
		for _, m := range []utils.Metadata{
			{ICCProfile: icc},
			{EXIF: exif},
			{XMP: xmp},
			{ICCProfile: icc, XMP: xmp},
			{ICCProfile: icc, EXIF: exif, XMP: xmp},
		} {
			o := *c.o
			o.Metadata = &m
			got := encodeWith(t, c.src, &o)

			muxed := plain
			for _, set := range []struct {
				kind string
				p    []byte
			}{{"icc", m.ICCProfile}, {"exif", m.EXIF}, {"xmp", m.XMP}} {
				if len(set.p) > 0 {
					muxed = mux("-set", set.kind, write(set.kind, set.p), write("in.webp", muxed))
				}
			}
			if !bytes.Equal(got, muxed) {
				t.Errorf("%s, %d/%d/%d bytes of metadata: the file (%d bytes) differs from webpmux -set's (%d bytes)",
					c.name, len(m.ICCProfile), len(m.EXIF), len(m.XMP), len(got), len(muxed))
			}

			file := write("got.webp", got)
			for _, get := range []struct {
				kind string
				p    []byte
			}{{"icc", m.ICCProfile}, {"exif", m.EXIF}, {"xmp", m.XMP}} {
				if len(get.p) == 0 {
					continue
				}
				if b := mux("-get", get.kind, file); !bytes.Equal(b, get.p) {
					t.Errorf("%s: webpmux -get %s gives %d bytes, which differ from the %d bytes set", c.name, get.kind, len(b), len(get.p))
				}
			}
			info, err := exec.Command(webpinfo, file).CombinedOutput()
			if err != nil || !strings.Contains(string(info), "No error detected.") || strings.Contains(string(info), "arning") {
				t.Errorf("%s: webpinfo: %v\n%s", c.name, err, info)
			}
			requireSamePixels(t, want, dwebp(t, dir, got), 0, c.name+": dwebp of the file with metadata")
		}
	}
}

// encodeWith encodes src with o through an Encoder.
func encodeWith(t *testing.T, src image.Image, o *encoder.Options) []byte {
	t.Helper()
	e, err := encoder.NewEncoder(src, o)
	if err != nil {
		t.Fatalf("NewEncoder: %v", err)
	}
	defer e.Release()
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return buf.Bytes()
}
