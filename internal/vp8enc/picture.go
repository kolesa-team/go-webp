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

package vp8enc

import (
	"encoding/binary"
	"image"
	"math"
	"math/bits"
	"slices"
	"sync"

	"github.com/kolesa-team/go-webp/v2/internal/bufpool"
	"github.com/kolesa-team/go-webp/v2/internal/status"
)

// Picture is a YUV 4:2:0 picture (BT.601 "studio" range as libwebp: Y in
// [16,235]). Y has YStride bytes per row; U and V have UVStride bytes per row
// and (Height+1)/2 rows of (Width+1)/2 samples.
type Picture struct {
	Width, Height     int
	Y, U, V           []byte
	YStride, UVStride int

	buf []byte // pooled backing storage, if any
}

// Reusable buffers of all sizes, under the process-wide retained-bytes
// budget of internal/bufpool.
var (
	bytePool      bufpool.Pool[byte]   // pictures, prediction modes, bit writers
	int32Pool     bufpool.Pool[int32]  // macroblock token offsets, RGB import
	uint16Pool    bufpool.Pool[uint16] // sharp YUV luma
	int16Pool     bufpool.Pool[int16]  // sharp YUV chroma
	mbInfoPool    bufpool.Pool[mbInfo] // macroblock decisions
	tokenPagePool bufpool.Pool[uint16] // token pages, all of tokenPageSize
)

func newPicture(w, h int) *Picture {
	uvw, uvh := (w+1)>>1, (h+1)>>1
	ySize := w * h
	uvSize := uvw * uvh
	n := ySize + 2*uvSize
	buf := bytePool.Get(n) // every sample is written by the conversions
	return &Picture{
		Width: w, Height: h,
		Y:       buf[:ySize:ySize],
		U:       buf[ySize : ySize+uvSize : ySize+uvSize],
		V:       buf[ySize+uvSize : n : n],
		YStride: w, UVStride: uvw,
		buf: buf,
	}
}

// unpooledPicture is newPicture with freshly allocated storage that Release
// does not return to the pool.
func unpooledPicture(w, h int) *Picture {
	uvw, uvh := (w+1)>>1, (h+1)>>1
	ySize := w * h
	uvSize := uvw * uvh
	n := ySize + 2*uvSize
	buf := make([]byte, n)
	return &Picture{
		Width: w, Height: h,
		Y:       buf[:ySize:ySize],
		U:       buf[ySize : ySize+uvSize : ySize+uvSize],
		V:       buf[ySize+uvSize : n : n],
		YStride: w, UVStride: uvw,
	}
}

// Release returns the storage of a picture made by FromNRGBA,
// FromNRGBADithered or FromYCbCr to an internal pool (bounded by the
// retained-bytes budget of internal/bufpool, whatever the picture size).
// The picture must not be used afterwards. Calling it is optional: a
// picture that is never released is garbage collected like any other
// value. It does nothing on pictures not created by this package, on
// SnapshotYCbCr pictures, on nil and when called again.
func (p *Picture) Release() {
	if p == nil || p.buf == nil {
		return
	}
	b := p.buf
	p.buf = nil
	p.Y, p.U, p.V = nil, nil, nil
	bytePool.Put(b)
}

func (p *Picture) validate() error {
	w, h := p.Width, p.Height
	if w < 1 || h < 1 || w > MaxDimension || h > MaxDimension {
		return status.InvalidParam("vp8enc: bad picture dimensions")
	}
	uvw, uvh := (w+1)>>1, (h+1)>>1
	if p.YStride < w || p.UVStride < uvw {
		return status.InvalidParam("vp8enc: bad picture stride")
	}
	if len(p.Y) < (h-1)*p.YStride+w || len(p.U) < (uvh-1)*p.UVStride+uvw || len(p.V) < (uvh-1)*p.UVStride+uvw {
		return status.InvalidParam("vp8enc: picture buffers too small")
	}
	return nil
}

//------------------------------------------------------------------------------
// RGB -> YUV conversion (libwebp's "fast" path with gamma-compressed chroma
// averaging). Algorithm adapted from libwebp (BSD-3-Clause).

const (
	yuvFix        = 16
	yuvHalf       = 1 << (yuvFix - 1)
	gammaFix      = 12
	gammaTabFix   = 7
	gammaTabSize  = 1 << (gammaFix - gammaTabFix)
	kGammaF       = 0.80
	kGammaScale   = (1 << gammaFix) - 1
	kGammaTabScl  = 1 << gammaTabFix
	kGammaRounder = kGammaTabScl >> 1
	kAlphaFix     = 19
)

var (
	csTablesOnce      sync.Once
	kGammaToLinearTab [256]uint32
	kLinearToGammaTab [gammaTabSize + 1]int32
	kInvAlpha         [4*0xff + 1]uint32
)

func initCSTables() {
	csTablesOnce.Do(func() {
		scale := float64(1<<gammaTabFix) / kGammaScale
		norm := 1. / 255.
		for v := 0; v <= 255; v++ {
			kGammaToLinearTab[v] = uint32(math.Pow(norm*float64(v), kGammaF)*kGammaScale + .5)
		}
		for v := 0; v <= gammaTabSize; v++ {
			kLinearToGammaTab[v] = int32(255.*math.Pow(scale*float64(v), 1./kGammaF) + .5)
		}
		for a := 1; a < len(kInvAlpha); a++ {
			kInvAlpha[a] = (1 << kAlphaFix) / uint32(a)
		}
	})
}

func linearToGamma(base uint32, shift uint) int32 {
	v := int32(base << shift)
	tabPos := (v >> (gammaTabFix + 2)) & 31
	x := v & ((kGammaTabScl << 2) - 1)
	v0 := kLinearToGammaTab[tabPos]
	v1 := kLinearToGammaTab[tabPos+1]
	y := v1*x + v0*((kGammaTabScl<<2)-x)
	return (y + kGammaRounder) >> gammaTabFix
}

func rgbToY(r, g, b int32) uint8 { return rgbToYR(r, g, b, yuvHalf) }

// rgbToYR is VP8RGBToY with an explicit rounding term.
func rgbToYR(r, g, b, rounding int32) uint8 {
	return uint8((16839*r + 33059*g + 6420*b + rounding + (16 << yuvFix)) >> yuvFix)
}

func clipUV(uv int32) uint8 { return clipUVR(uv, yuvHalf<<2) }

// clipUVR is VP8ClipUV with an explicit rounding term.
func clipUVR(uv, rounding int32) uint8 {
	uv = (uv + rounding + (128 << (yuvFix + 2))) >> (yuvFix + 2)
	if uint32(uv) <= 255 {
		return uint8(uv)
	}
	if uv < 0 {
		return 0
	}
	return 255
}

func rgbToU(r, g, b int32) uint8 { return clipUV(-9719*r - 19081*g + 28800*b) }
func rgbToV(r, g, b int32) uint8 { return clipUV(28800*r - 24116*g - 4684*b) }

// FromNRGBA converts img to a YUV 4:2:0 picture exactly like libwebp's
// RGBA import followed by WebPPictureARGBToYUVA (gamma-compressed, alpha
// weighted chroma averaging). If sharpYUV is true the iterative "sharp"
// conversion of libsharpyuv is used instead (for pictures of at least 4x4).
// If exact is false and the image has transparent pixels, the luma/chroma
// of fully transparent areas is flattened (WebPCleanupTransparentArea) to
// help compression. The returned picture may be pooled: call Release when
// done.
func FromNRGBA(img *image.NRGBA, sharpYUV bool, exact bool) *Picture {
	return FromNRGBADithered(img, sharpYUV, exact, 0)
}

// FromNRGBADithered is FromNRGBA with libwebp's dithered conversion
// (WebPPictureARGBToYUVADithered): when dithering > 0 and sharpYUV is not
// used, the rounding term of every RGB->Y/U/V conversion is randomized
// with amplitude dithering (0..1, see DitheringFor), which only affects the
// sub-LSB rounding of the samples.
func FromNRGBADithered(img *image.NRGBA, sharpYUV bool, exact bool, dithering float32) *Picture {
	initCSTables()
	b := img.Rect
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return &Picture{}
	}
	pic := newPicture(w, h)
	pix := img.Pix[img.PixOffset(b.Min.X, b.Min.Y):]
	stride := img.Stride
	hasAlpha := false
	for y := 0; y < h && !hasAlpha; y++ {
		row := pix[y*stride : y*stride+4*w]
		for x := 3; x < len(row); x += 4 {
			if row[x] != 0xff {
				hasAlpha = true
				break
			}
		}
	}
	if sharpYUV && w >= 4 && h >= 4 {
		sharpRGBToYUV(pix, stride, w, h, pic)
	} else {
		var rg *vp8Random
		if dithering > 0 {
			rg = newRandom(dithering)
		}
		importRGBA(pix, stride, w, h, hasAlpha, pic, rg)
	}
	if hasAlpha && !exact {
		cleanupTransparentArea(pic, pix[3:], stride, 4)
	}
	return pic
}

func rowsOpaque(pix []byte, stride, w, n int) bool {
	for y := 0; y < n; y++ {
		row := pix[y*stride : y*stride+4*w]
		for x := 3; x < len(row); x += 4 {
			if row[x] != 0xff {
				return false
			}
		}
	}
	return true
}

// importRGBA converts the RGB samples to Y'CbCr 4:2:0; rg, if not nil,
// randomizes the rounding (libwebp's ConvertRowToY/ConvertRowsToUV with a
// VP8Random, in the same draw order).
func importRGBA(pix []byte, stride, w, h int, hasAlpha bool, pic *Picture, rg *vp8Random) {
	uvw := (w + 1) >> 1
	tmp := int32Pool.Get(4 * uvw) // r,g,b accumulators, written before use
	defer int32Pool.Put(tmp)
	for y := 0; y < h; y += 2 {
		rows := 2
		rs := stride // stride to the second row
		if y+1 >= h {
			rows = 1
			rs = 0
		}
		r0 := pix[y*stride:]
		for k := 0; k < rows; k++ {
			src := pix[(y+k)*stride : (y+k)*stride+4*w]
			dst := pic.Y[(y+k)*pic.YStride : (y+k)*pic.YStride+w]
			if rg != nil {
				for x := range dst {
					p := src[4*x : 4*x+3 : 4*x+3]
					dst[x] = rgbToYR(int32(p[0]), int32(p[1]), int32(p[2]), rg.bits(yuvFix))
				}
				continue
			}
			for x := range dst {
				p := src[4*x : 4*x+3 : 4*x+3]
				dst[x] = rgbToY(int32(p[0]), int32(p[1]), int32(p[2]))
			}
		}
		rowsHaveAlpha := hasAlpha && !rowsOpaque(r0, stride, w, rows)
		accumulateRGBA(r0, rs, w, rowsHaveAlpha, tmp)
		cy := y >> 1
		du := pic.U[cy*pic.UVStride : cy*pic.UVStride+uvw]
		dv := pic.V[cy*pic.UVStride : cy*pic.UVStride+uvw]
		if rg != nil {
			for i := range du {
				t := tmp[4*i : 4*i+3 : 4*i+3]
				r, g, b := t[0], t[1], t[2]
				du[i] = clipUVR(-9719*r-19081*g+28800*b, rg.bits(yuvFix+2))
				dv[i] = clipUVR(28800*r-24116*g-4684*b, rg.bits(yuvFix+2))
			}
			continue
		}
		for i := range du {
			t := tmp[4*i : 4*i+3 : 4*i+3]
			du[i] = rgbToU(t[0], t[1], t[2])
			dv[i] = rgbToV(t[0], t[1], t[2])
		}
	}
}

func g2l(v byte) uint32 { return kGammaToLinearTab[v] }

func linearToGammaWeighted(src []byte, step, rs int, a0, a1, a2, a3 uint32, totalA uint32) int32 {
	sum := a0*g2l(src[0]) + a1*g2l(src[step]) + a2*g2l(src[rs]) + a3*g2l(src[rs+step])
	return linearToGamma((sum*kInvAlpha[totalA])>>(kAlphaFix-2), 0)
}

// accumulateRGBA averages 2x2 blocks (gamma-compressed, alpha-weighted if
// withAlpha) into tmp as 4x-scaled r,g,b values.
func accumulateRGBA(p []byte, rs, w int, withAlpha bool, tmp []int32) {
	j := 0
	i := 0
	for ; i < w>>1; i, j = i+1, j+8 {
		d := tmp[4*i : 4*i+3 : 4*i+3]
		if withAlpha {
			a0, a1, a2, a3 := uint32(p[j+3]), uint32(p[j+7]), uint32(p[j+rs+3]), uint32(p[j+rs+7])
			a := a0 + a1 + a2 + a3
			if a != 4*0xff && a != 0 {
				for c := 0; c < 3; c++ {
					d[c] = linearToGammaWeighted(p[j+c:], 4, rs, a0, a1, a2, a3, a)
				}
				continue
			}
		}
		for c := 0; c < 3; c++ {
			s := p[j+c:]
			d[c] = linearToGamma(g2l(s[0])+g2l(s[4])+g2l(s[rs])+g2l(s[rs+4]), 0)
		}
	}
	if w&1 != 0 {
		d := tmp[4*i : 4*i+3 : 4*i+3]
		if withAlpha {
			a0, a2 := uint32(p[j+3]), uint32(p[j+rs+3])
			a := 2 * (a0 + a2)
			if a != 4*0xff && a != 0 {
				for c := 0; c < 3; c++ {
					d[c] = linearToGammaWeighted(p[j+c:], 0, rs, a0, a0, a2, a2, a)
				}
				return
			}
		}
		for c := 0; c < 3; c++ {
			s := p[j+c:]
			d[c] = linearToGamma(g2l(s[0])+g2l(s[rs]), 1)
		}
	}
}

//------------------------------------------------------------------------------
// Transparent area cleanup (WebPCleanupTransparentArea on YUV).

// smoothenBlock replaces the luma of transparent pixels by the average of the
// non-transparent ones. Returns true if the whole block is transparent. The
// alpha of pixel (x, y) of the block is a[y*aStride+x*aStep]. The loops
// have no branch on alpha, which in blocks along the edges of a cutout
// is 0 or not in no order a branch predictor learns.
func smoothenBlock(a []byte, aStride, aStep int, yp []byte, yStride, w, h int) bool {
	sum, count := 0, 0
	for y := 0; y < h; y++ {
		ar, yr := a[y*aStride:], yp[y*yStride:][:w]
		for x, l := range yr {
			m := (int(ar[aStep*x]) + 0xff) >> 8 // 1 if the pixel is not transparent, else 0
			count += m
			sum += int(l) & -m
		}
	}
	if count > 0 && count < w*h {
		avg := byte(sum / count)
		for y := 0; y < h; y++ {
			ar, yr := a[y*aStride:], yp[y*yStride:][:w]
			for x, l := range yr {
				if ar[aStep*x] == 0 {
					l = avg
				}
				yr[x] = l
			}
		}
	}
	return count == 0
}

// smoothenBlock8 is smoothenBlock for an 8x8 block of an alpha plane (one
// byte per pixel) on 64-bit targets (see wide64). In most blocks either
// every alpha sample is 0 or none is, and smoothenBlock leaves them as
// they are: eight 8-byte loads tell them, instead of 64 tests of a sample.
func smoothenBlock8(a []byte, aStride int, yp []byte, yStride int) bool {
	const ones, highs = 0x0101010101010101, 0x8080808080808080
	var set, zero uint64
	for y := 0; y < 8; y++ {
		v := binary.LittleEndian.Uint64(a[y*aStride:])
		set |= v
		zero |= (v - ones) &^ v & highs // not 0 if a byte of v is 0
	}
	if set == 0 {
		return true
	}
	if zero == 0 {
		return false
	}
	return smoothenBlock(a, aStride, 1, yp, yStride, 8, 8)
}

func flatten(p []byte, v byte, stride, size int) {
	for y := 0; y < size; y++ {
		row := p[y*stride : y*stride+size]
		for i := range row {
			row[i] = v
		}
	}
}

// CleanupTransparentArea does to p what FromNRGBA does when exact is false
// and the picture has transparent pixels, for a picture whose alpha is the
// plane a (one byte per pixel, aStride bytes per row), as libwebp's
// WebPCleanupTransparentArea does to a YUVA picture: in every 8x8 block
// of pixels, the luma of the fully transparent pixels becomes the average
// luma of the others, and the blocks that are fully transparent are
// flattened (luma and chroma) to the samples of the first one of their
// run in the row of blocks, which compress better than whatever color
// they hide. The partial blocks of the right and bottom edges only get
// their luma averaged.
func (p *Picture) CleanupTransparentArea(a []byte, aStride int) {
	cleanupTransparentArea(p, a, aStride, 1)
}

// cleanupTransparentArea flattens fully transparent 8x8 blocks (see
// CleanupTransparentArea). The alpha of pixel (x, y) is
// a[y*aStride+x*aStep]: aStep is 4 for the A bytes of RGBA pixels, 1 for
// an alpha plane.
func cleanupTransparentArea(pic *Picture, a []byte, aStride, aStep int) {
	const size, size2 = 8, 4
	width, height := pic.Width, pic.Height
	var values [3]byte
	y := 0
	for ; y+size <= height; y += size {
		needReset := true
		ap := a[y*aStride:]
		yp := pic.Y[y*pic.YStride:]
		up := pic.U[(y>>1)*pic.UVStride:]
		vp := pic.V[(y>>1)*pic.UVStride:]
		x := 0
		for ; x+size <= width; x += size {
			var transparent bool
			if aStep == 1 && wide64 {
				transparent = smoothenBlock8(ap[x:], aStride, yp[x:], pic.YStride)
			} else {
				transparent = smoothenBlock(ap[aStep*x:], aStride, aStep, yp[x:], pic.YStride, size, size)
			}
			if transparent {
				if needReset {
					values[0] = yp[x]
					values[1] = up[x>>1]
					values[2] = vp[x>>1]
					needReset = false
				}
				flatten(yp[x:], values[0], pic.YStride, size)
				flatten(up[x>>1:], values[1], pic.UVStride, size2)
				flatten(vp[x>>1:], values[2], pic.UVStride, size2)
			} else {
				needReset = true
			}
		}
		if x < width {
			smoothenBlock(ap[aStep*x:], aStride, aStep, yp[x:], pic.YStride, width-x, size)
		}
	}
	if y < height {
		sub := height - y
		ap := a[y*aStride:]
		yp := pic.Y[y*pic.YStride:]
		x := 0
		for ; x+size <= width; x += size {
			smoothenBlock(ap[aStep*x:], aStride, aStep, yp[x:], pic.YStride, size, sub)
		}
		if x < width {
			smoothenBlock(ap[aStep*x:], aStride, aStep, yp[x:], pic.YStride, width-x, sub)
		}
	}
}

//------------------------------------------------------------------------------
// YCbCr import

// FromYCbCr builds a Picture from an *image.YCbCr. Go's YCbCr is full-range
// (JFIF) while VP8 expects BT.601 studio range, so samples are rescaled with
// the same fixed-point coefficients as libwebp's RGB->YUV matrix
// (Y' = 16 + Y*219/255, C' = 128 + (C-128)*224/255). Chroma planes with a
// subsampling other than 4:2:0 are averaged down to 4:2:0.
//
// The returned picture may be pooled: call Release when done with it.
func FromYCbCr(img *image.YCbCr) *Picture {
	return fromYCbCr(img, true, nil, 0)
}

// SnapshotYCbCr is FromYCbCr with storage that is never pooled: the picture
// can be kept indefinitely (and encoded several times) without a Release,
// which is then a no-op.
func SnapshotYCbCr(img *image.YCbCr) *Picture {
	return fromYCbCr(img, false, nil, 0)
}

// FromYCbCrAlpha is FromYCbCr for the Y'CbCr samples of a picture with
// alpha (an *image.NYCbCrA): a holds the alpha of its pixels, one byte per
// pixel and aStride bytes per row, from img.Rect.Min. Where a 2x2 block's
// chroma is averaged from more than one sample (every ratio but 4:2:0, and
// 4:2:0 at an odd or a negative origin), the samples are weighted by the
// alpha of the pixels that take them, as libwebp's RGBA import weights
// the colors of a block's pixels (AccumulateRGBA), whose result FromNRGBA
// gives: the colors that transparent pixels hide, often a background that
// was keyed out, then do not tint the visible pixels next to them, and a
// block whose pixels are all transparent or all opaque keeps the plain
// average, as in libwebp. A 4:2:0 picture at an even origin that is not
// negative has one sample per block, which is taken as it is.
//
// The returned picture may be pooled: call Release when done with it.
func FromYCbCrAlpha(img *image.YCbCr, a []byte, aStride int) *Picture {
	return fromYCbCr(img, true, a, aStride)
}

func fromYCbCr(img *image.YCbCr, pooled bool, a []byte, aStride int) *Picture {
	b := img.Rect
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return &Picture{}
	}
	var pic *Picture
	if pooled {
		pic = newPicture(w, h)
	} else {
		pic = unpooledPicture(w, h)
	}
	var lumaLUT, chromaLUT [256]uint8
	for v := 0; v < 256; v++ {
		lumaLUT[v] = uint8((56318*v + (16 << 16) + (1 << 15)) >> 16)
		c := 128 + ((v-128)*57600+(1<<15))>>16
		chromaLUT[v] = uint8(clipInt(c, 0, 255))
	}
	for y := 0; y < h; y++ {
		src := img.Y[img.YOffset(b.Min.X, b.Min.Y+y):]
		src = src[:w]
		dst := pic.Y[y*pic.YStride : y*pic.YStride+w]
		for x, v := range src {
			dst[x] = lumaLUT[v]
		}
	}
	uvw, uvh := (w+1)>>1, (h+1)>>1
	// A 4:2:0 picture at an even origin has a chroma sample per 2x2 block,
	// but left of x = 0 or above y = 0, where COffset's division rounds
	// toward zero, a block's pixels take two: FromYCbCr takes the first
	// one's, as it did up to v2.0.3, and FromYCbCrAlpha weights both.
	if img.SubsampleRatio == image.YCbCrSubsampleRatio420 && b.Min.X&1 == 0 && b.Min.Y&1 == 0 &&
		(a == nil || b.Min.X >= 0 && b.Min.Y >= 0) {
		for y := 0; y < uvh; y++ {
			co := img.COffset(b.Min.X, b.Min.Y+2*y)
			cb := img.Cb[co : co+uvw]
			cr := img.Cr[co : co+uvw]
			du := pic.U[y*pic.UVStride : y*pic.UVStride+uvw]
			dv := pic.V[y*pic.UVStride : y*pic.UVStride+uvw]
			for x := range du {
				du[x] = chromaLUT[cb[x]]
				dv[x] = chromaLUT[cr[x]]
			}
		}
		return pic
	}
	averageChroma(pic, img, &chromaLUT)
	if a != nil {
		weightChroma(pic, img, a, aStride, &chromaLUT)
	}
	return pic
}

// chromaShift returns log2 of the number of pixels of a row that share a
// chroma sample of the given ratio, as COffset divides x: 1 for 4:2:2 and
// 4:2:0, 2 for 4:1:1 and 4:1:0, 0 for the others (the image package takes
// unknown ratios for 4:4:4).
func chromaShift(r image.YCbCrSubsampleRatio) uint {
	switch r {
	case image.YCbCrSubsampleRatio422, image.YCbCrSubsampleRatio420:
		return 1
	case image.YCbCrSubsampleRatio411, image.YCbCrSubsampleRatio410:
		return 2
	}
	return 0
}

// averageChroma writes to pic the chroma of an *image.YCbCr of any other
// ratio, or of a 4:2:0 one whose origin is odd: for each 2x2 block of
// pixels, lut of the rounded average of the samples that COffset finds
// for its four pixels (a block in the last column or row of an odd width
// or height counts that column's or row's pixels twice).
//
// COffset is not inlined, and its four calls per block took 3 ms of a
// 1920x1080 picture on Apple M5, four times the whole conversion of a
// 4:2:0 one. Here each row of blocks finds the samples of its two rows of
// pixels once, and averageChromaRow averages them. A sample spans 1<<hs
// pixels of a row: COffset divides x by 2 for 4:2:2 and 4:2:0, by 4 for
// 4:1:1 and 4:1:0 (and y by 2 for 4:2:0, 4:4:0 and 4:1:0, which COffset
// of each row's first pixel takes care of). For x >= 0 that is x>>hs, so
// pixel i of a row takes the row's sample (phase+i)>>hs, phase being
// b.Min.X's place in its sample. Left of x = 0 the division rounds toward
// zero and the shift down, and a sample spans other numbers of pixels:
// a picture that starts there with hs > 0 (decoders return pictures at
// the origin) calls COffset for each block, as before.
func averageChroma(pic *Picture, img *image.YCbCr, lut *[256]uint8) {
	b := img.Rect
	w := b.Dx()
	uvw, uvh := (w+1)>>1, (b.Dy()+1)>>1
	hs := chromaShift(img.SubsampleRatio)
	if b.Min.X < 0 && hs > 0 {
		for y := 0; y < uvh; y++ {
			y0 := b.Min.Y + 2*y
			y1 := min(y0+1, b.Max.Y-1)
			for x := 0; x < uvw; x++ {
				x0 := b.Min.X + 2*x
				x1 := min(x0+1, b.Max.X-1)
				o00, o01 := img.COffset(x0, y0), img.COffset(x1, y0)
				o10, o11 := img.COffset(x0, y1), img.COffset(x1, y1)
				sb := int(img.Cb[o00]) + int(img.Cb[o01]) + int(img.Cb[o10]) + int(img.Cb[o11])
				sr := int(img.Cr[o00]) + int(img.Cr[o01]) + int(img.Cr[o10]) + int(img.Cr[o11])
				pic.U[y*pic.UVStride+x] = lut[(sb+2)>>2]
				pic.V[y*pic.UVStride+x] = lut[(sr+2)>>2]
			}
		}
		return
	}
	phase := b.Min.X & (1<<hs - 1)
	nc := (phase+w-1)>>hs + 1 // samples per row
	// A malformed picture (a chroma plane shorter than its bounds need)
	// panics exactly when it did when every sample was indexed, whatever
	// the planes' capacity: a row's samples are all used, and the planes
	// are clipped.
	cb, cr := slices.Clip(img.Cb), slices.Clip(img.Cr)
	for y := 0; y < uvh; y++ {
		y0 := b.Min.Y + 2*y
		y1 := min(y0+1, b.Max.Y-1)
		o0, o1 := img.COffset(b.Min.X, y0), img.COffset(b.Min.X, y1)
		du := pic.U[y*pic.UVStride:][:uvw]
		dv := pic.V[y*pic.UVStride:][:uvw]
		averageChromaRow(du, cb[o0:][:nc], cb[o1:][:nc], w, hs, phase, lut)
		averageChromaRow(dv, cr[o0:][:nc], cr[o1:][:nc], w, hs, phase, lut)
	}
}

// weightChroma rewrites the chroma that averageChroma wrote to pic for the
// 2x2 blocks whose pixels are neither all transparent nor all opaque under
// the alpha a (see FromYCbCrAlpha): lut of the average of the samples of
// the block's four pixels, weighted by their alpha and rounded. A block in
// the last column or row of an odd width or height counts that column's
// or row's pixels twice, as averageChroma does. Equal weights give
// averageChroma's value, so the blocks that are all transparent or all
// opaque, which libwebp tells apart too, keep it. The samples are found as
// averageChroma finds them, and are the ones it read, so that a malformed
// picture has already panicked there. At 1920x1080 on Apple M5 Pro it
// adds to the 0.8 ms of FromYCbCr 0.15 ms under opaque alpha, 0.3 ms
// under a cutout and 1 ms under alpha in runs of 8x8 blocks, a quarter of
// them with alpha in no order (BenchmarkFromYCbCrAlpha).
func weightChroma(pic *Picture, img *image.YCbCr, a []byte, aStride int, lut *[256]uint8) {
	b := img.Rect
	w, h := b.Dx(), b.Dy()
	uvw, uvh := (w+1)>>1, (h+1)>>1
	hs := chromaShift(img.SubsampleRatio)
	perPixel := b.Min.X < 0 && hs > 0 // see averageChroma
	phase := b.Min.X & (1<<hs - 1)
	for y := 0; y < uvh; y++ {
		r0 := 2 * y
		r1 := min(r0+1, h-1)
		a0, a1 := a[r0*aStride:][:w], a[r1*aStride:][:w]
		o0, o1 := img.COffset(b.Min.X, b.Min.Y+r0), img.COffset(b.Min.X, b.Min.Y+r1)
		du := pic.U[y*pic.UVStride:][:uvw]
		dv := pic.V[y*pic.UVStride:][:uvw]
		for x := 0; x < uvw; x++ {
			c0 := 2 * x
			// Most blocks of most pictures are all transparent or all
			// opaque: tell four of them at a time on 64-bit targets (see
			// wide64), from 8-byte words of their two rows of alpha.
			if wide64 && x&3 == 0 && c0+8 <= w {
				v0 := binary.LittleEndian.Uint64(a0[c0:])
				if v0 == binary.LittleEndian.Uint64(a1[c0:]) && (v0 == 0 || v0 == math.MaxUint64) {
					x += 3
					continue
				}
			}
			c1 := min(c0+1, w-1)
			w00, w01, w10, w11 := int(a0[c0]), int(a0[c1]), int(a1[c0]), int(a1[c1])
			t := w00 + w01 + w10 + w11
			if t == 0 || t == 4*0xff {
				continue
			}
			var i00, i01, i10, i11 int
			if perPixel {
				x0, x1, y0, y1 := b.Min.X+c0, b.Min.X+c1, b.Min.Y+r0, b.Min.Y+r1
				i00, i01 = img.COffset(x0, y0), img.COffset(x1, y0)
				i10, i11 = img.COffset(x0, y1), img.COffset(x1, y1)
			} else {
				j0, j1 := (phase+c0)>>hs, (phase+c1)>>hs
				i00, i01, i10, i11 = o0+j0, o0+j1, o1+j0, o1+j1
			}
			sb := w00*int(img.Cb[i00]) + w01*int(img.Cb[i01]) + w10*int(img.Cb[i10]) + w11*int(img.Cb[i11])
			sr := w00*int(img.Cr[i00]) + w01*int(img.Cr[i01]) + w10*int(img.Cr[i10]) + w11*int(img.Cr[i11])
			du[x] = lut[(sb+t>>1)/t]
			dv[x] = lut[(sr+t>>1)/t]
		}
	}
}

// averageChromaRow writes to d the chroma of the (w+1)/2 blocks of a row
// of w pixels, whose two rows of samples are s0 and s1, pixel i taking
// sample (phase+i)>>hs of each: lut of the rounded average of the four
// samples of a block, where the last block of an odd w counts its pixels
// twice.
func averageChromaRow(d, s0, s1 []byte, w int, hs uint, phase int, lut *[256]uint8) {
	switch {
	case hs == 0:
		// a sample per pixel (4:4:4, 4:4:0)
		n := w >> 1
		average2x2(d[:n], s0[:2*n], s1[:2*n], lut)
		if w&1 != 0 {
			d[n] = lut[(int(s0[w-1])+int(s1[w-1])+1)>>1]
		}
	case hs == 1 && phase == 0:
		// a sample per block (4:2:2, or 4:2:0 at an odd y)
		average1x2(d, s0[:len(d)], s1[:len(d)], lut)
	case hs == 1:
		// a block across two samples (4:2:2 and 4:2:0 at an odd x)
		n := w >> 1
		averageNeighbors(d[:n], s0[:n+1], s1[:n+1], lut)
		if w&1 != 0 {
			d[n] = lut[(int(s0[n])+int(s1[n])+1)>>1]
		}
	case hs == 2 && phase&1 == 0:
		// a sample per two blocks (4:1:1 and 4:1:0 at an even x): both
		// pixels of a block share a sample, and a sample spans two blocks,
		// or only the first block when phase is 2
		if phase != 0 {
			d[0] = lut[(int(s0[0])+int(s1[0])+1)>>1]
			d, s0, s1 = d[1:], s0[1:], s1[1:]
		}
		n := len(d) >> 1
		t0, t1 := s0[:n], s1[:n]
		for k := range t0 {
			v := lut[(int(t0[k])+int(t1[k])+1)>>1]
			p := d[2*k : 2*k+2 : 2*k+2]
			p[0], p[1] = v, v
		}
		if len(d)&1 != 0 {
			d[2*n] = lut[(int(s0[n])+int(s1[n])+1)>>1]
		}
	default:
		// 4:1:1 and 4:1:0 at an odd x (a sub-image), where every other
		// block takes two samples
		for x := range d {
			i0 := 2 * x
			i1 := min(i0+1, w-1)
			j0, j1 := (phase+i0)>>hs, (phase+i1)>>hs
			d[x] = lut[(int(s0[j0])+int(s0[j1])+int(s1[j0])+int(s1[j1])+2)>>2]
		}
	}
}

// average2x2 sets d[x] to lut of the rounded average of s0[2x], s0[2x+1],
// s1[2x] and s1[2x+1]; s0 and s1 hold 2*len(d) samples. On 64-bit targets
// (see wide64) it averages eight blocks at a time, whose sums it adds in
// the 16-bit lanes of two uint64, four in each (at most 4*255+2, so that
// no lane carries into the next; the bits that the shift brings into a
// lane from the next one are above its low byte). That averages a row of
// 1920 samples 2.2 times faster on Apple M5 than average2x2Bytes.
func average2x2(d, s0, s1 []byte, lut *[256]uint8) {
	const m = 0x00ff00ff00ff00ff
	for wide64 && len(d) >= 8 && len(s0) >= 16 && len(s1) >= 16 {
		a0, a1 := binary.LittleEndian.Uint64(s0), binary.LittleEndian.Uint64(s1)
		b0, b1 := binary.LittleEndian.Uint64(s0[8:]), binary.LittleEndian.Uint64(s1[8:])
		a := (a0&m + a0>>8&m + a1&m + a1>>8&m + 0x0002000200020002) >> 2
		b := (b0&m + b0>>8&m + b1&m + b1>>8&m + 0x0002000200020002) >> 2
		d[0], d[1], d[2], d[3] = lut[uint8(a)], lut[uint8(a>>16)], lut[uint8(a>>32)], lut[uint8(a>>48)]
		d[4], d[5], d[6], d[7] = lut[uint8(b)], lut[uint8(b>>16)], lut[uint8(b>>32)], lut[uint8(b>>48)]
		d, s0, s1 = d[8:], s0[16:], s1[16:]
	}
	average2x2Bytes(d, s0, s1, lut)
}

// average2x2Bytes is average2x2 a block at a time, for 32-bit targets and
// for the last blocks of a row.
func average2x2Bytes(d, s0, s1 []byte, lut *[256]uint8) {
	s0, s1 = s0[:2*len(d)], s1[:2*len(d)]
	for x := range d {
		p, q := s0[2*x:2*x+2:2*x+2], s1[2*x:2*x+2:2*x+2]
		d[x] = lut[(int(p[0])+int(p[1])+int(q[0])+int(q[1])+2)>>2]
	}
}

// average1x2 sets d[x] to lut of the rounded average of s0[x] and s1[x],
// each counted twice ((2s+2)>>2 is (s+1)>>1); s0 and s1 hold len(d)
// samples. On 64-bit targets (see wide64) it averages eight blocks at a
// time, in the 16-bit lanes of two uint64 (one for the even blocks, one
// for the odd ones), 1.3 times faster on Apple M5 than average1x2Bytes.
func average1x2(d, s0, s1 []byte, lut *[256]uint8) {
	const m = 0x00ff00ff00ff00ff
	for wide64 && len(d) >= 8 && len(s0) >= 8 && len(s1) >= 8 {
		u0, u1 := binary.LittleEndian.Uint64(s0), binary.LittleEndian.Uint64(s1)
		e := (u0&m + u1&m + 0x0001000100010001) >> 1
		o := (u0>>8&m + u1>>8&m + 0x0001000100010001) >> 1
		d[0], d[1], d[2], d[3] = lut[uint8(e)], lut[uint8(o)], lut[uint8(e>>16)], lut[uint8(o>>16)]
		d[4], d[5], d[6], d[7] = lut[uint8(e>>32)], lut[uint8(o>>32)], lut[uint8(e>>48)], lut[uint8(o>>48)]
		d, s0, s1 = d[8:], s0[8:], s1[8:]
	}
	average1x2Bytes(d, s0, s1, lut)
}

// average1x2Bytes is average1x2 a sample at a time, for 32-bit targets
// and for the last samples of a row.
func average1x2Bytes(d, s0, s1 []byte, lut *[256]uint8) {
	s0, s1 = s0[:len(d)], s1[:len(d)]
	for x := range d {
		d[x] = lut[(int(s0[x])+int(s1[x])+1)>>1]
	}
}

// averageNeighbors sets d[x] to lut of the rounded average of s0[x],
// s0[x+1], s1[x] and s1[x+1]; s0 and s1 hold len(d)+1 samples. On 64-bit
// targets (see wide64) it averages eight blocks at a time as average2x2
// does, the even ones from a word of eight samples of each row and the
// odd ones from the word one sample further, 2.3 times faster on Apple M5
// than averageNeighborsBytes.
func averageNeighbors(d, s0, s1 []byte, lut *[256]uint8) {
	const m = 0x00ff00ff00ff00ff
	for wide64 && len(d) >= 8 && len(s0) >= 9 && len(s1) >= 9 {
		a0, a1 := binary.LittleEndian.Uint64(s0), binary.LittleEndian.Uint64(s1)
		b0, b1 := binary.LittleEndian.Uint64(s0[1:]), binary.LittleEndian.Uint64(s1[1:])
		a := (a0&m + a0>>8&m + a1&m + a1>>8&m + 0x0002000200020002) >> 2
		b := (b0&m + b0>>8&m + b1&m + b1>>8&m + 0x0002000200020002) >> 2
		d[0], d[1], d[2], d[3] = lut[uint8(a)], lut[uint8(b)], lut[uint8(a>>16)], lut[uint8(b>>16)]
		d[4], d[5], d[6], d[7] = lut[uint8(a>>32)], lut[uint8(b>>32)], lut[uint8(a>>48)], lut[uint8(b>>48)]
		d, s0, s1 = d[8:], s0[8:], s1[8:]
	}
	averageNeighborsBytes(d, s0, s1, lut)
}

// averageNeighborsBytes is averageNeighbors a block at a time, for 32-bit
// targets and for the last blocks of a row.
func averageNeighborsBytes(d, s0, s1 []byte, lut *[256]uint8) {
	s0, s1 = s0[:len(d)+1], s1[:len(d)+1]
	for x := range d {
		p, q := s0[x:x+2:x+2], s1[x:x+2:x+2]
		d[x] = lut[(int(p[0])+int(p[1])+int(q[0])+int(q[1])+2)>>2]
	}
}

// wide64 is true where a uint64 fits in a register. There average2x2,
// average1x2 and averageNeighbors work on 8-byte words, which on a row of
// 960 blocks were 1.3 to 2.3 times faster than a block at a time on Apple
// M5, and 2.7 to 7.4 times on js/wasm (node). On 386 and arm a uint64 takes
// two registers, and the word loops of the encoder package were slower
// there than a pixel at a time. On riscv64 and mips64 the compiler builds
// each binary.LittleEndian.Uint64 from eight byte loads; the word loops
// have not been timed there.
const wide64 = bits.UintSize == 64
