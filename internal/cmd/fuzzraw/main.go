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

// Command fuzzraw writes the inputs of a Go fuzz corpus as raw files, so that
// tools which read plain files (dwebp, webpinfo, a WebPAnimDecoder harness
// such as the anim_raw oracle) can replay what the fuzzer found. It is a
// development tool, not part of the library.
//
// A corpus file, under testdata/fuzz/FuzzX/ of a package or under
// $(go env GOCACHE)/fuzz/<import path>/FuzzX/, holds the arguments of one
// call of the fuzz function in the "go test fuzz v1" encoding: a version
// line, then one Go expression per argument, such as []byte("RIFF...") or
// uint8(3). fuzzraw writes one argument of each file, by default the first
// []byte or string one (the file's data in the decoder's fuzz targets);
// -arg selects another, counting from 0.
//
// Usage:
//
//	go run ./internal/cmd/fuzzraw [-arg n] file > out.webp
//	go run ./internal/cmd/fuzzraw [-arg n] -o dir path...
//
// Without -o it writes the argument of one corpus file to standard output.
// With -o it writes one file into dir for every corpus file named, or found
// directly in a directory named, under the corpus file's own name (a hash
// of its content). It reports the files it cannot convert and goes on with
// the others; the exit status is then 1.
//
// fuzzraw only converts: it compares nothing. To compare go-webp with
// libwebp on a corpus (verdicts, frame tables, posters), replay it through
// the decoder package's TestInteropReplayCorpus (-tags interop), which
// reads the corpus files as they are; the comment at the top of
// .github/fuzz/campaign.sh shows how. To look at what a libwebp tool makes
// of each input, convert the corpus first. This writes anim_raw's output
// for each input of decoder.FuzzDecode (the verdict of WebPAnimDecoder in
// info.txt, and its frames) into /tmp/out, and checks nothing:
//
//	go run ./internal/cmd/fuzzraw -o /tmp/raw \
//	    "$(go env GOCACHE)/fuzz/github.com/kolesa-team/go-webp/v2/decoder/FuzzDecode" \
//	    decoder/testdata/fuzz/FuzzDecode
//	for f in /tmp/raw/*; do
//	    mkdir -p "/tmp/out/${f##*/}" && anim_raw "$f" "/tmp/out/${f##*/}"
//	done
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the whole command; it returns the exit status.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fuzzraw", flag.ContinueOnError)
	fs.SetOutput(stderr)
	arg := fs.Int("arg", -1, "write argument `n` of each corpus file, counting from 0; -1 for the first []byte or string argument")
	out := fs.String("o", "", "write one file per corpus file into `dir` (created if needed) instead of standard output")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: fuzzraw [-arg n] file")
		fmt.Fprintln(stderr, "       fuzzraw [-arg n] -o dir path...")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	paths := fs.Args()
	if len(paths) == 0 || (*out == "" && len(paths) != 1) {
		fs.Usage()
		return 2
	}
	if *out == "" {
		raw, err := convertFile(paths[0], *arg)
		if err == nil {
			_, err = stdout.Write(raw)
		}
		if err != nil {
			fmt.Fprintf(stderr, "fuzzraw: %v\n", err)
			return 1
		}
		return 0
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		fmt.Fprintf(stderr, "fuzzraw: %v\n", err)
		return 1
	}
	status := 0
	for _, file := range corpusFiles(paths, func(err error) {
		fmt.Fprintf(stderr, "fuzzraw: %v\n", err)
		status = 1
	}) {
		raw, err := convertFile(file, *arg)
		if err == nil {
			err = os.WriteFile(filepath.Join(*out, filepath.Base(file)), raw, 0o644)
		}
		if err != nil {
			fmt.Fprintf(stderr, "fuzzraw: %v\n", err)
			status = 1
		}
	}
	return status
}

// corpusFiles returns the files named in paths and the regular files directly
// inside the directories named there, reporting the paths it cannot read.
func corpusFiles(paths []string, report func(error)) []string {
	var files []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			report(err)
			continue
		}
		if !info.IsDir() {
			files = append(files, p)
			continue
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			report(err)
			continue
		}
		for _, e := range entries {
			if e.Type().IsRegular() {
				files = append(files, filepath.Join(p, e.Name()))
			}
		}
	}
	return files
}

// convertFile reads a corpus file and returns argument n of it (see raw).
func convertFile(path string, n int) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw, err := convert(data, n)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return raw, nil
}

// value is one argument of a corpus file.
type value struct {
	typ string // the Go type it is written as, e.g. "[]byte" or "uint8"
	raw []byte // the bytes of a []byte or string value
}

func (v value) isBytes() bool { return v.typ == "[]byte" || v.typ == "string" }

// convert returns argument n (counting from 0) of the corpus file data, which
// must be a []byte or a string; for n < 0, the first such argument.
func convert(data []byte, n int) ([]byte, error) {
	vals, err := parseCorpus(data)
	if err != nil {
		return nil, err
	}
	if n < 0 {
		for _, v := range vals {
			if v.isBytes() {
				return v.raw, nil
			}
		}
		return nil, errors.New("no []byte or string argument")
	}
	if n >= len(vals) {
		return nil, fmt.Errorf("argument %d requested, the file has %d", n, len(vals))
	}
	if !vals[n].isBytes() {
		return nil, fmt.Errorf("argument %d is %s, not []byte or string", n, vals[n].typ)
	}
	return vals[n].raw, nil
}

// version is the first line of a corpus file (internal/fuzz encVersion1).
const version = "go test fuzz v1"

// parseCorpus splits a corpus file into its values, following the decoder of
// Go's fuzzing engine (unmarshalCorpusFile in internal/fuzz/encoding.go): a
// version line, then one value per non-blank line.
func parseCorpus(data []byte) ([]value, error) {
	lines := bytes.Split(data, []byte("\n"))
	if len(lines) < 2 || string(bytes.TrimSuffix(lines[0], []byte("\r"))) != version {
		return nil, fmt.Errorf("not a %q corpus file", version)
	}
	var vals []value
	for _, line := range lines[1:] {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		v, err := parseValue(string(line))
		if err != nil {
			return nil, fmt.Errorf("malformed line %q: %w", line, err)
		}
		vals = append(vals, v)
	}
	if len(vals) == 0 {
		return nil, errors.New("no values")
	}
	return vals, nil
}

// primitives are the other types a corpus file may hold.
var primitives = map[string]bool{
	"bool": true, "byte": true, "rune": true, "float32": true, "float64": true,
	"int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true,
}

// parseValue parses one value line, T(literal). Only []byte and string
// values are decoded; the others are checked for their form (a conversion
// of a literal, a negated literal or NaN/Inf, or math.Float32frombits or
// math.Float64frombits of a literal) and kept by type only.
func parseValue(line string) (value, error) {
	expr, err := parser.ParseExpr(line)
	if err != nil {
		return value{}, err
	}
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return value{}, errors.New("expected a conversion with one argument")
	}
	arg := call.Args[0]
	var typ string
	switch fun := call.Fun.(type) {
	case *ast.ArrayType:
		if elt, ok := fun.Elt.(*ast.Ident); !ok || fun.Len != nil || elt.Name != "byte" {
			return value{}, errors.New("expected []byte")
		}
		typ = "[]byte"
	case *ast.SelectorExpr:
		pkg, ok := fun.X.(*ast.Ident)
		if !ok || pkg.Name != "math" || (fun.Sel.Name != "Float32frombits" && fun.Sel.Name != "Float64frombits") {
			return value{}, errors.New("unsupported selector")
		}
		typ = "math." + fun.Sel.Name
	case *ast.Ident:
		if fun.Name != "string" && !primitives[fun.Name] {
			return value{}, fmt.Errorf("unsupported type %s", fun.Name)
		}
		typ = fun.Name
	default:
		return value{}, errors.New("expected []byte or a primitive type")
	}
	if typ == "[]byte" || typ == "string" {
		lit, ok := arg.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return value{}, fmt.Errorf("string literal required for %s", typ)
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return value{}, err
		}
		return value{typ: typ, raw: []byte(s)}, nil
	}
	switch a := arg.(type) {
	case *ast.BasicLit:
		return value{typ: typ}, nil
	case *ast.Ident:
		if a.Name == "true" || a.Name == "false" || a.Name == "NaN" {
			return value{typ: typ}, nil
		}
	case *ast.UnaryExpr:
		// -1, -1.5, +Inf, -Inf.
		if x, ok := a.X.(*ast.BasicLit); ok && a.Op == token.SUB && x.Kind != token.STRING {
			return value{typ: typ}, nil
		}
		if x, ok := a.X.(*ast.Ident); ok && (a.Op == token.SUB || a.Op == token.ADD) && x.Name == "Inf" {
			return value{typ: typ}, nil
		}
	}
	return value{}, fmt.Errorf("literal required for %s", typ)
}
