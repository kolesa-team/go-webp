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
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// metaPayloads returns the made-up ICC profile, EXIF and XMP payloads of
// the webpmux fixtures, in the shape of each kind (an ICC header, a TIFF
// header with one IFD entry, an XMP packet). The ICC profile and the XMP
// packet have odd sizes, so that their chunks end with a padding byte.
func metaPayloads() (icc, exif, xmp []byte) {
	icc = make([]byte, 557)
	binary.BigEndian.PutUint32(icc, uint32(len(icc)))
	binary.BigEndian.PutUint32(icc[8:], 0x04300000)
	copy(icc[12:], "mntrRGB XYZ ")
	copy(icc[36:], "acsp")
	for i := 128; i < len(icc); i++ {
		icc[i] = byte(i*131 ^ i>>3)
	}
	exif = []byte("II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	xmp = []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?>` +
		`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">` +
		`<rdf:Description rdf:about="" xmlns:tiff="http://ns.adobe.com/tiff/1.0/"><tiff:Orientation>6</tiff:Orientation>` +
		`</rdf:Description></rdf:RDF></x:xmpmeta><?xpacket end="r"?>`)
	return icc, exif, xmp
}

// metaFixtures lists the files of testdata made with webpmux 1.6.0 from a
// picture of ../internal/container/testdata, adding the chunks of
// metaPayloads named in set, one "webpmux -set" after the other in that
// order (TestInteropMetadataFixtures makes them again).
var metaFixtures = []struct {
	name, src string
	set       []string // "icc", "exif", "xmp"
}{
	{"webpmux_lossy.webp", "grad_17x33_q70.webp", []string{"icc", "exif", "xmp"}}, // VP8
	{"webpmux_alpha.webp", "grada_17x33_q70.webp", []string{"icc", "xmp"}},        // ALPH + VP8
	{"webpmux_lossless.webp", "grada_17x33_ll.webp", []string{"exif"}},            // VP8L with alpha
	{"webpmux_anim.webp", "anim.webp", []string{"icc", "exif", "xmp"}},            // ANIM + 2 ANMF
}

// wantMetadata returns the Metadata of a fixture of metaFixtures.
func wantMetadata(set []string) utils.Metadata {
	icc, exif, xmp := metaPayloads()
	var m utils.Metadata
	for _, s := range set {
		switch s {
		case "icc":
			m.ICCProfile = icc
		case "exif":
			m.EXIF = exif
		case "xmp":
			m.XMP = xmp
		}
	}
	return m
}

func sameMetadata(a, b utils.Metadata) bool {
	return bytes.Equal(a.ICCProfile, b.ICCProfile) && bytes.Equal(a.EXIF, b.EXIF) && bytes.Equal(a.XMP, b.XMP) &&
		(a.ICCProfile == nil) == (b.ICCProfile == nil) && (a.EXIF == nil) == (b.EXIF == nil) && (a.XMP == nil) == (b.XMP == nil)
}

// metaFiles returns the files of the metadata tests and the Metadata they
// hold: the webpmux fixtures, the pictures with metadata of
// internal/container/testdata (where the chunks lie at the offsets that
// webpinfo 1.6.0 reports), and pictures without any.
func metaFiles(t testing.TB) map[string]utils.Metadata {
	t.Helper()
	files := map[string]utils.Metadata{}
	for _, f := range metaFixtures {
		files[filepath.Join("testdata", f.name)] = wantMetadata(f.set)
	}
	exif := readPath(t, "../internal/container/testdata/meta_exif.webp")
	files["../internal/container/testdata/meta_exif.webp"] = utils.Metadata{EXIF: exif[3888+8 : 3888+8+140]}
	xmp := readPath(t, "../internal/container/testdata/meta_xmp.webp")
	files["../internal/container/testdata/meta_xmp.webp"] = utils.Metadata{XMP: xmp[182+8 : 182+8+74]}
	for _, name := range []string{
		"../test_data/images/m4_q75.webp", "../test_data/images/100x150_lossless.webp",
		"../internal/container/testdata/grada_17x33_q70.webp", "../internal/container/testdata/anim.webp",
	} {
		files[name] = utils.Metadata{}
	}
	return files
}

func readPath(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestMetadata checks Metadata on Decoders of both constructors: it
// returns the chunks that webpmux wrote (and none for a picture without
// them), and every call returns new copies, which share no memory with
// the input or with the copies of other calls.
func TestMetadata(t *testing.T) {
	for name, want := range metaFiles(t) {
		data := readPath(t, name)
		in := withSpare(data)
		orig := bytes.Clone(in[:cap(in)])
		r, err := NewDecoder(bytes.NewReader(data), nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		b, err := NewDecoderBytes(in, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, d := range []*Decoder{r, b} {
			m1, m2 := d.Metadata(), d.Metadata()
			if !sameMetadata(m1, want) || !sameMetadata(m2, want) {
				t.Fatalf("%s: Metadata() = %q, want %q", name, m1, want)
			}
			for i, s := range [][2][]byte{{m1.ICCProfile, m2.ICCProfile}, {m1.EXIF, m2.EXIF}, {m1.XMP, m2.XMP}} {
				if s[0] == nil {
					continue
				}
				if cap(s[0]) != len(s[0]) {
					t.Errorf("%s: chunk %d: cap %d, want len %d", name, i, cap(s[0]), len(s[0]))
				}
				if spare(s[0], d.data[:cap(d.data)]) != cap(s[0]) || spare(s[0], in[:cap(in)]) != cap(s[0]) {
					t.Fatalf("%s: chunk %d shares memory with the input", name, i)
				}
				if spare(s[0], s[1]) != cap(s[0]) {
					t.Fatalf("%s: chunk %d: two calls return the same memory", name, i)
				}
				// The copies belong to the caller.
				for j := range s[0] {
					s[0][j] ^= 0xff
				}
				_ = append(s[0], "more"...)
			}
			if m3 := d.Metadata(); !sameMetadata(m2, want) || !sameMetadata(m3, want) {
				t.Fatalf("%s: a change to the result of a call shows in the others", name)
			}
		}
		if !bytes.Equal(in[:cap(in)], orig) {
			t.Fatalf("%s: Metadata changed the input", name)
		}
	}
}

// TestMetadataAllocs checks that Metadata allocates one slice per chunk
// and nothing else, and nothing for a picture without metadata.
func TestMetadataAllocs(t *testing.T) {
	for name, want := range metaFiles(t) {
		d, err := NewDecoderBytes(readPath(t, name), nil)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, s := range [][]byte{want.ICCProfile, want.EXIF, want.XMP} {
			if s != nil {
				n++
			}
		}
		if a := testing.AllocsPerRun(100, func() { d.Metadata() }); a != float64(n) {
			t.Errorf("%s: Metadata allocates %v times per call, want %d", name, a, n)
		}
	}
}
