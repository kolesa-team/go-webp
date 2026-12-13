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
	"encoding/hex"
	"image"
	"image/color"
	"testing"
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
	wrapHalf  = color.NRGBA{200, 100, 50, 128}
)

// scaleWrapCases are scaled where the sums of libwebp's rescaler wrap or
// come close (see internal/resample/wrap_test.go): one destination row
// averages over 2^32/255 = 16843009 premultiplied samples of a column, at
// 16384x1029 and more for one row. want is what libwebp 1.6.0's portable
// C rescaler gives (dwebp -noasm on x86-64 for the still pictures; for
// the posters, on anim_raw's frame_0000 premultiplied), not the mean of
// the picture. libwebp's NEON rescaler gives other pixels for most of
// them (TestInteropScaleWrap).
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
	// Posters: a frame on the whole canvas, and frames on part of it,
	// which leave transparent columns on one side.
	{16384, 1029, wrapBlack, image.Rect(0, 0, 16384, 1029), 3, 1, "000000000000000000000000"},
	{16384, 1100, wrapWhite, image.Rect(0, 0, 16000, 1100), 3, 1, "ffffff11ffffff11ffffffed"},
	{16384, 1100, wrapPink, image.Rect(384, 0, 16384, 1100), 5, 1, "ff0080e1ff008011ff008011ff008011ff008011"},
}

// TestScaleWrapLibwebpC decodes scaleWrapCases with Scale and compares
// the pixels with libwebp's.
func TestScaleWrapLibwebpC(t *testing.T) {
	if testing.Short() {
		t.Skip("pictures of 18 to 268 megapixels")
	}
	for _, c := range scaleWrapCases {
		img, err := newDec(t, c.file(), &Options{Scale: image.Rect(0, 0, c.dw, c.dh)}).Decode()
		if err != nil {
			t.Fatalf("%dx%d %v at %v -> %dx%d: %v", c.w, c.h, c.c, c.frame, c.dw, c.dh, err)
		}
		if got := hex.EncodeToString(img.(*image.NRGBA).Pix); got != c.want {
			t.Errorf("%dx%d %v at %v -> %dx%d:\n got %s\nwant %s", c.w, c.h, c.c, c.frame, c.dw, c.dh, got, c.want)
		}
	}
}
