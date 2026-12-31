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

package encoder

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"slices"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/rowdiff"
)

// pixelsAreSimilar is PixelsAreSimilar on two RGBA pixels, src of the
// previous canvas and dst of the current one: their alphas are equal and
// each color channel differs by at most maxDiff times 255 / alpha (limit
// is 255*maxDiff), so that any two colors under alpha 0 are similar.
// TestRowDiff checks rowdiff.Lossy with it.
func pixelsAreSimilar(src, dst []byte, limit int) bool {
	a := int(dst[3])
	return int(src[3]) == a &&
		absDiff(src[0], dst[0])*a <= limit &&
		absDiff(src[1], dst[1])*a <= limit &&
		absDiff(src[2], dst[2])*a <= limit
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// TestAnimRowDiffKernels runs the tests that pin the lossy rectangles and
// files of the encoder with each kernel of rowdiff.Lossy in turn (the
// other tests use the one the CPU selects): TestRowDiff and libwebp's
// RefineRect and frame sequence vectors, which pin the rectangles, the
// only output that the kernel decides, and without -short the hashes of
// TestAnimationEncoderIdentity and TestAnimationEncoderDeterminism. The
// kernel reaches those outputs only if the encoder's lossy search calls
// rowdiff.Lossy, which TestLossyDiffIsRowdiff checks.
func TestAnimRowDiffKernels(t *testing.T) {
	for _, k := range rowdiff.Kernels() {
		t.Run(k, func(t *testing.T) {
			defer rowdiff.SetKernelForTest(k)()
			t.Run("RowDiff", TestRowDiff)
			t.Run("RefineRectVectors", TestRefineRectVectors)
			t.Run("AnimSeqVectors", TestAnimSeqVectors)
			if !testing.Short() {
				t.Run("Identity", TestAnimationEncoderIdentity)
				t.Run("Determinism", TestAnimationEncoderDeterminism)
			}
		})
	}
}

// animBenchDiff sets the kernel of rowdiff.Lossy for the encoder's
// benchmarks to the one ANIM_BENCH_DIFF names: one of rowdiff.Kernels,
// that is go, and neon, sse41, avx2 or avx512 as the CPU has them. If the
// variable is unset or empty, the benchmarks run the kernel that the CPU
// selects. It returns the function that restores the kernel. The switch
// reaches the encoder's lossy search because that search calls
// rowdiff.Lossy, which TestLossyDiffIsRowdiff checks.
//
// To compare kernels, run one test binary from one path and one working
// directory, with ANIM_BENCH_DIFF set for every kernel, the default
// included; do not compare with a run that leaves it unset. Pad the
// environment with a variable that nothing reads, so that it has the same
// size in every run: give it one byte for each byte that the kernel's
// name is shorter than the longest name compared (for go, sse41, avx2 and
// avx512: PAD=xxxx, PAD=x, PAD=xx and PAD=; for go and neon: PAD=xx and
// PAD=). Rotate the order of the kernels from one round to the next. A
// path a few bytes longer has moved the timings of one binary by several
// percent, and the size of the environment may do the same.
func animBenchDiff(b *testing.B) (restore func()) {
	k := os.Getenv("ANIM_BENCH_DIFF")
	if k == "" {
		return func() {}
	}
	if !slices.Contains(rowdiff.Kernels(), k) {
		b.Fatalf("ANIM_BENCH_DIFF=%s: not one of %v", k, rowdiff.Kernels())
	}
	return rowdiff.SetKernelForTest(k)
}

// TestLossyDiffIsRowdiff checks, on the source of anim_rect.go, that the
// lossy search of minimizeChangeRect compares its rows with rowdiff.Lossy
// and with nothing else:
//   - the only assignments to diff are diff := rowdiff.Lossy and, under
//     if lossless, diff = losslessDiff;
//   - every call in the function is to diff, min or max, or to the
//     methods row and empty;
//   - every loop is a loop over the rows (for y := ...).
//
// The kernels give the results of the Go code, so a search that compared
// its rows in some other way would pass every other test, and the kernel
// that TestAnimRowDiffKernels and ANIM_BENCH_DIFF (animBenchDiff) select
// would never run. A run-time probe cannot tell them apart from the
// encoder: Lossy clamps large limits and sends negative ones to the Go
// code, so every kernel gives the Go code's results for every limit. Any
// new call or loop in minimizeChangeRect has to be added here.
func TestLossyDiffIsRowdiff(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "anim_rect.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var fn *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "minimizeChangeRect" {
			fn = fd
		}
	}
	if fn == nil {
		t.Fatal("anim_rect.go: no func minimizeChangeRect")
	}
	text := func(n ast.Node) string {
		var b bytes.Buffer
		if err := printer.Fprint(&b, fset, n); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	isIdent := func(e ast.Expr, name string) bool {
		id, ok := e.(*ast.Ident)
		return ok && id.Name == name
	}
	// where names the statements around the last node of stack, from the
	// outermost: "if <cond>: " for the body of an if, "else of if <cond>: "
	// for its else, and the kind of any other statement with a body.
	where := func(stack []ast.Node) string {
		var s string
		for i, n := range stack[:len(stack)-1] {
			switch n := n.(type) {
			case *ast.IfStmt:
				if stack[i+1] == n.Else {
					s += "else of "
				}
				s += "if " + text(n.Cond) + ": "
			case *ast.ForStmt, *ast.RangeStmt:
				s += "for: "
			case *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
				s += "switch: "
			case *ast.FuncLit:
				s += "func: "
			}
		}
		return s
	}
	var assigns, bad []string
	var stack []ast.Node
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, l := range n.Lhs {
				if isIdent(l, "diff") {
					assigns = append(assigns, where(stack)+text(n))
				}
			}
		case *ast.ValueSpec:
			for _, id := range n.Names {
				if id.Name == "diff" {
					assigns = append(assigns, where(stack)+"var "+text(n))
				}
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND && isIdent(n.X, "diff") {
				assigns = append(assigns, where(stack)+text(n))
			}
		case *ast.CallExpr:
			ok := false
			switch fun := n.Fun.(type) {
			case *ast.Ident:
				ok = fun.Name == "diff" || fun.Name == "min" || fun.Name == "max"
			case *ast.SelectorExpr:
				ok = fun.Sel.Name == "row" || fun.Sel.Name == "empty"
			}
			if !ok {
				bad = append(bad, "call "+text(n))
			}
		case *ast.ForStmt:
			if a, ok := n.Init.(*ast.AssignStmt); !ok || a.Tok != token.DEFINE || len(a.Lhs) != 1 || !isIdent(a.Lhs[0], "y") {
				bad = append(bad, "loop at "+fset.Position(n.Pos()).String())
			}
		case *ast.RangeStmt:
			bad = append(bad, "loop over "+text(n.X))
		}
		return true
	})
	if want := []string{"diff := rowdiff.Lossy", "if lossless: diff = losslessDiff"}; !slices.Equal(assigns, want) {
		t.Errorf("anim_rect.go: minimizeChangeRect: assignments to diff %q, want %q", assigns, want)
	}
	for _, b := range bad {
		t.Errorf("anim_rect.go: minimizeChangeRect: %s; want only calls of diff, min, max, row and empty, and only loops over y", b)
	}
}
