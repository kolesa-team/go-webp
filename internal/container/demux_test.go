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

package container

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// Bitstreams of 1×1 frames, from libwebp's src/mux/anim_encode.c:966-980
// (the frames WebPAnimEncoder adds to split a long duration): lossless,
// with the alpha hint set, and lossy with an uncompressed ALPH chunk.
var (
	dmxVP8L1 = []byte{0x2f, 0x00, 0x00, 0x00, 0x10, 0x88, 0x88, 0x08}
	dmxALPH1 = []byte{0x00, 0x00}
	dmxVP81  = []byte{
		0x30, 0x01, 0x00, 0x9d, 0x01, 0x2a, 0x01, 0x00, 0x01, 0x00, 0x02, 0x00,
		0x34, 0x25, 0xa4, 0x00, 0x03, 0x70, 0x00, 0xfe, 0xfb, 0xfd, 0x50, 0x00,
	}
)

// riffOf returns a RIFF file of chunks: the RIFF size covers them all.
func riffOf(chunks ...[]byte) []byte {
	b := []byte("RIFF\x00\x00\x00\x00WEBP")
	for _, c := range chunks {
		b = append(b, c...)
	}
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	return b
}

func le24Of(v int) []byte { return []byte{byte(v), byte(v >> 8), byte(v >> 16)} }

// vp8xOf returns a VP8X chunk of a w×h canvas.
func vp8xOf(flags byte, w, h int) []byte {
	p := append([]byte{flags, 0, 0, 0}, le24Of(w-1)...)
	return metaChunk("VP8X", append(p, le24Of(h-1)...))
}

// animOf returns an ANIM chunk.
func animOf(bg uint32, loop int) []byte {
	p := binary.LittleEndian.AppendUint32(nil, bg)
	return metaChunk("ANIM", binary.LittleEndian.AppendUint16(p, uint16(loop)))
}

// anmfHeaderOf returns the 16-byte ANMF frame header; x and y are even.
func anmfHeaderOf(x, y, w, h, dur int, bits byte) []byte {
	var p []byte
	for _, v := range []int{x / 2, y / 2, w - 1, h - 1, dur} {
		p = append(p, le24Of(v)...)
	}
	return append(p, bits)
}

// anmfOf returns an ANMF chunk holding sub.
func anmfOf(x, y, w, h, dur int, bits byte, sub ...[]byte) []byte {
	return metaChunk("ANMF", append(anmfHeaderOf(x, y, w, h, dur, bits), bytes.Join(sub, nil)...))
}

// anmfSized returns an ANMF chunk header of the given payload size and the
// frame header, without the chunks that follow.
func anmfSized(size uint32, x, y, w, h, dur int, bits byte) []byte {
	return append(binary.LittleEndian.AppendUint32([]byte("ANMF"), size), anmfHeaderOf(x, y, w, h, dur, bits)...)
}

// chunkSized returns a chunk header with the given size and the payload
// bytes that follow it, padding included if wanted.
func chunkSized(tag string, size uint32, payload ...byte) []byte {
	return append(binary.LittleEndian.AppendUint32([]byte(tag), size), payload...)
}

// vp8lOf returns a VP8L payload: the header of a w×h image and body.
func vp8lOf(w, h int, alpha bool, body ...byte) []byte {
	v := uint32(w-1) | uint32(h-1)<<14
	if alpha {
		v |= 1 << 28
	}
	return append(binary.LittleEndian.AppendUint32([]byte{vp8lMagicByte}, v), body...)
}

var (
	dmxL1 = metaChunk("VP8L", dmxVP8L1) // a lossless 1×1 frame
	dmxA1 = metaChunk("ALPH", dmxALPH1)
	dmxV1 = metaChunk("VP8 ", dmxVP81)
	dmxX4 = metaChunk("XXXX", []byte("unkn"))
)

// dmxAnim returns an animation on a 4×4 canvas with alpha, background
// 0xff00ff00 and loop count 0, of the chunks that follow ANIM.
func dmxAnim(chunks ...[]byte) []byte {
	return riffOf(append([][]byte{vp8xOf(alphaFlag|animationFlag, 4, 4), animOf(0xff00ff00, 0)}, chunks...)...)
}

// dmxF returns an ANMF of a lossless 1×1 frame at (x, y).
func dmxF(x, y int) []byte { return anmfOf(x, y, 1, 1, 100, 0, dmxL1) }

// dmxFL returns an ANMF of a lossy 1×1 frame with alpha at (0, 0).
func dmxFL() []byte { return anmfOf(0, 0, 1, 1, 50, 2, dmxA1, dmxV1) }

// bomb84 is the 84-byte file of the design (T1): a 65536×65535 canvas over
// one 1×1 lossless frame. libwebp 1.6.0 accepts it and allocates two
// canvases of 16 GiB in WebPAnimDecoderNew.
func bomb84() []byte {
	return riffOf(vp8xOf(animationFlag, 65536, 65535), animOf(0, 0), anmfOf(0, 0, 1, 1, 0, 0, dmxL1))
}

// demuxCase is a row of the verdict table: an input crafted after a rule
// of libwebp 1.6.0's demuxer (src/demux/demux.c) and what
// WebPAnimDecoderNew makes of it. TestInteropDemuxVerdicts checks the
// expectations against libwebp through anim_raw.
type demuxCase struct {
	name string
	data []byte
	// frames is the number of frames WebPDemux reports, -1 if
	// WebPAnimDecoderNew fails (in WebPGetFeatures or WebPDemux).
	frames int
	// drift says how libwebp's main branch (to be 1.7) changes the
	// verdict, from its sources, not run (main@ad9b751336, 2026-12-11).
	drift string
}

// demuxCases returns the verdict table.
func demuxCases() []demuxCase {
	basic := dmxAnim(dmxF(0, 0), dmxFL())
	l9 := metaChunk("VP8L", vp8lOf(1, 1, false, 1, 2, 3, 4)) // odd payload: 9 bytes
	still := func(flags byte, chunks ...[]byte) []byte {
		return riffOf(append([][]byte{vp8xOf(flags, 1, 1)}, chunks...)...)
	}
	badVP8 := bytes.Clone(dmxVP81)
	badVP8[3] = 0x9c // in the start code
	// A 5-byte ANIM chunk and its padding byte, 0x01.
	anim5 := chunkSized("ANIM", 5, 0x01, 0x02, 0x03, 0x04, 0x05, 0x01)
	swallowed := dmxF(2, 2)
	return []demuxCase{
		// The RIFF header and the end of the file.
		{name: "anim_basic", data: basic, frames: 2},
		{name: "anim_one_frame", data: dmxAnim(dmxF(0, 0)), frames: 1},
		{name: "riff_truncated", data: basic[:len(basic)-1], frames: -1},
		{name: "riff_short_header", data: basic[:19], frames: -1},
		{name: "bytes_after_riff", data: append(bytes.Clone(basic), "garbage!!"...), frames: 2},
		{name: "riff_tail_4_bytes", data: dmxAnim(dmxF(0, 0), []byte{0, 0, 0, 0}), frames: -1},
		{name: "riff_tail_empty_chunk", data: dmxAnim(dmxF(0, 0), metaChunk("XXXX", nil)), frames: 1},
		{name: "chunk_exceeds_riff", data: dmxAnim(dmxF(0, 0), chunkSized("XXXX", 100, 0, 0, 0, 0)), frames: -1},
		{name: "chunk_size_max", data: dmxAnim(dmxF(0, 0), chunkSized("XXXX", math.MaxUint32)), frames: -1},
		{name: "first_chunk_alph", data: riffOf(dmxA1, dmxV1), frames: -1},
		// WebPGetFeatures takes a raw bitstream after the RIFF header;
		// WebPDemux finds no known first chunk.
		{name: "first_chunk_raw_vp8l", data: riffOf(dmxVP8L1), frames: -1},
		// VP8X.
		{name: "vp8x_size_12", data: riffOf(metaChunk("VP8X", append(vp8xOf(0x12, 4, 4)[8:], 0, 0)), animOf(0, 0), dmxF(0, 0)), frames: -1},
		{name: "vp8x_reserved_01", data: riffOf(vp8xOf(0x13, 4, 4), animOf(0, 0), dmxF(0, 0)), frames: -1},
		{name: "vp8x_reserved_40", data: riffOf(vp8xOf(0x52, 4, 4), animOf(0, 0), dmxF(0, 0)), frames: -1},
		{name: "vp8x_reserved_80", data: riffOf(vp8xOf(0x92, 4, 4), animOf(0, 0), dmxF(0, 0)), frames: -1},
		{name: "vp8x_canvas_area_2_32", data: riffOf(vp8xOf(0x12, 65536, 65536), animOf(0, 0), dmxF(0, 0)), frames: -1},
		{name: "vp8x_only", data: riffOf(vp8xOf(0x12, 4, 4)), frames: -1},
		{name: "vp8x_twice", data: dmxAnim(dmxF(0, 0), vp8xOf(0x12, 4, 4)), frames: -1},
		{name: "zero_frames", data: dmxAnim(), frames: -1},
		{name: "anim_flag_off", data: riffOf(vp8xOf(alphaFlag, 4, 4), animOf(0, 0), dmxF(0, 0)), frames: -1},
		{name: "metadata_without_flags", data: dmxAnim(metaChunk("ICCP", []byte("icc")), dmxF(0, 0), metaChunk("EXIF", []byte("exif")), metaChunk("XMP ", []byte("xmp"))), frames: 1},
		{name: "metadata_out_of_order", data: riffOf(vp8xOf(0x12|iccpFlag|exifFlag, 4, 4), animOf(0, 0), metaChunk("EXIF", []byte("exif")), dmxF(0, 0), metaChunk("ICCP", []byte("icc"))), frames: 1},
		// ANIM.
		{name: "anim_5_bytes", data: riffOf(vp8xOf(0x12, 4, 4), anim5, dmxF(0, 0)), frames: 1},
		{name: "anim_4_bytes", data: riffOf(vp8xOf(0x12, 4, 4), chunkSized("ANIM", 4, 1, 2, 3, 4), dmxF(0, 0)), frames: -1},
		{name: "anim_8_bytes", data: riffOf(vp8xOf(0x12, 4, 4), metaChunk("ANIM", []byte{1, 2, 3, 4, 5, 6, 7, 8}), dmxF(0, 0)), frames: 1},
		{name: "anim_twice", data: riffOf(vp8xOf(0x12, 4, 4), animOf(0x11223344, 3), animOf(0x55667788, 7), dmxF(0, 0)), frames: 1},
		{name: "anim_after_frames", data: dmxAnim(dmxF(0, 0), animOf(0x55667788, 7)), frames: 1},
		{name: "anmf_before_anim", data: riffOf(vp8xOf(0x12, 4, 4), dmxF(0, 0), animOf(0, 0), dmxF(0, 0)), frames: -1},
		{name: "no_anim_chunk", data: riffOf(vp8xOf(0x12, 4, 4), dmxF(0, 0)), frames: -1},
		// Image chunks outside ANMF in an animation.
		{name: "top_level_vp8l", data: dmxAnim(dmxF(0, 0), dmxL1), frames: -1},
		{name: "top_level_alph", data: dmxAnim(dmxF(0, 0), dmxA1), frames: -1},
		{name: "top_level_image_no_anim", data: riffOf(vp8xOf(0x12, 1, 1), dmxL1), frames: -1},
		// ANMF.
		{name: "anmf_15_bytes", data: dmxAnim(dmxF(0, 0), metaChunk("ANMF", make([]byte, 15))), frames: -1},
		{name: "anmf_empty_mid", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0), dmxF(0, 0)), frames: 1,
			drift: "rejected: StoreFrame returns PARSE_ERROR for a frame without an image chunk (3f9e7e039e)"},
		{name: "anmf_empty_last", data: dmxAnim(dmxF(0, 0), anmfOf(0, 0, 1, 1, 100, 0)), frames: -1},
		{name: "anmf_unknown_only", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxX4), dmxF(0, 0)), frames: 1,
			drift: "rejected: StoreFrame returns PARSE_ERROR for a frame without an image chunk (3f9e7e039e)"},
		{name: "anmf_alph_only", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxA1), dmxF(0, 0)), frames: -1},
		{name: "anmf_alph_unknown_vp8", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxA1, dmxX4, dmxV1)), frames: -1},
		{name: "anmf_vp8_alph", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxV1, dmxA1)), frames: -1},
		{name: "anmf_alph_vp8l", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxA1, dmxL1)), frames: -1},
		{name: "anmf_two_alph", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxA1, dmxA1, dmxV1)), frames: -1},
		{name: "anmf_two_images", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxL1, dmxL1)), frames: -1},
		{name: "anmf_unknown_after_image", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxL1, dmxX4)), frames: 1},
		{name: "anmf_swallows_next", data: dmxAnim(append(anmfSized(uint32(anmfHeaderSize+len(dmxL1)+len(swallowed)), 0, 0, 1, 1, 100, 0),
			append(bytes.Clone(dmxL1), swallowed...)...)), frames: 2},
		{name: "anmf_overconsumed", data: dmxAnim(append(anmfSized(anmfHeaderSize+2, 0, 0, 1, 1, 100, 0), dmxL1...)), frames: -1},
		{name: "anmf_area_2_32", data: dmxAnim(anmfOf(0, 0, 65536, 65536, 100, 0, dmxL1)), frames: -1},
		{name: "anmf_size_mismatch", data: dmxAnim(anmfOf(0, 0, 2, 3, 100, 0, dmxL1)), frames: 1},
		{name: "anmf_reserved_bits", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0xfc, dmxL1)), frames: 1},
		{name: "anmf_dispose_no_blend", data: dmxAnim(anmfOf(2, 0, 1, 1, 0xffffff, 3, dmxL1)), frames: 1},
		{name: "frame_exceeds_canvas", data: dmxAnim(dmxF(4, 0)), frames: -1},
		{name: "frame_exceeds_canvas_y", data: dmxAnim(dmxF(0, 0), dmxF(2, 4)), frames: -1},
		{name: "frame_in_corner", data: riffOf(vp8xOf(0x12, 3, 3), animOf(0, 0), dmxF(2, 2)), frames: 1},
		{name: "frame_bad_vp8_header", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxA1, metaChunk("VP8 ", badVP8))), frames: -1},
		{name: "frame_vp8l_version", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, metaChunk("VP8L", []byte{0x2f, 0, 0, 0, 0x20}))), frames: -1},
		{name: "frame_vp8l_short", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, metaChunk("VP8L", []byte{0x2f, 0, 0}))), frames: -1},
		{name: "frame_vp8l_garbage", data: dmxAnim(anmfOf(0, 0, 3, 3, 100, 0, metaChunk("VP8L", vp8lOf(3, 3, true, 0xff, 0xff, 0xff)))), frames: 1},
		{name: "frame_odd_payload", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, l9), dmxF(2, 0)), frames: 2},
		{name: "frame_alpha_hint_off", data: dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, metaChunk("VP8L", vp8lOf(1, 1, false, 0x88, 0x88, 0x08)))), frames: 1},
		{name: "bomb_layout_small_canvas", data: riffOf(vp8xOf(animationFlag, 64, 64), animOf(0, 0), anmfOf(0, 0, 1, 1, 0, 0, dmxL1)), frames: 1},
		// Still images (§3.8 of the design).
		{name: "still_vp8l", data: riffOf(dmxL1), frames: 1},
		{name: "still_vp8", data: riffOf(dmxV1), frames: 1},
		{name: "still_vp8_tail_4_bytes", data: riffOf(dmxV1, []byte{0, 0, 0, 0}), frames: -1},
		{name: "still_vp8l_then_unknown", data: riffOf(dmxL1, dmxX4), frames: 1},
		{name: "still_vp8_then_alph", data: riffOf(dmxV1, dmxA1), frames: 1},
		{name: "still_vp8l_then_alph", data: riffOf(dmxL1, dmxA1), frames: 1},
		{name: "still_vp8l_then_vp8l", data: riffOf(dmxL1, dmxL1), frames: 1},
		{name: "still_vp8x_alph_vp8", data: still(alphaFlag, dmxA1, dmxV1), frames: 1},
		{name: "still_vp8x_vp8l_alpha_no_flag", data: still(0, dmxL1), frames: 1},
		{name: "still_vp8x_riff_ends_in_vp8x", data: append(riffOf(vp8xOf(0, 1, 1)[:8]), vp8xOf(0, 1, 1)[8:]...), frames: -1},
		{name: "still_vp8x_alph_no_flag", data: still(0, dmxA1, dmxV1), frames: 1},
		{name: "still_vp8x_anim_chunk", data: still(0, animOf(0, 0), dmxV1), frames: -1},
		{name: "still_vp8x_alph_vp8l", data: still(alphaFlag, dmxA1, dmxL1), frames: -1},
		{name: "still_vp8x_two_alph", data: still(alphaFlag, dmxA1, dmxA1, dmxV1), frames: -1},
		{name: "still_vp8x_alph_unknown_vp8", data: still(alphaFlag, dmxA1, dmxX4, dmxV1), frames: -1},
		{name: "still_vp8x_two_images", data: still(0, dmxV1, dmxV1), frames: -1},
		{name: "still_vp8x_vp8_then_alph", data: still(alphaFlag, dmxV1, dmxA1), frames: -1},
		{name: "still_vp8x_vp8_then_alph_no_flag", data: still(0, dmxV1, dmxA1), frames: 1},
		{name: "still_vp8x_canvas_mismatch", data: riffOf(vp8xOf(0, 2, 1), dmxV1), frames: -1},
		{name: "still_vp8x_anmf", data: still(0, animOf(0, 0), dmxF(0, 0)), frames: -1},
		{name: "raw_vp8l", data: append(bytes.Clone(dmxVP8L1), make([]byte, 12)...), frames: 1},
		{name: "raw_vp8l_19_bytes", data: append(bytes.Clone(dmxVP8L1), make([]byte, 11)...), frames: -1},
		{name: "raw_alph_vp8", data: append(bytes.Clone(dmxA1), dmxV1...), frames: 1},
	}
}

// TestDemuxVerdictTable checks Demux and DemuxFirst on the verdict table,
// whose expectations are libwebp's (TestInteropDemuxVerdicts), and against
// the reference model.
func TestDemuxVerdictTable(t *testing.T) {
	cases := demuxCases()
	if len(cases) < 44 {
		t.Fatalf("%d cases, the design asks for at least 44", len(cases))
	}
	names := map[string]bool{}
	for _, c := range cases {
		if names[c.name] {
			t.Fatalf("case %s twice", c.name)
		}
		names[c.name] = true
		t.Run(c.name, func(t *testing.T) {
			d, err := Demux(c.data, nil)
			got := d.FrameCount
			if err != nil {
				got = -1
			}
			if got != c.frames {
				t.Errorf("Demux: %d frames (%v), want %d", got, err, c.frames)
			}
			if err := checkDemux(c.data); err != nil {
				t.Error(err)
			}
		})
	}
}

// TestDemuxVerdictTableDetails checks the fields of a few rows of the
// verdict table that the frame count does not show.
func TestDemuxVerdictTableDetails(t *testing.T) {
	cases := map[string][]byte{}
	for _, c := range demuxCases() {
		cases[c.name] = c.data
	}
	demux := func(name string) Demuxed {
		t.Helper()
		d, err := Demux(cases[name], nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return d
	}
	if d := demux("anim_basic"); d.CanvasWidth != 4 || d.CanvasHeight != 4 || d.Flags != 0x12 || d.LoopCount != 0 || d.Background != 0xff00ff00 ||
		!d.HasAnimation() || d.Frames[1].Duration != 50 || !d.Frames[1].HasAlpha || d.Frames[1].Blend || !d.Frames[0].Blend {
		t.Errorf("anim_basic: %+v", d)
	}
	// The padding byte of a 5-byte ANIM chunk is the loop count's high byte.
	if d := demux("anim_5_bytes"); d.Background != 0x04030201 || d.LoopCount != 0x0105 {
		t.Errorf("anim_5_bytes: background %#x, loop %#x; want 0x4030201, 0x105", d.Background, d.LoopCount)
	}
	if d := demux("anim_twice"); d.Background != 0x11223344 || d.LoopCount != 3 {
		t.Errorf("anim_twice: background %#x, loop %d; want the first ANIM's", d.Background, d.LoopCount)
	}
	if d := demux("anmf_size_mismatch"); d.First.Width != 1 || d.First.Height != 1 {
		t.Errorf("anmf_size_mismatch: frame %dx%d, want the bitstream's 1x1", d.First.Width, d.First.Height)
	}
	if f := demux("anmf_dispose_no_blend").First; !f.DisposeBackground || f.Blend || f.X != 2 || f.Duration != 0xffffff {
		t.Errorf("anmf_dispose_no_blend: %+v", f)
	}
	if f := demux("frame_odd_payload").First; len(f.Fragment) != 8+10 || f.Fragment[len(f.Fragment)-1] != 0 {
		t.Errorf("frame_odd_payload: fragment of %d bytes, want 18, padding included", len(f.Fragment))
	}
	if f := demux("frame_alpha_hint_off").First; f.HasAlpha {
		t.Error("frame_alpha_hint_off: HasAlpha")
	}
	// A still image without the alpha flag drops its ALPH chunk.
	if d := demux("still_vp8x_alph_no_flag"); d.First.HasAlpha || !bytes.Equal(d.First.Fragment, dmxV1) {
		t.Errorf("still_vp8x_alph_no_flag: HasAlpha %v, fragment of %d bytes", d.First.HasAlpha, len(d.First.Fragment))
	}
	if d := demux("still_vp8x_alph_vp8"); !d.First.HasAlpha || len(d.First.Fragment) != len(dmxA1)+len(dmxV1) || d.LoopCount != 1 || d.Background != 0xffffffff {
		t.Errorf("still_vp8x_alph_vp8: %+v", d)
	}
	// The alpha hint of a VP8L frame does not set the VP8X alpha flag.
	if d := demux("still_vp8x_vp8l_alpha_no_flag"); d.Flags != 0 || !d.First.HasAlpha {
		t.Errorf("still_vp8x_vp8l_alpha_no_flag: flags %#x, HasAlpha %v", d.Flags, d.First.HasAlpha)
	}
	if d := demux("still_vp8l"); d.Flags != alphaFlag || d.CanvasWidth != 1 || !d.First.Blend || d.First.DisposeBackground {
		t.Errorf("still_vp8l: %+v", d)
	}
	// libwebp drops the ALPH chunk after the image of a simple file, and
	// the alpha it had.
	if d := demux("still_vp8_then_alph"); d.Flags != 0 || d.First.HasAlpha || !bytes.Equal(d.First.Fragment, dmxV1) {
		t.Errorf("still_vp8_then_alph: %+v", d)
	}
	// Even the alpha hint of a VP8L image goes with the ALPH chunk.
	if d := demux("still_vp8l_then_alph"); d.Flags != 0 || d.First.HasAlpha || !bytes.Equal(d.First.Fragment, dmxL1) {
		t.Errorf("still_vp8l_then_alph: %+v", d)
	}
	raw := cases["raw_alph_vp8"]
	if d := demux("raw_alph_vp8"); d.Flags != alphaFlag || unsafe.SliceData(d.First.Fragment) != unsafe.SliceData(raw) || len(d.First.Fragment) != len(raw) {
		t.Errorf("raw_alph_vp8: %+v", d)
	}
	if d := demux("bytes_after_riff"); d.FrameCount != 2 || &d.Frames[1].Fragment[len(d.Frames[1].Fragment)-1] != &cases["bytes_after_riff"][len(cases["anim_basic"])-1] {
		t.Errorf("bytes_after_riff: %+v", d)
	}
}

// demuxCount walks data as DemuxFirst does, without limits, and returns
// the walk: on error too, its canvas and the frames counted so far.
func demuxCount(data []byte) (demuxer, error) {
	var d demuxer
	err := d.run(data, nil)
	return d, err
}

// checkDemux runs Demux and DemuxFirst on data and reports the first way
// in which they differ from each other or from the reference model, or
// break an invariant.
func checkDemux(data []byte) error {
	table, terr := Demux(data, nil)
	first, ferr := DemuxFirst(data, nil)
	// The two modes agree.
	if (terr == nil) != (ferr == nil) || terr != nil && (terr.Error() != ferr.Error() || code(terr) != code(ferr)) {
		return fmt.Errorf("Demux: %v; DemuxFirst: %v", terr, ferr)
	}
	if terr != nil {
		var se *status.Error
		if !errors.As(terr, &se) || se.Code == utils.Vp8StatusOk {
			return fmt.Errorf("error without a status code: %v", terr)
		}
	}
	ref := refAnimDecoderNew(data)
	if (ref != nil) != (terr == nil) {
		return fmt.Errorf("Demux: %v; reference accepts: %v", terr, ref != nil)
	}
	if ref == nil {
		return nil
	}
	if table.Frames == nil || first.Frames != nil {
		return fmt.Errorf("Demux returned frames: %v; DemuxFirst: %v", table.Frames != nil, first.Frames != nil)
	}
	frames := table.Frames
	table.Frames = nil
	if !sameDemuxed(table, first) {
		return fmt.Errorf("Demux %+v, DemuxFirst %+v", table, first)
	}
	if table.CanvasWidth != ref.canvasWidth || table.CanvasHeight != ref.canvasHeight || uint32(table.Flags) != ref.flags ||
		table.LoopCount != ref.loopCount || table.Background != ref.bgcolor || table.FrameCount != len(ref.frames) || len(frames) != len(ref.frames) {
		return fmt.Errorf("Demux: canvas %dx%d flags %#x loop %d bg %#x frames %d (table %d); reference: canvas %dx%d flags %#x loop %d bg %#x frames %d",
			table.CanvasWidth, table.CanvasHeight, table.Flags, table.LoopCount, table.Background, table.FrameCount, len(frames),
			ref.canvasWidth, ref.canvasHeight, ref.flags, ref.loopCount, ref.bgcolor, len(ref.frames))
	}
	if !sameFrame(frames[0], first.First) {
		return fmt.Errorf("frame 1: table %+v, First %+v", frames[0], first.First)
	}
	isAnim := table.HasAnimation()
	riffEnd := uint64(len(data))
	if tagIs(data, "RIFF") {
		riffEnd = min(riffEnd, uint64(binary.LittleEndian.Uint32(data[4:]))+chunkHeaderSize)
	}
	for i, f := range frames {
		r := ref.frames[i]
		dispose, blend, alpha := 0, 1, 0
		if f.DisposeBackground {
			dispose = 1
		}
		if f.Blend {
			blend = 0
		}
		if f.HasAlpha {
			alpha = 1
		}
		off := uint64(uintptr(unsafe.Pointer(unsafe.SliceData(f.Fragment))) - uintptr(unsafe.Pointer(unsafe.SliceData(data))))
		if int(f.X) != r.x || int(f.Y) != r.y || int(f.Width) != r.w || int(f.Height) != r.h || int(f.Duration) != r.duration ||
			dispose != r.dispose || blend != r.blend || alpha != r.hasAlpha || r.complete != 1 || off != r.offset || uint64(len(f.Fragment)) != r.size {
			return fmt.Errorf("frame %d: %+v at %d; reference %+v", i+1, f, off, r)
		}
		if cap(f.Fragment) != len(f.Fragment) {
			return fmt.Errorf("frame %d: fragment of %d bytes with capacity %d", i+1, len(f.Fragment), cap(f.Fragment))
		}
		if off+uint64(len(f.Fragment)) > riffEnd {
			return fmt.Errorf("frame %d: fragment [%d, +%d) past the RIFF end %d", i+1, off, len(f.Fragment), riffEnd)
		}
		if f.Width < 1 || f.Height < 1 || f.X < 0 || f.Y < 0 {
			return fmt.Errorf("frame %d: %+v", i+1, f)
		}
		inside := int(f.X)+int(f.Width) <= table.CanvasWidth && int(f.Y)+int(f.Height) <= table.CanvasHeight
		exact := f.X == 0 && f.Y == 0 && int(f.Width) == table.CanvasWidth && int(f.Height) == table.CanvasHeight
		if !inside || !isAnim && !exact {
			return fmt.Errorf("frame %d: %dx%d at (%d, %d) on a %dx%d canvas", i+1, f.Width, f.Height, f.X, f.Y, table.CanvasWidth, table.CanvasHeight)
		}
		// The fragment's own features are the frame's.
		feat, err := GetFeatures(f.Fragment)
		if err != nil || int(feat.Width) != int(f.Width) || int(feat.Height) != int(f.Height) || isAnim && feat.HasAlpha != f.HasAlpha {
			return fmt.Errorf("frame %d: %+v; GetFeatures(fragment) = %+v, %v", i+1, f, feat, err)
		}
	}
	// A still image that Parse accepts too is the same image.
	if !isAnim {
		if img, err := Parse(data); err == nil {
			feat, _ := GetFeatures(frames[0].Fragment)
			if img.Width != int(frames[0].Width) || img.Height != int(frames[0].Height) || img.Format != feat.Format {
				return fmt.Errorf("still image: Parse %+v; frame %+v of format %v", img.Features, frames[0], feat.Format)
			}
		}
	}
	return nil
}

func sameFrame(a, b Frame) bool {
	return unsafe.SliceData(a.Fragment) == unsafe.SliceData(b.Fragment) && len(a.Fragment) == len(b.Fragment) &&
		cap(a.Fragment) == cap(b.Fragment) && a.X == b.X && a.Y == b.Y && a.Width == b.Width && a.Height == b.Height &&
		a.Duration == b.Duration && a.DisposeBackground == b.DisposeBackground && a.Blend == b.Blend && a.HasAlpha == b.HasAlpha
}

// sameDemuxed compares all but Frames.
func sameDemuxed(a, b Demuxed) bool {
	return a.CanvasWidth == b.CanvasWidth && a.CanvasHeight == b.CanvasHeight && a.Flags == b.Flags && a.LoopCount == b.LoopCount &&
		a.Background == b.Background && a.FrameCount == b.FrameCount && sameFrame(a.First, b.First)
}

// animFixtureDir holds the animated fixtures of the decoder and the
// manifest of what libwebp 1.6.0 makes of them.
const animFixtureDir = "../../decoder/testdata/anim"

// manifestFile is a record of animFixtureDir/manifest.txt.
type manifestFile struct {
	name   string
	size   int
	reject bool     // error -1
	header []string // the canvas line
	frames [][]string
}

// readAnimManifest reads the records of the manifest. It splits lines with
// strings.Fields, so that CRLF line ends do not matter.
func readAnimManifest(t *testing.T) []manifestFile {
	t.Helper()
	f, err := os.Open(filepath.Join(animFixtureDir, "manifest.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var files []manifestFile
	s := bufio.NewScanner(f)
	for s.Scan() {
		w := strings.Fields(s.Text())
		if len(w) == 0 || strings.HasPrefix(w[0], "#") {
			continue
		}
		if w[0] == "file" {
			if len(w) != 6 {
				t.Fatalf("manifest: %q", s.Text())
			}
			size, err := strconv.Atoi(w[3])
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, manifestFile{name: w[1], size: size})
			continue
		}
		if len(files) == 0 {
			t.Fatalf("manifest: %q before the first file", s.Text())
		}
		m := &files[len(files)-1]
		switch {
		case w[0] == "error" && len(w) == 2 && w[1] == "-1":
			m.reject = true
		case w[0] == "canvas":
			m.header = w
		case w[0] == "frame":
			m.frames = append(m.frames, w)
		}
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	return files
}

// TestDemuxManifest checks Demux on the animated fixtures against what
// libwebp 1.6.0 reports of them in the manifest: the verdict of
// WebPAnimDecoderNew ("error -1" when it fails), the canvas, loop count,
// background, frame count and flags, and each frame as the demuxer's
// iterator sees it, its fragment size included. The craft_* fixtures are
// rows of the verdict table too.
func TestDemuxManifest(t *testing.T) {
	files := readAnimManifest(t)
	if len(files) < 30 {
		t.Fatalf("%d files in the manifest, want the 30 of row 1.2 at least", len(files))
	}
	crafted := 0
	for _, m := range files {
		if strings.HasPrefix(m.name, "craft_") {
			crafted++
		}
		data, err := os.ReadFile(filepath.Join(animFixtureDir, m.name))
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != m.size {
			t.Fatalf("%s: %d bytes, the manifest says %d", m.name, len(data), m.size)
		}
		if err := checkDemux(data); err != nil {
			t.Errorf("%s: %v", m.name, err)
		}
		d, err := Demux(data, nil)
		if m.reject {
			if err == nil {
				t.Errorf("%s: accepted, libwebp rejects it", m.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v; libwebp accepts it", m.name, err)
			continue
		}
		header := fmt.Sprintf("canvas %d %d loop %d bgcolor 0x%08x frames %d flags 0x%x",
			d.CanvasWidth, d.CanvasHeight, d.LoopCount, d.Background, d.FrameCount, d.Flags)
		if want := strings.Join(m.header, " "); header != want {
			t.Errorf("%s: %s, want %s", m.name, header, want)
		}
		if len(m.frames) != len(d.Frames) {
			t.Errorf("%s: %d frames, the manifest lists %d", m.name, len(d.Frames), len(m.frames))
			continue
		}
		for i, f := range d.Frames {
			got := fmt.Sprintf("frame %d x %d y %d w %d h %d dur %d dispose %d blend %d alpha %d size %d",
				i+1, f.X, f.Y, f.Width, f.Height, f.Duration, b2i(f.DisposeBackground), b2i(f.Blend), b2i(f.HasAlpha), len(f.Fragment))
			if want := strings.Join(m.frames[i], " "); got != want {
				t.Errorf("%s: %s, want %s", m.name, got, want)
			}
		}
	}
	if crafted < 15 {
		t.Errorf("%d craft_* fixtures, want the 15 of row 1.2", crafted)
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// demuxInputs returns the inputs the reference checks run on: the verdict
// table, the animations that WriteAnimation refuses to remux
// (remuxRefusals), the fixtures of this package and the animated ones of
// the decoder.
func demuxInputs(t testing.TB) [][]byte {
	var inputs [][]byte
	for _, c := range demuxCases() {
		inputs = append(inputs, c.data)
	}
	for _, c := range remuxRefusals() {
		inputs = append(inputs, c.data)
	}
	for _, glob := range []string{"testdata/*.webp", filepath.Join(animFixtureDir, "*.webp")} {
		names, err := filepath.Glob(glob)
		if err != nil || len(names) == 0 {
			t.Fatalf("no fixtures in %s: %v", glob, err)
		}
		for _, name := range names {
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			inputs = append(inputs, b)
		}
	}
	return append(inputs, bomb84())
}

// TestDemuxMatchesReference runs checkDemux and checkRemux on every
// input, every truncation of it and every one-byte change of its first
// 128 bytes, and of its last 64.
func TestDemuxMatchesReference(t *testing.T) {
	n := 0
	for _, data := range demuxInputs(t) {
		check := func(b []byte) {
			n++
			if err := checkDemux(b); err != nil {
				t.Fatalf("%v\ninput: %x", err, b)
			}
			// With -short, mux∘demux is checked on one input in 8
			// (TestWriteAnimationRemux checks it on all the inputs).
			if testing.Short() && n%8 != 0 {
				return
			}
			if err := checkRemux(b); err != nil {
				t.Fatalf("%v\ninput: %x", err, b)
			}
		}
		check(data)
		step := 1
		if testing.Short() && len(data) > 2048 {
			step = 7
		}
		for i := 0; i < len(data); i += step {
			check(data[:i])
		}
		for off := range data {
			if off >= 128 && off < len(data)-64 {
				continue
			}
			for _, x := range []byte{0x01, 0x10, 0x80, 0xff} {
				m := bytes.Clone(data)
				m[off] ^= x
				check(m)
			}
		}
	}
	t.Logf("%d inputs", n)
}

// TestFrameSize checks that a frame of the table takes 48 bytes on 64-bit
// platforms (fewer on 32-bit ones): the table costs about as much as the
// input it describes, whose frames take 38 bytes at least.
func TestFrameSize(t *testing.T) {
	if s := unsafe.Sizeof(Frame{}); s > 48 || unsafe.Sizeof(uintptr(0)) == 4 && s > 36 {
		t.Errorf("Frame is %d bytes", s)
	}
}

// animOfN returns an animation of n lossless 1×1 frames on a 1×1 canvas.
func animOfN(n int) []byte {
	frame := dmxF(0, 0)
	chunks := make([][]byte, n)
	for i := range chunks {
		chunks[i] = frame
	}
	return riffOf(append([][]byte{vp8xOf(animationFlag, 1, 1), animOf(0, 0)}, chunks...)...)
}

// mixedFrames returns the ANMF chunks that animMixedN cycles through: a
// 1×1 frame of each kind the demuxer parses differently.
func mixedFrames() [][]byte {
	l9 := metaChunk("VP8L", vp8lOf(1, 1, false, 1, 2, 3, 4)) // odd payload: 9 bytes
	return [][]byte{
		dmxF(0, 0),                               // lossless
		dmxFL(),                                  // lossy with ALPH, no blend
		anmfOf(0, 0, 1, 1, 100, 0, dmxV1),        // lossy without alpha
		anmfOf(0, 0, 1, 1, 100, 0, l9),           // a padded image chunk
		anmfOf(0, 0, 1, 1, 100, 0, dmxL1, dmxX4), // an unknown chunk after the image
		anmfOf(0, 0, 1, 1, 100, 1, dmxA1, dmxV1), // dispose, blend
		anmfOf(0, 0, 1, 1, 100, 3, dmxL1),        // dispose, no blend
	}
}

// animMixedN returns an animation of n frames on a 1×1 canvas that cycles
// through mixedFrames, with chunks the demuxer walks and drops between
// them: an empty ANMF chunk, one with only an unknown chunk, and an
// unknown chunk.
func animMixedN(n int) []byte {
	kinds := mixedFrames()
	dropped := [][]byte{anmfOf(0, 0, 1, 1, 100, 0), anmfOf(0, 0, 1, 1, 100, 0, dmxX4), dmxX4}
	chunks := [][]byte{vp8xOf(alphaFlag|animationFlag, 1, 1), animOf(0, 0)}
	for i := range n {
		if i%4 == 1 {
			chunks = append(chunks, dropped...)
		}
		chunks = append(chunks, kinds[i%len(kinds)])
	}
	return riffOf(chunks...)
}

// TestDemuxFirstAllocs checks that DemuxFirst (the poster) allocates
// nothing, whatever the number and kind of frames, and that Demux
// allocates one table of exactly the frames.
func TestDemuxFirstAllocs(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector allocates")
	}
	lim := &DemuxLimits{MaxPixels: 1 << 28, MaxFrames: 1 << 20, MaxTotalPixels: 1 << 30, Interrupt: func() error { return nil }}
	for _, build := range []func(int) []byte{animOfN, animMixedN} {
		for _, n := range []int{1, 10, 1000, 100000} {
			data := build(n)
			if a := testing.AllocsPerRun(5, func() {
				if d, err := DemuxFirst(data, lim); err != nil || d.FrameCount != n {
					t.Fatalf("%d frames: %d, %v", n, d.FrameCount, err)
				}
			}); a != 0 {
				t.Errorf("DemuxFirst of %d frames: %v allocations, want 0", n, a)
			}
			var ms0, ms1 runtime.MemStats
			runtime.ReadMemStats(&ms0)
			d, err := Demux(data, lim)
			runtime.ReadMemStats(&ms1)
			if err != nil || len(d.Frames) != n || cap(d.Frames) != n {
				t.Fatalf("Demux of %d frames: %d (capacity %d), %v", n, len(d.Frames), cap(d.Frames), err)
			}
			if a := testing.AllocsPerRun(5, func() { _, _ = Demux(data, lim) }); a != 1 {
				t.Errorf("Demux of %d frames: %v allocations, want 1", n, a)
			}
			if got, want := ms1.TotalAlloc-ms0.TotalAlloc, uint64(n)*uint64(unsafe.Sizeof(Frame{})); got > want+16<<10 {
				t.Errorf("Demux of %d frames: %d bytes allocated, want about %d", n, got, want)
			}
		}
	}
}

// TestDemuxAllocsOnInputs checks the allocations of both modes on every
// input of demuxInputs that the demuxer accepts (verdict table, fixtures,
// animated fixtures, bomb): none for DemuxFirst, the table alone for
// Demux.
func TestDemuxAllocsOnInputs(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector allocates")
	}
	lim := &DemuxLimits{MaxPixels: math.MaxInt64, MaxFrames: math.MaxInt64, MaxTotalPixels: math.MaxInt64, Interrupt: func() error { return nil }}
	accepted := 0
	for i, data := range demuxInputs(t) {
		if _, err := DemuxFirst(data, nil); err != nil {
			continue
		}
		accepted++
		if a := testing.AllocsPerRun(3, func() { _, _ = DemuxFirst(data, lim) }); a != 0 {
			t.Errorf("input %d (%d bytes): DemuxFirst makes %v allocations, want 0", i, len(data), a)
		}
		if a := testing.AllocsPerRun(3, func() { _, _ = Demux(data, lim) }); a != 1 {
			t.Errorf("input %d (%d bytes): Demux makes %v allocations, want 1", i, len(data), a)
		}
	}
	t.Logf("%d accepted inputs", accepted)
	if accepted < 65 {
		t.Errorf("%d accepted inputs, want 65 at least: the 34 table rows, the fixtures libwebp accepts and the bomb", accepted)
	}
}

var errSentinel = errors.New("sentinel limit error")

// limitCall records a call of DemuxLimits.Exceeded.
type limitCall struct {
	l          Limit
	value, max int64
}

// sentinelLimits returns limits whose Exceeded records its call in *got
// and returns errSentinel.
func sentinelLimits(got *[]limitCall) *DemuxLimits {
	return &DemuxLimits{Exceeded: func(l Limit, value, max int64) error {
		*got = append(*got, limitCall{l, value, max})
		return errSentinel
	}}
}

// TestDemuxBomb checks the 84-byte file of the design (T1): with MaxPixels
// below its canvas, both modes fail with the limit, the exact area, before
// they allocate anything (and in well under 1 MB); without limits they
// accept it, as libwebp does, with no canvas allocated (the demuxer
// allocates none).
func TestDemuxBomb(t *testing.T) {
	data := bomb84()
	if len(data) != 84 {
		t.Fatalf("bomb of %d bytes, want 84", len(data))
	}
	const area = 65536 * 65535
	for _, mode := range []func([]byte, *DemuxLimits) (Demuxed, error){Demux, DemuxFirst} {
		var calls []limitCall
		lim := sentinelLimits(&calls)
		lim.MaxPixels = 1 << 28
		var ms0, ms1 runtime.MemStats
		runtime.ReadMemStats(&ms0)
		_, err := mode(data, lim)
		runtime.ReadMemStats(&ms1)
		if err != errSentinel || len(calls) != 1 || calls[0] != (limitCall{LimitPixels, area, 1 << 28}) {
			t.Fatalf("err %v, calls %v; want the sentinel from Exceeded(LimitPixels, %d, %d)", err, calls, int64(area), 1<<28)
		}
		if got := ms1.TotalAlloc - ms0.TotalAlloc; got >= 1<<20 {
			t.Errorf("%d bytes allocated before the limit, want < 1 MB", got)
		}
		quiet := &DemuxLimits{MaxPixels: 1 << 28, Exceeded: func(Limit, int64, int64) error { return errSentinel }}
		if a := testing.AllocsPerRun(10, func() { _, _ = mode(data, quiet) }); a != 0 && !raceEnabled {
			t.Errorf("%v allocations before the limit, want 0", a)
		}
		d, err := mode(data, nil)
		if err != nil || d.CanvasWidth != 65536 || d.CanvasHeight != 65535 || d.FrameCount != 1 || d.First.Width != 1 {
			t.Errorf("without limits: %+v, %v; want it accepted as libwebp does", d, err)
		}
		// With MaxPixels at the canvas area, the limit holds (bounds are
		// inclusive).
		if _, err := mode(data, &DemuxLimits{MaxPixels: area}); err != nil {
			t.Errorf("MaxPixels %d: %v", int64(area), err)
		}
	}
	// The default error is OUT_OF_MEMORY and names the limit.
	_, err := DemuxFirst(data, &DemuxLimits{MaxPixels: 1 << 28})
	if code(err) != utils.Vp8StatusOutOfMemory || !strings.Contains(err.Error(), "MaxPixels (4294901760 > 268435456)") {
		t.Errorf("default limit error %v", err)
	}
}

// TestDemuxPixelsFirst checks that MaxPixels comes before every check of
// the demuxer: an input whose features pass GetFeatures fails with the
// limit, whatever is wrong after its VP8X chunk, and an input that
// GetFeatures rejects fails with GetFeatures' error.
func TestDemuxPixelsFirst(t *testing.T) {
	big := func(chunks ...[]byte) []byte {
		return riffOf(append([][]byte{vp8xOf(animationFlag, 65536, 65535)}, chunks...)...)
	}
	full := bomb84()
	for name, data := range map[string][]byte{
		"truncated": full[:len(full)-1],
		"no frames": big(animOf(0, 0)),
		"vp8x only": big(),
		"reserved":  riffOf(vp8xOf(0xff, 65536, 65535), animOf(0, 0)),
		"no ANIM":   big(dmxF(0, 0)),
		"tail 4":    append(big(animOf(0, 0)), 0, 0, 0, 0),
		"bad frame": big(animOf(0, 0), anmfOf(0, 0, 1, 1, 0, 0, metaChunk("VP8L", []byte{0}))),
	} {
		var calls []limitCall
		lim := sentinelLimits(&calls)
		lim.MaxPixels = 1 << 28
		for _, mode := range []func([]byte, *DemuxLimits) (Demuxed, error){Demux, DemuxFirst} {
			if _, err := mode(data, lim); err != errSentinel {
				t.Errorf("%s: %v, want the MaxPixels limit", name, err)
			}
		}
		if _, err := Demux(data, nil); err == nil {
			t.Errorf("%s: accepted without limits", name)
		}
	}
	// GetFeatures fails first: a VP8X chunk of 12 bytes.
	data := riffOf(metaChunk("VP8X", append(vp8xOf(0x12, 65536, 65535)[8:], 0, 0)), animOf(0, 0), dmxF(0, 0))
	if _, err := Demux(data, &DemuxLimits{MaxPixels: 1}); err == nil || errors.Is(err, errSentinel) || code(err) != utils.Vp8StatusBitstreamError {
		t.Errorf("VP8X of 12 bytes: %v, want GetFeatures' error", err)
	}
}

// bigStill is a still image or raw bitstream larger than 2^28 pixels, or
// about that large.
type bigStill struct {
	name   string
	data   []byte
	w, h   int64
	accept bool // by the demuxer without limits
}

// bigStills returns an input of each kind that GetFeatures accepts but a
// VP8X animation: raw bitstreams, simple and VP8X stills, and a still that
// ends after its VP8X chunk (30 bytes), which the demuxer rejects.
func bigStills() []bigStill {
	vp8l := vp8lOf(16384, 16384, false, make([]byte, 31)...) // 36 bytes
	vp8 := bytes.Clone(dmxVP81)
	copy(vp8[6:], []byte{0xff, 0x3f, 0xff, 0x3f}) // 16383×16383
	return []bigStill{
		{"raw VP8L", vp8l, 16384, 16384, true},
		{"raw VP8", vp8, 16383, 16383, true},
		{"simple VP8L", riffOf(metaChunk("VP8L", vp8l)), 16384, 16384, true},
		{"simple VP8", riffOf(metaChunk("VP8 ", vp8)), 16383, 16383, true},
		{"VP8X still", riffOf(vp8xOf(0, 16384, 16384), metaChunk("VP8L", vp8l)), 16384, 16384, true},
		{"VP8X only", riffOf(vp8xOf(0, 65536, 65535)), 65536, 65535, false},
	}
}

// TestDemuxPixelsStill checks that MaxPixels holds, on the area that
// GetFeatures reports, for every kind of input it accepts, not only VP8X
// animations (bigStills).
func TestDemuxPixelsStill(t *testing.T) {
	for _, tt := range bigStills() {
		area := tt.w * tt.h
		for _, mode := range []func([]byte, *DemuxLimits) (Demuxed, error){Demux, DemuxFirst} {
			var calls []limitCall
			lim := sentinelLimits(&calls)
			lim.MaxPixels = area - 1
			if _, err := mode(tt.data, lim); err != errSentinel || len(calls) != 1 || calls[0] != (limitCall{LimitPixels, area, area - 1}) {
				t.Errorf("%s: %v, calls %v; want Exceeded(LimitPixels, %d, %d)", tt.name, err, calls, area, area-1)
			}
			lim.MaxPixels = area
			d, err := mode(tt.data, lim)
			if (err == nil) != tt.accept || len(calls) != 1 || tt.accept && int64(d.CanvasWidth)*int64(d.CanvasHeight) != area {
				t.Errorf("%s with MaxPixels at its area: %+v, %v, calls %v", tt.name, d, err, calls)
			}
		}
	}
	// The 30-byte file of the design, which Parse rejects with
	// NOT_ENOUGH_DATA, unlike the demuxer under MaxPixels.
	if d := riffOf(vp8xOf(0, 65536, 65535)); len(d) != 30 {
		t.Errorf("VP8X only: %d bytes, want 30", len(d))
	} else if _, err := Parse(d); code(err) != utils.Vp8StatusNotEnoughData {
		t.Errorf("Parse of VP8X only: %v, want NOT_ENOUGH_DATA", err)
	}
}

// TestDemuxErrorCodes checks the codes of the demuxer's errors, and the
// messages of those that the verdict alone does not tell apart.
func TestDemuxErrorCodes(t *testing.T) {
	basic := dmxAnim(dmxF(0, 0))
	noImage := "demux: frame without an image"
	alphaAfter := "demux: ALPH chunk after the image chunk"
	for _, tt := range []struct {
		name string
		data []byte
		code utils.VP8StatusCode
		msg  string // the end of the error's text, if not empty
	}{
		{"empty", nil, utils.Vp8StatusNotEnoughData, ""},
		{"truncated", basic[:len(basic)-1], utils.Vp8StatusNotEnoughData, ""},
		{"raw shorter than 20 bytes", append(bytes.Clone(dmxVP8L1), make([]byte, 4)...), utils.Vp8StatusNotEnoughData, ""},
		{"no frames", dmxAnim(), utils.Vp8StatusBitstreamError, "demux: no frames"},
		{"tail", dmxAnim(dmxF(0, 0), []byte{0, 0}), utils.Vp8StatusBitstreamError, ""},
		{"bad frame", dmxAnim(anmfOf(0, 0, 1, 1, 0, 0, metaChunk("VP8L", []byte{0x2f, 0}))), utils.Vp8StatusBitstreamError, ""},
		// A frame with an ALPH chunk and no image chunk is incomplete
		// (libwebp's !complete), whatever the size its ANMF chunk gives.
		{"ANMF with ALPH only", dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxA1), dmxF(0, 0)), utils.Vp8StatusBitstreamError, noImage},
		{"ANMF with ALPH, unknown, VP8", dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxA1, dmxX4, dmxV1)), utils.Vp8StatusBitstreamError, noImage},
		{"still with ALPH, unknown, VP8", riffOf(vp8xOf(alphaFlag, 1, 1), dmxA1, dmxX4, dmxV1), utils.Vp8StatusBitstreamError, noImage},
		{"ANMF with VP8, ALPH", dmxAnim(anmfOf(0, 0, 1, 1, 100, 0, dmxV1, dmxA1)), utils.Vp8StatusBitstreamError, alphaAfter},
		{"still with VP8, ALPH", riffOf(vp8xOf(alphaFlag, 1, 1), dmxV1, dmxA1), utils.Vp8StatusBitstreamError, alphaAfter},
	} {
		for _, mode := range []func([]byte, *DemuxLimits) (Demuxed, error){Demux, DemuxFirst} {
			if _, err := mode(tt.data, nil); code(err) != tt.code || tt.msg != "" && !strings.HasSuffix(err.Error(), tt.msg) {
				t.Errorf("%s: %v, want %v %q", tt.name, err, tt.code, tt.msg)
			}
		}
	}
}

// expectLimited returns what the demuxer must return for data under lim
// (MaxPixels unset), given its walk without limits: the limit exceeded
// first by the frames counted up to the end, or up to the first error in
// the structure, with their exact count; else the result without limits.
func expectLimited(d demuxer, lim *DemuxLimits) (l Limit, value, bound int64) {
	n := int64(d.frames)
	cost := max(int64(d.canvasW)*int64(d.canvasH), lim.OutputPixels)
	framesAt, totalAt := int64(math.MaxInt64), int64(math.MaxInt64)
	if lim.MaxFrames > 0 {
		framesAt = lim.MaxFrames + 1
	}
	if lim.MaxTotalPixels > 0 && cost > 0 {
		totalAt = lim.MaxTotalPixels/cost + 1
	}
	switch {
	case framesAt <= totalAt && n >= framesAt:
		return LimitFrames, n, lim.MaxFrames
	case totalAt < framesAt && n >= totalAt:
		return LimitTotalPixels, mulSat(n, cost), lim.MaxTotalPixels
	}
	return 0, 0, 0
}

// checkDemuxLimits checks Demux and DemuxFirst on data under the limits:
// MaxPixels exceeded by GetFeatures' area, if GetFeatures accepts data,
// whatever follows; else MaxFrames and MaxTotalPixels as expectLimited
// says.
func checkDemuxLimits(data []byte, maxPixels, maxFrames, maxTotal, output int64) error {
	d, _ := demuxCount(data)
	feat, ferr := GetFeatures(data)
	area := int64(feat.Width) * int64(feat.Height)
	for _, mode := range []func([]byte, *DemuxLimits) (Demuxed, error){Demux, DemuxFirst} {
		var calls []limitCall
		lim := sentinelLimits(&calls)
		lim.MaxPixels, lim.MaxFrames, lim.MaxTotalPixels, lim.OutputPixels = maxPixels, maxFrames, maxTotal, output
		got, err := mode(data, lim)
		l, value, bound := expectLimited(d, lim)
		if ferr == nil && maxPixels > 0 && area > maxPixels {
			l, value, bound = LimitPixels, area, maxPixels
		}
		if l != 0 {
			if err != errSentinel || len(calls) != 1 || calls[0] != (limitCall{l, value, bound}) {
				return fmt.Errorf("limits %d/%d/%d/%d: %v, calls %v; want %v (%d > %d)", maxPixels, maxFrames, maxTotal, output, err, calls, l, value, bound)
			}
			continue
		}
		want, werr := mode(data, nil)
		if len(calls) != 0 || (err == nil) != (werr == nil) || err != nil && err.Error() != werr.Error() ||
			err == nil && (!sameDemuxed(got, want) || len(got.Frames) != len(want.Frames)) {
			return fmt.Errorf("limits %d/%d/%d/%d: %+v, %v (calls %v); without limits: %+v, %v", maxPixels, maxFrames, maxTotal, output, got, err, calls, want, werr)
		}
	}
	return nil
}

// TestDemuxLimits checks MaxFrames and MaxTotalPixels: exceeded by frame
// N+1, an exact value from counting every frame, the limit exceeded first
// when both are, and the count up to the first error in the structure.
func TestDemuxLimits(t *testing.T) {
	ten := animOfN(10)
	broken := dmxAnim(dmxF(0, 0), dmxF(2, 0), dmxF(0, 2), dmxF(4, 4)) // frame 4 is outside the canvas
	for _, tt := range []struct {
		data                       []byte
		maxFrames, maxTotal, outPx int64
		l                          Limit
		value                      int64
	}{
		{ten, 10, 0, 0, 0, 0},
		{ten, 9, 0, 0, LimitFrames, 10},
		{ten, 1, 0, 0, LimitFrames, 10},
		{ten, 0, 10, 0, 0, 0},
		{ten, 0, 9, 0, LimitTotalPixels, 10},
		{ten, 0, 40, 4, 0, 0},
		{ten, 0, 39, 4, LimitTotalPixels, 40},
		{ten, 5, 3, 0, LimitTotalPixels, 10}, // total exceeded by frame 4, frames by 6
		{ten, 3, 5, 0, LimitFrames, 10},      // frames exceeded by 4, total by 6
		{ten, 4, 4, 0, LimitFrames, 10},      // both by frame 5
		{broken, 2, 0, 0, LimitFrames, 3},    // the count up to the error
		{broken, 3, 0, 0, 0, 0},              // the error, as without limits
		{broken, 0, 16*3 - 1, 0, LimitTotalPixels, 16 * 3},
		// Still images: one frame of the canvas, or of the output.
		{riffOf(dmxL1), 1, 0, 0, 0, 0},
		{riffOf(dmxL1), 0, 9, 10, LimitTotalPixels, 10},
		{riffOf(vp8xOf(alphaFlag, 1, 1), dmxA1, dmxV1), 0, 9, 10, LimitTotalPixels, 10},
		{append(bytes.Clone(dmxVP8L1), make([]byte, 12)...), 0, 9, 10, LimitTotalPixels, 10},
		{append(bytes.Clone(dmxVP8L1), make([]byte, 12)...), 0, 10, 10, 0, 0},
	} {
		if err := checkDemuxLimits(tt.data, 0, tt.maxFrames, tt.maxTotal, tt.outPx); err != nil {
			t.Error(err)
		}
		var calls []limitCall
		lim := sentinelLimits(&calls)
		lim.MaxFrames, lim.MaxTotalPixels, lim.OutputPixels = tt.maxFrames, tt.maxTotal, tt.outPx
		_, err := DemuxFirst(tt.data, lim)
		if tt.l == 0 {
			if len(calls) != 0 {
				t.Errorf("limits %d/%d/%d: calls %v", tt.maxFrames, tt.maxTotal, tt.outPx, calls)
			}
			continue
		}
		if err != errSentinel || len(calls) != 1 || calls[0].l != tt.l || calls[0].value != tt.value {
			t.Errorf("limits %d/%d/%d: %v, calls %v; want %v with value %d", tt.maxFrames, tt.maxTotal, tt.outPx, err, calls, tt.l, tt.value)
		}
	}
	if _, err := DemuxFirst(broken, nil); err == nil {
		t.Fatal("broken animation accepted")
	}
	// The default error.
	_, err := Demux(ten, &DemuxLimits{MaxFrames: 2})
	if code(err) != utils.Vp8StatusOutOfMemory || !strings.Contains(err.Error(), "MaxFrames (10 > 2)") {
		t.Errorf("default MaxFrames error: %v", err)
	}
	_, err = Demux(ten, &DemuxLimits{MaxTotalPixels: 2, OutputPixels: 1 << 62})
	if code(err) != utils.Vp8StatusOutOfMemory || !strings.Contains(err.Error(), "MaxTotalPixels (9223372036854775807 > 2)") {
		t.Errorf("default MaxTotalPixels error (saturated): %v", err)
	}
	if s := Limit(9).String(); s != "Limit(9)" {
		t.Errorf("Limit(9).String() = %q", s)
	}
}

// TestDemuxExceededNil checks that an Exceeded hook that returns nil does
// not turn an exceeded limit into success: the demuxer returns its
// default error then, and Demux allocates no table.
func TestDemuxExceededNil(t *testing.T) {
	const n = 10000
	many := animMixedN(n)
	for _, tt := range []struct {
		name string
		data []byte
		lim  DemuxLimits
		msg  string
	}{
		{"MaxPixels", bomb84(), DemuxLimits{MaxPixels: 1 << 28}, "MaxPixels (4294901760 > 268435456)"},
		{"MaxFrames", many, DemuxLimits{MaxFrames: 5}, "MaxFrames (10000 > 5)"},
		{"MaxTotalPixels", many, DemuxLimits{MaxTotalPixels: 5}, "MaxTotalPixels (10000 > 5)"},
	} {
		for _, mode := range []func([]byte, *DemuxLimits) (Demuxed, error){Demux, DemuxFirst} {
			var calls []limitCall
			lim := tt.lim
			lim.Exceeded = func(l Limit, value, max int64) error {
				calls = append(calls, limitCall{l, value, max})
				return nil
			}
			var ms0, ms1 runtime.MemStats
			runtime.ReadMemStats(&ms0)
			d, err := mode(tt.data, &lim)
			runtime.ReadMemStats(&ms1)
			if code(err) != utils.Vp8StatusOutOfMemory || !strings.Contains(err.Error(), tt.msg) || len(calls) != 1 ||
				d.Frames != nil || d.FrameCount != 0 {
				t.Errorf("%s with a nil Exceeded error: %v (calls %v, %d frames); want the default error", tt.name, err, calls, d.FrameCount)
			}
			if got := ms1.TotalAlloc - ms0.TotalAlloc; !raceEnabled && got > 16<<10 {
				t.Errorf("%s with a nil Exceeded error: %d bytes allocated, want no table (%d bytes)", tt.name, got, n*unsafe.Sizeof(Frame{}))
			}
		}
	}
}

// TestDemuxLimitsBeforeTable checks that a limit exceeded in Demux is
// reported before the table is allocated, and that the frames past it
// are only counted: the allocations do not grow with the frames, of any
// kind (animOfN, animMixedN).
func TestDemuxLimitsBeforeTable(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector allocates")
	}
	for _, build := range []func(int) []byte{animOfN, animMixedN} {
		for _, n := range []int{10, 10000, 100000} {
			data := build(n)
			for _, lim := range []*DemuxLimits{
				{MaxFrames: 5, Exceeded: func(Limit, int64, int64) error { return errSentinel }},
				{MaxTotalPixels: 5, Exceeded: func(Limit, int64, int64) error { return errSentinel }},
			} {
				if a := testing.AllocsPerRun(5, func() {
					if _, err := Demux(data, lim); err != errSentinel {
						t.Fatalf("%d frames: %v", n, err)
					}
				}); a != 0 {
					t.Errorf("%d frames over MaxFrames %d or MaxTotalPixels %d: %v allocations, want 0", n, lim.MaxFrames, lim.MaxTotalPixels, a)
				}
			}
		}
	}
}

// TestDemuxInterrupt checks that Interrupt is called every 1024 ANMF
// chunks and that its error stops the demuxer as it is, past an exceeded
// limit too.
func TestDemuxInterrupt(t *testing.T) {
	data := animOfN(3000)
	calls := 0
	lim := &DemuxLimits{Interrupt: func() error { calls++; return nil }}
	if _, err := DemuxFirst(data, lim); err != nil || calls != 2 {
		t.Errorf("DemuxFirst: %v, %d calls, want 2", err, calls)
	}
	calls = 0
	if d, err := Demux(data, lim); err != nil || calls != 4 || len(d.Frames) != 3000 {
		t.Errorf("Demux: %v, %d calls, want 2 per walk", err, calls)
	}
	stop := errors.New("stop")
	calls = 0
	lim = &DemuxLimits{MaxFrames: 1, Interrupt: func() error {
		if calls++; calls == 2 {
			return stop
		}
		return nil
	}}
	for _, mode := range []func([]byte, *DemuxLimits) (Demuxed, error){Demux, DemuxFirst} {
		calls = 0
		if _, err := mode(data, lim); err != stop || calls != 2 {
			t.Errorf("%v after %d calls, want the Interrupt error after 2", err, calls)
		}
	}
	// Few frames: no call.
	calls = 0
	if _, err := Demux(animOfN(1023), &DemuxLimits{Interrupt: func() error { calls++; return stop }}); err != nil || calls != 0 {
		t.Errorf("1023 frames: %v, %d calls", err, calls)
	}
	// Interrupt counts the ANMF chunks walked, not the frames: 2048 empty
	// ANMF chunks, which are dropped, and one frame make two calls a walk.
	chunks := [][]byte{vp8xOf(animationFlag, 1, 1), animOf(0, 0)}
	for range 2048 {
		chunks = append(chunks, anmfOf(0, 0, 1, 1, 0, 0))
	}
	sparse := riffOf(append(chunks, dmxF(0, 0))...)
	calls = 0
	lim = &DemuxLimits{Interrupt: func() error { calls++; return nil }}
	if d, err := DemuxFirst(sparse, lim); err != nil || calls != 2 || d.FrameCount != 1 {
		t.Errorf("DemuxFirst of 2048 empty ANMF chunks and a frame: %v, %d frames, %d calls, want 2", err, d.FrameCount, calls)
	}
	calls = 0
	if d, err := Demux(sparse, lim); err != nil || calls != 4 || len(d.Frames) != 1 {
		t.Errorf("Demux of 2048 empty ANMF chunks and a frame: %v, %d frames, %d calls, want 4", err, len(d.Frames), calls)
	}
	lim = &DemuxLimits{Interrupt: func() error {
		if calls++; calls == 2 {
			return stop
		}
		return nil
	}}
	for _, mode := range []func([]byte, *DemuxLimits) (Demuxed, error){Demux, DemuxFirst} {
		calls = 0
		if _, err := mode(sparse, lim); err != stop || calls != 2 {
			t.Errorf("2048 empty ANMF chunks: %v after %d calls, want the Interrupt error after 2", err, calls)
		}
	}
}

// TestDemuxChangedInput checks that Demux fails, rather than returns a
// result that its first walk did not check, if the input changes between
// its two walks (which the callers' contracts forbid): a table that the
// first walk did not count or that grows past it, or a canvas or flags
// that the limits did not see.
func TestDemuxChangedInput(t *testing.T) {
	frame := len(dmxF(0, 0))
	moveRIFFEnd := func(delta int) func([]byte) {
		return func(data []byte) {
			binary.LittleEndian.PutUint32(data[4:], uint32(int(binary.LittleEndian.Uint32(data[4:]))+delta))
		}
	}
	vp8xTo := func(flags byte, w, h int) func([]byte) {
		return func(data []byte) { copy(data[riffHeaderSize:], vp8xOf(flags, w, h)) }
	}
	for _, tt := range []struct {
		name   string
		extra  []byte // past the RIFF end, for the change to bring in
		change func(data []byte)
	}{
		{"one frame fewer", nil, moveRIFFEnd(-frame)},
		{"one frame more", dmxF(0, 0), moveRIFFEnd(frame)},
		// 2048 frames on 65536×65535 break both MaxPixels and
		// MaxTotalPixels, which the first walk checked on 1×1.
		{"larger canvas", nil, vp8xTo(animationFlag, 65536, 65535)},
		{"wider canvas", nil, vp8xTo(animationFlag, 2, 1)},
		{"taller canvas", nil, vp8xTo(animationFlag, 1, 2)},
		{"other flags", nil, vp8xTo(animationFlag|iccpFlag, 1, 1)},
	} {
		data := append(animOfN(2048), tt.extra...)
		calls, exceeded := 0, 0
		lim := &DemuxLimits{
			MaxPixels:      1 << 28,
			MaxTotalPixels: 1 << 30,
			Exceeded:       func(Limit, int64, int64) error { exceeded++; return errSentinel },
			Interrupt: func() error {
				if calls++; calls == 2 {
					// Between the walks: Interrupt runs after the
					// ANMF chunk 1024 of each walk.
					tt.change(data)
				}
				return nil
			},
		}
		var ms0, ms1 runtime.MemStats
		runtime.ReadMemStats(&ms0)
		d, err := Demux(data, lim)
		runtime.ReadMemStats(&ms1)
		if code(err) != utils.Vp8StatusBitstreamError || !strings.Contains(err.Error(), "input changed") || d.Frames != nil || exceeded != 0 {
			t.Errorf("%s between the walks: %v (%d frames, canvas %dx%d)", tt.name, err, len(d.Frames), d.CanvasWidth, d.CanvasHeight)
		}
		// The table does not grow past the frames of the first walk.
		if table := uint64(2048 * unsafe.Sizeof(Frame{})); !raceEnabled && ms1.TotalAlloc-ms0.TotalAlloc > table+16<<10 {
			t.Errorf("%s between the walks: %d bytes allocated, want about %d", tt.name, ms1.TotalAlloc-ms0.TotalAlloc, table)
		}
		// The changed input itself is valid.
		if _, err := Demux(data, nil); err != nil {
			t.Errorf("%s: the changed input fails: %v", tt.name, err)
		}
	}
}

// FuzzDemux checks the demuxer on raw bytes: no panics; every error has a
// status code; Demux and DemuxFirst agree on the verdict, frame 1 and the
// frame count; both agree with the reference model of libwebp's demuxer
// (verdict, canvas, flags, loop, background, every frame and its fragment);
// frames lie inside the canvas, fragments inside the input and its RIFF
// payload, with GetFeatures of a fragment giving the frame's size; still
// images that Parse accepts have Parse's size and format; WriteAnimation
// writes animations back as they demux (checkRemux). The limits hold
// as checkDemuxLimits expects: MaxFrames, MaxTotalPixels and OutputPixels
// from the input's tail, with MaxPixels one below GetFeatures' area, which
// must fail every input GetFeatures accepts, and at that area.
func FuzzDemux(f *testing.F) {
	for _, c := range demuxCases() {
		f.Add(c.data)
	}
	for _, data := range demuxInputs(f) {
		f.Add(data)
	}
	for _, s := range bigStills() {
		f.Add(s.data)
	}
	// The tokens of libwebp's tests/fuzzer/fuzz.dict.
	for _, tok := range []string{"ALPH", "ANIM", "ANMF", "EXIF", "ICCP", "RIFF", "VP8 ", "VP8L", "VP8X", "WEBP", "XMP ", "\x9D\x01\x2A"} {
		f.Add([]byte(tok))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if err := checkDemux(data); err != nil {
			t.Fatal(err)
		}
		if err := checkRemux(data); err != nil {
			t.Fatal(err)
		}
		var maxFrames, maxTotal, output int64
		if len(data) >= 3 {
			tail := data[len(data)-3:]
			maxFrames, maxTotal, output = int64(tail[0]%8), int64(tail[1]), int64(tail[2])
		}
		pixels := []int64{0}
		if feat, err := GetFeatures(data); err == nil {
			area := int64(feat.Width) * int64(feat.Height)
			pixels = []int64{area - 1, area}
		}
		for _, maxPixels := range pixels {
			if err := checkDemuxLimits(data, maxPixels, maxFrames, maxTotal, output); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func BenchmarkDemuxFirst(b *testing.B) {
	for _, n := range []int{1, 1000, 100000} {
		data := animOfN(n)
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(data)))
			for b.Loop() {
				if _, err := DemuxFirst(data, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
