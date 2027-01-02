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

//go:build interop && !purego

// Interoperability tests of the animated fixtures (testdata/anim) against
// libwebp 1.6.0: its WebPAnimDecoder through anim_raw (testdata/anim/
// anim_raw.c built against libwebp; ANIM_RAW names it, else it is looked up
// in PATH) and the tools gen.sh runs (cwebp, webpmux, img2webp, gif2webp).
// They test only the fixtures and the oracle, not the Go code, so they do
// not run again with -tags purego.
// Run with: go test -tags interop -run Interop ./decoder
// and, to check gen.sh (TestAnimFixturesRegen), make anim-fixtures.

package decoder

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// animRaw returns the anim_raw binary to run (see findAnimRaw), after
// checking that it runs and is built against libwebp 1.6.0.
func animRaw(t *testing.T) string {
	t.Helper()
	bin, required, err := findAnimRaw(os.Getenv, exec.LookPath)
	if err != nil {
		if required {
			t.Fatalf("%v; ANIM_RAW or CI is set, so anim_raw must be there", err)
		}
		t.Skipf("%v; build it as testdata/anim/gen.sh says", err)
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

// TestInteropAnimManifest writes the manifest from what anim_raw dumps for
// every fixture and requires it to be the committed one, byte for byte. CI
// runs it on linux/amd64 and linux/arm64, with anim_raw built against
// libwebp's 1.6.0 tarballs for each. With ANIM_MANIFEST_UPDATE=1 it writes
// testdata/anim/manifest.txt instead.
func TestInteropAnimManifest(t *testing.T) {
	bin := animRaw(t)
	files, err := filepath.Glob(filepath.Join(animDir, "*.webp"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures in %s: %v", animDir, err)
	}
	var entries []animManifestEntry
	for _, file := range files {
		e := animRawEntry(t, bin, file)
		// libwebp's frames do not depend on use_threads; nor will ours
		// (UseThreads).
		if mt := animRawEntry(t, bin, file, "-mt"); !reflect.DeepEqual(mt, e) {
			t.Errorf("%s: anim_raw -mt gives\n%+v\nwithout -mt\n%+v", file, mt, e)
		}
		entries = append(entries, e)
	}
	got := formatAnimManifest(entries)
	if parsed, err := parseAnimManifest(strings.NewReader(got)); err != nil || !reflect.DeepEqual(parsed, entries) {
		t.Fatalf("the manifest does not read back: %v", err)
	}
	if os.Getenv("ANIM_MANIFEST_UPDATE") == "1" {
		if err := os.WriteFile(animManifestPath, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s: %d files", animManifestPath, len(entries))
		return
	}
	data, err := os.ReadFile(animManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.ReplaceAll(string(data), "\r\n", "\n")
	if got == want {
		return
	}
	gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < max(len(gl), len(wl)); i++ {
		g, w := "(end)", "(end)"
		if i < len(gl) {
			g = gl[i]
		}
		if i < len(wl) {
			w = wl[i]
		}
		if g != w {
			t.Fatalf("%s differs from anim_raw's output from line %d:\n  anim_raw: %s\n  manifest: %s\n"+
				"regenerate it with ANIM_MANIFEST_UPDATE=1 if the fixtures changed", animManifestPath, i+1, g, w)
		}
	}
}

// animRawEntry runs anim_raw on file and returns its record.
func animRawEntry(t *testing.T, bin, file string, flags ...string) animManifestEntry {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(file)
	e := animManifestEntry{Name: name, Size: len(data), SHA256: animSHA256(data), ErrFrame: animNoError}
	dir := t.TempDir()
	cmd := exec.Command(bin, append(flags, file, dir)...)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("%v: %v\n%s", cmd, err, out)
		}
		code = ee.ExitCode()
	}
	info, err := os.ReadFile(filepath.Join(dir, "info.txt"))
	if err != nil {
		t.Fatalf("%v: exit status %d and no info.txt: %v\n%s", cmd, code, err, out)
	}
	bad := func(line string, err error) {
		t.Helper()
		t.Fatalf("%v: info.txt line %q: %v\n%s", cmd, line, err, info)
	}
	rejected := false
	sc := bufio.NewScanner(bytes.NewReader(info))
	for sc.Scan() {
		line := sc.Text()
		f := strings.Fields(line)
		if e.ErrFrame != animNoError || rejected {
			bad(line, errors.New("after the error"))
		}
		if len(f) == 0 {
			bad(line, errors.New("empty"))
		}
		var err error
		switch f[0] {
		case "demux_error", "animdec_new_error":
			rejected = true
			if len(f) != 1 {
				err = errors.New("arguments")
			}
		case "canvas":
			if len(f) != 3 {
				err = errors.New("want 2 numbers")
				break
			}
			e.CanvasW, e.CanvasH, err = animAtoi2(f[1], f[2])
		case "loop", "frames":
			if len(f) != 2 {
				err = errors.New("want a number")
				break
			}
			var n int
			n, err = strconv.Atoi(f[1])
			if f[0] == "loop" {
				e.Loop = n
			} else {
				e.FrameCount = n
			}
		case "bgcolor", "flags":
			if len(f) != 2 || !strings.HasPrefix(f[1], "0x") {
				err = errors.New("want a hexadecimal number")
				break
			}
			var n uint64
			n, err = strconv.ParseUint(f[1][2:], 16, 32)
			if f[0] == "bgcolor" {
				e.Background = uint32(n)
			} else {
				e.Flags = uint32(n)
			}
		case "iter":
			var fr animFrameInfo
			fr, err = parseAnimRawIter(f, len(e.Frames)+1)
			e.Frames = append(e.Frames, fr)
		case "out":
			if len(f) != 4 || f[1] != strconv.Itoa(len(e.Outputs)) || f[2] != "ts" {
				err = fmt.Errorf("want out %d ts T", len(e.Outputs))
				break
			}
			var ts int
			if ts, err = strconv.Atoi(f[3]); err != nil {
				break
			}
			pam := filepath.Join(dir, fmt.Sprintf("frame_%04d.pam", len(e.Outputs)))
			e.Outputs = append(e.Outputs, animOutput{Timestamp: ts, SHA256: animSHA256(readAnimRawPAM(t, pam, e.CanvasW, e.CanvasH))})
		case "getnext_error":
			if len(f) != 2 || f[1] != strconv.Itoa(len(e.Outputs)) {
				err = fmt.Errorf("want getnext_error %d", len(e.Outputs))
				break
			}
			e.ErrFrame = len(e.Outputs)
		default:
			err = errors.New("unknown")
		}
		if err != nil {
			bad(line, err)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("%v: info.txt: %v", cmd, err)
	}
	if rejected {
		e = animManifestEntry{Name: e.Name, Size: e.Size, SHA256: e.SHA256, ErrFrame: -1}
	}
	// Exit status 1 is libwebp rejecting the file, and only that.
	if want := animBit(e.ErrFrame != animNoError); code != want {
		t.Fatalf("%v: exit status %d, want %d for info.txt\n%s\n%s", cmd, code, want, info, out)
	}
	if pams, _ := filepath.Glob(filepath.Join(dir, "frame_*.pam")); len(pams) != len(e.Outputs) {
		t.Fatalf("%v: %d frame files for %d out lines", cmd, len(pams), len(e.Outputs))
	}
	if err := e.check(); err != nil {
		t.Fatalf("%v: %v\n%s", cmd, err, info)
	}
	return e
}

// parseAnimRawIter parses an iter line of info.txt, the frame from 1.
func parseAnimRawIter(f []string, frame int) (animFrameInfo, error) {
	v, err := animFields(f, 2, "x", "y", "w", "h", "dur", "dispose", "blend", "has_alpha", "size")
	if err != nil {
		return animFrameInfo{}, err
	}
	if f[1] != strconv.Itoa(frame) {
		return animFrameInfo{}, fmt.Errorf("frame %s, want %d", f[1], frame)
	}
	var n [9]int
	for i, s := range v {
		if i == 6 {
			continue
		}
		if n[i], err = strconv.Atoi(s); err != nil {
			return animFrameInfo{}, err
		}
	}
	if v[6] != "blend" && v[6] != "noblend" || uint(n[5]) > 1 || uint(n[7]) > 1 {
		return animFrameInfo{}, errors.New("bad dispose, blend or has_alpha")
	}
	return animFrameInfo{
		X: n[0], Y: n[1], W: n[2], H: n[3], Duration: n[4],
		Dispose: n[5] == 1, Blend: v[6] == "blend", HasAlpha: n[7] == 1, Size: n[8],
	}, nil
}

// readAnimRawPAM returns the RGBA pixels of a frame anim_raw wrote.
func readAnimRawPAM(t *testing.T, path string, w, h int) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	hdr := fmt.Sprintf("P7\nWIDTH %d\nHEIGHT %d\nDEPTH 4\nMAXVAL 255\nTUPLTYPE RGB_ALPHA\nENDHDR\n", w, h)
	if !bytes.HasPrefix(b, []byte(hdr)) || len(b) != len(hdr)+4*w*h {
		t.Fatalf("%s: not a %dx%d RGBA PAM file of %d bytes (%d bytes)", path, w, h, len(hdr)+4*w*h, len(b))
	}
	return b[len(hdr):]
}

// TestInteropAnimRawRequired checks the gate of TestInteropAnimManifest:
// without a working anim_raw (missing, failing, or built against another
// libwebp) it fails when ANIM_RAW or CI is set, and is skipped only
// otherwise. It runs the test binary on TestInteropAnimManifest with each
// environment, with a PATH where no anim_raw is.
func TestInteropAnimRawRequired(t *testing.T) {
	dir := t.TempDir()
	script := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	broken := script("broken", "exit 3")
	other := script("other", "echo decoder 1.7.0 demux 1.7.0")
	for _, c := range []struct {
		env  []string
		skip bool
	}{
		{nil, true},
		{[]string{"CI=true"}, false},
		{[]string{"ANIM_RAW=" + filepath.Join(dir, "missing")}, false},
		{[]string{"ANIM_RAW=" + broken}, false},
		{[]string{"ANIM_RAW=" + other}, false},
		{[]string{"ANIM_RAW=" + other, "CI=true"}, false},
	} {
		out, skipped, failed := runAnimTest(t, "TestInteropAnimManifest", dir, c.env)
		if c.skip && !skipped || !c.skip && !failed {
			t.Errorf("%v: skipped %v, failed %v, want skipped %v\n%s", c.env, skipped, failed, c.skip, out)
		}
	}
}

// runAnimTest runs the test binary on the test name alone, with the PATH
// path, the variables of env and none of those the animated fixtures'
// tests read otherwise, and reports whether the test was skipped (and the
// binary exited 0) or failed (and it did not).
func runAnimTest(t *testing.T, name, path string, env []string) (out []byte, skipped, failed bool) {
	t.Helper()
	var base []string
	for _, kv := range os.Environ() {
		switch strings.SplitN(kv, "=", 2)[0] {
		case "ANIM_RAW", "ANIM_MANIFEST_UPDATE", "ANIM_FIXTURES_STRICT", "CI", "PATH":
		default:
			base = append(base, kv)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+name+"$", "-test.v")
	cmd.Env = append(append(base, "PATH="+path), env...)
	out, err := cmd.CombinedOutput()
	skipped = err == nil && bytes.Contains(out, []byte("--- SKIP: "+name))
	failed = err != nil && bytes.Contains(out, []byte("--- FAIL: "+name))
	return out, skipped, failed
}

// animToolVersion returns what the tool at path prints for -version, as
// gen.sh reads it.
func animToolVersion(path string) (string, error) {
	out, err := exec.Command(path, "-version").CombinedOutput()
	return string(out), err
}

// TestInteropAnimFixturesTools checks when TestAnimFixturesRegen skips:
// with the tools missing or from another release of libwebp it is
// skipped, and fails only when CI or ANIM_FIXTURES_STRICT=1 is set. It
// runs the test binary on TestAnimFixturesRegen with a PATH that holds
// only stand-ins for the tools, so gen.sh never runs.
func TestInteropAnimFixturesTools(t *testing.T) {
	tools := func(versions ...string) string {
		dir := t.TempDir()
		for i, tool := range []string{"cwebp", "webpmux", "img2webp", "gif2webp"} {
			body := "#!/bin/sh\necho " + versions[i] + "\n"
			if err := os.WriteFile(filepath.Join(dir, tool), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	empty := t.TempDir()
	ubuntu := tools("1.3.2", "1.3.2", "1.3.2", "1.3.2")
	mixed := tools("1.6.0", "1.7.0", "1.6.0", "1.6.0")
	for _, c := range []struct {
		tools, path string
		env         []string
		skip        bool
		why         string
	}{
		{"none", empty, nil, true, "cwebp: "},
		{"none", empty, []string{"CI=true"}, false, "cwebp: "},
		{"1.3.2", ubuntu, nil, true, "cwebp is not libwebp 1.6.0: 1.3.2"},
		{"1.3.2", ubuntu, []string{"CI=true"}, false, "cwebp is not libwebp 1.6.0: 1.3.2"},
		{"1.3.2", ubuntu, []string{"ANIM_FIXTURES_STRICT=1"}, false, "cwebp is not libwebp 1.6.0: 1.3.2"},
		{"webpmux 1.7.0", mixed, nil, true, "webpmux is not libwebp 1.6.0: 1.7.0"},
		{"webpmux 1.7.0", mixed, []string{"ANIM_FIXTURES_STRICT=1"}, false, "webpmux is not libwebp 1.6.0: 1.7.0"},
	} {
		out, skipped, failed := runAnimTest(t, "TestAnimFixturesRegen", c.path, c.env)
		if c.skip && !skipped || !c.skip && !failed || !bytes.Contains(out, []byte(c.why)) {
			t.Errorf("tools %s, %v: skipped %v, failed %v, want skipped %v for %q\n%s",
				c.tools, c.env, skipped, failed, c.skip, c.why, out)
		}
	}
}

// TestInteropAnimHintOffBlends checks that the frames of
// animHintOffFrames tell blending from copying: with the frame's blending
// method set to WEBP_MUX_NO_BLEND, libwebp gives another canvas. So a
// compositor that copies such a frame (because its has_alpha is 0) where
// libwebp blends it cannot match the manifest.
func TestInteropAnimHintOffBlends(t *testing.T) {
	bin := animRaw(t)
	found := animHintOffFrames(t)
	if len(found) == 0 {
		t.Fatal("no fixture has a hint-off frame (see TestAnimHintOffFixture)")
	}
	for _, h := range found {
		data, err := os.ReadFile(filepath.Join(animDir, h.entry.Name))
		if err != nil {
			t.Fatal(err)
		}
		// The B bit of the ANMF flags (byte 15 of the payload): 1 is
		// WEBP_MUX_NO_BLEND.
		data[h.anmf.off+15] |= 0x02
		file := filepath.Join(t.TempDir(), "noblend_"+h.entry.Name)
		if err := os.WriteFile(file, data, 0o644); err != nil {
			t.Fatal(err)
		}
		e := animRawEntry(t, bin, file)
		if e.ErrFrame != animNoError || len(e.Outputs) != len(h.entry.Outputs) || e.Frames[h.frame].Blend {
			t.Fatalf("%s with frame %d not blended: %+v", h.entry.Name, h.frame+1, e)
		}
		if !slices.Equal(e.Outputs[:h.frame], h.entry.Outputs[:h.frame]) {
			t.Errorf("%s: canvases before frame %d differ without blending", h.entry.Name, h.frame+1)
		}
		if e.Outputs[h.frame] == h.entry.Outputs[h.frame] {
			t.Errorf("%s: frame %d gives the same canvas blended and copied", h.entry.Name, h.frame+1)
		}
	}
}

// TestAnimFixturesRegen runs gen.sh and requires the fixtures it writes to
// be the committed ones, byte for byte: the recipe, the Go generators and
// libwebp 1.6.0's tools give the same files on macOS arm64, linux/amd64
// and linux/arm64.
//
// It checks the recipe, and is not a gate: the committed fixtures and the
// manifest are the reference, and another runner image or Go release may
// change what gen.sh writes without changing them. So its name keeps it
// out of "-run Interop" (make interop and the interop steps of CI); CI
// runs it in a step of its own that may fail without failing the job,
// and make anim-fixtures runs it here. Tools that are missing, or are
// another release than libwebp 1.6.0 (Ubuntu's webp package, a later
// Homebrew), skip it, unless CI or ANIM_FIXTURES_STRICT=1 is set.
func TestAnimFixturesRegen(t *testing.T) {
	if err := checkAnimFixtureTools(exec.LookPath, animToolVersion); err != nil {
		if os.Getenv("CI") != "" || os.Getenv("ANIM_FIXTURES_STRICT") == "1" {
			t.Fatalf("%v; CI or ANIM_FIXTURES_STRICT=1 is set, so gen.sh must run", err)
		}
		t.Skipf("%v; gen.sh needs libwebp 1.6.0's tools", err)
	}
	dir := t.TempDir()
	cmd := exec.Command("sh", filepath.Join(animDir, "gen.sh"), dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", cmd, err, out)
	}
	got, _ := filepath.Glob(filepath.Join(dir, "*.webp"))
	want, _ := filepath.Glob(filepath.Join(animDir, "*.webp"))
	if len(got) != len(want) {
		t.Errorf("gen.sh wrote %d fixtures, %d are committed", len(got), len(want))
	}
	for _, file := range want {
		name := filepath.Base(file)
		w, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		g, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !bytes.Equal(g, w) {
			t.Errorf("%s: gen.sh wrote %d bytes, sha256 %s; committed: %d bytes, sha256 %s",
				name, len(g), animSHA256(g), len(w), animSHA256(w))
		}
	}
}
