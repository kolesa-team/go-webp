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
	"context"
	"encoding/binary"
	"image"
	"math/rand"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/oneshot"
	"github.com/kolesa-team/go-webp/v2/utils"
)

var (
	_ = assertComparable[Options]
	_ = assertComparable[Config]
)

// withMetadata returns cwebp's file for the picture webp and the metadata
// m: cwebp -metadata (WriteWebPWithMetadata, examples/cwebp.c) adds the
// metadata to the file libwebp's encoder writes. Without a VP8X chunk it
// inserts one with the metadata flags, plus the alpha flag for a VP8L
// bitstream whose header has its alpha bit; with one it adds the metadata
// flags to it. ICCP goes after VP8X, EXIF and XMP after the image.
func withMetadata(webp []byte, width, height int, m utils.Metadata) []byte {
	const kAlphaFlag, kEXIFFlag, kICCPFlag, kXMPFlag = 0x10, 0x08, 0x20, 0x04
	var flags byte
	size := 0
	chunk := func(fourcc string, p []byte) []byte {
		if len(p) == 0 {
			return nil
		}
		c := binary.LittleEndian.AppendUint32([]byte(fourcc), uint32(len(p)))
		c = append(c, p...)
		if len(p)&1 != 0 {
			c = append(c, 0)
		}
		return c
	}
	for _, c := range []struct {
		p    []byte
		flag byte
	}{{m.EXIF, kEXIFFlag}, {m.ICCProfile, kICCPFlag}, {m.XMP, kXMPFlag}} {
		if len(c.p) > 0 {
			flags |= c.flag
			size += 8 + len(c.p) + len(c.p)&1
		}
	}
	if size == 0 {
		return webp
	}
	body := webp[12:]
	var vp8x []byte
	if string(body[:4]) == "VP8X" {
		vp8x = append([]byte(nil), body[:18]...)
		vp8x[8] |= flags
		body = body[18:]
	} else {
		if string(body[:4]) == "VP8L" && body[8+4]&(1<<4) != 0 {
			flags |= kAlphaFlag
		}
		vp8x = []byte("VP8X\x0a\x00\x00\x00")
		vp8x = binary.LittleEndian.AppendUint32(vp8x, uint32(flags))
		vp8x = append(vp8x, byte(width-1), byte((width-1)>>8), byte((width-1)>>16))
		vp8x = append(vp8x, byte(height-1), byte((height-1)>>8), byte((height-1)>>16))
	}
	out := append([]byte("RIFF\x00\x00\x00\x00WEBP"), vp8x...)
	out = append(out, chunk("ICCP", m.ICCProfile)...)
	out = append(out, body...)
	out = append(out, chunk("EXIF", m.EXIF)...)
	out = append(out, chunk("XMP ", m.XMP)...)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out
}

// metadataSources returns a picture for each way the Encoder frames its
// output: lossy without alpha (in place) and with alpha (through a
// sliceWriter), from an *image.NRGBA used in place, from a snapshot and
// from the planes of an *image.YCbCr or *image.NYCbCrA; lossless with and
// without alpha, from an *image.NRGBA in place, from a snapshot and row by
// row (one-shot). The bool tells whether the picture is to be encoded
// lossless.
func metadataSources(t *testing.T) []struct {
	name     string
	src      image.Image
	lossless bool
} {
	t.Helper()
	rnd := rand.New(rand.NewSource(1))
	r := image.Rect(2, -3, 2+21, -3+13)
	opaque := image.NewNRGBA(r)
	rnd.Read(opaque.Pix)
	for i := 3; i < len(opaque.Pix); i += 4 {
		opaque.Pix[i] = 0xff
	}
	alpha := image.NewNRGBA(r)
	rnd.Read(alpha.Pix)
	gray := image.NewGray(r)
	rnd.Read(gray.Pix)
	rgba := image.NewRGBA(r)
	for i := range rgba.Pix {
		rgba.Pix[i] = 0x80
	}
	ycc := image.NewYCbCr(r, image.YCbCrSubsampleRatio420)
	nycca := image.NewNYCbCrA(r, image.YCbCrSubsampleRatio420)
	for _, p := range [][]byte{ycc.Y, ycc.Cb, ycc.Cr, nycca.Y, nycca.Cb, nycca.Cr, nycca.A} {
		rnd.Read(p)
	}
	return []struct {
		name     string
		src      image.Image
		lossless bool
	}{
		{"lossy opaque *image.NRGBA", opaque, false},
		{"lossy *image.NRGBA with alpha", alpha, false},
		{"lossy *image.RGBA with alpha", rgba, false},
		{"lossy *image.YCbCr", ycc, false},
		{"lossy *image.NYCbCrA with alpha", nycca, false},
		{"lossless opaque *image.NRGBA", opaque, true},
		{"lossless *image.NRGBA with alpha", alpha, true},
		{"lossless *image.Gray", gray, true},
		{"one-shot lossless *image.RGBA with alpha", oneshot.Source{Image: rgba}, true},
		{"one-shot lossless *image.Gray", oneshot.Source{Image: gray}, true},
	}
}

// metadataCases returns combinations of the three chunks, with odd and
// even sizes, and empty slices next to present ones.
func metadataCases() []utils.Metadata {
	icc, exif, xmp := []byte("ICC profile"), []byte("Exif\x00\x00MM\x00*"), []byte("<x:xmpmeta/>")
	return []utils.Metadata{
		{ICCProfile: icc},
		{EXIF: exif},
		{XMP: xmp[:11]},
		{ICCProfile: icc, EXIF: exif, XMP: xmp},
		{ICCProfile: icc[:4], EXIF: []byte{}, XMP: xmp[:3]},
		{ICCProfile: []byte{}, EXIF: exif[:1]},
	}
}

func lossyOrLossless(t *testing.T, lossless bool) *Options {
	t.Helper()
	o, err := NewLossyEncoderOptions(PresetDefault, 75)
	if lossless {
		o, err = NewLosslessEncoderOptions(PresetDefault, 6)
	}
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// TestMetadata checks the files of an Encoder with Metadata against
// cwebp's way of adding metadata to the file of the same Encoder without
// it, through each of the Encoder's three exits.
func TestMetadata(t *testing.T) {
	for _, s := range metadataSources(t) {
		o := lossyOrLossless(t, s.lossless)
		plain, err := encodeOnce(s.src, o)
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		b := s.src.Bounds()
		for _, m := range metadataCases() {
			om := *o
			om.Metadata = &m
			got, err := encodeOnce(s.src, &om)
			if err != nil {
				t.Fatalf("%s: Encode with metadata: %v", s.name, err)
			}
			if want := withMetadata(plain, b.Dx(), b.Dy(), m); !bytes.Equal(got, want) {
				t.Errorf("%s, %d/%d/%d bytes of metadata:\n got %q\nwant %q",
					s.name, len(m.ICCProfile), len(m.EXIF), len(m.XMP), got, want)
			}
			parsed, err := container.Parse(got)
			if err != nil {
				t.Fatalf("%s: container.Parse: %v", s.name, err)
			}
			if wantAlpha := parsed.ALPH != nil || parsed.VP8L != nil && parsed.VP8L[4]&0x10 != 0; parsed.HasAlpha != wantAlpha {
				t.Errorf("%s: HasAlpha = %v, want %v", s.name, parsed.HasAlpha, wantAlpha)
			}
		}
	}
}

// TestMetadataNoChunk checks that a Metadata without a chunk changes
// nothing: the same bytes as without Metadata, no snapshot for the
// pictures that have none, and no more allocations in NewEncoder.
func TestMetadataNoChunk(t *testing.T) {
	empties := []*utils.Metadata{
		{},
		{ICCProfile: []byte{}, EXIF: []byte{}, XMP: []byte{}},
		{ICCProfile: make([]byte, 0, 10)},
	}
	for _, s := range metadataSources(t) {
		o := lossyOrLossless(t, s.lossless)
		want, err := encodeOnce(s.src, o)
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		e, err := NewEncoder(s.src, o)
		if err != nil {
			t.Fatal(err)
		}
		snap := e.snap != nil
		e.Release()
		for _, m := range empties {
			om := *o
			om.Metadata = m
			e, err := NewEncoder(s.src, &om)
			if err != nil {
				t.Fatalf("%s: %v", s.name, err)
			}
			if (e.snap != nil) != snap {
				t.Errorf("%s: snapshot %v with an empty Metadata, %v without", s.name, e.snap != nil, snap)
			}
			var buf bytes.Buffer
			if err := e.Encode(&buf); err != nil {
				t.Fatalf("%s: Encode: %v", s.name, err)
			}
			e.Release()
			if !bytes.Equal(buf.Bytes(), want) {
				t.Errorf("%s: an empty Metadata (%d/%d/%d) changes the file", s.name, len(m.ICCProfile), len(m.EXIF), len(m.XMP))
			}
		}
	}

	src := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	o := lossyOrLossless(t, false)
	allocs := func(o *Options) float64 {
		return testing.AllocsPerRun(20, func() {
			if _, err := NewEncoder(src, o); err != nil {
				t.Fatal(err)
			}
		})
	}
	base := allocs(o)
	om := *o
	om.Metadata = empties[1]
	if n := allocs(&om); n != base {
		t.Errorf("NewEncoder with an empty Metadata: %v allocations, %v without", n, base)
	}
	om.Metadata = &utils.Metadata{ICCProfile: []byte{1}, EXIF: []byte{2, 3}, XMP: []byte{4}}
	// The copy: one buffer for the bytes of the three chunks, and the
	// Metadata that refers to it. (The snapshot struct is allocated in
	// any case, and kept only if it holds something.)
	if n := allocs(&om); n != base+2 {
		t.Errorf("NewEncoder with Metadata: %v allocations, want %v", n, base+2)
	}
}

// TestMetadataExits checks that without a chunk the Encoder frames its
// file by the exits of v2.1.0, the branch for Metadata being taken before
// them (§8.3 of the design): a VP8L payload, and a VP8 one without alpha,
// are framed in place, in the headroom before them, and a VP8 payload with
// alpha is assembled by WriteLossy into a buffer with 64 bytes of room for
// the headers. The bytes alone cannot tell: WriteExtended writes the same
// ones, but into a new buffer, which costs every encode without metadata
// a copy of its file. With a chunk, the file is assembled into a new
// buffer of its exact size.
func TestMetadataExits(t *testing.T) {
	rnd := rand.New(rand.NewSource(2))
	r := image.Rect(0, 0, 21, 13)
	opaque, alpha := image.NewNRGBA(r), image.NewNRGBA(r)
	rnd.Read(opaque.Pix)
	rnd.Read(alpha.Pix)
	for i := 3; i < len(opaque.Pix); i += 4 {
		opaque.Pix[i] = 0xff
	}
	metas := []*utils.Metadata{
		nil,
		{},
		{ICCProfile: []byte{}, EXIF: []byte{}, XMP: []byte{}},
		{XMP: []byte("<x/>")},
		{ICCProfile: []byte("icc"), EXIF: []byte("exif")},
	}
	for _, c := range []struct {
		name     string
		src      image.Image
		lossless bool
		headroom int
	}{
		{"lossless", opaque, true, container.LosslessHeaderSize},
		{"lossless with alpha", alpha, true, container.LosslessHeaderSize},
		{"lossy", opaque, false, container.LossyHeaderSize},
		{"lossy with alpha", alpha, false, 0},
	} {
		o := lossyOrLossless(t, c.lossless)
		plain, err := encodeOnce(c.src, o)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		parsed, err := container.Parse(plain)
		if err != nil {
			t.Fatalf("%s: container.Parse: %v", c.name, err)
		}
		payload := parsed.Chunk()
		if (parsed.ALPH != nil) != (c.headroom == 0) {
			t.Fatalf("%s: ALPH chunk %v", c.name, parsed.ALPH != nil)
		}
		for i, m := range metas {
			om := *o
			om.Metadata = m
			e, err := NewEncoder(c.src, &om)
			if err != nil {
				t.Fatal(err)
			}
			// What the encoders pass: the payload after the headroom, with
			// room for the padding byte of an odd payload.
			buf := make([]byte, c.headroom+len(payload), c.headroom+len(payload)+1)
			copy(buf[c.headroom:], payload)
			out, err := e.file(buf, c.headroom, parsed.ALPH)
			e.Release()
			if err != nil {
				t.Fatalf("%s: file: %v", c.name, err)
			}
			want := plain
			if hasChunk(m) {
				want = withMetadata(plain, r.Dx(), r.Dy(), *m)
			}
			if !bytes.Equal(out, want) {
				t.Errorf("%s, Metadata %d: file gives other bytes than Encode", c.name, i)
			}
			switch {
			case hasChunk(m):
				if &out[0] == &buf[0] || cap(out) != len(out) {
					t.Errorf("%s, Metadata %d: the file is not assembled into a new buffer of its size", c.name, i)
				}
			case c.headroom > 0:
				if &out[0] != &buf[0] {
					t.Errorf("%s, Metadata %d: the file is not framed in place", c.name, i)
				}
			default:
				if &out[0] == &buf[0] || cap(out) != len(payload)+len(parsed.ALPH)+64 {
					t.Errorf("%s, Metadata %d: the file is not assembled by WriteLossy (capacity %d)", c.name, i, cap(out))
				}
			}
		}
	}
}

// TestMetadataCopy checks that NewEncoder copies the bytes of Metadata:
// changing the caller's Metadata, its bytes or its Options afterwards
// changes nothing, and the copies do not alias them.
func TestMetadataCopy(t *testing.T) {
	for _, s := range metadataSources(t) {
		icc, exif, xmp := []byte("icc profile"), []byte("exif data"), []byte("<xmp/>")
		m := &utils.Metadata{ICCProfile: icc, EXIF: exif, XMP: xmp}
		o := lossyOrLossless(t, s.lossless)
		o.Metadata = m
		e, err := NewEncoder(s.src, o)
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		if err := e.Encode(&want); err != nil {
			t.Fatalf("%s: Encode: %v", s.name, err)
		}
		for _, p := range [][]byte{e.snap.meta.ICCProfile, e.snap.meta.EXIF, e.snap.meta.XMP} {
			for _, q := range [][]byte{icc, exif, xmp} {
				if &p[cap(p)-1] == &q[cap(q)-1] || &p[0] == &q[0] {
					t.Fatalf("%s: the Encoder's copy of Metadata aliases the caller's bytes", s.name)
				}
			}
		}
		for _, p := range [][]byte{icc, exif, xmp} {
			for i := range p {
				p[i] = 'X'
			}
		}
		m.EXIF, m.XMP = nil, []byte("other")
		o.Metadata = &utils.Metadata{ICCProfile: []byte("other")}
		for i := 0; i < 2; i++ {
			var got bytes.Buffer
			if err := e.Encode(&got); err != nil {
				t.Fatalf("%s: Encode: %v", s.name, err)
			}
			if !bytes.Equal(got.Bytes(), want.Bytes()) {
				t.Errorf("%s: Encode %d after the caller changed Metadata gives other bytes", s.name, i+2)
			}
		}
		e.Release()
	}
}

// writeCounter counts the Write calls.
type writeCounter struct {
	bytes.Buffer
	n int
}

func (w *writeCounter) Write(p []byte) (int, error) {
	w.n++
	return w.Buffer.Write(p)
}

// TestMetadataLifecycle checks that the copy of Metadata goes with the
// snapshot, also for the pictures that have no other snapshot: Release
// drops it and Encode then fails, and that Encode and EncodeContext write
// the file in one Write call.
func TestMetadataLifecycle(t *testing.T) {
	for _, s := range metadataSources(t) {
		o := lossyOrLossless(t, s.lossless)
		o.Metadata = &utils.Metadata{XMP: []byte("<x/>")}
		e, err := NewEncoder(s.src, o)
		if err != nil {
			t.Fatal(err)
		}
		if e.snap == nil {
			t.Fatalf("%s: no snapshot holds the copy of Metadata", s.name)
		}
		var w, wc writeCounter
		if err := e.Encode(&w); err != nil {
			t.Fatalf("%s: Encode: %v", s.name, err)
		}
		if err := e.EncodeContext(context.Background(), &wc); err != nil {
			t.Fatalf("%s: EncodeContext: %v", s.name, err)
		}
		if w.n != 1 || wc.n != 1 {
			t.Errorf("%s: Encode wrote in %d calls, EncodeContext in %d, want 1", s.name, w.n, wc.n)
		}
		if !bytes.Equal(w.Bytes(), wc.Bytes()) {
			t.Errorf("%s: EncodeContext writes other bytes than Encode", s.name)
		}
		before := snapshotsReleased.Load()
		snap := e.snap
		e.Release()
		if snapshotsReleased.Load() != before+1 {
			t.Errorf("%s: Release did not release the snapshot", s.name)
		}
		if snap.meta != nil {
			t.Errorf("%s: Release kept the copy of Metadata", s.name)
		}
		if err := e.Encode(&w); err != ErrReleased {
			t.Errorf("%s: Encode after Release: %v, want ErrReleased", s.name, err)
		}
	}
}

// TestMetadataInvalid checks the errors with Metadata: a picture that
// cannot be encoded is reported by Encode, as without Metadata.
func TestMetadataInvalid(t *testing.T) {
	o := lossyOrLossless(t, false)
	o.Metadata = &utils.Metadata{EXIF: []byte{1}}
	e, err := NewEncoder(image.NewNRGBA(image.Rect(0, 0, 16384, 1)), o)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Encode(&bytes.Buffer{}); err == nil {
		t.Error("Encode of a 16384x1 picture with Metadata succeeded")
	}
	e.Release()
}
