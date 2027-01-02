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

package decoder

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// fuzzCorpusVersion is the first line of a corpus file of Go's fuzzing
// engine.
const fuzzCorpusVersion = "go test fuzz v1"

// errNoInputValue is the error of fuzzCorpusInput for a corpus file without
// a []byte or string value: the corpus of a fuzz target that takes numbers
// or booleans only, such as internal/resample's FuzzRescale.
var errNoInputValue = errors.New("no []byte or string value")

// fuzzCorpusInput returns the first []byte or string value of a corpus file
// of Go's fuzzing engine: a version line, then one value per line, such as
// []byte("RIFF...") or uint8(3). The fuzz targets of this module that read
// WebP files take the file first.
func fuzzCorpusInput(data []byte) ([]byte, error) {
	lines := strings.Split(string(data), "\n")
	if strings.TrimSpace(lines[0]) != fuzzCorpusVersion {
		return nil, fmt.Errorf("not a %q corpus file", fuzzCorpusVersion)
	}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		for _, typ := range []string{"[]byte(", "string("} {
			if strings.HasPrefix(line, typ) && strings.HasSuffix(line, ")") {
				s, err := strconv.Unquote(line[len(typ) : len(line)-1])
				if err != nil {
					return nil, fmt.Errorf("value %q: %v", line, err)
				}
				return []byte(s), nil
			}
		}
	}
	return nil, errNoInputValue
}

// replayFileInput decides what TestInteropReplayCorpus does with a file
// under a directory of REPLAY_CORPUS. A corpus file of Go's fuzzing engine
// gives its first []byte or string value, or is skipped (skip is true)
// when it has none: such a file belongs to a fuzz target that reads no
// WebP file, and a fuzzing cache holds the corpora of every target. A
// value that does not unquote is an error, and any other file is a raw
// input (internal/cmd/fuzzraw writes them), replayed as it is.
func replayFileInput(data []byte) (input []byte, skip bool, err error) {
	if !bytes.HasPrefix(data, []byte(fuzzCorpusVersion)) {
		return data, false, nil
	}
	input, err = fuzzCorpusInput(data)
	if errors.Is(err, errNoInputValue) {
		return nil, true, nil
	}
	return input, false, err
}

func TestFuzzCorpusInput(t *testing.T) {
	for _, tt := range []struct {
		file string
		want string // "" for an error
	}{
		{"go test fuzz v1\n[]byte(\"RIFF\\x00\\xff\")\nuint8(3)\n", "RIFF\x00\xff"},
		{"go test fuzz v1\r\nuint8(3)\r\nstring(\"ab\")\r\n", "ab"},
		{"go test fuzz v1\n[]byte(`a\"b`)\n", "a\"b"},
		{"go test fuzz v1\nuint8(3)\n", ""},
		{"go test fuzz v1\n[]byte(\"\\q\")\n", ""},
		{"RIFF\x00\x00\x00\x00WEBP", ""},
	} {
		got, err := fuzzCorpusInput([]byte(tt.file))
		if tt.want == "" && err == nil || tt.want != "" && (err != nil || string(got) != tt.want) {
			t.Errorf("%q: %q, %v; want %q", tt.file, got, err, tt.want)
		}
	}
}

func TestReplayFileInput(t *testing.T) {
	for _, tt := range []struct {
		name, file string
		want       string // the input, unless skip or fail
		skip, fail bool
	}{
		{name: "bytes", file: "go test fuzz v1\n[]byte(\"RIFF\\x00\")\nuint8(3)\n", want: "RIFF\x00"},
		{name: "string", file: "go test fuzz v1\nbool(true)\nstring(\"ab\")\n", want: "ab"},
		// FuzzRescale's arguments, and FuzzConvertYCbCr's: numbers only.
		{name: "integers", file: "go test fuzz v1\nuint16(5)\nuint8(2)\nint64(-7)\n", skip: true},
		{name: "scalars", file: "go test fuzz v1\nbyte('\\x02')\nint8(-5)\nbool(false)\n", skip: true},
		{name: "version only", file: "go test fuzz v1\n", skip: true},
		{name: "bad quote", file: "go test fuzz v1\nuint8(1)\n[]byte(\"\\q\")\n", fail: true},
		{name: "unterminated", file: "go test fuzz v1\nstring(\"ab)\n", fail: true},
		{name: "bad version", file: "go test fuzz v1x\n[]byte(\"a\")\n", fail: true},
		{name: "raw", file: "RIFF\x00\x00\x00\x00WEBP", want: "RIFF\x00\x00\x00\x00WEBP"},
		{name: "raw empty", file: "", want: ""},
	} {
		input, skip, err := replayFileInput([]byte(tt.file))
		switch {
		case tt.fail:
			if err == nil || errors.Is(err, errNoInputValue) {
				t.Errorf("%s: %q, skip %v, %v; want an error", tt.name, input, skip, err)
			}
		case err != nil || skip != tt.skip || !tt.skip && string(input) != tt.want:
			t.Errorf("%s: %q, skip %v, %v; want %q, skip %v", tt.name, input, skip, err, tt.want, tt.skip)
		}
	}
}
