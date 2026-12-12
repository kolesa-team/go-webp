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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"math/rand"
	"os"
	"testing"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestFileIdentity pins the whole files the Encoder wrote at v2.1.0
// (d5ea480) for the paths that frame the coded picture differently:
// lossy without alpha (framed in place), lossy with alpha (VP8X, ALPH and
// VP8 through a sliceWriter), lossless (framed in place, from a snapshot,
// in place for an *image.NRGBA, or row by row for a one-shot encode), for
// *image.NRGBA, *image.YCbCr and *image.NYCbCrA (from its planes, with
// and without alpha), *image.Gray16 and *image.CMYK sources, with every
// alpha compression and filtering, with and without Exact and
// ThreadLevel. With ThreadLevel, the pictures of at least 64K pixels code
// their alpha plane alongside the VP8 frame, and those of at least 256K
// pixels split the lossless encodes among helpers. The lossless encodes of
// the small pictures are also compared with the one-shot encode of
// webp.Encode.
//
// Every encode is also done with a Metadata that has no chunk, which must
// write the same bytes: &utils.Metadata{} and, for the small pictures, one
// whose three slices are empty but not nil.
//
// Set ENCODER_PRINT_FILE_HASHES to print the hashes.
func TestFileIdentity(t *testing.T) {
	cases := fileIdentityCases(t)
	got := make([]string, len(cases))
	for i, c := range cases {
		noChunk := []*utils.Metadata{{}}
		if c.oneShot { // the small pictures
			noChunk = append(noChunk, &utils.Metadata{ICCProfile: []byte{}, EXIF: []byte{}, XMP: make([]byte, 0, 8)})
		}
		h := sha256.New()
		for _, o := range c.opts {
			b, err := encodeOnce(c.src, o)
			if err != nil {
				t.Fatalf("%s: Encode: %v", c.name, err)
			}
			if c.oneShot {
				if one := encodeOneShot(t, c.src, o); !bytes.Equal(one, b) {
					t.Fatalf("%s, method %d exact %d: the one-shot encode (%d bytes) differs from the snapshot's (%d bytes)",
						c.name, o.Method, o.Exact, len(one), len(b))
				}
			}
			for _, m := range noChunk {
				om := *o
				om.Metadata = m
				mb, err := encodeOnce(c.src, &om)
				if err != nil {
					t.Fatalf("%s: Encode with Metadata %+v: %v", c.name, m, err)
				}
				if !bytes.Equal(mb, b) {
					t.Fatalf("%s, method %d exact %d: Metadata %+v changes the file", c.name, o.Method, o.Exact, m)
				}
				if c.oneShot {
					if one := encodeOneShot(t, c.src, &om); !bytes.Equal(one, b) {
						t.Fatalf("%s, method %d exact %d: Metadata %+v changes the one-shot file", c.name, o.Method, o.Exact, m)
					}
				}
			}
			h.Write(b)
		}
		got[i] = hex.EncodeToString(h.Sum(nil)[:8])
	}
	if os.Getenv("ENCODER_PRINT_FILE_HASHES") != "" {
		for i, h := range got {
			fmt.Printf("\t%q, // %d %s\n", h, i, cases[i].name)
		}
	}
	if len(got) != len(fileIdentity) {
		t.Fatalf("%d cases, %d reference hashes", len(got), len(fileIdentity))
	}
	for i, h := range got {
		if h != fileIdentity[i] {
			t.Errorf("%d %s: the encodes hash to %s, want %s", i, cases[i].name, h, fileIdentity[i])
		}
	}
}

// fileIdentity holds, for each case of fileIdentityCases in turn, the first
// 8 bytes of the SHA-256 of its encodes, one after the other, as v2.1.0
// (d5ea480) wrote them.
var fileIdentity = []string{
	"f3d066a73159d7c5", // 0 opaque *image.NRGBA 41x27 lossy
	"5efac15561fbff72", // 1 opaque *image.NRGBA 41x27 lossless
	"123098172f913a7f", // 2 *image.NRGBA with alpha 41x27 lossy
	"1bcf72ecaccba401", // 3 *image.NRGBA with alpha 41x27 lossless
	"ae5009e6511b09c7", // 4 *image.YCbCr 41x27 lossy
	"17716ae29d1fb7fb", // 5 *image.YCbCr 41x27 lossless
	"20ac4d641085e960", // 6 opaque *image.NYCbCrA 41x27 lossy
	"76ba613d8e207c65", // 7 opaque *image.NYCbCrA 41x27 lossless
	"e9ab211c2f54adc1", // 8 *image.NYCbCrA with alpha 41x27 lossy
	"d996b701cc2a27ea", // 9 *image.NYCbCrA with alpha 41x27 lossless
	"9d2d6fd662e20b85", // 10 *image.Gray16 41x27 lossy
	"3300cb4d22cb8205", // 11 *image.Gray16 41x27 lossless
	"7dc7e91256614fc2", // 12 *image.CMYK 41x27 lossy
	"d5f0b177cde2fbbb", // 13 *image.CMYK 41x27 lossless
	"3057d9e2695aa9a7", // 14 *image.NRGBA with alpha 272x256 lossy
	"032836e99a8c24dd", // 15 *image.NYCbCrA with alpha 272x256 lossy
	"b972e5aa2676fc1a", // 16 *image.NRGBA with alpha 520x512 lossy and lossless
	"a9cc44dccf6d2147", // 17 *image.NYCbCrA with alpha 520x512 lossy and lossless
}

// fileIdentityCase is a source picture and the options it is encoded with,
// in turn, by TestFileIdentity.
type fileIdentityCase struct {
	name    string
	src     image.Image
	opts    []*Options
	oneShot bool // also compare with the one-shot encode (lossless)
}

// fileIdentityCases returns the cases of TestFileIdentity.
func fileIdentityCases(t testing.TB) []fileIdentityCase {
	t.Helper()
	lossy := func() *Options {
		o, err := NewLossyEncoderOptions(PresetDefault, 75)
		if err != nil {
			t.Fatalf("NewLossyEncoderOptions: %v", err)
		}
		return o
	}
	var lossyOpts, bigLossyOpts, losslessOpts, hugeOpts []*Options
	for _, thread := range []bool{false, true} {
		for exact := 0; exact <= 1; exact++ {
			for comp := 0; comp <= 1; comp++ {
				for filter := 0; filter <= 2; filter++ {
					o := lossy()
					o.AlphaCompression, o.AlphaFiltering = comp, filter
					o.Exact, o.ThreadLevel = exact, thread
					lossyOpts = append(lossyOpts, o)
					if comp == 1 && filter > 0 {
						bigLossyOpts = append(bigLossyOpts, o)
					}
					if comp == 1 && filter == 1 && exact == 0 {
						hugeOpts = append(hugeOpts, o)
					}
				}
			}
			for _, level := range []int{0, 6} {
				o, err := NewLosslessEncoderOptions(PresetDefault, level)
				if err != nil {
					t.Fatalf("NewLosslessEncoderOptions: %v", err)
				}
				o.Exact, o.ThreadLevel = exact, thread
				losslessOpts = append(losslessOpts, o)
				if level == 6 && exact == 0 {
					hugeOpts = append(hugeOpts, o)
				}
			}
		}
	}

	var cases []fileIdentityCase
	add := func(name string, src image.Image, area int) {
		switch {
		case area >= 1<<18:
			cases = append(cases, fileIdentityCase{name: name + " lossy and lossless", src: src, opts: hugeOpts})
			return
		case area >= 1<<16:
			cases = append(cases, fileIdentityCase{name: name + " lossy", src: src, opts: bigLossyOpts})
			return
		}
		cases = append(cases,
			fileIdentityCase{name: name + " lossy", src: src, opts: lossyOpts},
			fileIdentityCase{name: name + " lossless", src: src, opts: losslessOpts, oneShot: true})
	}
	for _, r := range []image.Rectangle{
		image.Rect(-5, 3, 36, 30),  // 41x27: odd sizes, padding
		image.Rect(0, 0, 272, 256), // 69632 pixels
		image.Rect(0, 0, 520, 512), // 266240 pixels
	} {
		rnd := rand.New(rand.NewSource(int64(r.Dx())))
		area := r.Dx() * r.Dy()
		suffix := fmt.Sprintf(" %dx%d", r.Dx(), r.Dy())
		alphaAt := identityAlpha(r, rnd)

		opaque := image.NewNRGBA(r)
		rnd.Read(opaque.Pix)
		for i := 3; i < len(opaque.Pix); i += 4 {
			opaque.Pix[i] = 0xff
		}
		nrgba := image.NewNRGBA(r)
		rnd.Read(nrgba.Pix)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				nrgba.Pix[nrgba.PixOffset(x, y)+3] = alphaAt(x, y)
			}
		}
		opaqueA := image.NewNYCbCrA(r, image.YCbCrSubsampleRatio420)
		alphaA := image.NewNYCbCrA(r, image.YCbCrSubsampleRatio420)
		for _, p := range []*image.NYCbCrA{opaqueA, alphaA} {
			rnd.Read(p.Y)
			rnd.Read(p.Cb)
			rnd.Read(p.Cr)
		}
		for i := range opaqueA.A {
			opaqueA.A[i] = 0xff
		}
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				alphaA.A[alphaA.AOffset(x, y)] = alphaAt(x, y)
			}
		}
		if area >= 1<<16 {
			add("*image.NRGBA with alpha"+suffix, nrgba, area)
			add("*image.NYCbCrA with alpha"+suffix, alphaA, area)
			continue
		}
		ycc := image.NewYCbCr(r, image.YCbCrSubsampleRatio422)
		rnd.Read(ycc.Y)
		rnd.Read(ycc.Cb)
		rnd.Read(ycc.Cr)
		gray16 := image.NewGray16(r)
		rnd.Read(gray16.Pix)
		cmyk := image.NewCMYK(r)
		rnd.Read(cmyk.Pix)
		add("opaque *image.NRGBA"+suffix, opaque, area)
		add("*image.NRGBA with alpha"+suffix, nrgba, area)
		add("*image.YCbCr"+suffix, ycc, area)
		add("opaque *image.NYCbCrA"+suffix, opaqueA, area)
		add("*image.NYCbCrA with alpha"+suffix, alphaA, area)
		add("*image.Gray16"+suffix, gray16, area)
		add("*image.CMYK"+suffix, cmyk, area)
	}
	return cases
}

// identityAlpha returns the alpha samples of the transparent pictures of
// TestFileIdentity: fully transparent, opaque and translucent blocks of
// 8x8 pixels, plus some isolated transparent pixels, so that Exact and the
// alpha filters matter.
func identityAlpha(r image.Rectangle, rnd *rand.Rand) func(x, y int) uint8 {
	bw, bh := (r.Dx()+7)/8, (r.Dy()+7)/8
	kinds := make([]int, bw*bh)
	for i := range kinds {
		kinds[i] = rnd.Intn(3)
	}
	noise := make([]uint8, r.Dx()*r.Dy())
	rnd.Read(noise)
	return func(x, y int) uint8 {
		x, y = x-r.Min.X, y-r.Min.Y
		n := noise[y*r.Dx()+x]
		switch kinds[(y/8)*bw+x/8] {
		case 0:
			return 0
		case 1:
			if n < 8 {
				return 0
			}
			return 0xff
		}
		return n
	}
}
