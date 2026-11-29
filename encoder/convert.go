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
	"math/bits"
	"runtime"
	"slices"

	"github.com/kolesa-team/go-webp/v2/internal/bufpool"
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
// bounds, origin at 0,0) with src converted to non-premultiplied RGBA. The
// common standard library image types are converted with dedicated loops
// (the results equal draw.Draw(dst, r, src, r.Min, draw.Src), i.e.
// color.NRGBAModel conversion, but without its per-pixel interface calls;
// an *image.NYCbCrA is the exception, see convertYCbCr); the opaque runs
// of an *image.RGBA, whose bytes are the same premultiplied or not
// (png.Decode returns opaque ones for RGB files), are copied (see
// unpremultiplyRow).
func convertNRGBA(dst *image.NRGBA, src image.Image) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()

	switch v := src.(type) {
	case *image.RGBA:
		// No v.Opaque() first: that scan, a byte at a time, took longer
		// than the copy of an opaque picture after it (0.57 vs 0.21 ms at
		// 1920x1080 on Apple M5), and unpremultiplyRow copies opaque runs
		// about as fast in the same pass.
		for y := 0; y < h; y++ {
			s := v.Pix[v.PixOffset(b.Min.X, b.Min.Y+y):][:4*w]
			d := dst.Pix[y*dst.Stride:][:4*w]
			unpremultiplyRow(d, s)
		}
	case *image.Gray:
		for y := 0; y < h; y++ {
			s := v.Pix[v.PixOffset(b.Min.X, b.Min.Y+y):][:w]
			d := dst.Pix[y*dst.Stride:][:4*w]
			for x, g := range s {
				p := d[4*x : 4*x+4 : 4*x+4]
				p[0], p[1], p[2], p[3] = g, g, g, 0xff
			}
		}
	case *image.YCbCr:
		convertYCbCr(dst, v, nil)
	case *image.NYCbCrA:
		convertYCbCr(dst, &v.YCbCr, v)
	case *image.Paletted:
		var lut [256]uint32
		paletteLUT(&lut, v.Palette)
		for y := 0; y < h; y++ {
			s := v.Pix[v.PixOffset(b.Min.X, b.Min.Y+y):][:w]
			paletteRow(dst.Pix[y*dst.Stride:][:4*w], s, &lut)
		}
	default:
		for y := 0; y < h; y++ {
			d := dst.Pix[y*dst.Stride:][:4*w]
			for x := 0; x < w; x++ {
				n := color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
				p := d[4*x : 4*x+4 : 4*x+4]
				p[0], p[1], p[2], p[3] = n.R, n.G, n.B, n.A
			}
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
// with the model's arithmetic repeated here (nrgbaModel in image/color):
// Convert boxes its result in a color.Color, which allocates for nearly
// every palette entry. color.NRGBA, which the model returns as is, and
// color.RGBA, the entries of image/color/palette's palettes and of the
// palettes image/gif and image/png decode (color.NRGBA for a PNG with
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

// convertYCbCr is convertNRGBA for an *image.YCbCr src (alpha nil: alpha
// 0xff) or for the *image.NYCbCrA alpha, whose Y'CbCr part is src. The
// colors are color.YCbCrToRGB of each pixel's samples: for an
// *image.YCbCr that is also color.NRGBAModel's result (YCbCr.RGBA is the
// same formula at 16 bits); the colors of an *image.NYCbCrA are not
// premultiplied, so its alpha is copied, where color.NRGBAModel would
// multiply the color by alpha and divide it back.
//
// Neither COffset, which finds a pixel's chroma samples, nor
// color.YCbCrToRGB is inlined (their costs are above the inliner's
// budget), and the clamping of the latter compiles to branches, which
// noisy pictures mispredict. Here each row finds its chroma samples once
// and ycbcrRow converts it, with color.YCbCrToRGB's sums and branch-free
// table lookups (see yccTables).
func convertYCbCr(dst *image.NRGBA, src *image.YCbCr, alpha *image.NYCbCrA) {
	b := src.Rect
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return
	}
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
	nc := (b.Max.X-1)>>hs - c0 + 1 // chroma samples per row, for b.Min.X >= 0
	phase := b.Min.X & (1<<hs - 1) // of the row's first pixel in its sample
	// A malformed picture (a plane shorter than its bounds need, or an
	// *image.NYCbCrA without alpha samples) panics exactly when it did in
	// earlier versions, whatever the planes' capacity: the rows of Y and
	// alpha samples are sliced as those versions sliced them, and the
	// chroma planes, which they indexed for each pixel, are clipped.
	for y := range h {
		d := dst.Pix[y*dst.Stride:][:4*w]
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
			continue
		}
		ci := src.COffset(b.Min.X, b.Min.Y+y)
		cb := slices.Clip(src.Cb)[ci:][:nc]
		cr := slices.Clip(src.Cr)[ci:][:nc]
		if w < yccBlock {
			// no block fits: skip ycbcrRow's calls and setup, which
			// made pictures a few pixels wide up to twice as slow
			ycbcrPixels(&yccTab, d, ys, cb, cr, as, hs, phase)
		} else {
			ycbcrRow(d, ys, cb, cr, as, hs, phase)
		}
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
