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

package pipeline

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestInteropBlendVectors builds testdata/blendvec.c, which runs libwebp
// 1.6.0's blending functions (copied verbatim, as they are static), and
// requires its output to equal testdata/blend_vectors.txt byte for byte:
// the table that TestBlendVectors holds the Go code to. It needs a C
// compiler ($CC, or cc in PATH); without one it fails when CI is set (as
// the interop jobs have cc) and is skipped otherwise.
//
// BLEND_VECTORS_UPDATE=1 writes the table instead.
func TestInteropBlendVectors(t *testing.T) {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	path, err := exec.LookPath(cc)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("%v; CI is set, so a C compiler must be there", err)
		}
		t.Skip(err)
	}
	bin := filepath.Join(t.TempDir(), "blendvec")
	cmd := exec.Command(path, "-O2", "-Wall", "-Wextra", "-Werror", filepath.Join("testdata", "blendvec.c"), "-o", bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", cmd, err, out)
	}
	var stderr bytes.Buffer
	cmd = exec.Command(bin)
	cmd.Stderr = &stderr
	got, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %v\n%s", cmd, err, stderr.Bytes())
	}
	if os.Getenv("BLEND_VECTORS_UPDATE") == "1" {
		if err := os.WriteFile(blendVectorsPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(blendVectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(got, want) {
		gl, wl := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
		for i := range min(len(gl), len(wl)) {
			if gl[i] != wl[i] {
				t.Fatalf("%s line %d: blendvec writes %q, the file has %q", blendVectorsPath, i+1, gl[i], wl[i])
			}
		}
		t.Fatalf("%s: blendvec writes %d lines, the file has %d", blendVectorsPath, len(gl), len(wl))
	}
}
