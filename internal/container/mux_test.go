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
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// muxTestPayload returns n bytes of payload that start with b.
func muxTestPayload(n int, b ...byte) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = byte(i*13 + 7)
	}
	copy(p, b)
	return p
}

// muxTestChunk returns a chunk as it is on disk: header, payload, padding.
func muxTestChunk(tag string, p []byte) []byte {
	if len(p) == 0 {
		return nil
	}
	c := append([]byte(tag), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(c[4:], uint32(len(p)))
	c = append(c, p...)
	if len(p)&1 != 0 {
		c = append(c, 0)
	}
	return c
}

// muxTestFile assembles the file WriteExtended must write, chunk by chunk,
// in the order of libwebp's WebPMuxAssemble.
func muxTestFile(s *Still, m utils.Metadata) []byte {
	tag := "VP8 "
	if s.Lossless {
		tag = "VP8L"
	}
	var flags byte
	for _, f := range []struct {
		p    []byte
		flag byte
	}{{m.ICCProfile, 0x20}, {s.ALPH, 0x10}, {m.EXIF, 0x08}, {m.XMP, 0x04}} {
		if len(f.p) > 0 {
			flags |= f.flag
		}
	}
	var body []byte
	if flags != 0 {
		if s.Lossless && len(s.Image) > 4 && s.Image[4]&0x10 != 0 {
			flags |= 0x10
		}
		vp8x := []byte{flags, 0, 0, 0,
			byte(s.Width - 1), byte((s.Width - 1) >> 8), byte((s.Width - 1) >> 16),
			byte(s.Height - 1), byte((s.Height - 1) >> 8), byte((s.Height - 1) >> 16)}
		body = append(body, muxTestChunk("VP8X", vp8x)...)
	}
	body = append(body, muxTestChunk("ICCP", m.ICCProfile)...)
	body = append(body, muxTestChunk("ALPH", s.ALPH)...)
	body = append(body, muxTestChunk(tag, s.Image)...)
	body = append(body, muxTestChunk("EXIF", m.EXIF)...)
	body = append(body, muxTestChunk("XMP ", m.XMP)...)
	f := append([]byte("RIFF\x00\x00\x00\x00WEBP"), body...)
	binary.LittleEndian.PutUint32(f[4:], uint32(len(f)-8))
	return f
}

// muxTestStills returns stills of each kind WriteExtended tells apart: VP8
// with and without ALPH, VP8L with and without its alpha bit, with odd and
// even payload sizes.
func muxTestStills() []Still {
	var stills []Still
	for _, n := range []int{10, 11} {
		vp8 := muxTestPayload(n)
		stills = append(stills,
			Still{Width: 17, Height: 33, Image: vp8},
			Still{Width: 17, Height: 33, Image: vp8, ALPH: muxTestPayload(n-4, 0)},
			Still{Width: 1, Height: 16383, Image: vp8, ALPH: muxTestPayload(n-5, 1)},
			Still{Width: 16383, Height: 2, Lossless: true, Image: muxTestPayload(n, 0x2f, 0, 0, 0, 0x10)},
			Still{Width: 3, Height: 5, Lossless: true, Image: muxTestPayload(n, 0x2f, 0, 0, 0, 0xef)})
	}
	return stills
}

// muxTestMetadata returns every combination of the three chunks, present
// (odd or even sized) or absent (nil or empty).
func muxTestMetadata() []utils.Metadata {
	var ms []utils.Metadata
	for i := 0; i < 27; i++ {
		var p [3][]byte
		for j, k := 0, i; j < 3; j, k = j+1, k/3 {
			switch k % 3 {
			case 0:
				if j == 1 {
					p[j] = []byte{} // empty, not nil: no chunk either
				}
			case 1:
				p[j] = muxTestPayload(3+j, byte('a'+j))
			case 2:
				p[j] = muxTestPayload(100+j, byte('A'+j))
			}
		}
		ms = append(ms, utils.Metadata{ICCProfile: p[0], EXIF: p[1], XMP: p[2]})
	}
	return ms
}

// TestWriteExtended checks the layout and the flags of the files
// WriteExtended writes against a file assembled chunk by chunk, for every
// kind of picture and combination of metadata, and that ExtendedSize is
// their size.
func TestWriteExtended(t *testing.T) {
	for _, s := range muxTestStills() {
		for _, m := range muxTestMetadata() {
			want := muxTestFile(&s, m)
			var buf bytes.Buffer
			if err := WriteExtended(&buf, &s, &m); err != nil {
				t.Fatalf("WriteExtended(%dx%d lossless=%v %d+%d bytes, %d/%d/%d bytes of metadata): %v",
					s.Width, s.Height, s.Lossless, len(s.Image), len(s.ALPH), len(m.ICCProfile), len(m.EXIF), len(m.XMP), err)
			}
			if !bytes.Equal(buf.Bytes(), want) {
				t.Fatalf("WriteExtended(%dx%d lossless=%v %d+%d bytes, %d/%d/%d bytes of metadata):\n got %q\nwant %q",
					s.Width, s.Height, s.Lossless, len(s.Image), len(s.ALPH), len(m.ICCProfile), len(m.EXIF), len(m.XMP), buf.Bytes(), want)
			}
			n, err := ExtendedSize(&s, &m)
			if err != nil || n != len(want) {
				t.Fatalf("ExtendedSize = %d, %v; want %d, nil", n, err, len(want))
			}
			if len(m.ICCProfile)+len(m.EXIF)+len(m.XMP) == 0 {
				var nilMeta bytes.Buffer
				if err := WriteExtended(&nilMeta, &s, nil); err != nil || !bytes.Equal(nilMeta.Bytes(), want) {
					t.Fatalf("WriteExtended(nil Metadata) = %q, %v; want %q (empty Metadata)", nilMeta.Bytes(), err, want)
				}
			}
		}
	}
}

// TestWriteExtendedSimple checks that without metadata WriteExtended
// writes the files of WriteLossless and WriteLossy.
func TestWriteExtendedSimple(t *testing.T) {
	for _, s := range muxTestStills() {
		var want, got bytes.Buffer
		var err error
		if s.Lossless {
			err = WriteLossless(&want, s.Image)
		} else {
			err = WriteLossy(&want, s.Width, s.Height, s.Image, s.ALPH)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteExtended(&got, &s, &utils.Metadata{}); err != nil {
			t.Fatalf("WriteExtended: %v", err)
		}
		if !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Errorf("WriteExtended(%dx%d lossless=%v, ALPH %v) without metadata:\n got %q\nwant %q",
				s.Width, s.Height, s.Lossless, s.ALPH != nil, got.Bytes(), want.Bytes())
		}
	}
}

// muxTestChunks splits a WebP file into its top-level chunks.
func muxTestChunks(t *testing.T, data []byte) (tags []string, payloads [][]byte) {
	t.Helper()
	for b := data[riffHeaderSize:]; len(b) > 0; {
		if len(b) < chunkHeaderSize {
			t.Fatalf("%d bytes after the last chunk", len(b))
		}
		n := int(binary.LittleEndian.Uint32(b[4:]))
		tags = append(tags, string(b[:4]))
		payloads = append(payloads, b[chunkHeaderSize:chunkHeaderSize+n])
		b = b[min(len(b), chunkHeaderSize+n+n&1):]
	}
	return tags, payloads
}

// TestWriteExtendedFixtures re-muxes files that libwebp wrote with
// metadata, which must give them back byte for byte.
func TestWriteExtendedFixtures(t *testing.T) {
	for _, name := range []string{"meta_exif.webp", "meta_xmp.webp"} {
		data := readFixture(t, name)
		img, err := Parse(data)
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		s := Still{Width: img.Width, Height: img.Height, Lossless: img.VP8L != nil, Image: img.Chunk(), ALPH: img.ALPH}
		var m utils.Metadata
		tags, payloads := muxTestChunks(t, data)
		for i, tag := range tags {
			switch tag {
			case "ICCP":
				m.ICCProfile = payloads[i]
			case "EXIF":
				m.EXIF = payloads[i]
			case "XMP ":
				m.XMP = payloads[i]
			}
		}
		if len(m.EXIF)+len(m.XMP) == 0 {
			t.Fatalf("%s: no metadata (chunks %q)", name, tags)
		}
		var buf bytes.Buffer
		if err := WriteExtended(&buf, &s, &m); err != nil {
			t.Fatalf("%s: WriteExtended: %v", name, err)
		}
		if !bytes.Equal(buf.Bytes(), data) {
			t.Errorf("%s: re-muxed file (len %d) differs from the original (len %d)", name, buf.Len(), len(data))
		}
	}
}

// TestWriteExtendedParse checks that Parse reads back what WriteExtended
// writes: the features and the payloads.
func TestWriteExtendedParse(t *testing.T) {
	m := utils.Metadata{ICCProfile: muxTestPayload(7), EXIF: muxTestPayload(8), XMP: muxTestPayload(9)}
	vp8 := readFixture(t, "grad_17x33_q70.webp")[20:]
	vp8l := readFixture(t, "grada_17x33_ll.webp")[20:]
	for _, s := range []Still{
		{Width: 17, Height: 33, Image: vp8},
		{Width: 17, Height: 33, Image: vp8, ALPH: []byte{0, 1, 2}},
		{Width: 17, Height: 33, Lossless: true, Image: vp8l},
	} {
		var buf bytes.Buffer
		if err := WriteExtended(&buf, &s, &m); err != nil {
			t.Fatalf("WriteExtended: %v", err)
		}
		img, err := Parse(buf.Bytes())
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		format := utils.FormatLossy
		if s.Lossless {
			format = utils.FormatLossless
		}
		if want := (Features{17, 33, s.ALPH != nil || s.Lossless, false, format}); img.Features != want {
			t.Errorf("lossless=%v ALPH=%v: features %+v, want %+v", s.Lossless, s.ALPH != nil, img.Features, want)
		}
		if !bytes.Equal(img.Chunk(), s.Image) || !bytes.Equal(img.ALPH, s.ALPH) {
			t.Errorf("lossless=%v ALPH=%v: Parse does not give back the payloads", s.Lossless, s.ALPH != nil)
		}
	}
}

func TestWriteExtendedInvalid(t *testing.T) {
	m := &utils.Metadata{EXIF: []byte("x")}
	vp8 := []byte{1, 2, 3}
	for _, c := range []struct {
		s    Still
		m    *utils.Metadata
		want string
	}{
		{Still{Width: 1, Height: 1}, m, "empty VP8 payload"},
		{Still{Width: 1, Height: 1, Lossless: true}, nil, "empty VP8L payload"},
		{Still{Width: 1, Height: 1, Lossless: true, Image: vp8, ALPH: []byte{0}}, m, "ALPH chunk with a VP8L payload"},
		{Still{Width: 1, Height: 1, Image: vp8, ALPH: []byte{}}, nil, "empty ALPH payload"},
		{Still{Width: 0, Height: 1, Image: vp8}, m, "invalid canvas dimensions"},
		{Still{Width: 1, Height: 0, Image: vp8, ALPH: []byte{0}}, nil, "invalid canvas dimensions"},
		{Still{Width: 16384, Height: 1, Image: vp8}, m, "invalid canvas dimensions"},
		{Still{Width: 1, Height: 16384, Lossless: true, Image: vp8}, m, "invalid canvas dimensions"},
	} {
		var buf bytes.Buffer
		err := WriteExtended(&buf, &c.s, c.m)
		if want := "VP8_STATUS_INVALID_PARAM: " + c.want; err == nil || err.Error() != want {
			t.Errorf("WriteExtended(%+v) error = %v, want %q", c.s, err, want)
		}
		if buf.Len() != 0 {
			t.Errorf("WriteExtended(%+v) wrote %d bytes, want 0", c.s, buf.Len())
		}
		if _, serr := ExtendedSize(&c.s, c.m); serr == nil || serr.Error() != err.Error() {
			t.Errorf("ExtendedSize(%+v) error = %v, want %v", c.s, serr, err)
		}
	}
	// Without a VP8X chunk the canvas is not written, and not checked, as
	// by WriteLossless.
	for _, s := range []Still{{Image: vp8}, {Lossless: true, Image: vp8}} {
		if err := WriteExtended(&bytes.Buffer{}, &s, &utils.Metadata{ICCProfile: []byte{}}); err != nil {
			t.Errorf("WriteExtended(%+v, no metadata): %v", s, err)
		}
	}
}

// countWriter counts the Write calls.
type countWriter struct {
	bytes.Buffer
	writes int
}

func (w *countWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.Buffer.Write(p)
}

// TestWriteExtendedWrites checks that the headers between two payloads
// go in one Write call, and that a failing writer stops the write.
func TestWriteExtendedWrites(t *testing.T) {
	m := utils.Metadata{ICCProfile: muxTestPayload(3), EXIF: muxTestPayload(5), XMP: muxTestPayload(7)}
	s := Still{Width: 3, Height: 3, Image: muxTestPayload(9), ALPH: muxTestPayload(11)}
	var w countWriter
	if err := WriteExtended(&w, &s, &m); err != nil {
		t.Fatal(err)
	}
	// RIFF+VP8X+ICCP header, ICCP, pad+ALPH header, ALPH, pad+VP8 header,
	// VP8, pad+EXIF header, EXIF, pad+XMP header, XMP, pad.
	if w.writes != 11 {
		t.Errorf("%d Write calls, want 11", w.writes)
	}
	for n := 0; n < w.writes; n++ {
		if err := WriteExtended(&failWriter{n: n}, &s, &m); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Errorf("WriteExtended to a writer that fails after %d writes: error %v, want boom", n, err)
		}
	}
}
