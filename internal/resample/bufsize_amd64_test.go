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

//go:build amd64 && !purego

package resample

import (
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// wantArchCells is the room archTableSize gives the record tables, in
// uint32 cells, written out: for 1 channel, at every level, a 192-byte
// record (48 cells) per whole 8 destination pixels; for 4 channels at the
// AVX512 level with VBMI, a 32-byte record (8 cells) per 4 destination
// pixels, the last one partial, and 512 bytes (128 cells) for the copy of
// the end of the source row.
func wantArchCells(w, c uint64, cfg bufferConfig) uint64 {
	switch {
	case c == 1:
		return w / 8 * 48
	case c == 4 && cfg.level >= cpuinfo.AVX512 && cfg.vbmi:
		return (w+3)/4*8 + 128
	}
	return 0
}

// TestRecordTablesFillTheirRoom checks that the room BufferSize gives the
// record tables is no larger than they can take: the records of
// shrink1S (from SSE4.1 on; those of shrink1P take 2/3 of it), and those
// of the AVX-512 VBMI shrink with its copy of the row end (whatever the
// CPU: only Init runs), fill it exactly, from the end of the column
// table.
func TestRecordTablesFillTheirRoom(t *testing.T) {
	for _, tc := range []struct {
		cfg       bufferConfig
		sw, dw, c int
		kind      uint8
	}{
		{bufferConfigs[1], 100, 24, 1, kindShrink1P},
		{bufferConfigs[2], 240, 17, 1, kindShrink1S},
		{bufferConfigs[4], 64, 16, 4, kindShrink4Z16},
		{bufferConfigs[4], 160, 11, 4, kindShrink4Z16},
		{bufferConfigs[4], 1 << 16, 1<<14 + 1, 4, kindShrink4Z16},
	} {
		restore := SetLevelForTest(tc.cfg.level, tc.cfg.vbmi)
		r, err := New(tc.sw, 3, tc.dw, 2, tc.c)
		restore()
		if err != nil {
			t.Fatal(err)
		}
		if r.arch.kind != tc.kind {
			t.Errorf("%s: %d -> %d, %d channels: kernel %d, want %d", tc.cfg.name, tc.sw, tc.dw, tc.c, r.arch.kind, tc.kind)
			continue
		}
		room := 4 * (len(r.work) - WorkSize(tc.dw, tc.c) - 2*tc.dw)
		used := len(r.arch.records) + len(r.arch.tail)
		if tc.kind == kindShrink1P {
			// Records of 128 bytes in the room of 192-byte ones.
			used = used / shrink1PRecordSize * shrink1SRecordSize
		}
		if used != room {
			t.Errorf("%s: %d -> %d, %d channels: the tables use %d bytes of their room of %d", tc.cfg.name, tc.sw, tc.dw, tc.c, used, room)
		}
		start := unsafe.Pointer(&r.work[WorkSize(tc.dw, tc.c)+2*tc.dw])
		if p := unsafe.Pointer(unsafe.SliceData(r.arch.records)); p != start {
			t.Errorf("%s: %d -> %d, %d channels: the records start at %p, want %p", tc.cfg.name, tc.sw, tc.dw, tc.c, p, start)
		}
	}
}
