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

package container

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// demuxAnimRaw returns the anim_raw binary of the decoder's animated
// fixtures (decoder/testdata/anim/anim_raw.c), built against libwebp
// 1.6.0: the file $ANIM_RAW names, else anim_raw from PATH. As in the
// decoder's interop tests, it is required when ANIM_RAW or CI is set, and
// the test is skipped without it otherwise.
func demuxAnimRaw(t *testing.T) string {
	t.Helper()
	env := os.Getenv("ANIM_RAW")
	name := "anim_raw"
	if env != "" {
		name = env
	}
	bin, err := exec.LookPath(name)
	if err != nil {
		if env != "" || os.Getenv("CI") != "" {
			t.Fatalf("anim_raw (ANIM_RAW=%q): %v; ANIM_RAW or CI is set, so anim_raw must be there", env, err)
		}
		t.Skipf("anim_raw: %v; build it as decoder/testdata/anim/gen.sh says", err)
	}
	out, err := exec.Command(bin, "-version").CombinedOutput()
	if err != nil {
		t.Fatalf("%s -version: %v\n%s", bin, err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "decoder 1.6.0 demux 1.6.0" {
		t.Fatalf("%s -version = %q, want libwebp 1.6.0 (decoder 1.6.0 demux 1.6.0)", bin, got)
	}
	return bin
}

// libwebpDemux runs anim_raw on data and returns what libwebp's demuxer
// reports of it, in the lines of anim_raw's info.txt (canvas to the last
// iter line), or nil if WebPDemux or WebPAnimDecoderNew rejects it.
func libwebpDemux(t *testing.T, bin string, data []byte) []string {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.webp")
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, in, dir).CombinedOutput()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Fatalf("anim_raw: %v\n%s", err, out)
		}
	}
	info, err := os.ReadFile(filepath.Join(dir, "info.txt"))
	if err != nil {
		t.Fatalf("anim_raw wrote no info.txt: %v\n%s", err, out)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(info)), "\n") {
		switch w := strings.Fields(line); {
		case len(w) == 0:
		case w[0] == "demux_error", w[0] == "animdec_new_error":
			return nil
		case w[0] == "out", w[0] == "getnext_error":
			// The decoder's business, not the demuxer's.
		default:
			lines = append(lines, strings.Join(w, " "))
		}
	}
	return lines
}

// demuxLines returns what Demux reports of data in the lines of
// anim_raw's info.txt, or nil if it fails.
func demuxLines(data []byte) []string {
	d, err := Demux(data, nil)
	if err != nil {
		return nil
	}
	lines := []string{
		fmt.Sprintf("canvas %d %d", d.CanvasWidth, d.CanvasHeight),
		fmt.Sprintf("loop %d", d.LoopCount),
		fmt.Sprintf("bgcolor 0x%08x", d.Background),
		fmt.Sprintf("frames %d", d.FrameCount),
		fmt.Sprintf("flags 0x%x", d.Flags),
	}
	for i, f := range d.Frames {
		blend := "noblend"
		if f.Blend {
			blend = "blend"
		}
		lines = append(lines, fmt.Sprintf("iter %d x %d y %d w %d h %d dur %d dispose %d blend %s has_alpha %d size %d",
			i+1, f.X, f.Y, f.Width, f.Height, f.Duration, b2i(f.DisposeBackground), blend, b2i(f.HasAlpha), len(f.Fragment)))
	}
	return lines
}

// TestInteropDemuxVerdicts checks the verdict table against libwebp 1.6.0:
// what WebPAnimDecoderNew makes of every row, and what Demux makes of it,
// line by line of anim_raw's report (canvas, loop count, background, frame
// count, flags and every frame). The fixtures of this package are checked
// too. The 84-byte bomb is not run: libwebp would allocate two 16 GiB
// canvases for it.
func TestInteropDemuxVerdicts(t *testing.T) {
	bin := demuxAnimRaw(t)
	type input struct {
		name   string
		data   []byte
		frames int // -1: rejected; -2: not in the table
	}
	var inputs []input
	for _, c := range demuxCases() {
		inputs = append(inputs, input{c.name, c.data, c.frames})
	}
	names, err := filepath.Glob("testdata/*.webp")
	if err != nil || len(names) == 0 {
		t.Fatalf("no fixtures in testdata: %v", err)
	}
	for _, name := range names {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, input{name, b, -2})
	}
	for _, in := range inputs {
		want := libwebpDemux(t, bin, in.data)
		frames := -1
		if want != nil {
			frames = 0
			for _, line := range want {
				if strings.HasPrefix(line, "iter ") {
					frames++
				}
			}
		}
		if in.frames != -2 && frames != in.frames {
			t.Errorf("%s: libwebp 1.6.0: %d frames (-1: rejected), the table says %d", in.name, frames, in.frames)
		}
		if got := demuxLines(in.data); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: Demux:\n%s\nlibwebp 1.6.0:\n%s", in.name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}
