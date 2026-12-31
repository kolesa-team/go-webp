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

package rowdiff

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
	"testing"
)

// funcBody returns the statements of the function name of the Go source
// file, printed without comments, one line of text per element, with the
// indentation trimmed.
func funcBody(t *testing.T, file, name string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Recv != nil || fd.Name.Name != name {
			continue
		}
		var lines []string
		for _, s := range fd.Body.List {
			var b bytes.Buffer
			if err := printer.Fprint(&b, fset, s); err != nil {
				t.Fatal(err)
			}
			for _, l := range strings.Split(b.String(), "\n") {
				lines = append(lines, strings.TrimSpace(l))
			}
		}
		return lines
	}
	t.Fatalf("%s: no func %s", file, name)
	return nil
}

// TestLossyDispatch checks, on the source, the path from Lossy to the
// kernels of every architecture: Lossy calls lossy, and lossy tries the
// conditions that TestKernelChoice checks from the highest level down,
// each before the kernel of its level, then the Go code. The kernels give
// the results of the Go code, so no other test sees a row sent past a
// kernel: the tests and benchmarks of a level, and ANIM_BENCH_DIFF in the
// encoder, would run another one under its name. TestKernelRuns checks at
// run time that a kernel, and not the Go code, runs; this test checks
// which one. It has no build tag, so every CI job checks every file.
func TestLossyDispatch(t *testing.T) {
	for _, f := range []struct {
		file, name string
		body       []string
	}{
		{"rowdiff.go", "Lossy", []string{
			"c = c[:len(p)]",
			"if limit < 0 {",
			"return lossyGo(p, c, limit)",
			"}",
			"return lossy(p, c, min(limit, maxLimit))",
		}},
		{"rowdiff_amd64.go", "lossy", []string{
			"n := len(p) / 4",
			"switch {",
			"case runsAVX512(n):",
			"return lossyAVX512(&p[0], &c[0], n, limit)",
			"case runsAVX2(n):",
			"return lossyAVX2(&p[0], &c[0], n, limit)",
			"case runsSSE41(n):",
			"return lossySSE41(&p[0], &c[0], n, limit)",
			"}",
			"return lossyGo(p, c, limit)",
		}},
		{"rowdiff_arm64.go", "lossy", []string{
			"if n := len(p) / 4; neonFor(n) {",
			"return lossyNEON(&p[0], &c[0], n, limit)",
			"}",
			"return lossyGo(p, c, limit)",
		}},
		{"rowdiff_generic.go", "lossy", []string{
			"return lossyGo(p, c, limit)",
		}},
	} {
		got := funcBody(t, f.file, f.name)
		if g, w := strings.Join(got, "\n"), strings.Join(f.body, "\n"); g != w {
			t.Errorf("%s: %s is\n\t%s\nwant\n\t%s", f.file, f.name,
				strings.ReplaceAll(g, "\n", "\n\t"), strings.ReplaceAll(w, "\n", "\n\t"))
		}
	}
}
