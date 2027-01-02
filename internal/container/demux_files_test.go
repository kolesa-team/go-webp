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

package container

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// demuxFilesDir holds the files of the verdict table (demuxCases), one
// NAME.webp per row, for the tests of other packages that cannot build
// the rows: the decoder's FuzzAnimDecode seeds its corpus with them.
const demuxFilesDir = "testdata/demux"

// TestDemuxVerdictFiles requires demuxFilesDir to hold exactly the rows of
// the verdict table, byte for byte. With DEMUX_FILES_UPDATE=1 it writes
// them instead (and removes the files of rows that are gone).
func TestDemuxVerdictFiles(t *testing.T) {
	want := map[string][]byte{}
	for _, c := range demuxCases() {
		want[c.name+".webp"] = c.data
	}
	names, err := filepath.Glob(filepath.Join(demuxFilesDir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, name := range names {
		have[filepath.Base(name)] = true
	}
	if os.Getenv("DEMUX_FILES_UPDATE") == "1" {
		if err := os.MkdirAll(demuxFilesDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name := range have {
			if want[name] == nil {
				if err := os.Remove(filepath.Join(demuxFilesDir, name)); err != nil {
					t.Fatal(err)
				}
			}
		}
		for name, data := range want {
			if err := os.WriteFile(filepath.Join(demuxFilesDir, name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("wrote %d files to %s", len(want), demuxFilesDir)
		return
	}
	var stale []string
	for name := range have {
		if want[name] == nil {
			stale = append(stale, name)
		}
	}
	for name, data := range want {
		if got, err := os.ReadFile(filepath.Join(demuxFilesDir, name)); err != nil || !bytes.Equal(got, data) {
			stale = append(stale, name)
		}
	}
	if len(stale) > 0 {
		slices.Sort(stale)
		t.Fatalf("%s is not the verdict table: %s differ, are missing or are left over; "+
			"rewrite it with DEMUX_FILES_UPDATE=1", demuxFilesDir, strings.Join(stale, ", "))
	}
}
