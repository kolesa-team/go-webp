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
		{"-dither 100 -alpha_dither -mt", Config{DitheringStrength: 100, AlphaDitheringStrength: 100, UseThreads: true}},
	}
	compared, failures := 0, 0
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame == -1 {
			continue
		}
		path := filepath.Join(animDir, e.Name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		frags, err := anmfFragments(data)
		if err != nil {
			t.Fatalf("%s: %v", e.Name, err)
		}
		var parsed container.Image
		for k, f := range e.Frames {
			if e.ErrFrame >= 0 && k > e.ErrFrame {
				break
			}
			frame := filepath.Join(dir, "frame.webp")
			if msg, err := exec.Command(webpmux, "-get", "frame", strconv.Itoa(k+1), path, "-o", frame).CombinedOutput(); err != nil {
				if muxRejects[e.Name] {
					t.Logf("%s: left out, webpmux refuses it: %s", e.Name, bytes.TrimSpace(msg))
					break
				}
				t.Fatalf("%s: webpmux -get frame %d: %v\n%s", e.Name, k+1, err, msg)
			}
			if err := container.ParseInto(frags[k], &parsed); err != nil {
				t.Fatalf("%s: frame %d: ParseInto: %v", e.Name, k+1, err)
			}
			for _, m := range modes {
				pam := filepath.Join(dir, "frame.pam")
				os.Remove(pam)
				args := append(strings.Fields(m.flags), frame, "-pam", "-o", pam)
				msg, derr := exec.Command(dwebp, args...).CombinedOutput()
				img, err := decodeFrameNRGBA(&parsed, &m.c, call{})
				name := fmt.Sprintf("%s: frame %d %q", e.Name, k+1, m.flags)
				if k == e.ErrFrame {
					if derr == nil || err == nil {
						t.Errorf("%s: dwebp error %v, decodeFrame error %v; both must fail", name, derr, err)
					}
					continue
				}
				if derr != nil {
					t.Fatalf("%s: dwebp: %v\n%s", name, derr, msg)
				}
				if err != nil {
					t.Fatalf("%s: decodeFrame: %v", name, err)
				}
				want := readFramePAM(t, pam, f.W, f.H)
				if !bytes.Equal(img.Pix, want) {
					t.Errorf("%s: the pixels differ from dwebp's", name)
				}
				compared++
			}
			if k == e.ErrFrame {
				failures++
			}
		}
	}
	t.Logf("%d frame decodes compared, %d failures", compared, failures)
	if compared < 4*80 || failures < 2 {
		t.Errorf("%d frame decodes compared and %d failures, want at least %d and 2", compared, failures, 4*80)
	}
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
