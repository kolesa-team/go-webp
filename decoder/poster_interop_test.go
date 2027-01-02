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

package decoder

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/status"
)

// TestInteropPosterVariants decodes the posters of the crafted animations
// of posterSynthetic and posterVariants, which are not fixtures, and
// compares them with the first image of libwebp 1.6.0's WebPAnimDecoder
// (anim_raw, see TestInteropAnimManifest): the poster is refused exactly
// when anim_raw writes no frame_0000, and otherwise has its pixels. It also
// checks the codes posterVariants expects. Unlike the tests of the
// fixtures it tests the Go code, so it runs with -tags purego too.
func TestInteropPosterVariants(t *testing.T) {
	bin := animRawBinary(t)
	files := map[string][]byte{}
	for name, data := range posterSynthetic(t) {
		files[name] = data
	}
	variants := posterVariants(t)
	for name, v := range variants {
		files[name] = v.data
	}
	refused := 0
	for name, data := range files {
		want, w, h := animRawPoster(t, bin, data)
		img, err := newDec(t, data, nil).Decode()
		switch {
		case want == nil && err == nil:
			t.Errorf("%s: anim_raw refuses it, the poster is %v", name, img.Bounds())
		case want == nil:
			refused++
		case err != nil:
			t.Errorf("%s: anim_raw decodes frame 1, the poster fails: %v", name, err)
		case img.Bounds() != image.Rect(0, 0, w, h) || !bytes.Equal(img.(*image.NRGBA).Pix, want):
			t.Errorf("%s: the poster (%v) differs from anim_raw's frame_0000 (%dx%d)", name, img.Bounds(), w, h)
		}
		if v, ok := variants[name]; ok && v.code != 0 && status.CodeOf(err) != v.code {
			t.Errorf("%s: %v, want %v", name, err, v.code)
		}
	}
	if refused < 6 {
		t.Errorf("%d refused files, want the 6 of posterVariants", refused)
	}
}

// animRawBinary returns the anim_raw to run (see findAnimRaw). Without
// one the test fails when ANIM_RAW or CI is set, and is skipped otherwise.
func animRawBinary(t *testing.T) string {
	t.Helper()
	bin, required, err := findAnimRaw(os.Getenv, exec.LookPath)
	if err != nil {
		if required {
			t.Fatalf("%v; ANIM_RAW or CI is set, so anim_raw must be there", err)
		}
		t.Skipf("%v; build it as testdata/anim/gen.sh says", err)
	}
	return bin
}

// animRawPoster runs anim_raw on data and returns frame_0000 (RGBA, the
// canvas size), or nil when libwebp refuses the file or its frame 1.
func animRawPoster(t *testing.T, bin string, data []byte) (pix []byte, w, h int) {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.webp")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, in, out)
	msg, err := cmd.CombinedOutput()
	b, rerr := os.ReadFile(filepath.Join(out, "frame_0000.pam"))
	if os.IsNotExist(rerr) {
		if err == nil {
			t.Fatalf("%v: no frame_0000.pam, exit status 0\n%s", cmd, msg)
		}
		return nil, 0, 0
	}
	if rerr != nil {
		t.Fatal(rerr)
	}
	if _, err := fmt.Sscanf(string(b), "P7\nWIDTH %d\nHEIGHT %d\n", &w, &h); err != nil {
		t.Fatalf("%v: frame_0000.pam: %v", cmd, err)
	}
	hdr := fmt.Sprintf("P7\nWIDTH %d\nHEIGHT %d\nDEPTH 4\nMAXVAL 255\nTUPLTYPE RGB_ALPHA\nENDHDR\n", w, h)
	if !bytes.HasPrefix(b, []byte(hdr)) || len(b) != len(hdr)+4*w*h {
		t.Fatalf("%v: frame_0000.pam is not a %dx%d RGBA PAM file", cmd, w, h)
	}
	return b[len(hdr):], w, h
}
