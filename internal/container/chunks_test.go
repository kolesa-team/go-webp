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
	"encoding/binary"
	"os"
	"testing"
	"unsafe"
)

// metaChunk returns a chunk with its header and padding byte.
func metaChunk(tag string, payload []byte) []byte {
	c := binary.LittleEndian.AppendUint32([]byte(tag), uint32(len(payload)))
	c = append(c, payload...)
	if len(payload)%2 == 1 {
		c = append(c, 0)
	}
	return c
}

// metaFile returns a RIFF file of a 1x1 VP8X canvas with flags, followed
// by chunks.
func metaFile(flags byte, chunks ...[]byte) []byte {
	b := append([]byte("RIFF\x00\x00\x00\x00WEBP"), metaChunk("VP8X", []byte{flags, 0, 0, 0, 0, 0, 0, 0, 0, 0})...)
	for _, c := range chunks {
		b = append(b, c...)
	}
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	return b
}

// TestMetadataChunksFixtures checks MetadataChunks on the fixtures, at the
// offsets that webpinfo 1.6.0 reports for the chunks: the payloads alias
// the input, without their padding byte.
func TestMetadataChunksFixtures(t *testing.T) {
	for _, tt := range []struct {
		file               string
		iccp, exif, xmp    int // payload offsets, -1 for none
		iccpN, exifN, xmpN int
	}{
		{"meta_exif.webp", -1, 3888 + 8, -1, 0, 140, 0},
		{"meta_xmp.webp", -1, -1, 182 + 8, 0, 0, 74},
		{"grad_17x33_q70.webp", -1, -1, -1, 0, 0, 0},
		{"grada_17x33_q70.webp", -1, -1, -1, 0, 0, 0},
		{"grada_17x33_ll.webp", -1, -1, -1, 0, 0, 0},
		{"anim.webp", -1, -1, -1, 0, 0, 0},
	} {
		data := readFixture(t, tt.file)
		iccp, exif, xmp := MetadataChunks(data)
		for i, c := range []struct {
			got    []byte
			off, n int
		}{{iccp, tt.iccp, tt.iccpN}, {exif, tt.exif, tt.exifN}, {xmp, tt.xmp, tt.xmpN}} {
			switch {
			case c.off < 0 && c.got != nil:
				t.Errorf("%s: chunk %d: got %d bytes, want none", tt.file, i, len(c.got))
			case c.off >= 0 && (len(c.got) != c.n || cap(c.got) != c.n || &c.got[0] != &data[c.off]):
				t.Errorf("%s: chunk %d: got %d bytes (cap %d), want data[%d:%d]", tt.file, i, len(c.got), cap(c.got), c.off, c.off+c.n)
			}
		}
		if a := testing.AllocsPerRun(10, func() { MetadataChunks(data) }); a != 0 {
			t.Errorf("%s: MetadataChunks allocates %v times", tt.file, a)
		}
	}
}

// TestMetadataChunks checks MetadataChunks on files made up for each rule
// of libwebp's demuxer that it follows (ParseVP8XChunks and
// WebPDemuxGetChunk in src/demux/demux.c).
func TestMetadataChunks(t *testing.T) {
	const all = iccpFlag | exifFlag | xmpFlag
	// The ICC profile and XMP are odd-sized: their chunks end with a
	// padding byte, and XMP is the last chunk of full.
	icc, exif, xmp := []byte("icc profile"), []byte("exif!!"), []byte("<xmp/>!")
	icc2, exif2, xmp2 := []byte("second icc"), []byte("second exif"), []byte("second xmp")
	frame := metaChunk("VP8L", []byte("\x2f\x00\x00\x00\x00"))
	anmf := func(chunks ...[]byte) []byte {
		p := make([]byte, anmfHeaderSize)
		for _, c := range chunks {
			p = append(p, c...)
		}
		return metaChunk("ANMF", p)
	}
	full := metaFile(all, metaChunk("ICCP", icc), frame, metaChunk("EXIF", exif), metaChunk("XMP ", xmp))
	cut := func(b []byte, n int) []byte { return b[:len(b)-n] }
	withRIFFSize := func(b []byte, size uint32) []byte {
		b = bytes.Clone(b)
		binary.LittleEndian.PutUint32(b[4:], size)
		return b
	}
	for _, tt := range []struct {
		name            string
		data            []byte
		iccp, exif, xmp []byte
	}{
		{"all three", full, icc, exif, xmp},
		{"any order", metaFile(all, metaChunk("XMP ", xmp), metaChunk("EXIF", exif), frame, metaChunk("ICCP", icc)), icc, exif, xmp},
		{"no flags", metaFile(0, metaChunk("ICCP", icc), frame, metaChunk("EXIF", exif), metaChunk("XMP ", xmp)), nil, nil, nil},
		{"ICCP flag only", metaFile(iccpFlag|alphaFlag, metaChunk("ICCP", icc), frame, metaChunk("EXIF", exif), metaChunk("XMP ", xmp)), icc, nil, nil},
		{"EXIF flag only", metaFile(exifFlag, metaChunk("ICCP", icc), frame, metaChunk("EXIF", exif), metaChunk("XMP ", xmp)), nil, exif, nil},
		{"XMP flag only", metaFile(xmpFlag, metaChunk("ICCP", icc), frame, metaChunk("EXIF", exif), metaChunk("XMP ", xmp)), nil, nil, xmp},
		{"the first of each", metaFile(all, metaChunk("ICCP", icc), metaChunk("ICCP", icc2), frame, metaChunk("EXIF", exif),
			metaChunk("XMP ", xmp), metaChunk("EXIF", exif2), metaChunk("XMP ", xmp2)), icc, exif, xmp},
		{"empty chunks", metaFile(all, metaChunk("ICCP", nil), metaChunk("ICCP", icc), frame, metaChunk("EXIF", nil), metaChunk("XMP ", nil)),
			[]byte{}, []byte{}, []byte{}},
		{"unknown chunks", metaFile(all, metaChunk("ICCX", icc2), metaChunk("UNKN", []byte("odd")), metaChunk("ICCP", icc), frame,
			metaChunk("exif", exif2), metaChunk("EXIF", exif), metaChunk("xmp ", xmp2), metaChunk("XMP ", xmp)), icc, exif, xmp},
		{"animation", metaFile(all|animationFlag, metaChunk("ICCP", icc), metaChunk("ANIM", make([]byte, 6)), anmf(frame), anmf(frame),
			metaChunk("EXIF", exif), metaChunk("XMP ", xmp)), icc, exif, xmp},
		// The demuxer reads the chunks of an ANMF payload after its frame
		// as top-level ones.
		{"inside ANMF", metaFile(all|animationFlag, metaChunk("ANIM", make([]byte, 6)), anmf(frame, metaChunk("XMP ", xmp)),
			anmf(frame, metaChunk("ICCP", icc), metaChunk("EXIF", exif)), metaChunk("ICCP", icc2)), icc, exif, xmp},
		// Too short for a frame header: skipped whole.
		{"short ANMF", metaFile(all|animationFlag, metaChunk("ANIM", make([]byte, 6)), metaChunk("ANMF", []byte("ICCP\x00\x00\x00\x00")),
			metaChunk("ICCP", icc)), icc, nil, nil},
		// The demuxer skips what follows the first 10 bytes of VP8X.
		{"VP8X of 12 bytes", withRIFFSize(append(append([]byte("RIFF\x00\x00\x00\x00WEBP"),
			metaChunk("VP8X", []byte{all, 0, 0, 0, 0, 0, 0, 0, 0, 0, 'X', 'Y'})...), metaChunk("EXIF", exif)...), 4+20+8+6), nil, exif, nil},
		{"trailing bytes", append(bytes.Clone(full), metaChunk("ICCP", icc2)...), icc, exif, xmp},
		{"past the RIFF size", withRIFFSize(full, uint32(len(full)-8-len(metaChunk("XMP ", xmp)))), icc, exif, nil},
		{"RIFF size in a chunk", withRIFFSize(full, uint32(len(full)-8-2)), icc, exif, nil},
		// A chunk counts only with its padding byte: ParseVP8XChunks
		// checks the padded size. Without it, an odd-sized last chunk is
		// dropped: when the data ends early WebPDemuxPartial keeps the
		// chunks before it, and when the RIFF size does the demuxer
		// rejects the file and the walk stops there, as for a cut.
		{"RIFF size before the padding byte", withRIFFSize(full, uint32(len(full)-8-1)), icc, exif, nil},
		{"cut in the last chunk", cut(full, 3), icc, exif, nil},
		{"no padding byte", cut(full, 1), icc, exif, nil},
		{"cut in a chunk header", cut(full, len(metaChunk("XMP ", xmp))-4), icc, exif, nil},
		{"cut in the image", full[:len(full)-len(metaChunk("XMP ", xmp))-len(metaChunk("EXIF", exif))-3], icc, nil, nil},
		{"chunk too large", metaFile(all, metaChunk("ICCP", icc), []byte("EXIF\xf7\xff\xff\xff"), metaChunk("XMP ", xmp)), icc, nil, nil},
		{"raw VP8L", frame[8:], nil, nil, nil},
		{"simple file", append(withRIFFSize([]byte("RIFF\x00\x00\x00\x00WEBP"), uint32(4+len(frame)+len(metaChunk("ICCP", icc)))),
			append(bytes.Clone(frame), metaChunk("ICCP", icc)...)...), nil, nil, nil},
		{"no VP8X", append(withRIFFSize([]byte("RIFF\x00\x00\x00\x00WEBP"), uint32(4+len(metaChunk("ICCP", icc)))), metaChunk("ICCP", icc)...), nil, nil, nil},
		{"short VP8X", withRIFFSize(append([]byte("RIFF\x00\x00\x00\x00WEBPVP8X\x09\x00\x00\x00"), full[20:]...), uint32(len(full)-8-2)), nil, nil, nil},
		{"cut in VP8X", full[:25], nil, nil, nil},
		{"not WEBP", append([]byte("RIFF\x00\x00\x00\x00WAVE"), full[12:]...), nil, nil, nil},
		{"RIFF size too small", withRIFFSize(full, 7), nil, nil, nil},
		{"RIFF size too large", withRIFFSize(full, maxChunkPayload+1), nil, nil, nil},
		{"short", full[:11], nil, nil, nil},
		{"empty", nil, nil, nil, nil},
	} {
		iccp, exif, xmp := MetadataChunks(tt.data)
		for i, c := range [][2][]byte{{iccp, tt.iccp}, {exif, tt.exif}, {xmp, tt.xmp}} {
			if !bytes.Equal(c[0], c[1]) || (c[0] == nil) != (c[1] == nil) {
				t.Errorf("%s: chunk %d = %q, want %q", tt.name, i, c[0], c[1])
			}
		}
	}
}

// checkMetadataChunks checks the result of MetadataChunks on data against
// a transliteration of libwebp's demuxer (ReadHeader, ParseVP8X and
// ParseVP8XChunks in src/demux/demux.c) that keeps the chunks it would
// store, up to the point where it would stop for a chunk that is not well
// framed.
func checkMetadataChunks(t *testing.T, data []byte) {
	iccp, exif, xmp := MetadataChunks(data)
	got := [3][]byte{iccp, exif, xmp}
	var want [3][]byte
	tags := [3]string{"ICCP", "EXIF", "XMP "}
	flagOf := [3]byte{iccpFlag, exifFlag, xmpFlag}
	func() {
		le32 := func(i uint64) uint32 { return binary.LittleEndian.Uint32(data[i:]) }
		if len(data) < 20 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			return
		}
		riffSize := le32(4)
		if riffSize < 8 || riffSize > maxChunkPayload {
			return
		}
		end := min(uint64(len(data)), uint64(riffSize)+8)
		start := uint64(12)
		if end-start < 8 || string(data[12:16]) != "VP8X" {
			return
		}
		size := le32(16)
		if size > maxChunkPayload || size < 10 {
			return
		}
		start += 8
		if uint64(size+size&1) > end-start {
			return
		}
		flags := data[start]
		start += uint64(size + size&1)
		for end-start >= 8 {
			fourcc, size := string(data[start:start+4]), le32(start+4)
			start += 8
			if size > maxChunkPayload || uint64(size)+uint64(size&1) > end-start {
				return
			}
			if fourcc == "ANMF" && size+size&1 >= anmfHeaderSize {
				start += anmfHeaderSize
				continue
			}
			for i := range tags {
				if fourcc == tags[i] && flags&flagOf[i] != 0 && want[i] == nil {
					want[i] = data[start : start+uint64(size)]
				}
			}
			start += uint64(size) + uint64(size&1)
		}
	}()
	for i := range got {
		if (got[i] == nil) != (want[i] == nil) || len(got[i]) != len(want[i]) ||
			len(got[i]) > 0 && unsafe.SliceData(got[i]) != unsafe.SliceData(want[i]) {
			t.Fatalf("MetadataChunks: %s chunk of %d bytes, want %d (nil: %v, %v)", tags[i], len(got[i]), len(want[i]), got[i] == nil, want[i] == nil)
		}
	}
}

// oddFixtures lists webpmux fixtures of the decoder whose metadata chunks
// are odd-sized (an ICC profile of 557 bytes, XMP of 321), so they end in
// a padding byte. In each the XMP chunk is the last one.
var oddFixtures = []string{
	"../../decoder/testdata/webpmux_lossy.webp",
	"../../decoder/testdata/webpmux_alpha.webp",
	"../../decoder/testdata/webpmux_anim.webp",
}

// TestMetadataChunksPadding checks that an odd-sized last chunk counts only
// with its padding byte, as in libwebp's demuxer, which stores a chunk only
// when its padded size fits (ParseVP8XChunks). The XMP chunk of the odd
// fixtures is found in the whole file. Without the last byte of the file,
// it is dropped and the chunks before it are kept, as WebPDemuxPartial
// keeps them; with a RIFF size one byte short the demuxer rejects the
// file, and the walk stops at the XMP chunk in the same way.
func TestMetadataChunksPadding(t *testing.T) {
	const xmpN = 321
	for _, name := range oddFixtures {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		xmpOff := len(data) - 1 - xmpN
		if !bytes.Equal(data[xmpOff-8:xmpOff], []byte("XMP \x41\x01\x00\x00")) || data[len(data)-1] != 0 {
			t.Fatalf("%s: want the XMP chunk of %d bytes and its padding byte last", name, xmpN)
		}
		iccp, _, xmp := MetadataChunks(data)
		if len(iccp) != 557 || len(xmp) != xmpN || &xmp[0] != &data[xmpOff] {
			t.Errorf("%s: ICC profile of %d bytes, XMP of %d, want 557 and data[%d:%d]", name, len(iccp), len(xmp), xmpOff, xmpOff+xmpN)
		}
		short := bytes.Clone(data)
		binary.LittleEndian.PutUint32(short[4:], uint32(len(data)-8-1))
		for i, d := range [][]byte{data[:len(data)-1], short} {
			if iccp, _, xmp := MetadataChunks(d); len(iccp) != 557 || xmp != nil {
				t.Errorf("%s: without the padding byte (%s): ICC profile of %d bytes, XMP of %d (nil: %v), want 557 and none",
					name, [...]string{"cut", "RIFF size"}[i], len(iccp), len(xmp), xmp == nil)
			}
		}
	}
}

// TestMetadataChunksModel runs checkMetadataChunks on every truncation, and
// every one-byte change, of fixtures with metadata, odd-sized chunks among
// them.
func TestMetadataChunksModel(t *testing.T) {
	files := []string{"testdata/meta_exif.webp", "testdata/meta_xmp.webp", "testdata/anim.webp", "testdata/grada_17x33_q70.webp"}
	for _, name := range append(files, oddFixtures...) {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for n := range len(data) {
			checkMetadataChunks(t, data[:n])
		}
		for off := range data {
			m := bytes.Clone(data)
			m[off] ^= 0x41
			checkMetadataChunks(t, m)
		}
	}
}

// TestAnimBackground checks AnimBackground on files made up for each rule:
// the first ANIM counts, a frame before it hides it, and a chunk too short
// for the demuxer counts as none.
func TestAnimBackground(t *testing.T) {
	const bg = 0x80402010
	frame := anmfOf(0, 0, 1, 1, 100, 0, dmxL1)
	short := func(n int) []byte { return metaChunk("ANIM", []byte{0x10, 0x20, 0x40, 0x80, 0, 0}[:n]) }
	for _, tt := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"ANIM", riffOf(vp8xOf(animationFlag, 4, 4), animOf(bg, 0), frame), true},
		{"after other chunks", riffOf(vp8xOf(animationFlag|iccpFlag, 4, 4), metaChunk("ICCP", []byte("icc")), dmxX4, animOf(bg, 3), frame), true},
		{"the first ANIM", riffOf(vp8xOf(animationFlag, 4, 4), animOf(bg, 0), animOf(0x01020304, 0), frame), true},
		{"ANIM after a frame", riffOf(vp8xOf(animationFlag, 4, 4), frame, animOf(bg, 0)), false},
		{"no ANIM", riffOf(vp8xOf(animationFlag, 4, 4), frame), false},
		{"5 bytes and padding", riffOf(vp8xOf(animationFlag, 4, 4), short(5), frame), true},
		{"4 bytes", riffOf(vp8xOf(animationFlag, 4, 4), short(4), frame), false},
		{"empty ANIM", riffOf(vp8xOf(animationFlag, 4, 4), short(0)), false},
		{"without the animation flag", riffOf(vp8xOf(0, 4, 4), animOf(bg, 0), frame), true},
		{"cut in ANIM", riffOf(vp8xOf(animationFlag, 4, 4), animOf(bg, 0))[:12+18+8+3], false},
		{"ANIM past the RIFF chunk", append(riffOf(vp8xOf(animationFlag, 4, 4)), animOf(bg, 0)...), false},
		{"no VP8X", riffOf(animOf(bg, 0), dmxL1), false},
		{"empty", nil, false},
	} {
		got, ok := AnimBackground(tt.data)
		want := uint32(0)
		if tt.ok {
			want = bg
		}
		if got != want || ok != tt.ok {
			t.Errorf("%s: %#x, %v; want %#x, %v", tt.name, got, ok, want, tt.ok)
		}
		if a := testing.AllocsPerRun(10, func() { AnimBackground(tt.data) }); a != 0 {
			t.Errorf("%s: AnimBackground allocates %v times", tt.name, a)
		}
	}
	// It agrees with the demuxer on every animation the demuxer accepts.
	n := 0
	for _, data := range demuxInputs(t) {
		d, err := Demux(data, nil)
		if err != nil || !d.HasAnimation() {
			continue
		}
		n++
		if got, ok := AnimBackground(data); !ok || got != d.Background {
			t.Errorf("AnimBackground %#x, %v; demuxer %#x\ninput: %x", got, ok, d.Background, data[:min(len(data), 64)])
		}
	}
	if n < 20 {
		t.Errorf("only %d animations", n)
	}
}
