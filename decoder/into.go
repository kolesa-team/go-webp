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
	"image"
	"unsafe"
)

// DecodeInto decodes the picture like Decode, but into dst, so that a caller
// decoding many pictures can reuse one output buffer instead of allocating
// (and having the garbage collector reclaim) a new image per picture. It
// returns dst.
//
// dst is treated as raw memory: its previous Rect and Stride are ignored.
// For an output of w x h pixels (after cropping and scaling), when
// cap(dst.Pix) >= 4*w*h the pixels are written to dst.Pix[:4*w*h] without
// allocating or clearing anything (for an animated file whose first frame
// does not cover the canvas, the pixels around it are set to transparent
// black: the poster is the first frame on a transparent canvas); otherwise
// a new buffer is allocated.
// When dst.Pix (up to its capacity) shares memory with the data of
// NewDecoderBytes, only its bytes before data count, so that data is never
// written to. On
// success dst.Pix is set to that w x h image (keeping the capacity of a
// reused buffer), dst.Stride to 4*w and dst.Rect to (0, 0)-(w, h); crop,
// scale and flip options apply as for Decode. Do not pass a SubImage: its
// Pix starts at the sub-image origin, so the decoded pixels would overwrite
// the rest of the parent image.
//
// On error the dst fields are left unchanged, but the bytes of the memory
// dst.Pix refers to (up to its capacity) may have been partially
// overwritten.
//
// DecodeInto fails with an error that wraps a *LimitError, before allocating
// or writing pixels, when the area of the input (the frame of a still
// picture, the canvas of an animation) exceeds Options.Limits.MaxPixels,
// also when dst is large enough: the limit bounds the work, not only the
// memory. DecodeConfig still reports that size. For an animated file
// DecodeInto returns the poster, as Decode does.
//
// The returned image is dst itself: decoding into dst again overwrites it.
// dst must not be used by other goroutines during the call. A nil dst
// makes DecodeInto behave like Decode (a new image is allocated).
func (d *Decoder) DecodeInto(dst *image.NRGBA) (*image.NRGBA, error) {
	return d.decodeInto(call{dst: dst})
}

func (d *Decoder) decodeInto(c call) (*image.NRGBA, error) {
	dst := c.dst
	if dst != nil {
		if n := spare(dst.Pix, d.data); n < cap(dst.Pix) {
			// The decode reads data while it writes the pixels, and must
			// not overwrite the input of NewDecoderBytes: lend it only the
			// bytes of dst before data (a new buffer is allocated if they
			// are too few).
			c.dst = &image.NRGBA{Pix: dst.Pix[:0:n]}
		}
	}
	img, err := d.decode(c)
	if err != nil {
		return nil, &statusError{prefix: "cannot decode picture", err: err}
	}
	if dst == nil {
		return img, nil
	}
	if c.dst != dst && cap(c.dst.Pix) >= len(img.Pix) {
		// Written in place: keep the whole capacity of dst.Pix.
		img.Pix = dst.Pix[:len(img.Pix)]
	}
	dst.Pix, dst.Stride, dst.Rect = img.Pix, img.Stride, img.Rect
	return dst, nil
}

// spare returns how many bytes at the start of p, up to its capacity, can
// be written without writing to data: cap(p) if they do not share memory.
// Only NewDecoderBytes gives a Decoder memory that a caller can also pass
// to DecodeInto; NewDecoder decodes its own copy of the input.
func spare(p, data []byte) int {
	p = p[:cap(p)]
	if len(p) == 0 || len(data) == 0 {
		return len(p)
	}
	p0, p1 := uintptr(unsafe.Pointer(&p[0])), uintptr(unsafe.Pointer(&p[len(p)-1]))
	d0, d1 := uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&data[len(data)-1]))
	switch {
	case d1 < p0 || p1 < d0: // no overlap
		return len(p)
	case p0 < d0: // data starts inside p
		return int(d0 - p0)
	}
	return 0
}
