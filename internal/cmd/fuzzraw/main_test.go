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

package main

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// marshal encodes values as Go's fuzzing engine writes a corpus file
// (marshalCorpusFile in internal/fuzz/encoding.go, Go 1.27).
func marshal(vals ...any) []byte {
	b := bytes.NewBufferString(version + "\n")
	for _, val := range vals {
		switch t := val.(type) {
		case int, int8, int16, int64, uint, uint16, uint32, uint64, bool:
			fmt.Fprintf(b, "%T(%v)\n", t, t)
		case float32:
			if math.IsNaN(float64(t)) && math.Float32bits(t) != math.Float32bits(float32(math.NaN())) {
				fmt.Fprintf(b, "math.Float32frombits(0x%x)\n", math.Float32bits(t))
			} else {
				fmt.Fprintf(b, "%T(%v)\n", t, t)
			}
		case float64:
			if math.IsNaN(t) && math.Float64bits(t) != math.Float64bits(math.NaN()) {
				fmt.Fprintf(b, "math.Float64frombits(0x%x)\n", math.Float64bits(t))
			} else {
				fmt.Fprintf(b, "%T(%v)\n", t, t)
			}
		case string:
			fmt.Fprintf(b, "string(%q)\n", t)
		case rune:
			if utf8.ValidRune(t) {
				fmt.Fprintf(b, "rune(%q)\n", t)
			} else {
				fmt.Fprintf(b, "int32(%v)\n", t)
			}
		case byte:
			fmt.Fprintf(b, "byte(%q)\n", t)
		case []byte:
			fmt.Fprintf(b, "[]byte(%q)\n", t)
		default:
			panic(fmt.Sprintf("unsupported type: %T", t))
		}
	}
	return b.Bytes()
}

// TestConvertEveryType parses a file holding a value of every type the
// fuzzing engine writes, in each of its forms, and picks its []byte and
// string arguments.
func TestConvertEveryType(t *testing.T) {
	vals := []any{
		int(-7), int8(-128), int16(300), int64(math.MinInt64),
		uint(7), uint16(65535), uint32(1 << 31), uint64(math.MaxUint64),
		true, false,
		float32(1.5), float32(math.Inf(-1)), math.Float32frombits(0x7fc00001),
		float64(-0.25), math.Inf(1), math.NaN(), math.Float64frombits(0x7ff8000000000001),
		rune('ж'), rune(-1), byte(0), byte('\xff'),
		[]byte("RIFF\x00\xff"), "string \xfe",
	}
	file := marshal(vals...)
	got, err := parseCorpus(file)
	if err != nil {
		t.Fatalf("parseCorpus:\n%s\n%v", file, err)
	}
	if len(got) != len(vals) {
		t.Fatalf("%d values, want %d:\n%s", len(got), len(vals), file)
	}
	byteArg := len(vals) - 2
	for i, v := range got {
		if v.isBytes() != (i >= byteArg) {
			t.Errorf("value %d (%s): isBytes = %v", i, v.typ, v.isBytes())
		}
	}
	for _, c := range []struct {
		n    int
		want string
	}{
		{-1, "RIFF\x00\xff"},
		{byteArg, "RIFF\x00\xff"},
		{byteArg + 1, "string \xfe"},
	} {
		raw, err := convert(file, c.n)
		if err != nil || string(raw) != c.want {
			t.Errorf("convert(-arg %d) = %q, %v; want %q", c.n, raw, err, c.want)
		}
	}
}

// TestConvertRoundTrip checks that every byte value, and random data, come
// back unchanged from the engine's quoting.
func TestConvertRoundTrip(t *testing.T) {
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	inputs := [][]byte{nil, {}, all}
	rng := rand.New(rand.NewSource(1))
	for range 200 {
		b := make([]byte, rng.Intn(300))
		rng.Read(b)
		inputs = append(inputs, b)
	}
	for _, in := range inputs {
		// As in decoder.FuzzDecode: the data, then other arguments.
		for _, file := range [][]byte{
			marshal(in, byte(3), uint16(9), uint16(0)),
			marshal(uint8(1), string(in)),
		} {
			raw, err := convert(file, -1)
			if err != nil || !bytes.Equal(raw, in) {
				t.Fatalf("convert(%q) = %q, %v; want %q", file, raw, err, in)
			}
		}
	}
}

func TestConvertCommittedCorpus(t *testing.T) {
	path := filepath.Join("..", "..", "container", "testdata", "fuzz", "FuzzParse", "05f76a4b765967ba")
	raw, err := convertFile(path, -1)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/\xff\xff0\x000000000"; string(raw) != want {
		t.Errorf("got %q, want %q", raw, want)
	}
}

func TestConvertErrors(t *testing.T) {
	for _, c := range []struct {
		file string
		n    int
		want string
	}{
		{"", -1, "not a"},
		{"go test fuzz v1", -1, "not a"},
		{"go test fuzz v2\n[]byte(\"\")\n", -1, "not a"},
		{"go test fuzz v1\n\n  \n", -1, "no values"},
		{"go test fuzz v1\r\n[]byte(\"x\")\r\n", -1, ""},
		{"go test fuzz v1\nint(1)\nbool(true)\n", -1, "no []byte or string argument"},
		{"go test fuzz v1\n[]byte(\"x\")\nint(1)\n", 1, "argument 1 is int, not []byte or string"},
		{"go test fuzz v1\n[]byte(\"x\")\nint(1)\n", 2, "argument 2 requested, the file has 2"},
		{"go test fuzz v1\n[]byte(\n", -1, "malformed line"},
		{"go test fuzz v1\n\"x\"\n", -1, "expected a conversion with one argument"},
		{"go test fuzz v1\nint(1, 2)\n", -1, "expected a conversion with one argument"},
		{"go test fuzz v1\n[4]byte(\"x\")\n", -1, "expected []byte"},
		{"go test fuzz v1\n[]int(\"x\")\n", -1, "expected []byte"},
		{"go test fuzz v1\nstrings.Clone(\"x\")\n", -1, "unsupported selector"},
		{"go test fuzz v1\nmath.Sqrt(2)\n", -1, "unsupported selector"},
		{"go test fuzz v1\na.b.Float64frombits(2)\n", -1, "unsupported selector"},
		{"go test fuzz v1\ncomplex128(1)\n", -1, "unsupported type complex128"},
		{"go test fuzz v1\n(*T)(nil)\n", -1, "expected []byte or a primitive type"},
		{"go test fuzz v1\n[]byte(1)\n", -1, "string literal required for []byte"},
		{"go test fuzz v1\nstring(x)\n", -1, "string literal required for string"},
		{"go test fuzz v1\n[]byte(\"\\q\")\n", -1, "malformed line"},
		{"go test fuzz v1\nint(x)\n", -1, "literal required for int"},
		{"go test fuzz v1\nint(-x)\n", -1, "literal required for int"},
		{"go test fuzz v1\nint(+1)\n", -1, "literal required for int"},
		{"go test fuzz v1\nfloat64(-NaN)\n", -1, "literal required for float64"},
		{"go test fuzz v1\nint(f(1))\n", -1, "literal required for int"},
		{"go test fuzz v1\nint(-\"1\")\n", -1, "literal required for int"},
	} {
		_, err := convert([]byte(c.file), c.n)
		if c.want == "" {
			if err != nil {
				t.Errorf("convert(%q, %d): %v", c.file, c.n, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("convert(%q, %d) = %v, want an error containing %q", c.file, c.n, err, c.want)
		}
	}
}

// runCmd runs the command and returns its exit status and output.
func runCmd(args ...string) (status int, stdout, stderr string) {
	var o, e bytes.Buffer
	status = run(args, &o, &e)
	return status, o.String(), e.String()
}

func TestRunStdout(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "abc")
	if err := os.WriteFile(file, marshal([]byte("one"), uint8(2), "two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, out, errs := runCmd(file); status != 0 || out != "one" || errs != "" {
		t.Errorf("fuzzraw file = %d, %q, %q", status, out, errs)
	}
	if status, out, errs := runCmd("-arg", "2", file); status != 0 || out != "two" || errs != "" {
		t.Errorf("fuzzraw -arg 2 file = %d, %q, %q", status, out, errs)
	}
	if status, out, errs := runCmd("-arg", "1", file); status != 1 || out != "" || !strings.Contains(errs, "argument 1 is byte") {
		t.Errorf("fuzzraw -arg 1 file = %d, %q, %q", status, out, errs)
	}
	if status, _, errs := runCmd(filepath.Join(dir, "missing")); status != 1 || !strings.Contains(errs, "missing") {
		t.Errorf("fuzzraw missing = %d, %q", status, errs)
	}
	var e bytes.Buffer
	if status := run([]string{file}, failingWriter{}, &e); status != 1 || !strings.Contains(e.String(), "write failed") {
		t.Errorf("fuzzraw file > failing writer = %d, %q", status, e.String())
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestRunUsage(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"a", "b"},
		{"-arg"},
		{"-o"},
		{"-x", "a"},
		{"-o", t.TempDir()},
	} {
		if status, out, errs := runCmd(args...); status != 2 || out != "" || !strings.Contains(errs, "usage: fuzzraw") {
			t.Errorf("fuzzraw %q = %d, %q, %q; want the usage and status 2", args, status, out, errs)
		}
	}
}

func TestRunDir(t *testing.T) {
	corpus := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		p := filepath.Join(corpus, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("0a", marshal([]byte("first"), uint8(1)))
	write("0b", marshal([]byte{}, uint8(2)))
	write("0c", []byte("not a corpus file"))
	if err := os.Mkdir(filepath.Join(corpus, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "1a")
	if err := os.WriteFile(elsewhere, marshal("third"), 0o644); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "raw", "nested")
	status, stdout, errs := runCmd("-o", out, corpus, elsewhere, filepath.Join(corpus, "missing"))
	if status != 1 || stdout != "" {
		t.Errorf("status %d, stdout %q; want 1 and nothing", status, stdout)
	}
	for _, want := range []string{"0c: not a", "missing"} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr %q does not mention %q", errs, want)
		}
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(out, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		got[e.Name()] = string(b)
	}
	want := map[string]string{"0a": "first", "0b": "", "1a": "third"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("wrote %v, want %v", got, want)
	}

	// A clean run exits with 0.
	if status, _, errs := runCmd("-o", out, elsewhere); status != 0 || errs != "" {
		t.Errorf("fuzzraw -o out file = %d, %q", status, errs)
	}
	// An output that cannot be written.
	if err := os.Mkdir(filepath.Join(out, "2a"), 0o755); err != nil {
		t.Fatal(err)
	}
	two := filepath.Join(t.TempDir(), "2a")
	if err := os.WriteFile(two, marshal([]byte("x")), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, _, errs := runCmd("-o", out, two); status != 1 || !strings.Contains(errs, "2a") {
		t.Errorf("fuzzraw -o out (dir in the way) = %d, %q", status, errs)
	}
	// An output directory that cannot be created.
	if status, _, errs := runCmd("-o", filepath.Join(elsewhere, "x"), elsewhere); status != 1 || errs == "" {
		t.Errorf("fuzzraw -o file/x = %d, %q", status, errs)
	}
}

func TestCorpusFilesUnreadableDir(t *testing.T) {
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("the directory stays readable (running as root, or no permission bits here)")
	}
	var reported []error
	files := corpusFiles([]string{locked}, func(err error) { reported = append(reported, err) })
	if len(files) != 0 || len(reported) != 1 {
		t.Errorf("corpusFiles = %q, reported %v; want nothing and one error", files, reported)
	}
}
