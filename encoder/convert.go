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
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"math/bits"
	"runtime"
	"slices"

	"github.com/kolesa-team/go-webp/v2/internal/bufpool"
	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
)

// toNRGBA returns src as an *image.NRGBA. An *image.NRGBA is returned as is
// (shared, as in v1); every other image is copied (see convertNRGBA), so
// that the result is a snapshot of src.
func toNRGBA(src image.Image) *image.NRGBA {
	if v, ok := src.(*image.NRGBA); ok {
		return v
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	convertNRGBA(dst, src)
	return dst
}

// pixPool holds the storage of NRGBA snapshots. It is a size-class pool
// under the process-wide budget of internal/bufpool, shared with the lossy
// encoder's buffers, so snapshots of any size are reused while the memory
// kept between calls stays bounded (see bufpool).
var pixPool bufpool.Pool[byte]

// pooledNRGBA returns a w x h *image.NRGBA whose pixels (unspecified, to be
// overwritten) may come from a pool, and the storage to hand back to
// putPix when the image is no longer used.
func pooledNRGBA(w, h int) (*image.NRGBA, []byte) {
	pix := pixPool.Get(4 * w * h)
	return &image.NRGBA{Pix: pix, Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}, pix
}

// putPix returns storage obtained from pooledNRGBA to the pool (if the
// budget allows it). It may be called from any goroutine.
func putPix(pix []byte) {
	if pix != nil {
		pixPool.Put(pix)
	}
}

// convertNRGBA overwrites every pixel of dst (whose size is that of src's
// bounds, origin at 0,0) with src converted to non-premultiplied RGBA, a
// row at a time (see rowConverter).
func convertNRGBA(dst *image.NRGBA, src image.Image) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return // no pixel, no row of Pix to slice
	}
	var c rowConverter
	c.init(src, b)
	for y := 0; y < h; y++ {
		c.convertRow(dst.Pix[y*dst.Stride:][:4*w], y)
	}
}

// rowConverter converts a picture to non-premultiplied RGBA a row at a
// time: NewEncoder's snapshot (convertNRGBA) and a lossless one-shot
// encode, which converts each row straight into the encoder's working
// image (see Encoder.src), share it and so give the same bytes.
//
// The image types of package image (but *image.NRGBA, which NewEncoder
// uses in place, *image.Uniform and image.Rectangle) are converted with
// dedicated loops, whose results are color.NRGBAModel's on src.At (an
// *image.NYCbCrA is the exception, see yccRows) without its per-pixel
// interface calls and allocations; the opaque runs of an *image.RGBA,
// whose bytes are the same premultiplied or not (png.Decode returns
// opaque ones for RGB files), are copied (see unpremultiplyRow). Any other
// image, an image.RGBA64Image of another package included, goes through
// src.At and color.NRGBAModel: the model returns a color.NRGBA as it is,
// and a dedicated loop over RGBA64At, premultiplied, would not.
type rowConverter struct {
	src image.Image
	b   image.Rectangle // src's bounds, not empty
	lut [256]uint32     // an *image.Paletted's palette (paletteLUT)
	ycc yccRows         // *image.YCbCr and *image.NYCbCrA
}

// init prepares c to convert the rows of src, whose bounds b are not empty.
func (c *rowConverter) init(src image.Image, b image.Rectangle) {
	c.src, c.b = src, b
	switch v := src.(type) {
	case *image.YCbCr:
		c.ycc.init(v, nil)
	case *image.NYCbCrA:
		c.ycc.init(&v.YCbCr, v)
	case *image.Paletted:
		paletteLUT(&c.lut, v.Palette)
	}
}

// convertRow writes row y of the picture (counted from its top, 0 <= y <
// its height) to d, 4 bytes per pixel.
func (c *rowConverter) convertRow(d []byte, y int) {
	b := c.b
	w := b.Dx()
	switch v := c.src.(type) {
	case *image.RGBA:
		// No v.Opaque() first: that scan, a byte at a time, took longer
		// than the copy of an opaque picture after it (0.57 vs 0.21 ms at
		// 1920x1080 on Apple M5), and unpremultiplyRow copies opaque runs
		// about as fast in the same pass.
		unpremultiplyRow(d, v.Pix[v.PixOffset(b.Min.X, b.Min.Y+y):][:4*w])
	case *image.Gray:
		// A table and paletteRow's 8 pixels per iteration: about 3 times
		// faster than 4 byte stores per pixel on Apple M5.
		paletteRow(d, v.Pix[v.PixOffset(b.Min.X, b.Min.Y+y):][:w], &grayLUT)
	case *image.Alpha:
		paletteRow(d, pixRow(v.Pix, v.PixOffset(b.Min.X, b.Min.Y+y), w, true), &alphaLUT)
	case *image.Gray16:
		gray16Row(d, pixRow(v.Pix, v.PixOffset(b.Min.X, b.Min.Y+y), 2*w, true))
	case *image.Alpha16:
		alpha16Row(d, pixRow(v.Pix, v.PixOffset(b.Min.X, b.Min.Y+y), 2*w, true))
	case *image.RGBA64:
		rgba64Row(d, pixRow(v.Pix, v.PixOffset(b.Min.X, b.Min.Y+y), 8*w, false), rgba64Word)
	case *image.NRGBA64:
		rgba64Row(d, pixRow(v.Pix, v.PixOffset(b.Min.X, b.Min.Y+y), 8*w, false), nrgba64Word)
	case *image.CMYK:
		cmykRow(d, pixRow(v.Pix, v.PixOffset(b.Min.X, b.Min.Y+y), 4*w, false))
	case *image.YCbCr, *image.NYCbCrA:
		c.ycc.row(d, y)
	case *image.Paletted:
		paletteRow(d, v.Pix[v.PixOffset(b.Min.X, b.Min.Y+y):][:w], &c.lut)
	default:
		for x := 0; x < w; x++ {
			n := color.NRGBAModel.Convert(c.src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			p := d[4*x : 4*x+4 : 4*x+4]
			p[0], p[1], p[2], p[3] = n.R, n.G, n.B, n.A
		}
	}
}

// paletteLUT sets lut[i] to palette entry i converted to non-premultiplied
// RGBA, as a little-endian uint32 (R in the low byte, see nrgbaWord), for
// every index a uint8 can hold: the entries of p beyond the 256th are never
// reached, and an index beyond p gives transparent black (Paletted.At
// would panic on it). The results are those of color.NRGBAModel on each
// entry; draw.Draw gives other ones for some color.NRGBA entries, which it
// converts through Paletted.RGBA64At, premultiplied (translucent colors
// lose precision, transparent ones their RGB).
func paletteLUT(lut *[256]uint32, p color.Palette) {
	for i := range lut {
		var c color.Color // nil beyond p
		if i < len(p) {
			c = p[i]
		}
		lut[i] = nrgbaWord(c)
	}
}

// nrgbaWord returns color.NRGBAModel.Convert(c) as a little-endian uint32,
// with the model's arithmetic repeated here (nrgbaModel in image/color, see
// premulWord): Convert boxes its result in a color.Color, which allocates
// for nearly every palette entry. color.NRGBA, which the model returns as
// is, and color.RGBA, the entries of image/color/palette's palettes and of
// the palettes image/gif and image/png decode (color.NRGBA for a PNG with
// transparency), are converted without an interface call. A nil c, on
// which the model panics, gives transparent black, like an index beyond
// the palette.
func nrgbaWord(c color.Color) uint32 {
	var r, g, b, a uint32
	switch c := c.(type) {
	case nil:
		return 0
	case color.NRGBA:
		return uint32(c.R) | uint32(c.G)<<8 | uint32(c.B)<<16 | uint32(c.A)<<24
	case color.RGBA:
		r, g, b, a = c.RGBA()
	default:
		r, g, b, a = c.RGBA()
	}
	return premulWord(r, g, b, a)
}

// premulWord returns color.NRGBAModel's result for a color whose RGBA
// method returns r, g, b and a (alpha-premultiplied, 16 bits each for a
// valid color), as a little-endian uint32 (see nrgbaWord): the model's
// arithmetic, repeated.
func premulWord(r, g, b, a uint32) uint32 {
	switch a {
	case 0xffff:
		return uint32(uint8(r>>8)) | uint32(uint8(g>>8))<<8 | uint32(uint8(b>>8))<<16 | 0xff<<24
	case 0:
		return 0
	}
	// A color above alpha (invalid premultiplied input) wraps around in
	// the uint8 conversions, as in the model.
	r = (r * 0xffff) / a
	g = (g * 0xffff) / a
	b = (b * 0xffff) / a
	return uint32(uint8(r>>8)) | uint32(uint8(g>>8))<<8 | uint32(uint8(b>>8))<<16 | uint32(uint8(a>>8))<<24
}

// grayLUT and alphaLUT hold color.NRGBAModel's result for each
// color.Gray and color.Alpha, the colors of an *image.Gray and an
// *image.Alpha, for paletteRow: a gray Y gives (Y, Y, Y, 255), an alpha A
// above 0 gives (255, 255, 255, A), as the model divides A*0x101 by itself.
var grayLUT, alphaLUT = func() (gray, alpha [256]uint32) {
	for i := range 256 {
		gray[i] = nrgbaWord(color.Gray{uint8(i)})
		alpha[i] = nrgbaWord(color.Alpha{uint8(i)})
	}
	return gray, alpha
}()

// pixRow returns the n bytes of pix at off, the samples of a row, sliced
// so that a malformed picture (Pix shorter than its bounds need) panics
// exactly when v2.0.3's per-pixel path did: the At methods of the types
// with 1-byte and 2-byte samples index Pix, which len(pix) bounds (clip),
// those of the types with 4-byte and 8-byte pixels slice it, which
// cap(pix) bounds.
func pixRow(pix []byte, off, n int, clip bool) []byte {
	if clip {
		pix = slices.Clip(pix)
	}
	return pix[off : off+n]
}

// gray16Row writes to d the pixels of the big-endian *image.Gray16
// samples s (2 bytes each): color.Gray16's RGBA method gives the sample as
// R, G and B with alpha 0xffff, which the model shifts down to its high
// byte (grayLUT). Four pixels go per iteration on 64-bit targets: one
// 8-byte load of their samples and two 8-byte stores (see paletteRow).
func gray16Row(d, s []byte) {
	for wide64 && len(s) >= 8 && len(d) >= 16 {
		u := binary.LittleEndian.Uint64(s)
		binary.LittleEndian.PutUint64(d[0:], uint64(grayLUT[uint8(u)])|uint64(grayLUT[uint8(u>>16)])<<32)
		binary.LittleEndian.PutUint64(d[8:], uint64(grayLUT[uint8(u>>32)])|uint64(grayLUT[uint8(u>>48)])<<32)
		d, s = d[16:], s[8:]
	}
	for len(s) >= 2 && len(d) >= 4 {
		binary.LittleEndian.PutUint32(d, grayLUT[s[0]])
		d, s = d[4:], s[2:]
	}
}

// alpha16Row writes to d the pixels of the big-endian *image.Alpha16
// samples s, 4 at a time on 64-bit targets like gray16Row.
func alpha16Row(d, s []byte) {
	for wide64 && len(s) >= 8 && len(d) >= 16 {
		u := binary.LittleEndian.Uint64(s)
		binary.LittleEndian.PutUint64(d[0:], uint64(alpha16Word(uint32(u)))|uint64(alpha16Word(uint32(u>>16)))<<32)
		binary.LittleEndian.PutUint64(d[8:], uint64(alpha16Word(uint32(u>>32)))|uint64(alpha16Word(uint32(u>>48)))<<32)
		d, s = d[16:], s[8:]
	}
	for len(s) >= 2 && len(d) >= 4 {
		binary.LittleEndian.PutUint32(d, alpha16Word(uint32(binary.LittleEndian.Uint16(s))))
		d, s = d[4:], s[2:]
	}
}

// alpha16Word returns the model's result for the color.Alpha16 whose two
// bytes, read little-endian, are the low 16 bits of v (the high byte of
// the sample is the low byte of v). Its RGBA method gives the sample A as
// all four values, which the model divides by A: (255, 255, 255, A>>8)
// for any A above 0 (white with alpha 0 for A from 1 to 255), transparent
// black for 0.
func alpha16Word(v uint32) uint32 {
	v &= 0xffff
	nz := -((v + 0xffff) >> 16) // all ones for A > 0, 0 for A = 0
	return (v<<24 | 0xffffff) & nz
}

// rgba64Row writes to d the pixels of the samples s of an *image.RGBA64
// or *image.NRGBA64 (16 bits each, big-endian). For both types the model
// gives an opaque pixel the high bytes of its samples and a transparent
// one transparent black; the other pixels are word's (rgba64Word or
// nrgba64Word). On 64-bit targets four pixels go per iteration, and four
// opaque or four transparent ones are written with two 8-byte stores
// (pictures from 16-bit files are mostly opaque, or transparent): 40% less
// time than a pixel at a time for an opaque picture on Apple M5.
// Elsewhere a pixel's 8 bytes are read as two uint32 halves.
func rgba64Row(d, s []byte, word func(lo, hi uint32) uint32) {
	for wide64 && len(s) >= 32 && len(d) >= 16 {
		u0, u1 := binary.LittleEndian.Uint64(s[0:]), binary.LittleEndian.Uint64(s[8:])
		u2, u3 := binary.LittleEndian.Uint64(s[16:]), binary.LittleEndian.Uint64(s[24:])
		switch {
		case u0&u1&u2&u3 >= 0xffff<<48:
			binary.LittleEndian.PutUint64(d[0:], highBytes(u0)|highBytes(u1)<<32)
			binary.LittleEndian.PutUint64(d[8:], highBytes(u2)|highBytes(u3)<<32)
		case u0|u1|u2|u3 < 1<<48:
			*(*[16]byte)(d) = [16]byte{}
		default:
			binary.LittleEndian.PutUint32(d[0:], rgba64Pixel(uint32(u0), uint32(u0>>32), word))
			binary.LittleEndian.PutUint32(d[4:], rgba64Pixel(uint32(u1), uint32(u1>>32), word))
			binary.LittleEndian.PutUint32(d[8:], rgba64Pixel(uint32(u2), uint32(u2>>32), word))
			binary.LittleEndian.PutUint32(d[12:], rgba64Pixel(uint32(u3), uint32(u3>>32), word))
		}
		d, s = d[16:], s[32:]
	}
	for len(s) >= 8 && len(d) >= 4 {
		binary.LittleEndian.PutUint32(d, rgba64Pixel(binary.LittleEndian.Uint32(s[0:]), binary.LittleEndian.Uint32(s[4:]), word))
		d, s = d[4:], s[8:]
	}
}

// rgba64Pixel returns the model's result for the pixel whose 8 bytes,
// read little-endian, are lo and hi (R and G in lo, B and A in hi, each
// sample high byte first): the high bytes for an opaque pixel, 0 for a
// transparent one, word's result for the others.
func rgba64Pixel(lo, hi uint32, word func(lo, hi uint32) uint32) uint32 {
	switch {
	case hi >= 0xffff0000:
		return lo&0xff | lo>>8&0xff00 | hi<<16&0xff0000 | 0xff000000
	case hi < 1<<16:
		return 0
	}
	return word(lo, hi)
}

// highBytes returns the high bytes of the four big-endian 16-bit samples
// read little-endian into u (bytes 0, 2, 4 and 6), in the low 32 bits.
func highBytes(u uint64) uint64 {
	u &= 0x00ff00ff00ff00ff
	u = (u | u>>8) & 0x0000ffff0000ffff
	return (u | u>>16) & 0xffffffff
}

// rgba64Word returns the model's result for the color.RGBA64 whose 8
// bytes, read little-endian, are lo and hi (see rgba64Pixel).
func rgba64Word(lo, hi uint32) uint32 {
	return premulWord(swap16(lo), swap16(lo>>16), swap16(hi), swap16(hi>>16))
}

// nrgba64Word is rgba64Word for a color.NRGBA64. The model's result is
// not the samples' high bytes: color.NRGBA64's RGBA method premultiplies
// the colors (rounding them down), which the model divides back, so that
// a translucent pixel loses precision (the more the lower its alpha), and
// the colors of a transparent one are zeroed. That round trip is repeated
// here exactly, so that the snapshot stays that of v2.0.3.
func nrgba64Word(lo, hi uint32) uint32 {
	a := swap16(hi >> 16)
	return premulWord(swap16(lo)*a/0xffff, swap16(lo>>16)*a/0xffff, swap16(hi)*a/0xffff, a)
}

// swap16 returns the big-endian 16-bit sample read little-endian into the
// low 16 bits of v.
func swap16(v uint32) uint32 {
	return uint32(bits.ReverseBytes16(uint16(v)))
}

// cmykRow writes to d the pixels of the *image.CMYK samples s (C, M, Y
// and K, a byte each). color.CMYK's RGBA method is color.CMYKToRGB at 16
// bits, opaque, so that the model's result is color.CMYKToRGB's: red is
// ((0xffff - C*0x101) * w / 0xffff) >> 8 with w = 0xffff - K*0x101, that
// is (X*0x10201 / 0xffff) >> 8 for X = (255-C)*(255-K), which equals
// X*33025 >> 23 for every X up to 255*255 (TestCMYKMultiplier checks them
// all): one multiplication per color, against two and a division by a
// constant (a third). The bytes are stored one by one: the compiler split
// the 4-byte store of a word with a constant alpha byte into three
// stores, which took 10% longer on Apple M5.
func cmykRow(d, s []byte) {
	s = s[:len(d)]
	for i := 0; i+3 < len(s); i += 4 {
		p, q := s[i:i+4:i+4], d[i:i+4:i+4]
		w := cmykK[p[3]]
		q[0] = byte((255 - uint32(p[0])) * w >> 23)
		q[1] = byte((255 - uint32(p[1])) * w >> 23)
		q[2] = byte((255 - uint32(p[2])) * w >> 23)
		q[3] = 0xff
	}
}

// cmykK[K] is (255-K)*33025, the factor of a pixel's colors in cmykRow (a
// table: the compiler multiplied each color by 255-K and then by 33025).
var cmykK = func() (t [256]uint32) {
	for k := range t {
		t[k] = uint32(255-k) * 33025
	}
	return t
}()

// paletteRow sets the 4 bytes of d at 4*i to lut[s[i]] (see paletteLUT) for
// every index in s; d holds 4*len(s) bytes. Eight pixels go per iteration:
// one 8-byte load of their indices and four 8-byte stores of two pixels
// each, about three times faster than a 4-byte copy per pixel, whose bounds
// and overlap checks took most of the time. On 32-bit targets (see wide64)
// a pixel goes per iteration: there the 8-byte loads and stores are pairs
// of 4-byte ones, and that loop was slower than the copy. The full slice
// expression leaves one bounds check per pixel, where d[4*i:] and
// PutUint32 left two (on 386, 2.11 ms for 1920x1080 against 2.52 ms, and
// 2.35 ms for v2.0.2's copy).
func paletteRow(d []byte, s []uint8, lut *[256]uint32) {
	for wide64 && len(s) >= 8 && len(d) >= 32 {
		ix := binary.LittleEndian.Uint64(s)
		binary.LittleEndian.PutUint64(d[0:], uint64(lut[uint8(ix)])|uint64(lut[uint8(ix>>8)])<<32)
		binary.LittleEndian.PutUint64(d[8:], uint64(lut[uint8(ix>>16)])|uint64(lut[uint8(ix>>24)])<<32)
		binary.LittleEndian.PutUint64(d[16:], uint64(lut[uint8(ix>>32)])|uint64(lut[uint8(ix>>40)])<<32)
		binary.LittleEndian.PutUint64(d[24:], uint64(lut[uint8(ix>>48)])|uint64(lut[uint8(ix>>56)])<<32)
		d, s = d[32:], s[8:]
	}
	for i, ix := range s {
		binary.LittleEndian.PutUint32(d[4*i:4*i+4:4*i+4], lut[ix])
	}
}

// yccRows converts the rows of an *image.YCbCr src (alpha nil: alpha 0xff)
// or of the *image.NYCbCrA alpha, whose Y'CbCr part is src, for
// rowConverter. The colors are color.YCbCrToRGB of each pixel's samples:
// for an *image.YCbCr that is also color.NRGBAModel's result (YCbCr.RGBA
// is the same formula at 16 bits); the colors of an *image.NYCbCrA are not
// premultiplied, so its alpha is copied, where color.NRGBAModel would
// multiply the color by alpha and divide it back.
//
// Neither COffset, which finds a pixel's chroma samples, nor
// color.YCbCrToRGB is inlined (their costs are above the inliner's
// budget), and the clamping of the latter compiles to branches, which
// noisy pictures mispredict. Here each row finds its chroma samples once
// and ycbcrRow converts it, with color.YCbCrToRGB's sums and branch-free
// table lookups (see yccTables).
type yccRows struct {
	src   *image.YCbCr
	alpha *image.NYCbCrA
	hs    uint // a chroma sample spans 1<<hs pixels of a row
	nc    int  // chroma samples per row, for src.Rect.Min.X >= 0
	phase int  // of the row's first pixel in its chroma sample
}

// init prepares r to convert the rows of src and alpha.
func (r *yccRows) init(src *image.YCbCr, alpha *image.NYCbCrA) {
	b := src.Rect
	// A chroma sample spans 1<<hs pixels of a row: COffset divides x by 2
	// for 4:2:2 and 4:2:0, by 4 for 4:1:1 and 4:1:0 (and y by 2 for 4:2:0,
	// 4:4:0 and 4:1:0, which COffset of each row's first pixel takes care
	// of). For x >= 0 that is x>>hs, so the chroma column of the row's
	// pixel x is (b.Min.X+x)>>hs - c0. Left of x = 0 the division rounds
	// toward zero and the shift down: a picture that starts there (decoders
	// return pictures at the origin) takes COffset and color.YCbCrToRGB for
	// each pixel.
	var hs uint
	switch src.SubsampleRatio {
	case image.YCbCrSubsampleRatio422, image.YCbCrSubsampleRatio420:
		hs = 1
	case image.YCbCrSubsampleRatio411, image.YCbCrSubsampleRatio410:
		hs = 2
	}
	c0 := b.Min.X >> hs
	*r = yccRows{src: src, alpha: alpha, hs: hs,
		nc: (b.Max.X-1)>>hs - c0 + 1, phase: b.Min.X & (1<<hs - 1)}
}

// row writes row y of the picture (counted from its top) to d.
//
// A malformed picture (a plane shorter than its bounds need, or an
// *image.NYCbCrA without alpha samples) panics exactly when it did in
// earlier versions, whatever the planes' capacity: the rows of Y and alpha
// samples are sliced as those versions sliced them, and the chroma planes,
// which they indexed for each pixel, are clipped.
func (r *yccRows) row(d []byte, y int) {
	src, alpha, hs := r.src, r.alpha, r.hs
	b := src.Rect
	w := b.Dx()
	yi := y * src.YStride
	ys := src.Y[yi : yi+w]
	var as []byte // the row's alpha samples, nil for 0xff
	if alpha != nil {
		ai := y * alpha.AStride
		as = alpha.A[ai : ai+w]
	}
	if b.Min.X < 0 {
		for x, yv := range ys {
			ci := src.COffset(b.Min.X+x, b.Min.Y+y)
			p := d[4*x : 4*x+4 : 4*x+4]
			p[0], p[1], p[2] = color.YCbCrToRGB(yv, src.Cb[ci], src.Cr[ci])
			p[3] = 0xff
			if as != nil {
				p[3] = as[x]
			}
		}
		return
	}
	ci := src.COffset(b.Min.X, b.Min.Y+y)
	cb := slices.Clip(src.Cb)[ci:][:r.nc]
	cr := slices.Clip(src.Cr)[ci:][:r.nc]
	if w < yccBlock {
		// no block fits: skip ycbcrRow's calls and setup, which made
		// pictures a few pixels wide up to twice as slow
		ycbcrPixels(&yccTab, d, ys, cb, cr, as, hs, r.phase)
	} else {
		ycbcrRow(d, ys, cb, cr, as, hs, r.phase)
	}
}

// yccBlock is the number of pixels the ycbcrBlock functions convert: 32
// converts 1920x1080 7% faster than 16 on Apple M5, and no slower than 64,
// and leaves ycbcrPixels fewer than 35 pixels of a row.
const yccBlock = 32

// ycbcrRow writes to d the pixels of the luma samples ys, with alpha
// samples as (nil for 0xff), whose chroma samples cb and cr span 1<<hs
// pixels each, the first one starting phase pixels before ys. From the
// first pixel that starts a chroma sample on, the pixels are converted in
// blocks of yccBlock by the ycbcrBlock functions, whose loops need no
// bounds checks and no more registers than amd64 has; the pixels before
// (at most 3) and after the blocks by ycbcrPixels.
func ycbcrRow(d, ys, cb, cr, as []byte, hs uint, phase int) {
	t := &yccTab
	x := min(-phase&(1<<hs-1), len(ys))
	if x > 0 {
		ycbcrPixels(t, d[:4*x], ys[:x], cb, cr, as, hs, phase)
	}
	j := (phase + x) >> hs
	for ; x+yccBlock <= len(ys); x, j = x+yccBlock, j+yccBlock>>hs {
		pd, py := (*[4 * yccBlock]byte)(d[4*x:]), (*[yccBlock]byte)(ys[x:])
		switch {
		case hs == 0 && as == nil:
			ycbcrBlock1(t, pd, py, (*[yccBlock]byte)(cb[j:]), (*[yccBlock]byte)(cr[j:]))
		case hs == 0:
			ycbcrBlock1A(t, pd, py, (*[yccBlock]byte)(as[x:]), (*[yccBlock]byte)(cb[j:]), (*[yccBlock]byte)(cr[j:]))
		case hs == 1 && as == nil:
			ycbcrBlock2(t, pd, py, (*[yccBlock / 2]byte)(cb[j:]), (*[yccBlock / 2]byte)(cr[j:]))
		case hs == 1:
			ycbcrBlock2A(t, pd, py, (*[yccBlock]byte)(as[x:]), (*[yccBlock / 2]byte)(cb[j:]), (*[yccBlock / 2]byte)(cr[j:]))
		case as == nil:
			ycbcrBlock4(t, pd, py, (*[yccBlock / 4]byte)(cb[j:]), (*[yccBlock / 4]byte)(cr[j:]))
		default:
			ycbcrBlock4A(t, pd, py, (*[yccBlock]byte)(as[x:]), (*[yccBlock / 4]byte)(cb[j:]), (*[yccBlock / 4]byte)(cr[j:]))
		}
	}
	if as != nil {
		as = as[x:]
	}
	ycbcrPixels(t, d[4*x:], ys[x:], cb[j:], cr[j:], as, hs, 0)
}

// ycbcrPixels is ycbcrRow without the blocks, for a few pixels of a row.
func ycbcrPixels(t *yccTables, d, ys, cb, cr, as []byte, hs uint, phase int) {
	tr, tg, ty := &t.r, &t.g, &t.y
	crR, cbG, crG, cbB := &t.crR, &t.cbG, &t.crG, &t.cbB
	hs &= 3 // lets the compiler drop the check for shifts of 64 bits and more
	if as == nil {
		tb := &t.ba
		for x, yv := range ys {
			j := (phase + x) >> hs
			c, e := cb[j], cr[j]
			binary.LittleEndian.PutUint32(d[4*x:4*x+4:4*x+4], yccWord(tr, tg, tb, ty[yv], crR[e], cbG[c]+crG[e], cbB[c]))
		}
		return
	}
	tb := &t.b
	as = as[:len(ys)]
	for x, yv := range ys {
		j := (phase + x) >> hs
		c, e := cb[j], cr[j]
		binary.LittleEndian.PutUint32(d[4*x:4*x+4:4*x+4], yccWord(tr, tg, tb, ty[yv], crR[e], cbG[c]+crG[e], cbB[c])|uint32(as[x])<<24)
	}
}

// yccTables holds the terms of color.YCbCrToRGB's sums, whose comments
// explain the constants, and their clamped results. A pixel's sum for
// red is y[Y] + crR[Cr], for green y[Y] + cbG[Cb] + crG[Cr], for blue
// y[Y] + cbB[Cb]; that is color.YCbCrToRGB's sum plus 1<<24, a bias that
// keeps every sum positive (they range from 1<<24 - 128*116130 to 1<<24
// + 255*0x10101 + 127*116130). Entry yccIndex(sum) of r, g and b holds
// color.YCbCrToRGB's result, the byte it clamps the unbiased sum to, at
// its place in a little-endian NRGBA word, which ba also sets the alpha
// of to 0xff.
type yccTables struct {
	r, g, b, ba        [1024]uint32
	y                  [256]int32
	crR, cbG, crG, cbB [256]int32
}

var yccTab yccTables

func init() {
	t := &yccTab
	for i := range 1024 {
		// color.YCbCrToRGB's clamping of the unbiased sum s, for every s
		// with s>>16 = i - 256.
		c := uint32(min(max(i-256, 0), 255))
		t.r[i], t.g[i], t.b[i], t.ba[i] = c, c<<8, c<<16, c<<16|0xff<<24
	}
	for i := range int32(256) {
		t.y[i] = i*0x10101 + 1<<24
		t.crR[i] = 91881 * (i - 128)
		t.cbG[i] = -22554 * (i - 128)
		t.crG[i] = -46802 * (i - 128)
		t.cbB[i] = 116130 * (i - 128)
	}
}

// yccIndex returns the index of the yccTables entries of biased sum s.
// The mask changes no index (s>>16 is below 1024), but lets the compiler
// drop the bounds checks.
func yccIndex(s int32) uint32 {
	return uint32(s) >> 16 & 1023
}

// yccWord returns the little-endian NRGBA word, its alpha byte from tb,
// of the biased luma term yy and chroma terms r, g and b (see yccTables).
func yccWord(tr, tg, tb *[1024]uint32, yy, r, g, b int32) uint32 {
	return tr[yccIndex(yy+r)] | tg[yccIndex(yy+g)] | tb[yccIndex(yy+b)]
}

// The ycbcrBlock functions write to d the yccBlock pixels of luma samples
// ys and chroma samples cb and cr, which span 1, 2 or 4 pixels, the first
// one starting at the first pixel; the ycbcrBlock*A functions take alpha
// samples a, the others write alpha 0xff. Array arguments leave their
// loops without bounds checks, and the loops are written so that their
// values fit amd64's 14 registers (the Go compiler neither weighs register
// pressure when it orders instructions nor hoists loop-invariant ones):
//   - the tables are addressed from t, which amd64 does with one register
//     for all of them and arm64 with one each, set up before the loop (the
//     address of a global would be recomputed at every use);
//   - the loop index is the pixel's, so that luma and alpha bytes load
//     from base+index+offset, with no address registers;
//   - a pixel's samples are loaded after the previous pixel is stored,
//     which keeps the sums of all pixels of a chroma sample from being
//     computed first;
//   - the word is stored at once (an alpha constant in the word, instead of
//     in tb, would split the store into bytes).

func ycbcrBlock1(t *yccTables, d *[4 * yccBlock]byte, ys, cb, cr *[yccBlock]byte) {
	tr, tg, tb, ty := &t.r, &t.g, &t.ba, &t.y
	crR, cbG, crG, cbB := &t.crR, &t.cbG, &t.crG, &t.cbB
	_, _, _, _ = d[0], ys[0], cb[0], cr[0] // the nil checks, out of the loop
	for i := range yccBlock {
		c, e := cb[i], cr[i]
		r, g, b := crR[e], cbG[c]+crG[e], cbB[c]
		binary.LittleEndian.PutUint32(d[4*i:], yccWord(tr, tg, tb, ty[ys[i]], r, g, b))
	}
}

func ycbcrBlock1A(t *yccTables, d *[4 * yccBlock]byte, ys, a, cb, cr *[yccBlock]byte) {
	tr, tg, tb, ty := &t.r, &t.g, &t.b, &t.y
	crR, cbG, crG, cbB := &t.crR, &t.cbG, &t.crG, &t.cbB
	_, _, _, _, _ = d[0], ys[0], a[0], cb[0], cr[0]
	for i := range yccBlock {
		c, e := cb[i], cr[i]
		r, g, b := crR[e], cbG[c]+crG[e], cbB[c]
		binary.LittleEndian.PutUint32(d[4*i:], yccWord(tr, tg, tb, ty[ys[i]], r, g, b)|uint32(a[i])<<24)
	}
}

func ycbcrBlock2(t *yccTables, d *[4 * yccBlock]byte, ys *[yccBlock]byte, cb, cr *[yccBlock / 2]byte) {
	tr, tg, tb, ty := &t.r, &t.g, &t.ba, &t.y
	crR, cbG, crG, cbB := &t.crR, &t.cbG, &t.crG, &t.cbB
	_, _, _, _ = d[0], ys[0], cb[0], cr[0]
	for i := 0; i < yccBlock; i += 2 {
		c, e := cb[i/2], cr[i/2]
		r, g, b := crR[e], cbG[c]+crG[e], cbB[c]
		binary.LittleEndian.PutUint32(d[4*i:], yccWord(tr, tg, tb, ty[ys[i]], r, g, b))
		binary.LittleEndian.PutUint32(d[4*i+4:], yccWord(tr, tg, tb, ty[ys[i+1]], r, g, b))
	}
}

func ycbcrBlock2A(t *yccTables, d *[4 * yccBlock]byte, ys, a *[yccBlock]byte, cb, cr *[yccBlock / 2]byte) {
	tr, tg, tb, ty := &t.r, &t.g, &t.b, &t.y
	crR, cbG, crG, cbB := &t.crR, &t.cbG, &t.crG, &t.cbB
	_, _, _, _, _ = d[0], ys[0], a[0], cb[0], cr[0]
	for i := 0; i < yccBlock; i += 2 {
		c, e := cb[i/2], cr[i/2]
		r, g, b := crR[e], cbG[c]+crG[e], cbB[c]
		binary.LittleEndian.PutUint32(d[4*i:], yccWord(tr, tg, tb, ty[ys[i]], r, g, b)|uint32(a[i])<<24)
		binary.LittleEndian.PutUint32(d[4*i+4:], yccWord(tr, tg, tb, ty[ys[i+1]], r, g, b)|uint32(a[i+1])<<24)
	}
}

func ycbcrBlock4(t *yccTables, d *[4 * yccBlock]byte, ys *[yccBlock]byte, cb, cr *[yccBlock / 4]byte) {
	tr, tg, tb, ty := &t.r, &t.g, &t.ba, &t.y
	crR, cbG, crG, cbB := &t.crR, &t.cbG, &t.crG, &t.cbB
	_, _, _, _ = d[0], ys[0], cb[0], cr[0]
	for i := 0; i < yccBlock; i += 4 {
		c, e := cb[i/4], cr[i/4]
		r, g, b := crR[e], cbG[c]+crG[e], cbB[c]
		binary.LittleEndian.PutUint32(d[4*i:], yccWord(tr, tg, tb, ty[ys[i]], r, g, b))
		binary.LittleEndian.PutUint32(d[4*i+4:], yccWord(tr, tg, tb, ty[ys[i+1]], r, g, b))
		binary.LittleEndian.PutUint32(d[4*i+8:], yccWord(tr, tg, tb, ty[ys[i+2]], r, g, b))
		binary.LittleEndian.PutUint32(d[4*i+12:], yccWord(tr, tg, tb, ty[ys[i+3]], r, g, b))
	}
}

func ycbcrBlock4A(t *yccTables, d *[4 * yccBlock]byte, ys, a *[yccBlock]byte, cb, cr *[yccBlock / 4]byte) {
	tr, tg, tb, ty := &t.r, &t.g, &t.b, &t.y
	crR, cbG, crG, cbB := &t.crR, &t.cbG, &t.crG, &t.cbB
	_, _, _, _, _ = d[0], ys[0], a[0], cb[0], cr[0]
	for i := 0; i < yccBlock; i += 4 {
		c, e := cb[i/4], cr[i/4]
		r, g, b := crR[e], cbG[c]+crG[e], cbB[c]
		binary.LittleEndian.PutUint32(d[4*i:], yccWord(tr, tg, tb, ty[ys[i]], r, g, b)|uint32(a[i])<<24)
		binary.LittleEndian.PutUint32(d[4*i+4:], yccWord(tr, tg, tb, ty[ys[i+1]], r, g, b)|uint32(a[i+1])<<24)
		binary.LittleEndian.PutUint32(d[4*i+8:], yccWord(tr, tg, tb, ty[ys[i+2]], r, g, b)|uint32(a[i+2])<<24)
		binary.LittleEndian.PutUint32(d[4*i+12:], yccWord(tr, tg, tb, ty[ys[i+3]], r, g, b)|uint32(a[i+3])<<24)
	}
}

// unpremulRecip[a] = ceil(0xffff<<8 / a), and 0 for a = 0, unpremultiplies
// a color sample c of alpha a exactly like color.NRGBAModel, without its
// division: uint8(c*unpremulRecip[a]>>16), in uint32 arithmetic, is
// NRGBAModel's uint8((c*0xffff/a)>>8) for every c and a.
//
// NRGBAModel divides the 16-bit samples of color.RGBA's RGBA method,
// 0x101*c and 0x101*a; the factors 0x101 cancel, so its result is q mod 256
// with q = floor(c*0xffff / (256*a)). Write m = unpremulRecip[a] =
// (256*0xffff + k) / a with 0 <= k < a, and c*0xffff = 256*a*q + r with
// 0 <= r < 256*a. Then c*m / 2^16 = q + r/(256*a) + c*k/(2^16*a), whose
// floor is q if and only if 256*r + c*k < 2^16*a. Modulo 256*a, c*0xffff =
// 2^16*c - c is 256*u - c with u = 256*c mod a. If u > 0, r = 256*u - c
// and 256*r + c*k = 2^16*u - c*(256-k) <= 2^16*(a-1); if u = 0 and c > 0,
// r = 256*a - c and 256*r + c*k = 2^16*a - c*(256-k); both are below
// 2^16*a since k < a <= 255, and c = 0 gives 0. So floor(c*m / 2^16) = q.
// c*m <= 255*0xffff*256 < 2^32 does not wrap, and byte 2 of it is q mod
// 256, also for c > a (not a valid premultiplied color), where
// NRGBAModel's uint8 conversion wraps the same way. Alpha 255 gives c (m =
// 0x101<<8) and alpha 0 gives 0, NRGBAModel's two special cases, so no
// pixel needs a branch. As c*m < 2^32, two samples multiplied in the two
// 32-bit halves of one uint64 do not carry into each other (see
// unpremultiplyPixel). TestUnpremulRecip checks all 65536 (c, a) pairs and
// the bound; TestUnpremultiplyLanes every (R, B, alpha).
//
// internal/resample's unpremulScale, (255<<24)/a with rounding, follows
// libwebp (the nearest integer to c*255/a) and cannot serve here: it
// differs by 1 from NRGBAModel's truncation of c*0xffff/a / 256 for 7757 of
// the 32895 valid pairs (c <= a, a > 0); 1 at alpha 2 becomes 128, not 127.
var unpremulRecip = func() (t [256]uint32) {
	for a := uint64(1); a < 256; a++ {
		t[a] = uint32((0xffff<<8 + a - 1) / a)
	}
	return t
}()

// alphaBytes masks the alpha bytes of two RGBA pixels read as a
// little-endian uint64.
const alphaBytes = 0xff000000ff000000

// unpremultiplyRow converts alpha-premultiplied RGBA samples (s) to
// non-premultiplied ones (d, as long as s) exactly like color.NRGBAModel,
// 8 pixels at a time: 8 opaque pixels are copied and 8 transparent ones
// zeroed, which is what NRGBAModel makes of them, and any other 8 are
// multiplied by unpremulRecip, a pixel at a time. Opaque and transparent
// areas, the bulk of most pictures with alpha (and all of an opaque one),
// run at about the speed of copy; the other pixels cost two
// multiplications each, where NRGBAModel divides three times. 32-bit
// targets go a pixel at a time (see unpremultiplyPixels).
//
// A group of 8 opaque or 8 transparent pixels starts a run: if the group
// after it is opaque or transparent too, the 64-byte blocks after both
// are copied or zeroed by a loop of their own for as long as they are all
// opaque or all transparent, with less than half the instructions per
// pixel of the loop over groups. The group after the first one is tested
// alone: most runs of a picture with binary alpha end there, and when a
// failed test of the 64 bytes after the first group was all they got,
// such pictures took longer than with the loop over groups alone (on
// Apple M5, 6% for runs of 1 to 32 pixels, 43% for stripes of 8). When a
// block ends the run, its first half is copied or zeroed if it can be, so
// that the run does not end with a group tested twice.
//
// The groups are indexed, not resliced: s, d = s[32:], d[32:] made the
// compiler clamp both advanced pointers (a pointer past the end of an
// empty slice must not be formed), 16 instructions of loop control per
// group on amd64 against 8 now. With cap(d) = len(s), the prove pass
// drops every bounds check of the loops, once the loop conditions say
// i >= 0: the run loops advance i too, so it is no induction variable,
// and prove does not know its sign.
func unpremultiplyRow(d, s []byte) {
	if !wide64 {
		unpremultiplyPixels(d, s)
		return
	}
	// With equal lengths and capacities, s and d share their slice
	// arithmetic, and the checks of d[i:...] go with those of s[i:...].
	n := len(s)
	s, d = s[:n:n], d[:n:n]
	i := 0
	for i >= 0 && i < len(s)-31 {
		// Capacity i+32, not len(s)-i: the compiler would share that
		// difference with the opaque run's slices and compute it for
		// every group (4 instructions on amd64).
		ps, pd := (*[32]byte)(s[i:i+32:i+32]), (*[32]byte)(d[i:i+32:i+32])
		// The compiler marks each inlined call with a NOP unless another
		// instruction is on its line: here the ANDs and the ORs below.
		and := binary.LittleEndian.Uint64(ps[0:]) & binary.LittleEndian.Uint64(ps[8:]) &
			binary.LittleEndian.Uint64(ps[16:]) & binary.LittleEndian.Uint64(ps[24:])
		switch {
		case and&alphaBytes == alphaBytes:
			copy32(pd, ps)
			// A run of one group ends with a test of 32 bytes, not 64.
			if i >= len(s)-63 {
				break
			}
			// The next group is tested through a 64-byte view at i: on
			// 64-bit targets the prove pass drops its checks, not those
			// of s[i+32:i+64].
			q, p := (*[64]byte)(s[i:i+64:i+64]), (*[64]byte)(d[i:i+64:i+64])
			if binary.LittleEndian.Uint64(q[32:])&binary.LittleEndian.Uint64(q[40:])&
				binary.LittleEndian.Uint64(q[48:])&binary.LittleEndian.Uint64(q[56:])&alphaBytes != alphaBytes {
				break
			}
			copy32((*[32]byte)(p[32:]), (*[32]byte)(q[32:]))
			// This run loop advances slices, not i: Go's amd64 backend has
			// no indexed 16-byte move, and with i each move took up to two
			// LEAQs for its addresses (39 instructions per block, against
			// 27). With len(rs) > 64, rs[64:] is not empty, so its pointer
			// is not masked; a block that ends the row is left to the loop
			// over groups. len(rd) is tested too: prove does not know that
			// it equals len(rs), and without it the two conversions of rd
			// below kept their bounds checks.
			rs, rd := s[i+64:], d[i+64:]
			for len(rs) > 64 && len(rd) > 64 {
				q := (*[64]byte)(rs)
				lo := binary.LittleEndian.Uint64(q[0:]) & binary.LittleEndian.Uint64(q[8:]) &
					binary.LittleEndian.Uint64(q[16:]) & binary.LittleEndian.Uint64(q[24:])
				if lo&binary.LittleEndian.Uint64(q[32:])&binary.LittleEndian.Uint64(q[40:])&
					binary.LittleEndian.Uint64(q[48:])&binary.LittleEndian.Uint64(q[56:])&alphaBytes != alphaBytes {
					// The run ends in this block. An opaque first half
					// is copied here, or the loop over groups would test
					// it, copy it and test the next block again.
					if lo&alphaBytes == alphaBytes {
						copy32((*[32]byte)(rd), (*[32]byte)(q[0:]))
						rs = rs[32:]
					}
					break
				}
				copy64((*[64]byte)(rd), q)
				rs, rd = rs[64:], rd[64:]
			}
			i = len(s) - len(rs)
			continue
		case (binary.LittleEndian.Uint64(ps[0:])|binary.LittleEndian.Uint64(ps[8:])|
			binary.LittleEndian.Uint64(ps[16:])|binary.LittleEndian.Uint64(ps[24:]))&alphaBytes == 0:
			*pd = [32]byte{}
			if i >= len(s)-63 {
				break
			}
			q, p := (*[64]byte)(s[i:i+64:i+64]), (*[64]byte)(d[i:i+64:i+64])
			if (binary.LittleEndian.Uint64(q[32:])|binary.LittleEndian.Uint64(q[40:])|
				binary.LittleEndian.Uint64(q[48:])|binary.LittleEndian.Uint64(q[56:]))&alphaBytes != 0 {
				break
			}
			*(*[32]byte)(p[32:]) = [32]byte{}
			for i += 64; i < len(s)-63; i += 64 {
				q := (*[64]byte)(s[i : i+64])
				lo := binary.LittleEndian.Uint64(q[0:]) | binary.LittleEndian.Uint64(q[8:]) |
					binary.LittleEndian.Uint64(q[16:]) | binary.LittleEndian.Uint64(q[24:])
				if (lo|binary.LittleEndian.Uint64(q[32:])|binary.LittleEndian.Uint64(q[40:])|
					binary.LittleEndian.Uint64(q[48:])|binary.LittleEndian.Uint64(q[56:]))&alphaBytes != 0 {
					// As in the opaque run.
					if lo&alphaBytes == 0 {
						*(*[32]byte)(d[i : i+32]) = [32]byte{}
						i += 32
					}
					break
				}
				*(*[64]byte)(d[i : i+64]) = [64]byte{}
			}
			continue
		default:
			// Unrolled: a loop over the 8 pixels is about 10% slower.
			unpremultiplyPixel((*[4]byte)(pd[0:]), (*[4]byte)(ps[0:]))
			unpremultiplyPixel((*[4]byte)(pd[4:]), (*[4]byte)(ps[4:]))
			unpremultiplyPixel((*[4]byte)(pd[8:]), (*[4]byte)(ps[8:]))
			unpremultiplyPixel((*[4]byte)(pd[12:]), (*[4]byte)(ps[12:]))
			unpremultiplyPixel((*[4]byte)(pd[16:]), (*[4]byte)(ps[16:]))
			unpremultiplyPixel((*[4]byte)(pd[20:]), (*[4]byte)(ps[20:]))
			unpremultiplyPixel((*[4]byte)(pd[24:]), (*[4]byte)(ps[24:]))
			unpremultiplyPixel((*[4]byte)(pd[28:]), (*[4]byte)(ps[28:]))
		}
		// The one increment for every path that ends with this group:
		// one per path made the compiler compute i+32 before the switch.
		i += 32
	}
	for ; i >= 0 && i < len(s)-3; i += 4 {
		unpremultiplyPixel((*[4]byte)(d[i:i+4]), (*[4]byte)(s[i:i+4]))
	}
}

// splitMoves is true where the compiler inlines a copy between arrays that
// may overlap (as two converted from slices may) only up to 16 bytes, and
// calls runtime.memmove for a larger one (cmd/compile's
// isInlinableMemmove): copy32 and copy64 then copy 16 bytes at a time.
// arm64 inlines up to 64 bytes; the other architectures inline less than
// 16 bytes or nothing, and one move of the whole array is one call there
// instead of several.
const splitMoves = runtime.GOARCH == "amd64" || runtime.GOARCH == "loong64"

// copy32 copies s to d, with no call on amd64 (see splitMoves). There,
// *d = *s was a call to runtime.memmove for every 8 opaque pixels, with
// five registers spilled and reloaded around it: 72 instructions per 8
// pixels, where the run loop now takes 27 per 16.
func copy32(d, s *[32]byte) {
	if splitMoves {
		*(*[16]byte)(d[0:]) = *(*[16]byte)(s[0:])
		*(*[16]byte)(d[16:]) = *(*[16]byte)(s[16:])
	} else {
		*d = *s
	}
}

// copy64 copies s to d like copy32.
func copy64(d, s *[64]byte) {
	if splitMoves {
		*(*[16]byte)(d[0:]) = *(*[16]byte)(s[0:])
		*(*[16]byte)(d[16:]) = *(*[16]byte)(s[16:])
		*(*[16]byte)(d[32:]) = *(*[16]byte)(s[32:])
		*(*[16]byte)(d[48:]) = *(*[16]byte)(s[48:])
	} else {
		*d = *s
	}
}

// wide64 is true where a uint64 fits in a register. There unpremultiplyRow
// and paletteRow work on 8-byte words, and unpremultiplyPixel multiplies R
// and B together. On 386 and arm a uint64 load or store takes two
// instructions, and a product two multiplications and an add (MULL,
// IMULL, ADDL; UMULL, MLA). The word loops also spilled registers there,
// and were slower than a pixel at a time.
const wide64 = bits.UintSize == 64

// unpremultiplyPixels is unpremultiplyRow a pixel at a time, for 32-bit
// targets (see wide64): a run of opaque pixels is found by its alpha
// bytes and copied at once, a transparent pixel is zeroed, and the others
// are multiplied by unpremulRecip. Each pixel is a 4-byte slice of d and
// s, which leaves one bounds check for each; the prove pass kept one for
// every byte of d[i+1] and the like there. On 386 on an AMD EPYC 8024P, an
// opaque 1920x1080 picture took 1.61 ms, against 1.65 ms for v2.0.2's
// Opaque scan and copy, and 2.59 ms for the word loops of unpremultiplyRow.
func unpremultiplyPixels(d, s []byte) {
	d = d[:len(s)]
	for i := 0; i+3 < len(s); {
		q := s[i : i+4 : i+4]
		switch a := q[3]; a {
		case 0xff:
			j := i + 4
			for j+3 < len(s) && s[j+3] == 0xff {
				j += 4
			}
			copy(d[i:j], s[i:j])
			i = j
			continue
		case 0:
			p := d[i : i+4 : i+4]
			p[0], p[1], p[2], p[3] = 0, 0, 0, 0
		default:
			p := d[i : i+4 : i+4]
			m := unpremulRecip[a]
			p[0] = uint8(uint32(q[0]) * m >> 16)
			p[1] = uint8(uint32(q[1]) * m >> 16)
			p[2] = uint8(uint32(q[2]) * m >> 16)
			p[3] = a
		}
		i += 4
	}
}

// unpremultiplyPixel converts one alpha-premultiplied RGBA pixel (s) to a
// non-premultiplied one (d) like color.NRGBAModel (see unpremulRecip),
// with R and B multiplied together in the two 32-bit halves of a uint64
// (c*m < 2^32, see unpremulRecip): two multiplications per pixel, not
// three. Alpha is read before any store: d may alias s as far as the
// compiler knows, so d[3] = s[3] after the other stores read it a second
// time (one load more per pixel).
func unpremultiplyPixel(d, s *[4]byte) {
	a := s[3]
	m := uint64(unpremulRecip[a])
	rb := (uint64(s[0]) | uint64(s[2])<<32) * m
	d[0] = byte(rb >> 16)
	d[1] = byte(uint32(s[1]) * uint32(m) >> 16)
	d[2] = byte(rb >> 48)
	d[3] = a
}

// importNYCbCrA converts src for a lossy encode: its Y'CbCr part to the
// encoder's YUV 4:2:0 picture as vp8enc.FromYCbCr converts an
// *image.YCbCr, with the chroma averaged under its alpha
// (vp8enc.FromYCbCrAlpha), and its alpha samples, as they are, to a
// snapshot plane from planePool (Dx() bytes per row), or to nil if they
// are all 0xff: the picture is then coded without alpha, as before.
//
// Up to v2.0.3 the picture went through an NRGBA snapshot (convertYCbCr),
// which every Encode converted to YUV again (vp8enc.FromNRGBADithered):
// two conversions of every pixel, the second one at each encode, and a
// round trip through RGB that rounded and clamped the colors and averaged
// the chroma of each 2x2 block again (gamma-compressed) even when src
// already had one chroma sample per block, as the pictures of
// DecodeNYCbCrA and golang.org/x/image/webp do. At 1920x1080 on Apple M5
// Pro the snapshot took 3.2 ms and the conversion of each Encode 8.8 ms
// (opaque) to 15 ms (alpha in random 8x8 blocks); importNYCbCrA takes 1.2
// to 3.1 ms, once (BenchmarkNYCbCrAToYUV). The alpha plane, and so the
// ALPH chunk, is the same as before.
//
// The colors under transparent pixels are handled as the RGB path handles
// them. Without exact, the luma under fully transparent pixels and the
// fully transparent 8x8 blocks are flattened by the function that
// FromNRGBADithered calls (libwebp's WebPCleanupTransparentArea works on
// the YUV and alpha planes whether the picture came as RGBA or as YUVA);
// with exact, the samples are kept. With or without exact, the RGB path
// weights the colors of each 2x2 block by its pixels' alpha (libwebp's
// RGBA import), so that what transparent pixels hide does not tint the
// visible ones; FromYCbCrAlpha weights the chroma samples of a block the
// same way where it has more than one: for every ratio but 4:2:0, and for
// a 4:2:0 picture at an odd origin, such as a sub-image of a decoded one
// (or a negative one). A 4:2:0 picture at the origin, as DecodeNYCbCrA
// and golang.org/x/image/webp return, has one sample per block, which is
// taken as it is, as libwebp takes the chroma of a YUVA picture.
func importNYCbCrA(src *image.NYCbCrA, exact bool) (*vp8enc.Picture, []byte) {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	// The rows of alpha samples are sliced as convertYCbCr slices them, so
	// that a malformed picture (an A plane too short or missing) panics as
	// it did when it was converted to NRGBA.
	opaque := true
	for y := range h {
		if !opaqueAlpha(src.A[y*src.AStride : y*src.AStride+w]) {
			opaque = false
			break
		}
	}
	if opaque {
		return vp8enc.FromYCbCr(&src.YCbCr), nil
	}
	plane := planePool.Get(w * h)
	for y := range h {
		copy(plane[y*w:y*w+w], src.A[y*src.AStride:y*src.AStride+w])
	}
	pic := vp8enc.FromYCbCrAlpha(&src.YCbCr, plane, w)
	if !exact {
		pic.CleanupTransparentArea(plane, w)
	}
	return pic, plane
}

// opaqueAlpha reports whether every alpha sample of a is 0xff, eight at a
// time on 64-bit targets (see wide64).
func opaqueAlpha(a []byte) bool {
	for wide64 && len(a) >= 8 {
		if binary.LittleEndian.Uint64(a) != math.MaxUint64 {
			return false
		}
		a = a[8:]
	}
	for _, v := range a {
		if v != 0xff {
			return false
		}
	}
	return true
}

// hasTransparency reports whether any pixel of img has alpha below 255
// (libwebp's WebPPictureHasTransparency).
func hasTransparency(img *image.NRGBA) bool {
	b := img.Rect
	w := b.Dx()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := img.Pix[img.PixOffset(b.Min.X, y):][:4*w]
		for x := 3; x < len(row); x += 4 {
			if row[x] != 0xff {
				return true
			}
		}
	}
	return false
}
