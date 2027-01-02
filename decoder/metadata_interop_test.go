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

// Interoperability of Metadata with libwebp's webpmux, which must be in
// PATH (or set WEBPMUX). Run with: go test -tags interop ./decoder/

package decoder

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// webpmuxPath returns the webpmux to run, or skips the test.
func webpmuxPath(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("WEBPMUX"); p != "" {
		return p
	}
	p, err := exec.LookPath("webpmux")
	if err != nil {
		t.Skip("webpmux not found")
	}
	return p
}

// muxSet returns src with the chunk of kind ("icc", "exif" or "xmp") set
// to payload by "webpmux -set".
func muxSet(t *testing.T, dir string, src []byte, kind string, payload []byte) []byte {
	t.Helper()
	in, p, out := filepath.Join(dir, "in.webp"), filepath.Join(dir, "payload"), filepath.Join(dir, "out.webp")
	if err := os.WriteFile(in, src, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command(webpmuxPath(t), "-set", kind, p, in, "-o", out).CombinedOutput(); err != nil {
		t.Fatalf("webpmux -set %s: %v: %s", kind, err, msg)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// muxGet returns the metadata of file as "webpmux -get" extracts it; ok is
// false if webpmux does not read the file.
func muxGet(t *testing.T, dir, file string) (m utils.Metadata, ok bool) {
	t.Helper()
	for _, kind := range []string{"icc", "exif", "xmp"} {
		out := filepath.Join(dir, "chunk")
		msg, err := exec.Command(webpmuxPath(t), "-get", kind, file, "-o", out).CombinedOutput()
		if err != nil {
			if !strings.Contains(string(msg), "WEBP_MUX_NOT_FOUND") {
				return utils.Metadata{}, false
			}
			continue
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		switch kind {
		case "icc":
			m.ICCProfile = data
		case "exif":
			m.EXIF = data
		case "xmp":
			m.XMP = data
		}
	}
	return m, true
}

// TestInteropMetadataFixtures makes the webpmux fixtures of testdata again
// from their sources and metaPayloads, as metaFixtures says, and checks
// that they are the files of testdata, byte for byte.
func TestInteropMetadataFixtures(t *testing.T) {
	icc, exif, xmp := metaPayloads()
	payload := map[string][]byte{"icc": icc, "exif": exif, "xmp": xmp}
	dir := t.TempDir()
	for _, f := range metaFixtures {
		data := readPath(t, filepath.Join("../internal/container/testdata", f.src))
		for _, kind := range f.set {
			data = muxSet(t, dir, data, kind, payload[kind])
		}
		if want := readPath(t, filepath.Join("testdata", f.name)); !bytes.Equal(data, want) {
			t.Errorf("%s: webpmux makes a different file (%d bytes, testdata has %d)", f.name, len(data), len(want))
		}
	}
}

// TestInteropMetadata compares Metadata with "webpmux -get icc|exif|xmp" on
// every picture of the tests that both read, and on pictures (VP8, VP8L,
// VP8 with ALPH, an animation) whose chunks webpmux set to payloads of
// sizes around the padding and the chunk header.
func TestInteropMetadata(t *testing.T) {
	dir := t.TempDir()
	compared := 0
	check := func(name, file string, data []byte) {
		t.Helper()
		want, ok := muxGet(t, dir, file)
		if !ok {
			return
		}
		d, err := NewDecoderBytes(data, nil)
		if err != nil {
			return
		}
		if got := d.Metadata(); !sameMetadata(got, want) {
			t.Errorf("%s: Metadata() has %d, %d and %d bytes, webpmux %d, %d and %d", name,
				len(got.ICCProfile), len(got.EXIF), len(got.XMP), len(want.ICCProfile), len(want.EXIF), len(want.XMP))
		}
		compared++
	}
	var files []string
	for _, g := range []string{"../test_data/images/*.webp", "../internal/container/testdata/*.webp", "testdata/*.webp"} {
		more, _ := filepath.Glob(g)
		files = append(files, more...)
	}
	for _, file := range files {
		check(file, file, readPath(t, file))
	}

	sources := []string{"grad_17x33_q70.webp", "grada_17x33_ll.webp", "grada_17x33_q70.webp", "anim.webp"}
	for _, src := range sources {
		for _, kind := range []string{"icc", "exif", "xmp"} {
			for _, n := range []int{1, 2, 7, 8, 9, 255, 256, 4097} {
				payload := make([]byte, n)
				for i := range payload {
					payload[i] = byte(i*7 + n)
				}
				data := muxSet(t, dir, readPath(t, filepath.Join("../internal/container/testdata", src)), kind, payload)
				file := filepath.Join(dir, "set.webp")
				if err := os.WriteFile(file, data, 0o644); err != nil {
					t.Fatal(err)
				}
				check(fmt.Sprintf("%s with %d bytes of %s", src, n, kind), file, data)
			}
		}
	}
	if want := len(sources) * 3 * 8; compared < want {
		t.Errorf("%d files compared, want at least %d", compared, want)
	}
	t.Logf("%d files compared", compared)
}
