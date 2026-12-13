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
	"encoding/hex"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// TestInteropScaleWrap compares Scale with dwebp -scale where the 32-bit
// arithmetic of libwebp's rescaler overflows. It runs dwebp on the still
// pictures of scaleWrapCases; on a lossless copy of the posters of
// scaleWrapCases at most 16383 pixels wide (cwebp's limit), anim_raw's
// frame_0000 through cwebp -lossless -exact, as
// TestInteropPosterTransforms does; and it checks their want against
// dwebp too. And on lossy pictures that cwebp makes of PAM pictures 16383
// pixels wide (white, white with alpha 254, black and white stripes 7
// pixels wide) scaled to one row, whose Y, U, V and alpha planes are
// rescaled one by one: at 1100 rows only the alpha plane of the second
// wraps, while the luma of white (235) adds up past 2^31 and under 2^32;
// at 1200 rows the luma of white wraps too.
//
// Scale follows libwebp's portable C rescaler, which dwebp -noasm runs on
// x86 (its SSE2 rescaler gives the same on every size dwebp scales). On
// arm64 dwebp runs libwebp's NEON rescaler, -noasm or not, and it gives
// other pixels here: when dwebp misses a want, the test skips, unless
// INTEROP_EXACT_RESCALE=1 demands the C rescaler (CI's x86-64 interop
// job). DWEBP and CWEBP name other binaries; ANIM_RAW names anim_raw,
// without which the posters skip, unless ANIM_RAW or CI is set.
func TestInteropScaleWrap(t *testing.T) {
	if testing.Short() {
		t.Skip("pictures of 18 to 268 megapixels")
	}
	cwebp, dwebp := cwebpPath(t), dwebpPath(t)
	exact := os.Getenv("INTEROP_EXACT_RESCALE") == "1"
	dir := t.TempDir()
	out := filepath.Join(dir, "out.pam")
	type input struct {
		name   string
		data   []byte
		dw, dh int
	}
	// scale returns dwebp's pixels of in.
	scale := func(t *testing.T, in input) []byte {
		t.Helper()
		file := filepath.Join(dir, "in.webp")
		if err := os.WriteFile(file, in.data, 0o600); err != nil {
			t.Fatal(err)
		}
		os.Remove(out)
		cmd := exec.Command(dwebp, file, "-scale", strconv.Itoa(in.dw), strconv.Itoa(in.dh), "-noasm", "-pam", "-quiet", "-o", out)
		if msg, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %v\n%s", in.name, cmd, err, msg)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return readFramePAMBytes(t, b, in.dw, in.dh)
	}
	// compare checks Decode's pixels of in against dwebp's, lib.
	compare := func(t *testing.T, in input, lib []byte) {
		t.Helper()
		img, err := newDec(t, in.data, &Options{Scale: image.Rect(0, 0, in.dw, in.dh)}).Decode()
		if err != nil {
			t.Fatalf("%s: %v", in.name, err)
		}
		if got := img.(*image.NRGBA).Pix; !bytes.Equal(got, lib) {
			t.Errorf("%s -> %dx%d:\n   got %x\n dwebp %x", in.name, in.dw, in.dh, got, lib)
		}
	}
	// matches reports whether dwebp's pixels of in, lib, are want; with
	// INTEROP_EXACT_RESCALE=1 a miss is an error.
	matches := func(t *testing.T, in input, lib []byte, want string) bool {
		t.Helper()
		if hex.EncodeToString(lib) == want {
			return true
		}
		if exact {
			t.Errorf("%s -> %dx%d: dwebp gives\n%x, want\n%s", in.name, in.dw, in.dh, lib, want)
		}
		return false
	}

	var stills []input
	var libs [][]byte
	missed := 0
	for _, c := range scaleWrapCases {
		if !c.frame.Empty() {
			continue // a poster: below
		}
		in := input{fmt.Sprintf("%dx%d %v", c.w, c.h, c.c), c.file(), c.dw, c.dh}
		lib := scale(t, in)
		if !matches(t, in, lib, c.want) {
			missed++
		}
		stills, libs = append(stills, in), append(libs, lib)
	}
	if missed > 0 && !exact {
		t.Skipf("dwebp's rescaler is not libwebp's portable C code (NEON?): %d of %d still pictures scaled otherwise", missed, len(stills))
	}
	for i, in := range stills {
		compare(t, in, libs[i])
	}

	t.Run("posters", func(t *testing.T) {
		bin := animRawBinary(t)
		n := 0
		for _, c := range scaleWrapCases {
			if c.frame.Empty() || c.w > 16383 {
				continue // a still picture, or a canvas too wide for cwebp
			}
			data := c.file()
			pix, w, h := animRawPoster(t, bin, data)
			if pix == nil {
				t.Fatalf("%dx%d %v at %v: anim_raw gives no frame_0000", c.w, c.h, c.c, c.frame)
			}
			pam, still := filepath.Join(dir, "frame_0000.pam"), filepath.Join(dir, "still.webp")
			if err := os.WriteFile(pam, append(pamHeader(w, h), pix...), 0o600); err != nil {
				t.Fatal(err)
			}
			if msg, err := exec.Command(cwebp, "-quiet", "-lossless", "-exact", pam, "-o", still).CombinedOutput(); err != nil {
				t.Fatalf("cwebp -lossless -exact: %v\n%s", err, msg)
			}
			copied, err := os.ReadFile(still)
			if err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("poster %dx%d, %v at %v", c.w, c.h, c.c, c.frame)
			in := input{name + ", lossless copy", copied, c.dw, c.dh}
			lib := scale(t, in)
			if !matches(t, in, lib, c.want) && !exact {
				t.Skipf("%s: dwebp's rescaler is not libwebp's portable C code (NEON?)", in.name)
			}
			compare(t, input{name, data, c.dw, c.dh}, lib)
			n++
		}
		if n == 0 {
			t.Fatal("no poster of scaleWrapCases is at most 16383 pixels wide")
		}
	})

	const w = 16383
	for _, h := range []int{1100, 1200} {
		for _, l := range []struct {
			name  string
			pixel func(x int) []byte
		}{
			{"white", func(int) []byte { return []byte{255, 255, 255, 255} }},
			{"white, alpha 254", func(int) []byte { return []byte{255, 255, 255, 254} }},
			{"stripes", func(x int) []byte {
				v := byte(x / 7 % 2 * 255)
				return []byte{v, v, v, 255}
			}},
		} {
			row := make([]byte, 0, 4*w)
			for x := range w {
				row = append(row, l.pixel(x)...)
			}
			pam, webp := filepath.Join(dir, "in.pam"), filepath.Join(dir, "lossy.webp")
			if err := os.WriteFile(pam, append(pamHeader(w, h), bytes.Repeat(row, h)...), 0o600); err != nil {
				t.Fatal(err)
			}
			if msg, err := exec.Command(cwebp, "-quiet", "-q", "75", pam, "-o", webp).CombinedOutput(); err != nil {
				t.Fatalf("cwebp: %v\n%s", err, msg)
			}
			data, err := os.ReadFile(webp)
			if err != nil {
				t.Fatal(err)
			}
			for _, dw := range []int{1, 9, 17} {
				in := input{fmt.Sprintf("lossy %dx%d %s", w, h, l.name), data, dw, 1}
				compare(t, in, scale(t, in))
			}
		}
	}
}
