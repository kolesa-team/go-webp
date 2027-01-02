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
	"runtime"
	"slices"
	"strings"
	"testing"
)

// xImageWebP holds the packages of golang.org/x/image/webp with their
// imports, as in x/image v0.49.0 (in v0.10.0 webp does not import bufio,
// which changes nothing here). That module is not a dependency of this
// one, so TestXImageRegistersFirst takes them from here.
var xImageWebP = map[string][]string{
	"golang.org/x/image/webp": {"bufio", "bytes", "errors", "golang.org/x/image/riff",
		"golang.org/x/image/vp8", "golang.org/x/image/vp8l", "image", "image/color", "io"},
	"golang.org/x/image/riff": {"errors", "io", "io/ioutil", "math"},
	"golang.org/x/image/vp8":  {"errors", "image", "io"},
	"golang.org/x/image/vp8l": {"bufio", "errors", "image", "image/color", "io"},
}

// initOrder returns the order in which Go initializes the packages of
// imports (each package with its imports; an import outside the map is
// taken as initialized), as the specification says since Go 1.21:
// repeatedly the first package, by import path, that is not initialized
// yet and all of whose imports are.
func initOrder(t *testing.T, imports map[string][]string) []string {
	pkgs := make([]string, 0, len(imports))
	for p := range imports {
		pkgs = append(pkgs, p)
	}
	slices.Sort(pkgs)
	done := make(map[string]bool, len(pkgs))
	order := make([]string, 0, len(pkgs))
	for len(order) < len(pkgs) {
		next := slices.IndexFunc(pkgs, func(p string) bool {
			return !done[p] && !slices.ContainsFunc(imports[p], func(i string) bool {
				_, known := imports[i]
				return known && !done[i]
			})
		})
		if next < 0 {
			t.Fatalf("import cycle among %d packages", len(pkgs)-len(order))
		}
		done[pkgs[next]] = true
		order = append(order, pkgs[next])
	}
	return order
}

// TestXImageRegistersFirst checks what the README (Decode) and the package
// documentation say: in a program that links in golang.org/x/image/webp
// too, Go initializes it before this package, whatever the order and the
// place of the imports, so it registers the "webp" format first and
// image.Decode uses it. The order of initialization depends only on the
// import paths and the imports of the two packages and of everything they
// import (the rest of the program initializes in between without moving
// them), so the test computes it from `go list -deps` of this package and
// xImageWebP, for every target that CI tests or vets. Today this package
// waits for runtime/debug (internal/bufpool, internal/workers), which
// comes after golang.org/x/image/webp. Probes with x/image v0.10.0 to
// v0.49.0, both imports in either order, directly and through other
// packages, gave the same order under GODEBUG=inittrace=1 on darwin/arm64,
// darwin/amd64, linux/amd64, linux/386, linux/arm64 and js/wasm.
// TestInteropXImage checks the outcome with x/image itself.
func TestXImageRegistersFirst(t *testing.T) {
	switch runtime.GOOS {
	case "js", "wasip1", "ios", "android":
		t.Skip("cannot run the go command on " + runtime.GOOS)
	}
	gocmd, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go command not found:", err)
	}
	targets := []struct{ goos, goarch, tags string }{
		{"linux", "amd64", ""}, {"linux", "amd64", "purego"},
		{"linux", "arm64", ""}, {"linux", "arm64", "purego"},
		{"darwin", "arm64", ""}, {"darwin", "amd64", ""}, {"windows", "amd64", ""},
		{"linux", "386", ""}, {"linux", "riscv64", ""}, {"linux", "ppc64le", ""},
		{"linux", "s390x", ""}, {"js", "wasm", ""}, {"wasip1", "wasm", ""},
	}
	if testing.Short() {
		targets = targets[:1]
	}
	// The packages of xImageWebP import nothing else outside the standard
	// library; listing those with this package gives the whole graph.
	var std []string
	for _, imports := range xImageWebP {
		for _, i := range imports {
			if _, ok := xImageWebP[i]; !ok && !slices.Contains(std, i) {
				std = append(std, i)
			}
		}
	}
	const self = "github.com/kolesa-team/go-webp/v2/webp"
	for _, tg := range targets {
		name := tg.goos + "/" + tg.goarch
		if tg.tags != "" {
			name += "," + tg.tags
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := []string{"list", "-deps", "-tags=" + tg.tags, "-f", "{{.ImportPath}}{{range .Imports}} {{.}}{{end}}", "."}
			cmd := exec.Command(gocmd, append(args, std...)...)
			cmd.Env = append(os.Environ(), "GOOS="+tg.goos, "GOARCH="+tg.goarch, "GOWORK=off", "GOTOOLCHAIN=local", "GOFLAGS=")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("go list: %v\n%s", err, stderr.Bytes())
			}
			imports := map[string][]string{}
			for line := range strings.Lines(string(out)) {
				if f := strings.Fields(line); len(f) > 0 {
					imports[f[0]] = f[1:]
				}
			}
			if _, ok := imports[self]; !ok {
				t.Fatalf("go list does not list %s", self)
			}
			for p, i := range xImageWebP {
				imports[p] = i
			}
			order := initOrder(t, imports)
			x, s := slices.Index(order, "golang.org/x/image/webp"), slices.Index(order, self)
			if x > s {
				t.Errorf("%s now initializes before golang.org/x/image/webp (%d, %d of %d packages): "+
					"image.Decode would use this package when both are linked in; "+
					"the README (Decode) and the package documentation say otherwise", self, s, x, len(order))
			}
		})
	}
}
