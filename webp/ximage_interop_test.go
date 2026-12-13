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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// xImageVersion is the release of golang.org/x/image that
// TestInteropXImage links in, the latest when the test was written;
// xImageSum holds the go.sum lines of it and of the golang.org/x/sys
// release it requires.
const (
	xImageVersion = "v0.49.0"
	xImageSys     = "v0.51.0"
	xImageSum     = `golang.org/x/image v0.49.0 h1:Qtqdy1fMtVp/Lg1555q6Xv/m6KmImY62ehi5b+qsbxI=
golang.org/x/image v0.49.0/go.mod h1:Z/n6QWDp5NMaE+pq/cGnoSYXTDNMrrvXbw32qa2azgM=
golang.org/x/sys v0.51.0 h1:GiQbI5SIsPK6ijvHbEJTccHfVpu1NeUOzk2I0ojkU/s=
golang.org/x/sys v0.51.0/go.mod h1:hNLxWAXmnKAxqDtdwIYC4bM9oQPEecfsnNMuSxOs3og=
`
)

// TestInteropXImage checks what the README and the package documentation
// say of a program that links in golang.org/x/image/webp too: image.Decode
// and image.DecodeConfig give that package's results (an *image.YCbCr or
// *image.NYCbCrA for a lossy still, the color models of x/image, "webp:
// invalid format" for an animation, and no *decoder.LimitError for a
// canvas over MaxPixels), and webp.Decode and webp.DecodeConfig still give
// go-webp's. TestXImageRegistersFirst checks the reason (the order of
// initialization) on every target, without x/image; this test checks the
// outcome with x/image xImageVersion, on the host.
//
// Like TestExternalModuleClassifiesErrors, it builds testdata/ximageprobe
// as the main package of a module of its own, which requires x/image and
// go-webp and replaces go-webp with this checkout, and runs it. The go
// command takes x/image from the module cache, or else through GOPROXY:
// without either, the test is skipped, or fails when CI is set.
func TestInteropXImage(t *testing.T) {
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
	src, err := os.ReadFile(filepath.Join("testdata", "ximageprobe", "main.go"))
	if err != nil {
		t.Fatal(err)
	}

	// The probe's go.mod has this module's go version and lists the
	// golang.org/x/sys that the build selects: the newer of this module's
	// and x/image's. Its go.sum is this module's plus xImageSum.
	goVersion, sys := "", xImageSys
	for line := range strings.Lines(string(gomod)) {
		f := strings.Fields(line)
		if len(f) > 0 && f[0] == "require" {
			f = f[1:]
		}
		switch {
		case len(f) == 2 && f[0] == "go":
			goVersion = f[1]
		case len(f) >= 2 && f[0] == "golang.org/x/sys" && semverLess(sys, f[1]):
			sys = f[1]
		}
	}
	if goVersion == "" {
		t.Fatal("no go line in go.mod")
	}
	mod := "module example.com/ximageprobe\n\ngo " + goVersion + "\n\n" +
		"require github.com/kolesa-team/go-webp/v2 v2.0.0\n" +
		"require golang.org/x/image " + xImageVersion + "\n" +
		"require golang.org/x/sys " + sys + " // indirect\n" +
		"replace github.com/kolesa-team/go-webp/v2 => " + strconv.Quote(filepath.ToSlash(root)) + "\n"
	var sum []string
	for line := range strings.Lines(string(gosum) + xImageSum) {
		if line = strings.TrimSpace(line); line != "" && !slices.Contains(sum, line) {
			sum = append(sum, line)
		}
	}

	dir := t.TempDir()
	for name, b := range map[string]string{"go.mod": mod, "go.sum": strings.Join(sum, "\n") + "\n", "main.go": string(src)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Built like a user's program: no workspace, no other toolchain,
	// go.mod and go.sum taken as they are.
	env := append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly")
	gocommand := func(args ...string) ([]byte, error) {
		cmd := exec.Command(gocmd, args...)
		cmd.Dir = dir
		cmd.Env = env
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go %s: %v\n%s\ngo.mod:\n%s", args[0], err, stderr.Bytes(), mod)
		}
		return out, nil
	}
	// This step does not check go.mod: only fetching the modules can fail
	// it.
	if _, err := gocommand("mod", "download", "golang.org/x/image@"+xImageVersion, "golang.org/x/sys@"+sys); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("CI is set, so x/image must be there: %v", err)
		}
		t.Skipf("golang.org/x/image %s is neither in the module cache nor reachable through GOPROXY: %v", xImageVersion, err)
	}
	args := []string{"run", "."}
	for _, f := range []string{
		"../test_data/images/m4_q75.webp", "../test_data/images/100x150_lossy.webp",
		"../test_data/images/100x150_lossless.webp", "../decoder/testdata/anim/mux_wide_lossy.webp",
	} {
		abs, err := filepath.Abs(f)
		if err != nil {
			t.Fatal(err)
		}
		args = append(args, abs)
	}
	out, err := gocommand(args...)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); got != xImageWant {
		t.Errorf("probe output differs\ngot:\n%s\nwant:\n%s", got, xImageWant)
	}
}

// semverLess reports whether the release version a (vMAJOR.MINOR.PATCH)
// precedes b.
func semverLess(a, b string) bool {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := range min(len(pa), len(pb)) {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb)
}

// xImageWant is the output of testdata/ximageprobe. image.Decode and
// image.DecodeConfig give x/image's results: Y'CbCr images and models for
// lossy stills, color.NRGBAModel for a lossless one, the canvas for an
// animation and "webp: invalid format" when decoding it, and for the
// 84-byte canvas of 65536x65535 pixels (over 1<<31-1, which x/image
// refuses) no *decoder.LimitError. webp.Decode and webp.DecodeConfig give
// go-webp's: *image.NRGBA, the poster, color.RGBAModel, the limit.
const xImageWant = `m4_q75.webp: image.Decode: webp *image.YCbCr 675x900
m4_q75.webp: image.DecodeConfig: webp color.YCbCrModel 675x900
m4_q75.webp: webp.Decode: *image.NRGBA 675x900
m4_q75.webp: webp.DecodeConfig: color.RGBAModel 675x900
100x150_lossy.webp: image.Decode: webp *image.NYCbCrA 100x150
100x150_lossy.webp: image.DecodeConfig: webp color.NYCbCrAModel 100x150
100x150_lossy.webp: webp.Decode: *image.NRGBA 100x150
100x150_lossy.webp: webp.DecodeConfig: color.RGBAModel 100x150
100x150_lossless.webp: image.Decode: webp *image.NRGBA 100x150
100x150_lossless.webp: image.DecodeConfig: webp color.NRGBAModel 100x150
100x150_lossless.webp: webp.Decode: *image.NRGBA 100x150
100x150_lossless.webp: webp.DecodeConfig: color.RGBAModel 100x150
mux_wide_lossy.webp: image.Decode: error: webp: invalid format
mux_wide_lossy.webp: image.DecodeConfig: webp color.NYCbCrAModel 160x96
mux_wide_lossy.webp: webp.Decode: *image.NRGBA 160x96
mux_wide_lossy.webp: webp.DecodeConfig: color.RGBAModel 160x96
bomb: image.Decode: error: webp: invalid format
bomb: image.DecodeConfig: error: webp: invalid format
bomb: webp.Decode: error, limit exceeded: cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxPixels (4294901760 > 268435456)
bomb: webp.DecodeConfig: color.RGBAModel 65536x65535
`
