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

package pipeline

// Algorithm adapted from libwebp (BSD-3-Clause): src/demux/anim_decode.c
// (BlendPixelNonPremult, BlendPixelRowNonPremult, FindBlendRangeAtRow).

import (
	"encoding/binary"
	"image"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// This file holds the arithmetic with which libwebp's WebPAnimDecoder
// blends a frame of an animation over its canvas in MODE_RGBA, the mode
// that *image.NRGBA corresponds to: the pixels are not premultiplied.
// CanvasSink.Blend applies it. It is ported literally, rounding included,
// because the output must equal libwebp's byte for byte: blending over
// transparent black is not the identity (a colour c >= 1 under an alpha
// that is not a power of two comes out as c-1), and a source alpha of 0
// keeps the canvas pixel, RGB included.
//
// The row kernel, blendRowNonPremult, is the dispatch point for SIMD
// kernels (blend_amd64.go, blend_arm64.go, blend_generic.go), which must
// match blendRowNonPremultGo bit for bit.

// blendLevel selects the x86 SIMD level of blendRowNonPremult
// (blend_amd64.go); tests lower it to cover every level. Other builds
// ignore it.
var blendLevel = cpuinfo.Max

// blendChannelNonPremult is libwebp's BlendChannelNonPremult: the channel
// at shift of src (alpha srcA) blended with the one of dst, weighted by
// dstA, the destination's alpha factor, and scaled by scale, (1<<24) over
// the blended alpha. The product cannot overflow 32 bits: the weights add
// up to at most 255 (see blendPixelNonPremult).
func blendChannelNonPremult(src uint32, srcA uint8, dst uint32, dstA uint8, scale uint32, shift uint) uint8 {
	srcChannel := uint8(src >> shift)
	dstChannel := uint8(dst >> shift)
	blendUnscaled := uint32(srcChannel)*uint32(srcA) + uint32(dstChannel)*uint32(dstA)
	return uint8((blendUnscaled * scale) >> 24)
}

// blendPixelNonPremult is libwebp's BlendPixelNonPremult: src blended over
// dst, both non-premultiplied RGBA pixels with red in the low byte (as
// libwebp reads them on a little-endian machine). A transparent src keeps
// dst as it is.
func blendPixelNonPremult(src, dst uint32) uint32 {
	srcA := uint8(src >> 24)
	if srcA == 0 {
		return dst
	}
	dstA := uint8(dst >> 24)
	// This is the approximate integer arithmetic for the actual formula:
	// dstFactorA = (dstA * (255 - srcA)) / 255. srcA + dstFactorA never
	// exceeds 255, and is at least 1.
	dstFactorA := uint8((uint32(dstA) * (256 - uint32(srcA))) >> 8)
	blendA := srcA + dstFactorA
	scale := (uint32(1) << 24) / uint32(blendA)

	blendR := blendChannelNonPremult(src, srcA, dst, dstFactorA, scale, 0)
	blendG := blendChannelNonPremult(src, srcA, dst, dstFactorA, scale, 8)
	blendB := blendChannelNonPremult(src, srcA, dst, dstFactorA, scale, 16)
	return uint32(blendR) | uint32(blendG)<<8 | uint32(blendB)<<16 | uint32(blendA)<<24
}

// blendRowNonPremultGo blends the pixels of src over those of dst, into
// dst, as libwebp's BlendPixelRowNonPremult does (it writes into its
// source, the decoded frame, what this writes into the canvas): an opaque
// source pixel replaces the canvas pixel, a transparent one leaves it, and
// the others are blended by blendPixelNonPremult. src and dst hold
// len(src)/4 pixels of non-premultiplied RGBA; dst may be longer.
func blendRowNonPremultGo(dst, src []byte) {
	dst = dst[:len(src)]
	for i := 0; i+4 <= len(src); i += 4 {
		s, d := src[i:i+4:i+4], dst[i:i+4:i+4]
		switch s[3] {
		case 0xff:
			d[0], d[1], d[2], d[3] = s[0], s[1], s[2], s[3]
		case 0:
		default:
			p := blendPixelNonPremult(binary.LittleEndian.Uint32(s), binary.LittleEndian.Uint32(d))
			binary.LittleEndian.PutUint32(d, p)
		}
	}
}

// findBlendRangeAtRow is libwebp's FindBlendRangeAtRow: it returns the two
// ranges (left, width) of row canvasY of the frame src that lie outside
// the rectangle dst, the previous frame's when it was disposed to the
// background. A range is empty when its width is 0 (its left is then -1).
// WebPAnimDecoder blends the frame there and leaves its pixels unblended
// inside dst, where the canvas was just cleared: blending over
// transparent black would change them (see blendPixelNonPremult). canvasY
// must be a row of src.
func findBlendRangeAtRow(src, dst image.Rectangle, canvasY int) (left1, width1, left2, width2 int) {
	srcMaxX := src.Max.X
	dstMaxX := dst.Max.X
	dstMaxY := dst.Max.Y
	left1, width1, left2, width2 = -1, 0, -1, 0

	if canvasY < dst.Min.Y || canvasY >= dstMaxY ||
		src.Min.X >= dstMaxX || srcMaxX <= dst.Min.X {
		left1 = src.Min.X
		width1 = src.Dx()
		return left1, width1, left2, width2
	}

	if src.Min.X < dst.Min.X {
		left1 = src.Min.X
		width1 = dst.Min.X - src.Min.X
	}

	if srcMaxX > dstMaxX {
		left2 = dstMaxX
		width2 = srcMaxX - dstMaxX
	}
	return left1, width1, left2, width2
}
