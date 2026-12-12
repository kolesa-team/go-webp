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
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// fuzzCorpusVersion is the first line of a corpus file of Go's fuzzing
// engine.
const fuzzCorpusVersion = "go test fuzz v1"

// fuzzCorpusInput returns the first []byte or string value of a corpus file
// of Go's fuzzing engine: a version line, then one value per line, such as
// []byte("RIFF...") or uint8(3). The fuzz targets of this module take the
// input first.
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
	return nil, errors.New("no []byte or string value")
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
