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
// *image.NRGBA (also sub-images), *image.YCbCr and *image.NYCbCrA (from
// its planes, with and without alpha), *image.Gray16 and *image.CMYK
// sources, with every alpha compression and filtering, with and without
// Exact and ThreadLevel. With ThreadLevel, the pictures of at least 64K
// pixels code their alpha plane alongside the VP8 frame, those of at
// least 256K pixels split the lossless encodes among helpers, and the
// opaque 704x480 ones (not with -short) code their VP8 frame in bands and
// as a wavefront. The lossless encodes of the small pictures, and of a
// large *image.RGBA and *image.NYCbCrA with alpha (not with -short), are
// also compared with the one-shot encode of webp.Encode. A few more cases
// pin the other options the Encoder hands to the encoders.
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
		if c.long && testing.Short() {
			continue // got[i] stays empty
		}
		noChunk := []*utils.Metadata{{}}
		if c.oneShot && c.src.Bounds().Dx() < 64 { // the small pictures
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
		if h != "" && h != fileIdentity[i] {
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
	"6e9ec4a0a08f001a", // 18 opaque *image.NRGBA sub-image 41x27 lossy
	"023ca8f70461b46c", // 19 opaque *image.NRGBA sub-image 41x27 lossless
	"38cb573d4c1222b2", // 20 *image.NRGBA sub-image with alpha 41x27 lossy
	"63fc21a3b8be9a67", // 21 *image.NRGBA sub-image with alpha 41x27 lossless
	"813e5bcbd5c1beba", // 22 *image.YCbCr 4:2:0 41x27 lossy
	"d08c34cd3e3026cc", // 23 *image.YCbCr 4:2:0 41x27 lossless
	"4a4dce6c5742864d", // 24 *image.NRGBA sub-image with alpha 80x35, other options
	"df85c90ad06dba2e", // 25 *image.NRGBA palette sub-image 80x35, LowMemory
	"181e7aee1f5ea403", // 26 *image.NRGBA palette sub-image 80x35, ImageHint
	"fc2e3b60607a97b2", // 27 *image.RGBA 520x512 lossless
	"c7254fad7fc3efa2", // 28 opaque *image.NRGBA 704x480 lossy
	"215f8251fff1b6fd", // 29 *image.YCbCr 4:2:0 704x480 lossy
	"76ee8d578aa85747", // 30 opaque *image.NYCbCrA 704x480 lossy
	"158d32129dd6c0ff", // 31 *image.NYCbCrA with alpha 520x512 lossless
	"1a7aad97126b46b1", // 32 *image.NRGBA with alpha 272x256, Preprocessing 1
	"0cce9ed72089200b", // 33 *image.NYCbCrA with alpha 272x256, Preprocessing 1
}

// fileIdentityCase is a source picture and the options it is encoded with,
// in turn, by TestFileIdentity.
type fileIdentityCase struct {
	name    string
	src     image.Image
	opts    []*Options
	oneShot bool // also compare with the one-shot encode (lossless)
	long    bool // skipped with -short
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

	// The cases below were added in v2.3.0, before the payloads moved to
	// encodePayload; their hashes also come from d5ea480. Sub-images of a
	// larger picture (Stride above 4*Dx(), at an odd origin), opaque and
	// with alpha, as an animation's frames are, and a 4:2:0 *image.YCbCr,
	// the ratio of jpeg.Decode's pictures (the one above is 4:2:2).
	r := image.Rect(-3, 2, 90, 47)
	rnd := rand.New(rand.NewSource(99))
	opaque := image.NewNRGBA(r)
	rnd.Read(opaque.Pix)
	nrgba := image.NewNRGBA(r)
	copy(nrgba.Pix, opaque.Pix)
	alphaAt := identityAlpha(r, rnd)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			opaque.Pix[opaque.PixOffset(x, y)+3] = 0xff
			nrgba.Pix[nrgba.PixOffset(x, y)+3] = alphaAt(x, y)
		}
	}
	sr := image.Rect(5, 9, 46, 36) // 41x27
	add("opaque *image.NRGBA sub-image 41x27", opaque.SubImage(sr), sr.Dx()*sr.Dy())
	add("*image.NRGBA sub-image with alpha 41x27", nrgba.SubImage(sr), sr.Dx()*sr.Dy())
	ycc := image.NewYCbCr(image.Rect(-5, 3, 36, 30), image.YCbCrSubsampleRatio420)
	rnd.Read(ycc.Y)
	rnd.Read(ycc.Cb)
	rnd.Read(ycc.Cr)
	add("*image.YCbCr 4:2:0 41x27", ycc, 41*27)

	// The other options that the Encoder hands to the encoders, on an 80x35
	// sub-image (near-lossless needs 64 pixels in a dimension): those that
	// change the conversion of an *image.NRGBA to Y'CbCr, sharp YUV
	// (UseSharpYuv or Preprocessing 4) and dithering (Preprocessing 2),
	// with and without Exact, and the other fields of the lossy and the
	// lossless configurations. Partitions apply for Method >= 3 with
	// LowMemory only. ImageHint (graph) and LowMemory change the lossless
	// encodes of some palette pictures only: the seeds and the block sizes
	// of the two below were picked so that they do. (Preprocessing 1, bit 0,
	// the smoothing of the segment map, changes no byte of this picture:
	// cases 32 and 33 pin it at 272x256. The lossy encoder ignores
	// ImageHint.)
	lossless := func() *Options {
		o, err := NewLosslessEncoderOptions(PresetDefault, 2)
		if err != nil {
			t.Fatalf("NewLosslessEncoderOptions: %v", err)
		}
		return o
	}
	var otherOpts []*Options
	for _, set := range []func(o *Options){
		func(o *Options) { o.UseSharpYuv = true },
		func(o *Options) { o.UseSharpYuv, o.Exact = true, 1 },
		func(o *Options) { o.Preprocessing = 4 },
		func(o *Options) { o.Preprocessing = 2 },
		func(o *Options) { o.Preprocessing, o.Exact = 2, 1 },
		func(o *Options) {
			o.Method, o.Segments, o.SnsStrength = 6, 2, 20
			o.FilterStrength, o.FilterSharpness, o.FilterType = 40, 3, 0
			o.Partitions, o.PartitionLimit, o.LowMemory = 2, 90, true
		},
		func(o *Options) { o.TargetSize, o.Pass = 1500, 3 },
		func(o *Options) { o.TargetPsnr, o.Pass = 38, 2 },
		func(o *Options) {
			o.Autofilter, o.Preprocessing, o.EmulateJpegSize = true, 1, true
			o.ImageHint = HintPhoto
		},
	} {
		o := lossy()
		set(o)
		otherOpts = append(otherOpts, o)
	}
	nearLossless := lossless()
	nearLossless.NearLossless = 60
	otherOpts = append(otherOpts, nearLossless)
	sr = image.Rect(2, 5, 82, 40) // 80x35
	cases = append(cases, fileIdentityCase{name: "*image.NRGBA sub-image with alpha 80x35, other options", src: nrgba.SubImage(sr), opts: otherOpts})

	palette := func(seed int64, block int) image.Image {
		rnd := rand.New(rand.NewSource(seed))
		var colors [16][4]uint8
		for i := range colors {
			rnd.Read(colors[i][:])
		}
		colors[0][3], colors[1][3] = 0, 0xff
		pal := image.NewNRGBA(r)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				c := colors[(x/block+y/block*3+30)%len(colors)]
				copy(pal.Pix[pal.PixOffset(x, y):], c[:])
			}
		}
		return pal.SubImage(sr)
	}
	losslessOf := func(set ...func(o *Options)) []*Options {
		var opts []*Options
		for _, f := range set {
			o := lossless()
			f(o)
			opts = append(opts, o)
		}
		return opts
	}
	cases = append(cases,
		fileIdentityCase{name: "*image.NRGBA palette sub-image 80x35, LowMemory", src: palette(0, 3), opts: losslessOf(
			func(o *Options) { o.Quality, o.Method = 100, 6 },
			func(o *Options) { o.Quality, o.Method, o.LowMemory = 100, 6, true },
		)},
		fileIdentityCase{name: "*image.NRGBA palette sub-image 80x35, ImageHint", src: palette(20, 8), opts: losslessOf(
			func(o *Options) { o.Quality, o.Method = 50, 4 },
			func(o *Options) { o.Quality, o.Method, o.ImageHint = 50, 4, HintGraph },
		)})

	// The one-shot lossless encode of a picture of 266240 pixels, whose
	// match search and histogram remap ThreadLevel splits among helpers:
	// an opaque *image.RGBA (as png.Decode returns for RGB files), smooth
	// with some noise, which costs less than noise.
	r = image.Rect(0, 0, 520, 512)
	rgba := image.NewRGBA(r)
	for y := range r.Dy() {
		for x := range r.Dx() {
			p := rgba.Pix[rgba.PixOffset(x, y):][:4:4]
			p[0] = uint8((x + y + rnd.Intn(8)) / 2)
			p[1] = uint8((2*x + rnd.Intn(8)) / 3)
			p[2] = uint8((3*y + rnd.Intn(8)) / 4)
			p[3] = 0xff
		}
	}
	var oneShotOpts []*Options
	for _, thread := range []bool{false, true} {
		o := lossless()
		o.ThreadLevel = thread
		oneShotOpts = append(oneShotOpts, o)
	}
	cases = append(cases, fileIdentityCase{name: "*image.RGBA 520x512 lossless", src: rgba, opts: oneShotOpts, oneShot: true, long: true})

	// Pictures on which ThreadLevel changes how the work is done (not with
	// -short), each with and without ThreadLevel and Exact: lossy without
	// alpha, framed in place, at 704x480 (1320 macroblocks, above the
	// thresholds of the analysis bands and of the wavefront at method 4),
	// for an *image.NRGBA used in place and an *image.YCbCr and an opaque
	// *image.NYCbCrA coded from their planes; and the one-shot lossless
	// encode of an *image.NYCbCrA with alpha of 266240 pixels, whose
	// transparent pixels make Exact matter.
	var lossyThreads, losslessThreads []*Options
	for _, thread := range []bool{false, true} {
		for exact := 0; exact <= 1; exact++ {
			o := lossy()
			o.Exact, o.ThreadLevel = exact, thread
			lossyThreads = append(lossyThreads, o)
			o = lossless()
			o.Exact, o.ThreadLevel = exact, thread
			losslessThreads = append(losslessThreads, o)
		}
	}
	r = image.Rect(0, 0, 704, 480)
	opaque = image.NewNRGBA(r)
	ycc = image.NewYCbCr(r, image.YCbCrSubsampleRatio420)
	opaqueA := image.NewNYCbCrA(r, image.YCbCrSubsampleRatio420)
	for y := range r.Dy() {
		for x := range r.Dx() {
			p := opaque.Pix[opaque.PixOffset(x, y):][:4:4]
			p[0] = uint8((x + y + rnd.Intn(8)) / 2)
			p[1] = uint8((2*x + rnd.Intn(8)) / 3)
			p[2] = uint8((3*y + rnd.Intn(8)) / 4)
			p[3] = 0xff
			ycc.Y[ycc.YOffset(x, y)] = p[0]
			opaqueA.Y[opaqueA.YOffset(x, y)] = p[1]
			opaqueA.A[opaqueA.AOffset(x, y)] = 0xff
			ci := ycc.COffset(x, y)
			ycc.Cb[ci], ycc.Cr[ci] = 96+p[1]/4, 160-p[2]/4
			opaqueA.Cb[ci], opaqueA.Cr[ci] = 160-p[2]/4, 96+p[0]/4
		}
	}
	cases = append(cases,
		fileIdentityCase{name: "opaque *image.NRGBA 704x480 lossy", src: opaque, opts: lossyThreads, long: true},
		fileIdentityCase{name: "*image.YCbCr 4:2:0 704x480 lossy", src: ycc, opts: lossyThreads, long: true},
		fileIdentityCase{name: "opaque *image.NYCbCrA 704x480 lossy", src: opaqueA, opts: lossyThreads, long: true})
	r = image.Rect(0, 0, 520, 512)
	alphaAt = identityAlpha(r, rnd)
	alphaA := image.NewNYCbCrA(r, image.YCbCrSubsampleRatio420)
	for y := range r.Dy() {
		for x := range r.Dx() {
			alphaA.Y[alphaA.YOffset(x, y)] = uint8((x + y + rnd.Intn(8)) / 2)
			alphaA.A[alphaA.AOffset(x, y)] = alphaAt(x, y)
			ci := alphaA.COffset(x, y)
			alphaA.Cb[ci], alphaA.Cr[ci] = uint8(96+x/8), uint8(160-y/8)
		}
	}
	cases = append(cases, fileIdentityCase{name: "*image.NYCbCrA with alpha 520x512 lossless", src: alphaA, opts: losslessThreads, oneShot: true, long: true})

	// Preprocessing 1 (bit 0, the smoothing of the segment map), the one
	// bit that reaches the encoder through the vp8enc configuration only
	// (bits 1 and 2 also change the conversion of an *image.NRGBA:
	// dithering and sharp YUV). It changes no byte of the 80x35 picture
	// above but does change those of the 272x256 pictures with alpha, an
	// *image.NRGBA converted to Y'CbCr and an *image.NYCbCrA coded from
	// its planes, with and without ThreadLevel.
	var smooth []*Options
	for _, thread := range []bool{false, true} {
		o := lossy()
		o.Preprocessing, o.ThreadLevel = 1, thread
		smooth = append(smooth, o)
	}
	srcOf := func(name string) image.Image {
		for _, c := range cases {
			if c.name == name {
				return c.src
			}
		}
		t.Fatalf("no case %q", name)
		return nil
	}
	cases = append(cases,
		fileIdentityCase{name: "*image.NRGBA with alpha 272x256, Preprocessing 1", src: srcOf("*image.NRGBA with alpha 272x256 lossy"), opts: smooth},
		fileIdentityCase{name: "*image.NYCbCrA with alpha 272x256, Preprocessing 1", src: srcOf("*image.NYCbCrA with alpha 272x256 lossy"), opts: smooth})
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
