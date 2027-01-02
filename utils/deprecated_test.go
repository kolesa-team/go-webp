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

package utils

import (
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestVp8EncStatusDeprecated checks that Vp8EncStatus and its constants
// carry a "Deprecated:" paragraph, which go doc, gopls and staticcheck
// recognize.
func TestVp8EncStatusDeprecated(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "vp8.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := doc.NewFromFiles(fset, []*ast.File{f}, "github.com/kolesa-team/go-webp/v2/utils")
	if err != nil {
		t.Fatal(err)
	}
	deprecated := func(text string) bool { return strings.Contains("\n\n"+text, "\n\nDeprecated: ") }
	found := false
	for _, typ := range pkg.Types {
		switch typ.Name {
		case "Vp8EncStatus":
			found = true
			if !deprecated(typ.Doc) {
				t.Errorf("Vp8EncStatus is not marked deprecated:\n%s", typ.Doc)
			}
			if len(typ.Consts) != 1 || !deprecated(typ.Consts[0].Doc) {
				t.Errorf("the constants of Vp8EncStatus are not marked deprecated")
			}
		case "VP8StatusCode":
			if deprecated(typ.Doc) {
				t.Errorf("VP8StatusCode is marked deprecated")
			}
		}
	}
	if !found {
		t.Fatal("no type Vp8EncStatus")
	}
}
