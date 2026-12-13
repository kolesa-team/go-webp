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
	"encoding/hex"
	"hash/fnv"
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/encoder"
)

// vp8lColor returns the VP8L bitstream of a w x h picture of one color:
// like vp8lSolid, its five Huffman codes have one symbol each, so the
// pixels cost no bits.
func vp8lColor(w, h int, c color.NRGBA) []byte {
	var bw bitWriter
	bw.put(0x2f, 8)
	bw.put(uint32(w-1), 14)
	bw.put(uint32(h-1), 14)
	if c.A == 255 {
		bw.put(0, 1) // alpha hint
	} else {
		bw.put(1, 1)
	}
	bw.put(0, 3) // version
	bw.put(0, 1) // no transform
	bw.put(0, 1) // no color cache
	bw.put(0, 1) // no meta Huffman codes
	for _, s := range []uint8{c.G, c.R, c.B, c.A, 0} {
		bw.put(1, 1) // simple code
		bw.put(0, 1) // of one symbol
		bw.put(1, 1) // of 8 bits
		bw.put(uint32(s), 8)
	}
	return bw.b
}

// scaleWrapCase is a lossless picture of one color, w x h, or, when frame
// is not empty, an animation of a w x h canvas whose first frame is such
// a picture at frame (blended on a transparent canvas), scaled to
// dw x dh.
type scaleWrapCase struct {
	w, h   int
	c      color.NRGBA
	frame  image.Rectangle
	dw, dh int
	want   string // the NRGBA pixels in hex
}

func (c scaleWrapCase) file() []byte {
	if c.frame.Empty() {
		return riffFile(riffChunk("VP8L", vp8lColor(c.w, c.h, c.c)))
	}
	f := c.frame
	return animFile(c.w, c.h, animFrame{f.Min.X, f.Min.Y, f.Dx(), f.Dy(), riffChunk("VP8L", vp8lColor(f.Dx(), f.Dy(), c.c))})
}

var (
	wrapBlack = color.NRGBA{0, 0, 0, 255}
	wrapWhite = color.NRGBA{255, 255, 255, 255}
	wrapPink  = color.NRGBA{255, 0, 128, 255}
	wrapBrown = color.NRGBA{200, 100, 50, 255}
	wrapHalf  = color.NRGBA{200, 100, 50, 128}
)

// scaleWrapCases are scaled where the 32-bit arithmetic of libwebp's
// rescaler overflows (see internal/resample/wrap_test.go). Mostly where
// its sums wrap or come close: a destination sample adds up about
// 255*X*H/h for an opaque picture H pixels high scaled to h rows, where
// X is its width, or the width of Scale minus 1 when Scale enlarges the
// width, and that wraps from X*H/h >= 2^32/255 = 16843009 on, at
// 16384x1029 and more for one row. Also where a picture 1 pixel wide is
// enlarged vertically to at most 2 pixels wide, which turns every sample
// to 0.
//
// want is what libwebp 1.6.0's portable C rescaler gives, not the mean of
// the picture. For the still pictures, dwebp -noasm on x86-64
// (TestInteropScaleWrap checks them against dwebp). For the posters, its
// C rows on anim_raw's frame_0000 as its lossless decoder runs them,
// premultiplied (internal/resample/testdata/wrapref.c rgba), as no still
// picture can copy a canvas over 16383 pixels wide; TestInteropScaleWrap
// checks the posters up to 16383 pixels wide against dwebp on a lossless
// copy of frame_0000. libwebp's NEON rescaler gives other pixels for most
// of them.
var scaleWrapCases = []scaleWrapCase{
	// Row 1.8a of the animation design: alpha 1f and 7f, not ff.
	{16384, 16384, wrapBlack, image.Rectangle{}, 3, 2, "0000001f0000001f0000001f0000001f0000001f0000001f"},
	{8192, 8192, wrapBlack, image.Rectangle{}, 3, 2, "0000007f0000007f0000007f0000007f0000007f0000007f"},
	// The largest sums that fit, and the first that wrap: an opaque
	// picture scaled to a transparent one.
	{16384, 1028, wrapBlack, image.Rectangle{}, 3, 1, "000000ff000000ff000000ff"},
	{16384, 1029, wrapBlack, image.Rectangle{}, 3, 1, "000000000000000000000000"},
	{16384, 1100, wrapWhite, image.Rectangle{}, 5, 1, "ffffff11ffffff11ffffff11ffffff11ffffff11"},
	{16384, 1100, wrapPink, image.Rectangle{}, 3, 1, "ff008011ff008011ff008011"},
	// Half transparent: the premultiplied sums fit.
	{16384, 1100, wrapHalf, image.Rectangle{}, 3, 1, "c7643280c7643280c7643280"},
	// Enlarging the width: 1028*16383 fits, 1029*16383 wraps.
	{2, 16383, wrapBlack, image.Rectangle{}, 1029, 1, strings.Repeat("000000ff", 1029)},
	{2, 16383, wrapBlack, image.Rectangle{}, 1030, 1, strings.Repeat("00000000", 1030)},
	// 1 pixel wide, enlarged vertically: transparent at 2x3, as at 1x2
	// or 2x2; 3x3 enlarges with x_add 2 and keeps the color.
	{1, 1, wrapBrown, image.Rectangle{}, 2, 3, strings.Repeat("00000000", 6)},
	{1, 1, wrapBrown, image.Rectangle{}, 3, 3, strings.Repeat("c86432ff", 9)},
	// Posters: a frame on the whole canvas, and frames on part of it,
	// which leave transparent columns on one side.
	{16384, 1029, wrapBlack, image.Rect(0, 0, 16384, 1029), 3, 1, "000000000000000000000000"},
	{16384, 1100, wrapWhite, image.Rect(0, 0, 16000, 1100), 3, 1, "ffffff11ffffff11ffffffed"},
	{16384, 1100, wrapPink, image.Rect(384, 0, 16384, 1100), 5, 1, "ff0080e1ff008011ff008011ff008011ff008011"},
	{16383, 1100, wrapWhite, image.Rect(0, 0, 16000, 1100), 5, 1, "ffffff11ffffff11ffffff11ffffff11ffffffe1"},
	{16383, 1100, wrapPink, image.Rect(384, 0, 16383, 1100), 3, 1, "ff0080edff008011ff008011"},
}

// TestScaleWrapLibwebpC decodes scaleWrapCases with Scale and compares
// the pixels with libwebp's. -short skips those that cost over 4M
// samples per channel: wrapping takes 2^32/255.
func TestScaleWrapLibwebpC(t *testing.T) {
	for _, c := range scaleWrapCases {
		if testing.Short() && max(c.w, c.dw)*c.h > 4<<20 {
			continue
		}
		img, err := newDec(t, c.file(), &Options{Scale: image.Rect(0, 0, c.dw, c.dh)}).Decode()
		if err != nil {
			t.Fatalf("%dx%d %v at %v -> %dx%d: %v", c.w, c.h, c.c, c.frame, c.dw, c.dh, err)
		}
		if got := hex.EncodeToString(img.(*image.NRGBA).Pix); got != c.want {
			t.Errorf("%dx%d %v at %v -> %dx%d:\n got %s\nwant %s", c.w, c.h, c.c, c.frame, c.dw, c.dh, got, c.want)
		}
	}
}

// TestScaleWrapLossyLibwebpC scales lossy pictures whose luma sums wrap:
// the encoder's white 16383x1200 pictures, opaque and with alpha 254, at
// quality 75. The decoder rescales their Y, U, V and alpha planes one by
// one. One output row adds up 235*16383*1200 > 2^32 of luma per column,
// and alpha 254 as much, and the white picture comes out black, almost
// transparent with alpha 254; two rows fit, over 2^31, and come out 1 too
// low (fe). want is what libwebp 1.6.0's portable C rescaler gives on
// the encoder's bytes, whose hash pins them (dwebp -scale -noasm on
// x86-64, or a dwebp built without SIMD).
func TestScaleWrapLossyLibwebpC(t *testing.T) {
	if testing.Short() {
		t.Skip("pictures of 20 megapixels")
	}
	for _, c := range []struct {
		alpha byte
		hash  uint64 // FNV-1a of the encoder's file
		want  []string
	}{
		{255, 0xc0b449f6136183e2, []string{
			"000000ff",
			strings.Repeat("000000ff", 17),
			strings.Repeat("fefefeff", 6),
		}},
		{254, 0x593bbbef973bcd26, []string{
			"00000023",
			strings.Repeat("00000023", 17),
			strings.Repeat("fefefefd", 6),
		}},
	} {
		img := image.NewNRGBA(image.Rect(0, 0, 16383, 1200))
		for i := range img.Pix {
			img.Pix[i] = 255
			if i%4 == 3 {
				img.Pix[i] = c.alpha
			}
		}
		o, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := encodeTo(&buf, img, o); err != nil {
			t.Fatal(err)
		}
		h := fnv.New64a()
		h.Write(buf.Bytes())
		if h.Sum64() != c.hash {
			t.Fatalf("alpha %d: the encoder's file has hash %#016x, want %#016x: derive want anew with dwebp -scale -noasm", c.alpha, h.Sum64(), c.hash)
		}
		for i, s := range []image.Rectangle{image.Rect(0, 0, 1, 1), image.Rect(0, 0, 17, 1), image.Rect(0, 0, 3, 2)} {
			got, err := newDec(t, buf.Bytes(), &Options{Scale: s}).Decode()
			if err != nil {
				t.Fatalf("alpha %d -> %v: %v", c.alpha, s.Max, err)
			}
			if g := hex.EncodeToString(got.(*image.NRGBA).Pix); g != c.want[i] {
				t.Errorf("alpha %d -> %v:\n got %s\nwant %s", c.alpha, s.Max, g, c.want[i])
			}
		}
	}
}
