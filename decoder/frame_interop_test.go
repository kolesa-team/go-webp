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

// Interoperability of decodeFrame with libwebp's webpmux and dwebp, which
// must be in PATH (or set WEBPMUX and DWEBP). Run with:
// go test -tags interop ./decoder/

package decoder

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
)

// dwebpPath returns the dwebp to run, or skips the test.
func dwebpPath(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("DWEBP"); p != "" {
		return p
	}
	p, err := exec.LookPath("dwebp")
	if err != nil {
		t.Skip("dwebp not found")
	}
	return p
}

// TestInteropDecodeFrame decodes every frame of the animated fixtures that
// libwebp's demuxer reads (up to the frame libwebp fails on) with
// container.ParseInto and decodeFrame, with each decoder option that
// applies to a frame, and compares the pixels with what dwebp, with the
// same option, makes of the frame that "webpmux -get frame" extracts. The
// frame libwebp's animation decoder fails on must fail in both.
// webpmux refuses craft_vp8x_alpha_flag_off, whose VP8X alpha flag is
// cleared while its frames have alpha (WebPMuxCreate validates the flags;
// the demuxer does not), so its frames are left out.
//
// Dithering acts on few pictures: libwebp dithers a VP8 picture only where
// its uv quantizer index is below 12 (VP8InitDithering), and an alpha
// plane only when its ALPH header says the levels were quantized (as the
// encoder writes for an alpha quality below 100). No frame of the
// fixtures is such a picture, so the frames of
// ditherAnim are decoded too. Each mode must change dwebp's output on at
// least one frame: a mode that changes nothing would not see decodeFrame
// drop its option.
func TestInteropDecodeFrame(t *testing.T) {
	muxRejects := map[string]bool{"craft_vp8x_alpha_flag_off.webp": true}
	webpmux, dwebp := webpmuxPath(t), dwebpPath(t)
	dir := t.TempDir()
	modes := []struct {
		flags string
		c     Config
	}{
		{"", Config{}},
		{"-nofancy", Config{NoFancyUpsampling: true}},
		{"-nofilter", Config{BypassFiltering: true}},
		{"-dither 100", Config{DitheringStrength: 100}},
		{"-alpha_dither", Config{AlphaDitheringStrength: 100}},
		{"-dither 50 -alpha_dither -mt", Config{DitheringStrength: 50, AlphaDitheringStrength: 100, UseThreads: true}},
	}
	compared, failures := 0, 0
	changed := make([]int, len(modes)) // frames on which modes[i] changed dwebp's output
	var parsed container.Image
	// check compares the frames of the animated file at path, from the
	// first to frame last (from 0); frame errFrame must fail in both
	// decoders.
	check := func(name, path string, last, errFrame int) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		frags, err := anmfFragments(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if last >= len(frags) {
			t.Fatalf("%s: %d fragments, want at least %d", name, len(frags), last+1)
		}
		frame, pam := filepath.Join(dir, "frame.webp"), filepath.Join(dir, "frame.pam")
		for k := 0; k <= last; k++ {
			if msg, err := exec.Command(webpmux, "-get", "frame", strconv.Itoa(k+1), path, "-o", frame).CombinedOutput(); err != nil {
				if muxRejects[name] {
					t.Logf("%s: left out, webpmux refuses it: %s", name, bytes.TrimSpace(msg))
					return
				}
				t.Fatalf("%s: webpmux -get frame %d: %v\n%s", name, k+1, err, msg)
			}
			if err := container.ParseInto(frags[k], &parsed); err != nil {
				t.Fatalf("%s: frame %d: ParseInto: %v", name, k+1, err)
			}
			var plain []byte // dwebp's pixels without options
			for i, m := range modes {
				os.Remove(pam)
				args := append(strings.Fields(m.flags), frame, "-pam", "-o", pam)
				msg, derr := exec.Command(dwebp, args...).CombinedOutput()
				img, err := decodeFrameNRGBA(&parsed, &m.c, call{})
				what := fmt.Sprintf("%s: frame %d %q", name, k+1, m.flags)
				if k == errFrame {
					if derr == nil || err == nil {
						t.Errorf("%s: dwebp error %v, decodeFrame error %v; both must fail", what, derr, err)
					}
					continue
				}
				if derr != nil {
					t.Fatalf("%s: dwebp: %v\n%s", what, derr, msg)
				}
				if err != nil {
					t.Fatalf("%s: decodeFrame: %v", what, err)
				}
				want := readFramePAM(t, pam, parsed.Width, parsed.Height)
				if !bytes.Equal(img.Pix, want) {
					t.Errorf("%s: the pixels differ from dwebp's", what)
				}
				if i == 0 {
					plain = want
				} else if !bytes.Equal(want, plain) {
					changed[i]++
				}
				compared++
			}
			if k == errFrame {
				failures++
			}
		}
	}
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame == -1 {
			continue
		}
		last := len(e.Frames) - 1
		if e.ErrFrame >= 0 {
			last = e.ErrFrame
		}
		check(e.Name, filepath.Join(animDir, e.Name), last, e.ErrFrame)
	}
	check("ditherAnim", ditherAnim(t, webpmux, dir), 2, animNoError)
	t.Logf("%d frame decodes compared, %d failures; frames each mode changed: %v", compared, failures, changed)
	if compared < len(modes)*80 || failures < 2 {
		t.Errorf("%d frame decodes compared and %d failures, want at least %d and 2", compared, failures, len(modes)*80)
	}
	for i, m := range modes[1:] {
		if changed[i+1] == 0 {
			t.Errorf("%q changed dwebp's output on no frame: it checks nothing", m.flags)
		}
	}
}

// ditherAnim writes to dir, with webpmux, an animation of three frames
// that dithering acts on, and returns its path. Frame 1 is a VP8 picture
// whose uv quantizer index is below 12, which "-dither" changes; frames 2
// (at an offset) and 3 have an ALPH chunk of quantized levels, which
// "-alpha_dither" smooths.
func ditherAnim(t *testing.T, webpmux, dir string) string {
	t.Helper()
	out := filepath.Join(dir, "dither.webp")
	args := []string{
		"-frame", filepath.Join("..", "internal", "vp8", "testdata", "grad_129x65_o7.webp"), "+100+0+0+0-b",
		"-frame", filepath.Join("..", "internal", "vp8l", "testdata", "alpha", "alpha_64x64_aq30.webp"), "+100+10+10+1+b",
		"-frame", filepath.Join("..", "internal", "vp8l", "testdata", "alpha", "pal4_257x129_aq10.webp"), "+100",
		"-loop", "0", "-o", out,
	}
	if msg, err := exec.Command(webpmux, args...).CombinedOutput(); err != nil {
		t.Fatalf("webpmux %v: %v\n%s", args, err, msg)
	}
	return out
}

// readFramePAM returns the pixels of the w x h RGBA PAM file that
// "dwebp -pam" wrote. (readAnimRawPAM reads the same format, but its file
// is left out with -tags purego, and this test runs with it.)
func readFramePAM(t *testing.T, path string, w, h int) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	hdr := fmt.Sprintf("P7\nWIDTH %d\nHEIGHT %d\nDEPTH 4\nMAXVAL 255\nTUPLTYPE RGB_ALPHA\nENDHDR\n", w, h)
	if !bytes.HasPrefix(b, []byte(hdr)) || len(b) != len(hdr)+4*w*h {
		t.Fatalf("%s: not a %dx%d RGBA PAM file", path, w, h)
	}
	return b[len(hdr):]
}
