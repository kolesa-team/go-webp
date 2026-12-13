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

package resample

import (
	"encoding/hex"
	"hash/fnv"
	"testing"
)

// Rescales at the limits of libwebp's 32-bit fixed-point arithmetic,
// pinned to what libwebp 1.6.0's portable C rows give: testdata/wrapref.c
// prints the hashes ("wrapref c"), and the comments say where libwebp's
// NEON or SSE2 rows ("wrapref simd") give something else.
//
// When it shrinks vertically, libwebp adds up, for each destination
// sample, a value of about mean*X per source row (frow: X is the source
// width when shrinking horizontally, the destination width minus 1 when
// expanding) over the R source rows of the destination row, in a uint32
// (irow). Once mean*X*R reaches 2^32 the sum wraps, and the sample is the
// remainder scaled down, unrelated to the mean: at 255, from
// X*R >= 2^32/255 = 16843009.004, such as a 16384x1029 picture scaled to
// one row (16384*1028 still fits). A single row wraps alike once 255*X
// does. Below that, fxy_scale, the 32-bit reciprocal of X*R, loses up to 1
// on sums over 2^31. This package follows libwebp's C code there too:
// the outputs below are not the means of the inputs.
//
// When it enlarges vertically, libwebp scales every interpolated sample
// by fy_scale = 2^32/X in 32 bits (rescaler_utils.c:76): for X = 1, a
// source 1 pixel wide scaled to 1 or 2 pixels wide, that is 0, and every
// sample comes out 0. libwebp special-cases the same overflow of
// fxy_scale when it does not enlarge, but not this one; this package
// follows it (also golden.bin.gz records 18, 210 and 233).
//
// libwebp's NEON export rows (rescaler_neon.c) multiply in signed 32-bit
// lanes with half of each scale: they differ from the C rows on sums of
// 2^31 and more, and by 1 in rare cases on smaller ones. Its SSE2 import
// rows (rescaler_sse2.c) hold x_sub in 16 bits: they differ for
// destinations 65536 pixels wide and more, which dwebp never asks for.
// The NEON export rows leave the last dw*ch mod 8 bytes of each row to
// the C code, so part of a row can differ.

// wrapCase is a rescale of sw x sh pixels of ch channels to dw x dh, of
// rows made from pattern and seed as wrapref.c makes them.
type wrapCase struct {
	sw, sh, dw, dh, ch int
	pattern            int
	seed               uint32
	hash               uint64 // FNV-1a of every output byte, by "wrapref c"
	out                string // the output in hex, when at most 64 bytes
}

var wrapCases = []wrapCase{
	// NEON gives 7f for one 80 (row 4, byte 3).
	{2, 4096, 8, 9, 4, 2, 9, 0xdbe698979c286a0b, ""},
	// 65536 pixels wide: the SSE2 import truncates x_sub to 0.
	{65536, 1, 65536, 1, 4, 4, 0xff102030, 0xafcdef977d4a2325, ""},
	{65536, 2, 65536, 1, 4, 3, 11, 0x348b38157ae9ffd4, ""},
	// Random bytes: NEON gives 7f for the 80 at bytes 14 and 18.
	{24065, 19, 15, 1, 4, 1, 67, 0xa44a535ddb9cceca, "7f807f80808080807f8080807f8080807f7f808080808080807f808080807f7f807f7f80808080807f807f7f7f807f80807e7f807f80807f807f7f80"},
	// The largest sum that fits, 255*16384*1028 (NEON: 00), and the first
	// that wraps, 255*16384*1029: 00 where the mean is ff.
	{16384, 1028, 32, 1, 1, 0, 255, 0x9ac5e12119fd3f85, "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"},
	{16384, 1029, 32, 1, 1, 0, 255, 0x0c8210784d8af5a5, "0000000000000000000000000000000000000000000000000000000000000000"},
	// Sums over 2^31 that fit: fxy_scale gives fe for ff (NEON: ff).
	{16384, 600, 64, 1, 1, 0, 255, 0xd2015b4ff0c58425, "fefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefefe"},
	// fe as well (NEON: fe too, as it leaves the last dw*ch mod 8 bytes of
	// a row to the C code, here all 3).
	{5785, 5785, 3, 2, 1, 0, 255, 0x8edd8fa103b9e33d, "fefefefefefe"},
	// Expanding horizontally X is dw-1: 250..255 * 1000 * 17000 fits
	// (fc; NEON: 00 but for the last pixel), * 1100 * 17000 wraps (17).
	{2, 17000, 1001, 1, 1, 3, 5, 0xbb30d2ecc0566bbb, ""},
	{2, 17000, 1101, 1, 1, 3, 5, 0x9ac72d6579eb5f1a, ""},
	// The same with opaque black RGBA, as Scale enlarges a lossless
	// picture: the alpha sum wraps, 19 where it is ff (NEON: the same).
	{2, 17000, 1101, 1, 4, 4, 0xff000000, 0x335be6867a9eb34a, ""},
	// Opaque black RGBA (a lossless picture, premultiplied): alpha 11
	// where it is ff.
	{16384, 1100, 3, 1, 4, 4, 0xff000000, 0x61f52a75910c3762, "000000110000001100000011"},
	// Two destination rows of 1500 source rows each, of 250..255: 4d.
	{16384, 3000, 7, 2, 1, 3, 11, 0xf1208f119ba50053, "4d4d4d4d4d4d4d4d4d4d4d4d4d4d"},
	// A single row of 16843010 pixels of ff wraps on its own: 00.
	{16843010, 1, 3, 1, 1, 0, 255, 0xd94d12186c0f2fb7, "000000"},
	// A column 1 pixel wide enlarged vertically: fy_scale is 0, and so is
	// every sample, of random bytes here (NEON: the same).
	{1, 5, 1, 9, 1, 1, 7, 0xe604823a249029bf, "000000000000000000"},
}

// wrapRows is wrapref.c's row generator.
type wrapRows struct {
	rng     uint32
	pattern int
	seed    uint32
	ch      int
}

func (g *wrapRows) next() uint32 {
	g.rng ^= g.rng << 13
	g.rng ^= g.rng >> 17
	g.rng ^= g.rng << 5
	return g.rng
}

func (g *wrapRows) fill(row []byte) {
	for i := range row {
		switch g.pattern {
		case 0:
			row[i] = byte(g.seed)
		case 1:
			row[i] = byte(g.next() >> 24)
		case 2:
			row[i] = 0
			if g.next()>>31 != 0 {
				row[i] = 255
			}
		case 3:
			row[i] = byte(250 + (g.next()>>24)%6)
		default:
			row[i] = byte(g.seed >> (8 * (i % g.ch)))
		}
	}
}

// run rescales c's rows one at a time and returns the FNV-1a hash of the
// output and its first 64 bytes.
func (c wrapCase) run(t *testing.T) (uint64, []byte) {
	t.Helper()
	r, err := New(c.sw, c.sh, c.dw, c.dh, c.ch)
	if err != nil {
		t.Fatal(err)
	}
	g := wrapRows{rng: c.seed*2654435761 + 1, pattern: c.pattern, seed: c.seed, ch: c.ch}
	src, dst := make([]byte, c.sw*c.ch), make([]byte, c.dw*c.ch)
	h := fnv.New64a()
	var head []byte
	for y := 0; ; y++ {
		for r.HasPendingOutput() {
			r.ExportRow(dst)
			h.Write(dst)
			head = append(head, dst[:min(len(dst), 64-len(head))]...)
		}
		if y == c.sh {
			break
		}
		g.fill(src)
		r.ImportRow(src)
	}
	if !r.OutputDone() {
		t.Fatalf("%dx%d -> %dx%d: %d rows out of %d", c.sw, c.sh, c.dw, c.dh, r.DstY(), c.dh)
	}
	return h.Sum64(), head
}

// TestWrapLibwebpC checks wrapCases at every level of the kernels. In
// -short mode only those that cost under 4M samples run: wrapping takes
// more than 2^32/255 per channel.
func TestWrapLibwebpC(t *testing.T) {
	forEachLevel(t, func(t *testing.T) {
		for _, c := range wrapCases {
			if testing.Short() && max(c.sw, c.dw)*c.sh*c.ch > 4<<20 {
				continue
			}
			hash, head := c.run(t)
			if hash != c.hash || (c.out != "" && hex.EncodeToString(head) != c.out) {
				t.Errorf("%dx%d -> %dx%d, %d channels, pattern %d, seed %#x: hash %#016x, want %#016x\n got %x\nwant %s",
					c.sw, c.sh, c.dw, c.dh, c.ch, c.pattern, c.seed, hash, c.hash, head, c.out)
			}
		}
	})
}
