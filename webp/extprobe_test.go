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
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestExternalModuleClassifiesErrors builds testdata/extprobe as the main
// package of a module of its own, which requires go-webp and replaces it
// with this checkout, and runs it: a caller outside this module, which
// cannot import internal/status, classifies the errors of the decoder and
// of the encoder with errors.Is, errors.As and StatusCode alone, through an
// interface of its own declaration, and StatusCode finds the code of an
// error type of that module too.
func TestExternalModuleClassifiesErrors(t *testing.T) {
	switch runtime.GOOS {
	case "js", "wasip1", "ios", "android":
		t.Skip("cannot run the go command on " + runtime.GOOS)
	}
	gocmd, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go command not found:", err)
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	gosum, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join("testdata", "extprobe", "main.go"))
	if err != nil {
		t.Fatal(err)
	}

	// The probe's go.mod is this module's (its go version, and its
	// requirements, whose go.sum lines it shares), with another module
	// path, plus a requirement of this module, replaced with the checkout.
	var mod strings.Builder
	mod.WriteString("module example.com/extprobe\n")
	for line := range strings.SplitSeq(string(gomod), "\n") {
		if !strings.HasPrefix(line, "module ") {
			mod.WriteString(line + "\n")
		}
	}
	mod.WriteString("require github.com/kolesa-team/go-webp/v2 v2.0.0\n")
	mod.WriteString("replace github.com/kolesa-team/go-webp/v2 => " + strconv.Quote(filepath.ToSlash(root)) + "\n")

	dir := t.TempDir()
	for name, b := range map[string][]byte{"go.mod": []byte(mod.String()), "go.sum": gosum, "main.go": src} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(gocmd, "run", ".")
	cmd.Dir = dir
	// The probe is built like a user's program: no workspace, no other
	// toolchain, go.mod and go.sum taken as they are.
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go run: %v\n%s\ngo.mod:\n%s", err, stderr.Bytes(), mod.String())
	}
	if got := string(out); got != extprobeWant {
		t.Errorf("probe output differs\ngot:\n%s\nwant:\n%s", got, extprobeWant)
	}
}

// extprobeWant is the output of testdata/extprobe: per error, the row of
// the classification table, the code StatusCode reports ("-" when ok is
// false) and the text.
const extprobeWant = `empty input: empty VP8_STATUS_NOT_ENOUGH_DATA: data is empty
empty bytes: empty VP8_STATUS_NOT_ENOUGH_DATA: data is empty
empty features: empty VP8_STATUS_NOT_ENOUGH_DATA: data is empty
truncated: truncated VP8_STATUS_NOT_ENOUGH_DATA: cannot decode picture: VP8_STATUS_NOT_ENOUGH_DATA
truncated headers: truncated VP8_STATUS_NOT_ENOUGH_DATA: cannot fetch features: VP8_STATUS_NOT_ENOUGH_DATA
not webp: corrupt VP8_STATUS_BITSTREAM_ERROR: cannot fetch features: VP8_STATUS_BITSTREAM_ERROR
crop outside: invalid options VP8_STATUS_INVALID_PARAM: cannot decode picture: VP8_STATUS_INVALID_PARAM
ycbcr of lossless: unsupported VP8_STATUS_UNSUPPORTED_FEATURE: cannot decode picture: VP8_STATUS_UNSUPPORTED_FEATURE
scale above cap: out of memory (cap or broken ALPH) VP8_STATUS_OUT_OF_MEMORY: cannot decode picture: VP8_STATUS_OUT_OF_MEMORY
limit exceeded: limit exceeded VP8_STATUS_OUT_OF_MEMORY: cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxPixels (3072 > 3071)
limit exceeded: MaxPixels 3072 > 3071
limit exceeded ycbcr: limit exceeded VP8_STATUS_OUT_OF_MEMORY: cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxPixels (3072 > 3071)
limit exceeded ycbcr: MaxPixels 3072 > 3071
limit exceeded image.Decode: limit exceeded VP8_STATUS_OUT_OF_MEMORY: cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxPixels (4294901760 > 268435456)
limit exceeded image.Decode: MaxPixels 4294901760 > 268435456
limit not applied to DecodeConfig: ok -: <nil>
invalid limits: invalid options VP8_STATUS_INVALID_PARAM: VP8_STATUS_INVALID_PARAM: invalid Limits.MaxFrames -2 (want 0 for the default, NoLimit, or a positive bound)
invalid limits empty: empty VP8_STATUS_NOT_ENOUGH_DATA: data is empty
canceled before: canceled -: context canceled
canceled before into: canceled -: context canceled
canceled while reading: canceled VP8_STATUS_USER_ABORT: cannot decode picture: VP8_STATUS_USER_ABORT: context canceled
canceled with cause: canceled VP8_STATUS_USER_ABORT: cannot decode picture: VP8_STATUS_USER_ABORT: context canceled
canceled decoding: canceled VP8_STATUS_USER_ABORT: cannot decode picture: VP8_STATUS_USER_ABORT: context canceled
deadline before: deadline -: context deadline exceeded
deadline while reading: deadline VP8_STATUS_USER_ABORT: cannot decode picture: VP8_STATUS_USER_ABORT: context deadline exceeded
encode canceled: canceled -: context canceled
body too large: body too large -: http: request body too large
jpeg body too large: corrupt VP8_STATUS_BITSTREAM_ERROR: cannot fetch features: VP8_STATUS_BITSTREAM_ERROR
read deadline: read deadline -: read pipe: i/o timeout
reader error: other -: connection reset
encode after release: released -: encoder: Encode called after Release
encode bad dimension: encode failed -: cannot encode webppicture
invalid encoder options: other -: cannot validate config
own coded error: code VP8_STATUS_SUSPENDED VP8_STATUS_SUSPENDED: resize: my error
`
