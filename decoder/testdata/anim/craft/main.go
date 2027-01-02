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

// Command craft writes the craft_* fixtures, byte-level mutations of
// animated WebP files for the edge cases of libwebp's demuxer, into the
// directory given as its argument. It reads mux_bg_then_fa.webp,
// mux_blend_over_opaque.webp, mux_keyframe_dispose.webp, spr_bg_lossy.webp
// and spr_clear_lossy.webp from that directory (gen.sh makes them first).
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
)

type chunk struct {
	tag  string
	off  int // offset of the chunk header
	size int // payload size
}

// chunks lists the chunks of d[start:end].
func chunks(d []byte, start, end int) []chunk {
	var cs []chunk
	for o := start; o+8 <= end; {
		sz := int(binary.LittleEndian.Uint32(d[o+4:]))
		cs = append(cs, chunk{string(d[o : o+4]), o, sz})
		o += 8 + sz + sz&1
	}
	return cs
}

// top lists the chunks after the RIFF header.
func top(d []byte) []chunk { return chunks(d, 12, len(d)) }

// anmf returns the n-th ANMF chunk (from 0).
func anmf(d []byte, n int) chunk {
	k := 0
	for _, c := range top(d) {
		if c.tag == "ANMF" {
			if k == n {
				return c
			}
			k++
		}
	}
	panic(fmt.Sprintf("no ANMF #%d", n))
}

// anmfChunks lists the chunks inside an ANMF payload, after its 16-byte
// frame header.
func anmfChunks(d []byte, a chunk) []chunk {
	return chunks(d, a.off+8+16, a.off+8+a.size)
}

func put24(b []byte, v int) { b[0], b[1], b[2] = byte(v), byte(v>>8), byte(v>>16) }

func fixRIFF(d []byte) []byte {
	binary.LittleEndian.PutUint32(d[4:], uint32(len(d)-8))
	return d
}

// insertInANMF inserts extra into the n-th ANMF at the offset that at picks
// from its sub-chunks and fixes the ANMF and RIFF sizes.
func insertInANMF(d []byte, n int, at func(sub []chunk) int, extra []byte) []byte {
	a := anmf(d, n)
	pos := at(anmfChunks(d, a))
	out := append([]byte{}, d[:pos]...)
	out = append(out, extra...)
	out = append(out, d[pos:]...)
	binary.LittleEndian.PutUint32(out[a.off+4:], uint32(a.size+len(extra)))
	return fixRIFF(out)
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: craft dir")
		os.Exit(2)
	}
	dir := os.Args[1]
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			fail(err)
		}
		return b
	}
	write := func(name string, d []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), d, 0o644); err != nil {
			fail(err)
		}
	}

	// The VP8L alpha hint cleared on a full-canvas, blended frame that is
	// not the first one: the frame is a keyframe and its real alpha shows.
	{
		d := read("mux_bg_then_fa.webp")
		sub := anmfChunks(d, anmf(d, 1))
		if sub[0].tag != "VP8L" {
			panic(sub[0].tag)
		}
		hdr := d[sub[0].off+8:]
		hdr[4] &^= 0x10 // bit 28 of the 32-bit word after the 0x2f signature
		write("craft_vp8l_alpha_hint_off.webp", d)
	}
	// The same hint cleared on a smaller, blended VP8L frame with real
	// alpha that is not a keyframe (frame 2, 20x16 at (10,8), over the
	// opaque frame 1): demux reports has_alpha 0, and libwebp blends the
	// frame all the same. A compositor that writes such a frame directly
	// because has_alpha is 0 gets this file wrong.
	{
		d := read("mux_blend_over_opaque.webp")
		sub := anmfChunks(d, anmf(d, 1))
		if sub[0].tag != "VP8L" {
			panic(sub[0].tag)
		}
		d[sub[0].off+8+4] &^= 0x10
		write("craft_vp8l_alpha_hint_off_sub.webp", d)
	}
	// A canvas narrower than a frame: demux rejects the file.
	{
		d := read("mux_blend_over_opaque.webp")
		vp8x := top(d)[0]
		w := 1 + (int(d[vp8x.off+12]) | int(d[vp8x.off+13])<<8 | int(d[vp8x.off+14])<<16)
		put24(d[vp8x.off+12:], w-1-2)
		write("craft_frame_exceeds_canvas.webp", d)
	}
	// ANMF width and height fields that disagree with the bitstream (demux
	// takes the bitstream's).
	{
		d := read("mux_blend_over_opaque.webp")
		a := anmf(d, 1) // a.webp, 20x16 at (10,8)
		put24(d[a.off+8+6:], 30-1)
		put24(d[a.off+8+9:], 4-1)
		write("craft_anmf_dims_mismatch.webp", d)
	}
	// An animation with ANIM and no ANMF.
	{
		d := read("mux_blend_over_opaque.webp")
		cs := top(d)
		out := append([]byte{}, d[:cs[2].off]...) // RIFF, VP8X, ANIM
		write("craft_zero_frames.webp", fixRIFF(out))
	}
	// ANMF without ANIM.
	{
		d := read("mux_blend_over_opaque.webp")
		cs := top(d)
		out := append([]byte{}, d[:cs[1].off]...)
		out = append(out, d[cs[2].off:]...)
		write("craft_no_anim_chunk.webp", fixRIFF(out))
	}
	// The animation flag of VP8X cleared, with ANIM and ANMF present.
	{
		d := read("mux_blend_over_opaque.webp")
		d[top(d)[0].off+8] &^= 0x02
		write("craft_anim_flag_off.webp", d)
	}
	// An unknown chunk inside an ANMF payload, after the bitstream.
	{
		d := read("mux_blend_over_opaque.webp")
		a := anmf(d, 1)
		end := a.off + 8 + a.size
		extra := []byte{'X', 'Y', 'Z', 'W', 2, 0, 0, 0, 0xab, 0xcd}
		out := append([]byte{}, d[:end]...)
		out = append(out, extra...)
		out = append(out, d[end:]...)
		binary.LittleEndian.PutUint32(out[a.off+4:], uint32(a.size+len(extra)))
		write("craft_unknown_in_anmf.webp", fixRIFF(out))
	}
	// Truncated: the last 10 bytes (of the last frame) dropped.
	{
		d := read("mux_blend_over_opaque.webp")
		write("craft_truncated.webp", d[:len(d)-10])
	}
	// A frame offset that pushes a frame over the canvas edge.
	{
		d := read("mux_blend_over_opaque.webp")
		a := anmf(d, 4)        // c.webp, 16x16 at (40,0)
		put24(d[a.off+8:], 25) // x = 50: 50+16 > 64
		write("craft_offset_exceeds_canvas.webp", d)
	}
	// ALPH, an unknown chunk, then VP8 inside the second ANMF: the frame
	// ends at the unknown chunk, without an image, and demux rejects it.
	{
		unk := []byte{'X', 'Y', 'Z', 'W', 2, 0, 0, 0, 1, 2}
		d := insertInANMF(read("spr_bg_lossy.webp"), 1, func(s []chunk) int { return s[1].off }, unk)
		write("craft_alph_unknown_vp8.webp", d)
	}
	// ALPH before VP8L inside the second ANMF: demux rejects it.
	{
		alph := []byte{'A', 'L', 'P', 'H', 2, 0, 0, 0, 0, 0}
		d := insertInANMF(read("mux_blend_over_opaque.webp"), 1, func(s []chunk) int { return s[0].off }, alph)
		write("craft_alph_vp8l.webp", d)
	}
	// The alpha flag of VP8X cleared on an animation whose frames have
	// ALPH: the ALPH data is still used.
	{
		d := read("spr_clear_lossy.webp")
		d[top(d)[0].off+8] &^= 0x10
		write("craft_vp8x_alpha_flag_off.webp", d)
	}
	// A VP8L frame whose data after its header is garbage: demux and
	// WebPAnimDecoderNew accept the file (they read only the header), and
	// WebPAnimDecoderGetNext fails on that frame. On frame 2 the first
	// frame (the poster) decodes; on frame 1 nothing does.
	write("craft_vp8l_garbage_frame1.webp", garbleVP8L(read("mux_keyframe_dispose.webp"), 0))
	write("craft_vp8l_garbage_frame2.webp", garbleVP8L(read("mux_blend_over_opaque.webp"), 1))
}

// garbleVP8L overwrites the VP8L data of the n-th ANMF with 0xff, after
// the 5-byte header (signature, size and flags) and 3 more bytes.
func garbleVP8L(d []byte, n int) []byte {
	sub := anmfChunks(d, anmf(d, n))
	if sub[0].tag != "VP8L" {
		panic(sub[0].tag)
	}
	start := sub[0].off + 8
	for i := start + 5 + 3; i < start+sub[0].size; i++ {
		d[i] = 0xff
	}
	return d
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "craft:", err)
	os.Exit(1)
}
