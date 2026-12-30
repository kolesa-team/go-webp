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
	"encoding/binary"
	"image"
	"math"
	"math/bits"
)

// This file ports the search of the part of the canvas that a frame
// changes, from libwebp 1.6.0's src/mux/anim_encode.c (lines 348-623):
// MinimizeChangeRectangle with its two pixel comparisons, QualityToMaxDiff,
// SnapToEvenOffsets and GetSubRect(s). WebPAnimEncoderRefineRect, which
// chains the same functions, is the oracle of the interop tests
// (testdata/anim/refine_rect.c).

// animRect is a rectangle of an animation's canvas, as libwebp's
// FrameRectangle: the offset of its top-left corner and its size. The
// empty rectangle is the zero value.
type animRect struct{ x, y, w, h int }

func (r animRect) empty() bool { return r.w == 0 || r.h == 0 }

// bounds returns r as an image.Rectangle of the canvas.
func (r animRect) bounds() image.Rectangle { return image.Rect(r.x, r.y, r.x+r.w, r.y+r.h) }

// canvasView is a picture of an animation's size in non-premultiplied
// RGBA: pixel (x, y) of the canvas is pix[y*stride+4*x:][:4], whatever the
// origin of the image it comes from.
type canvasView struct {
	pix    []byte
	stride int
}

// viewOf returns the view of img, which is not empty.
func viewOf(img *image.NRGBA) canvasView {
	return canvasView{pix: img.Pix[img.PixOffset(img.Rect.Min.X, img.Rect.Min.Y):], stride: img.Stride}
}

// row returns the pixels x0 to x1 (excluded) of row y.
func (v canvasView) row(y, x0, x1 int) []byte {
	return v.pix[y*v.stride+4*x0 : y*v.stride+4*x1]
}

// qualityToMaxDiff is QualityToMaxDiff: the largest difference of a color
// channel (at full alpha) that the lossy comparison ignores, from 31 at
// quality 0 to 1 at quality 100. The C code computes in double (quality,
// a float, is promoted first), and its result depends on the build near
// the halves of max_diff: a compiler that contracts 31*(1-val) + 1*val
// into a fused multiply-add (Apple clang does by default, and GCC on
// arm64) rounds it once, and libwebp then gives 27 at quality 2.25 and 14
// at 30.25, where an x86-64 build (whose baseline instruction set has no
// FMA) gives 26 and 15. The explicit conversions keep Go from fusing it
// too (it may on arm64, ppc64le, s390x and riscv64), so that the port
// gives x86-64 libwebp's results on every architecture.
func qualityToMaxDiff(quality float32) int {
	val := math.Pow(float64(quality)/100, 0.5)
	maxDiff := float64(31*(1-val)) + float64(1*val)
	return int(maxDiff + 0.5)
}

// minimizeChangeRect is MinimizeChangeRectangle: it shrinks r, a rectangle
// of the canvas, to the columns and then the rows where curr differs from
// prev, and returns the empty rectangle if nothing in r differs. lossless
// compares the pixels exactly (ComparePixelsLossless); otherwise two
// pixels differ unless pixelsAreSimilar with maxDiff
// (ComparePixelsLossy).
//
// libwebp drops the columns of r from the left while every pixel of the
// column compares equal, then from the right, then the rows from the top
// and the bottom, within the columns left. Since a column or a row
// compares equal exactly when each of its pixels does, that leaves the
// bounding box of the pixels of r that differ, which this function finds
// a row at a time, for the memory's sake: the first and the last rows
// with a difference, then in the rows between only the pixels outside
// the columns found so far.
func minimizeChangeRect(prev, curr canvasView, r animRect, lossless bool, maxDiff int) animRect {
	if r.empty() {
		return animRect{}
	}
	diff := lossyDiff
	if lossless {
		diff = losslessDiff
	}
	x0, x1 := r.x, r.x+r.w
	limit := maxDiff * 255
	top, left, right := -1, 0, 0
	for y := r.y; y < r.y+r.h; y++ {
		if f, l := diff(prev.row(y, x0, x1), curr.row(y, x0, x1), limit); f >= 0 {
			top, left, right = y, x0+f, x0+l
			break
		}
	}
	if top < 0 {
		return animRect{}
	}
	bottom := top
	for y := r.y + r.h - 1; y > top; y-- {
		if f, l := diff(prev.row(y, x0, x1), curr.row(y, x0, x1), limit); f >= 0 {
			bottom, left, right = y, min(left, x0+f), max(right, x0+l)
			break
		}
	}
	for y := top + 1; y < bottom; y++ {
		if left > x0 {
			if f, _ := diff(prev.row(y, x0, left), curr.row(y, x0, left), limit); f >= 0 {
				left = x0 + f
			}
		}
		if right < x1-1 {
			if _, l := diff(prev.row(y, right+1, x1), curr.row(y, right+1, x1), limit); l >= 0 {
				right += 1 + l
			}
		}
	}
	return animRect{x: left, y: top, w: right - left + 1, h: bottom - top + 1}
}

// losslessDiff returns the indices of the first and the last pixels that
// differ between the rows p and c, of the same length, or -1, -1 if they
// are equal.
func losslessDiff(p, c []byte, _ int) (first, last int) {
	if bytes.Equal(p, c) {
		return -1, -1
	}
	// The rows differ: find the first and the last differing words of 8
	// bytes (two pixels), then the pixel in them.
	n := len(p)
	i := 0
	for ; i+8 <= n; i += 8 {
		if x := binary.LittleEndian.Uint64(p[i:]) ^ binary.LittleEndian.Uint64(c[i:]); x != 0 {
			first = (i + bits.TrailingZeros64(x)/8) / 4
			break
		}
	}
	if i+8 > n {
		first = i / 4 // the odd pixel at the end
	}
	j := n - 8
	for ; j >= 0; j -= 8 {
		if x := binary.LittleEndian.Uint64(p[j:]) ^ binary.LittleEndian.Uint64(c[j:]); x != 0 {
			last = (j + 7 - bits.LeadingZeros64(x)/8) / 4
			return first, last
		}
	}
	return first, 0 // the odd pixel at the start
}

// lossyDiff is losslessDiff for the pixels that are not similar
// (pixelsAreSimilar with limit = 255*maxDiff, written out in its loops,
// which it does not inline).
func lossyDiff(p, c []byte, limit int) (first, last int) {
	c = c[:len(p)]
	first = -1
	for i := 0; i+4 <= len(p); i += 4 {
		s, d := p[i:i+4:i+4], c[i:i+4:i+4]
		a := int(d[3])
		if int(s[3]) != a || absDiff(s[0], d[0])*a > limit || absDiff(s[1], d[1])*a > limit || absDiff(s[2], d[2])*a > limit {
			first = i / 4
			break
		}
	}
	if first < 0 {
		return -1, -1
	}
	for i := len(p) - 4; i >= 0; i -= 4 {
		s, d := p[i:i+4:i+4], c[i:i+4:i+4]
		a := int(d[3])
		if int(s[3]) != a || absDiff(s[0], d[0])*a > limit || absDiff(s[1], d[1])*a > limit || absDiff(s[2], d[2])*a > limit {
			return first, i / 4
		}
	}
	return first, first // not reached: the pixel first differs
}

// pixelsAreSimilar is PixelsAreSimilar on two RGBA pixels, src of the
// previous canvas and dst of the current one: their alphas are equal and
// each color channel differs by at most maxDiff times 255 / alpha (limit
// is 255*maxDiff), so that any two colors under alpha 0 are similar.
func pixelsAreSimilar(src, dst []byte, limit int) bool {
	a := int(dst[3])
	return int(src[3]) == a &&
		absDiff(src[0], dst[0])*a <= limit &&
		absDiff(src[1], dst[1])*a <= limit &&
		absDiff(src[2], dst[2])*a <= limit
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// snapToEvenOffsets is SnapToEvenOffsets: an ANMF frame starts at even
// coordinates, so an odd offset moves one pixel up or left and the
// rectangle grows by as much, keeping its other edges.
func snapToEvenOffsets(r animRect) animRect {
	r.w += r.x & 1
	r.h += r.y & 1
	r.x &^= 1
	r.y &^= 1
	return r
}

// subRect is GetSubRect for a frame that is not a key frame (libwebp's
// default, and the only kind here): r minimized as minimizeChangeRect
// does, then snapped to even offsets. An empty rectangle stays empty (the
// frame is skipped), except on the first frame, which becomes the pixel
// at (0, 0).
func subRect(prev, curr canvasView, r animRect, lossless bool, maxDiff int, first bool) animRect {
	r = minimizeChangeRect(prev, curr, r, lossless, maxDiff)
	if r.empty() {
		if !first {
			return animRect{}
		}
		r = animRect{w: 1, h: 1}
	}
	return snapToEvenOffsets(r)
}

// changedRect is GetSubRects for the frame curr of a w x h canvas whose
// reference is prev, reduced to the rectangle of the codec in use: the
// lossless rectangle, searched from the whole canvas, is the frame's
// rectangle when lossless, and the start of the search of the lossy one,
// with the tolerance of quality, otherwise. interrupt, if not nil, is
// polled between the two searches (it returns true to stop, and
// changedRect then returns ok false).
func changedRect(prev, curr canvasView, w, h int, lossless bool, quality float32, first bool, interrupt func() bool) (r animRect, ok bool) {
	r = subRect(prev, curr, animRect{w: w, h: h}, true, 0, first)
	if lossless {
		return r, true
	}
	if interrupt != nil && interrupt() {
		return animRect{}, false
	}
	return subRect(prev, curr, r, false, qualityToMaxDiff(quality), first), true
}

// candidate is an encoding of a frame that AddFrame may keep: its
// rectangle and its payloads. libwebp codes up to four of them per frame
// (lossless or lossy, blended or not, with or without the dispose of the
// previous frame) and keeps the smallest (PickBestCandidate); this encoder
// codes one, but picks it the same way (pickBest), so that more can be
// added.
type candidate struct {
	rect     animRect
	lossless bool
	p        payload
}

// size returns the size of the candidate's file as libwebp measures it
// (the output of WebPEncode on the sub-frame, which PickBestCandidate
// compares): the RIFF header and the image chunk, after an extended
// header and the ALPH chunk if the frame is lossy with alpha.
func (c *candidate) size() int64 {
	padded := func(n int) int64 { return int64(n + n&1) }
	n := 12 + 8 + padded(len(c.p.image()))
	if c.p.alph != nil {
		n += 18 + 8 + padded(len(c.p.alph))
	}
	return n
}

// pickBest returns the index of the smallest of cands, the first one on a
// tie, as PickBestCandidate does (a strict <).
func pickBest(cands []candidate) int {
	best := 0
	for i := 1; i < len(cands); i++ {
		if cands[i].size() < cands[best].size() {
			best = i
		}
	}
	return best
}
