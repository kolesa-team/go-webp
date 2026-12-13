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
	"path/filepath"
	"strings"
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
// background: the fixtures spr_clear_opaque_* of animDir, which
// TestDecodePosterAlphaFlag checks.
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

// TestDecodePosterAlphaFlag checks contract K9 on the fixtures of the
// manifest: the HasAlpha of an animation is the alpha flag of its VP8X
// chunk, the flag libwebp reports (the manifest's flags), and a poster may
// be transparent when it is false. spr_clear_opaque_lossy and
// spr_clear_opaque_lossless (img2webp 1.6.0, -lossy and -lossless, from
// two 64x48 pictures that are transparent but for an opaque 24x18 box at
// (20, 12) and then at (24, 16); see gen.sh) show it: no frame has alpha,
// so img2webp writes no alpha flag, but it crops frame 1 to the box, and
// the poster, which TestDecodePoster holds to libwebp's first canvas, is
// transparent around it.
func TestDecodePosterAlphaFlag(t *testing.T) {
	const alphaFlag = 0x10 // of VP8X
	transparent := map[string]bool{}
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame == -1 {
			continue // refused: the manifest has no flags
		}
		d, err := NewDecoderBytes(readPath(t, filepath.Join(animDir, e.Name)), nil)
		if err != nil {
			t.Fatalf("%s: %v", e.Name, err)
		}
		f := d.GetFeatures()
		if want := e.Flags&alphaFlag != 0; f.HasAlpha != want || !f.HasAnimation {
			t.Errorf("%s: HasAlpha %v, HasAnimation %v; libwebp's flags 0x%x", e.Name, f.HasAlpha, f.HasAnimation, e.Flags)
		}
		if f.HasAlpha || !posterAccepted(e) {
			continue
		}
		img, err := d.Decode()
		if err != nil {
			t.Fatalf("%s: %v", e.Name, err)
		}
		poster := img.(*image.NRGBA)
		frame1 := image.Rect(e.Frames[0].X, e.Frames[0].Y, e.Frames[0].X+e.Frames[0].W, e.Frames[0].Y+e.Frames[0].H)
		zero := 0
		for y := range e.CanvasH {
			for x := range e.CanvasW {
				if !image.Pt(x, y).In(frame1) && poster.NRGBAAt(x, y).A == 0 {
					zero++
				}
			}
		}
		if zero > 0 {
			transparent[e.Name] = true
		}
		if strings.HasPrefix(e.Name, "spr_clear_opaque_") {
			for i, fr := range e.Frames {
				if fr.HasAlpha {
					t.Errorf("%s: frame %d has alpha", e.Name, i+1)
				}
			}
			if want := e.CanvasW*e.CanvasH - frame1.Dx()*frame1.Dy(); zero != want {
				t.Errorf("%s: %d transparent pixels around frame 1, want all %d", e.Name, zero, want)
			}
		}
	}
	for _, name := range []string{"spr_clear_opaque_lossless.webp", "spr_clear_opaque_lossy.webp"} {
		if !transparent[name] {
			t.Errorf("%s: want a poster with transparent pixels and no alpha flag", name)
		}
	}
}
