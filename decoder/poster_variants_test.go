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
	"bytes"
	"image"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// posterVariant is an animation crafted for a verdict of the poster that
// the fixtures of animDir do not show, with the outcome libwebp 1.6.0's
// WebPAnimDecoder gives it (TestInteropPosterVariants checks it against
// anim_raw): the code of the refusal, or 0 when frame 1 comes out, the
// same as the poster of the file named by same (when not empty). noAlpha
// marks the files whose VP8X alpha flag is off.
type posterVariant struct {
	data    []byte
	code    utils.VP8StatusCode
	same    string
	noAlpha bool
}

// posterVariants returns the crafted animations by name: lossless and
// lossy frames 1 off the origin with
//   - a VP8 frame header in frame 2 whose first partition is as long as
//     its chunk or longer (the demuxer checks the headers of every frame:
//     refused);
//   - garbage after the VP8 frame header of frame 2 (its compressed data,
//     which the poster does not read: accepted);
//   - the last frame cut short, the RIFF size unchanged (NOT_ENOUGH_DATA);
//   - 16 bytes after the RIFF chunk (dropped by the demuxer: accepted);
//   - the alpha flag of VP8X off while frame 1 does not cover the canvas
//     (accepted: HasAlpha is false, and the poster has alpha 0 around
//     frame 1, contract K9).
//
// The last case is what img2webp writes for pictures with a transparent
// background, as testdata/poster/img2webp_transparent_*.webp show (also
// returned): two 64x48 PNG pictures, transparent but for an opaque 24x18
// box at (20, 12) and then at (24, 16), through img2webp 1.6.0 with
// -lossy and with -lossless. img2webp crops frame 1 to the box and writes
// no alpha flag, since no frame has alpha.
func posterVariants(t testing.TB) map[string]posterVariant {
	r := rand.New(rand.NewPCG(7, 8))
	picture := func(w, h int) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for i := range img.Pix {
			img.Pix[i] = byte(r.IntN(40) + i/4%200)
		}
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
		return img
	}
	const cw, ch = 96, 64
	lossy2 := posterFrameChunks(t, picture(50, 30), false)
	if string(lossy2[:4]) != "VP8 " {
		t.Fatalf("frame 2 starts with %q, want a VP8 chunk", lossy2[:4])
	}
	// The VP8 payload starts with the 3-byte frame tag: the key frame bit,
	// the version, the show bit and the 19-bit first partition size.
	withPartition := func(chunks []byte, size int) []byte {
		c := bytes.Clone(chunks)
		tag := uint32(c[8]) | uint32(c[9])<<8 | uint32(c[10])<<16
		tag = tag&0x1f | uint32(size)<<5
		c[8], c[9], c[10] = byte(tag), byte(tag>>8), byte(tag>>16)
		return c
	}
	payload := len(lossy2) - 8
	garbage := bytes.Clone(lossy2)
	for i := 8 + 10 + 4; i < len(garbage); i++ { // past the tag, the start code, the size and the first bytes
		garbage[i] = byte(r.Uint32())
	}
	out := map[string]posterVariant{}
	for _, f1 := range []struct {
		name     string
		lossless bool
	}{{"lossless", true}, {"lossy", false}} {
		frame1 := animFrame{10, 8, 41, 37, posterFrameChunks(t, picture(41, 37), f1.lossless)}
		frame2 := func(chunks []byte) animFrame { return animFrame{20, 30, 50, 30, chunks} }
		base := "variant " + f1.name
		good := animFile(cw, ch, frame1, frame2(lossy2))
		out[base] = posterVariant{data: good}
		out[base+", frame 2 partition = chunk"] = posterVariant{
			data: animFile(cw, ch, frame1, frame2(withPartition(lossy2, payload))), code: utils.Vp8StatusBitstreamError}
		out[base+", frame 2 partition > chunk"] = posterVariant{
			data: animFile(cw, ch, frame1, frame2(withPartition(lossy2, payload+100))), code: utils.Vp8StatusBitstreamError}
		out[base+", frame 2 garbage"] = posterVariant{data: animFile(cw, ch, frame1, frame2(garbage)), same: base}
		out[base+", last frame cut"] = posterVariant{data: good[:len(good)-20], code: utils.Vp8StatusNotEnoughData}
		out[base+", 16 bytes after RIFF"] = posterVariant{data: append(bytes.Clone(good), make([]byte, 16)...), same: base}
		noAlpha := bytes.Clone(good)
		noAlpha[20] &^= 0x10 // the alpha flag of VP8X
		out[base+", alpha flag off"] = posterVariant{data: noAlpha, same: base, noAlpha: true}
		data, err := os.ReadFile("testdata/poster/img2webp_transparent_" + f1.name + ".webp")
		if err != nil {
			t.Fatal(err)
		}
		out["img2webp "+f1.name] = posterVariant{data: data, noAlpha: true}
	}
	return out
}

// TestDecodePosterVariants checks the posters of posterVariants: refused
// with their code, or the poster of the file they were made from.
func TestDecodePosterVariants(t *testing.T) {
	variants := posterVariants(t)
	for name, v := range variants {
		d, err := NewDecoderBytes(v.data, nil)
		if err != nil {
			t.Fatalf("%s: NewDecoderBytes: %v", name, err)
		}
		img, err := d.Decode()
		if v.code != 0 {
			if status.CodeOf(err) != v.code || img != nil {
				t.Errorf("%s: %v, want %v", name, err, v.code)
			}
			continue
		}
		if f := d.GetFeatures(); err != nil || img.Bounds() != image.Rect(0, 0, f.Width, f.Height) || !f.HasAnimation {
			t.Errorf("%s: %v, want a poster of the canvas size", name, err)
			continue
		}
		pix := img.(*image.NRGBA).Pix
		if pix[3] != 0 {
			t.Errorf("%s: the canvas around frame 1 is not transparent", name)
		}
		if v.same != "" {
			want, err := newDec(t, variants[v.same].data, nil).Decode()
			if err != nil || !bytes.Equal(pix, want.(*image.NRGBA).Pix) {
				t.Errorf("%s: not the poster of %s (%v)", name, v.same, err)
			}
		}
		if hasAlpha := d.GetFeatures().HasAlpha; hasAlpha == v.noAlpha {
			t.Errorf("%s: HasAlpha %v", name, hasAlpha)
		}
	}
}
