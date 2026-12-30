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
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image/color"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// vp8Of returns a VP8 payload: the frame header of a w×h key frame whose
// first partition is empty, then body.
func vp8Of(w, h int, body ...byte) []byte {
	return append([]byte{0x10, 0, 0, 0x9d, 0x01, 0x2a, byte(w), byte(w >> 8), byte(h), byte(h >> 8)}, body...)
}

// muxAnimBackground returns the background as the demuxer reads it: the
// little-endian value of the bytes blue, green, red and alpha.
func muxAnimBackground(c color.NRGBA) uint32 {
	return uint32(c.B) | uint32(c.G)<<8 | uint32(c.R)<<16 | uint32(c.A)<<24
}

// muxAnimFlags returns the VP8X flags of the file WriteAnimation writes
// for a and meta: animation; alpha if HasAlpha is set, or a frame has an
// ALPH chunk or a VP8L header with the alpha bit; and the flag of each
// metadata chunk with a payload.
func muxAnimFlags(a *Animation, meta *utils.Metadata) byte {
	flags := byte(0x02)
	if a.HasAlpha {
		flags |= 0x10
	}
	for _, f := range a.Frames {
		if f.ALPH != nil || f.Lossless && f.Image[4]&0x10 != 0 {
			flags |= 0x10
		}
	}
	if meta != nil {
		for _, c := range []struct {
			p    []byte
			flag byte
		}{{meta.ICCProfile, 0x20}, {meta.EXIF, 0x08}, {meta.XMP, 0x04}} {
			if len(c.p) > 0 {
				flags |= c.flag
			}
		}
	}
	return flags
}

// muxAnimFile assembles the file WriteAnimation must write for a and
// meta, chunk by chunk, in the order of libwebp's WebPMuxAssemble.
func muxAnimFile(a *Animation, meta *utils.Metadata) []byte {
	var m utils.Metadata
	if meta != nil {
		m = *meta
	}
	chunks := [][]byte{
		vp8xOf(muxAnimFlags(a, meta), a.Width, a.Height),
		muxTestChunk("ICCP", m.ICCProfile),
		animOf(muxAnimBackground(a.Background), a.LoopCount),
	}
	for _, f := range a.Frames {
		var bits byte
		if f.DisposeBackground {
			bits |= 1
		}
		if !f.Blend {
			bits |= 2
		}
		tag := "VP8 "
		if f.Lossless {
			tag = "VP8L"
		}
		chunks = append(chunks, anmfOf(int(f.X), int(f.Y), int(f.Width), int(f.Height), int(f.Duration), bits,
			muxTestChunk("ALPH", f.ALPH), muxTestChunk(tag, f.Image)))
	}
	chunks = append(chunks, muxTestChunk("EXIF", m.EXIF), muxTestChunk("XMP ", m.XMP))
	return riffOf(chunks...)
}

// muxAnimError returns the message of the error that WriteAnimation must
// return for a and meta, "" if none: a model of the checks, written from
// the documentation of WriteAnimation and the container specification,
// for test inputs (whose payloads add up to less than 2^62 bytes).
func muxAnimError(a *Animation, meta *utils.Metadata) string {
	switch {
	case a.Width <= 0 || a.Height <= 0 || a.Width > 1<<24 || a.Height > 1<<24:
		return "invalid canvas dimensions"
	case int64(a.Width)*int64(a.Height) > math.MaxUint32:
		return "canvas too large"
	case a.LoopCount < 0 || a.LoopCount > 65535:
		return "loop count out of range"
	case len(a.Frames) == 0:
		return "animation without frames"
	}
	chunk := func(p []byte) uint64 {
		if len(p) == 0 {
			return 0
		}
		return 8 + uint64(len(p)+len(p)%2)
	}
	size := uint64(4 + 18 + 14) // WEBP, VP8X, ANIM
	if meta != nil {
		size += chunk(meta.ICCProfile) + chunk(meta.EXIF) + chunk(meta.XMP)
	}
	for i := range a.Frames {
		if msg := muxAnimFrameError(a, &a.Frames[i]); msg != "" {
			return fmt.Sprintf("frame %d: %s", i+1, msg)
		}
		size += 24 + chunk(a.Frames[i].ALPH) + chunk(a.Frames[i].Image)
	}
	if size > math.MaxUint32-9 { // libwebp's MAX_CHUNK_PAYLOAD
		return "payload too large"
	}
	return ""
}

// muxAnimFrameError is muxAnimError for frame f.
func muxAnimFrameError(a *Animation, f *AnimFrame) string {
	b := f.Image
	var w, h int
	if f.Lossless {
		switch {
		case len(b) == 0:
			return "empty VP8L payload"
		case f.ALPH != nil:
			return "ALPH chunk with a VP8L payload"
		case len(b) < 5 || b[0] != 0x2f || b[4] >= 0x20: // signature, version
			return "invalid VP8L header"
		}
		// 14 bits of width - 1, 14 bits of height - 1.
		w = 1 + int(b[1]) + int(b[2]&0x3f)<<8
		h = 1 + int(b[2]>>6) + int(b[3])<<2 + int(b[4]&0x0f)<<10
	} else {
		switch {
		case len(b) == 0:
			return "empty VP8 payload"
		case f.ALPH != nil && len(f.ALPH) == 0:
			return "empty ALPH payload"
		case len(b) < 10 || b[3] != 0x9d || b[4] != 0x01 || b[5] != 0x2a:
			return "invalid VP8 frame header"
		}
		tag := int(b[0]) | int(b[1])<<8 | int(b[2])<<16
		keyFrame, profile, shown, partition := tag&1 == 0, tag>>1&7, tag&0x10 != 0, tag>>5
		w, h = int(b[6])|int(b[7]&0x3f)<<8, int(b[8])|int(b[9]&0x3f)<<8
		if !keyFrame || profile > 3 || !shown || partition >= len(b) || w == 0 || h == 0 {
			return "invalid VP8 frame header"
		}
	}
	switch {
	case int(f.Width) != w || int(f.Height) != h:
		return "frame size differs from the bitstream's"
	case f.X%2 != 0 || f.Y%2 != 0:
		return "odd frame offset"
	case f.X < 0 || f.Y < 0 || int64(f.X)+int64(f.Width) > int64(a.Width) || int64(f.Y)+int64(f.Height) > int64(a.Height):
		return "frame outside the canvas"
	case f.Duration < 0 || f.Duration > 1<<24-1:
		return "frame duration out of range"
	}
	return ""
}

// recordWriter keeps what is written, and the slices each Write call got.
type recordWriter struct {
	bytes.Buffer
	calls [][]byte
}

func (w *recordWriter) Write(p []byte) (int, error) {
	w.calls = append(w.calls, p)
	return w.Buffer.Write(p)
}

// checkWriteAnimation checks WriteAnimation and AnimationSize on a and
// meta: they must fail with the error of the model, muxAnimError, before
// any Write; or write the file of muxAnimFile, whose size AnimationSize
// gives, in Write calls that alternate between a run of headers and a
// payload (not copied), and which demuxes to a and meta.
func checkWriteAnimation(a *Animation, meta *utils.Metadata) error {
	var w recordWriter
	err := WriteAnimation(context.Background(), &w, a, meta)
	n, serr := AnimationSize(a, meta)
	if want := muxAnimError(a, meta); want != "" {
		want = "VP8_STATUS_INVALID_PARAM: " + want
		if err == nil || err.Error() != want || code(err) != utils.Vp8StatusInvalidParam {
			return fmt.Errorf("WriteAnimation error %v, want %q", err, want)
		}
		if serr == nil || serr.Error() != want || n != 0 {
			return fmt.Errorf("AnimationSize = %d, %v; want %q", n, serr, want)
		}
		if len(w.calls) != 0 {
			return fmt.Errorf("%d Write calls with error %v, want none", len(w.calls), err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("WriteAnimation: %v", err)
	}
	data := w.Bytes()
	if want := muxAnimFile(a, meta); !bytes.Equal(data, want) {
		return fmt.Errorf("WriteAnimation wrote\n%x\nwant\n%x", data, want)
	}
	if serr != nil || n != int64(len(data)) {
		return fmt.Errorf("AnimationSize = %d, %v; want %d", n, serr, len(data))
	}
	sum := AnimationHeaderSize(meta)
	for i := range a.Frames {
		sum += AnimFrameChunkSize(&a.Frames[i])
	}
	if sum+chunkHeaderSize != uint64(len(data)) {
		return fmt.Errorf("AnimationHeaderSize and AnimFrameChunkSize add up to %d bytes of RIFF payload, want %d", sum, len(data)-chunkHeaderSize)
	}
	var payloads [][]byte
	if meta != nil {
		payloads = append(payloads, meta.ICCProfile)
	}
	for _, f := range a.Frames {
		payloads = append(payloads, f.ALPH, f.Image)
	}
	if meta != nil {
		payloads = append(payloads, meta.EXIF, meta.XMP)
	}
	payloads = slices.DeleteFunc(payloads, func(p []byte) bool { return len(p) == 0 })
	calls := 2 * len(payloads)
	if len(payloads[len(payloads)-1])%2 == 1 {
		calls++ // the padding byte
	}
	if len(w.calls) != calls {
		return fmt.Errorf("%d Write calls, want %d", len(w.calls), calls)
	}
	for i, p := range w.calls {
		if i%2 == 0 && (len(p) == 0 || len(p) > animHeaderRun) {
			return fmt.Errorf("Write call %d of %d header bytes", i+1, len(p))
		}
		if i%2 == 1 && (unsafe.SliceData(p) != unsafe.SliceData(payloads[i/2]) || len(p) != len(payloads[i/2])) {
			return fmt.Errorf("Write call %d is not payload %d", i+1, i/2+1)
		}
	}
	// The reference model of libwebp's demuxer agrees with Demux.
	if err := checkDemux(data); err != nil {
		return fmt.Errorf("checkDemux: %v", err)
	}
	return checkMuxDemux(a, meta, data)
}

// checkMuxDemux checks that data, the file WriteAnimation wrote for a and
// meta, demuxes to them: the canvas, flags, loop count, background,
// metadata, and each frame, its chunks included.
func checkMuxDemux(a *Animation, meta *utils.Metadata, data []byte) error {
	d, err := Demux(data, nil)
	if err != nil {
		return fmt.Errorf("Demux: %v", err)
	}
	bg := muxAnimBackground(a.Background)
	if d.CanvasWidth != a.Width || d.CanvasHeight != a.Height || d.Flags != muxAnimFlags(a, meta) || d.LoopCount != a.LoopCount ||
		d.Background != bg || d.FrameCount != len(a.Frames) {
		return fmt.Errorf("Demux: canvas %dx%d flags %#x loop %d background %#x frames %d; want %dx%d %#x %d %#x %d",
			d.CanvasWidth, d.CanvasHeight, d.Flags, d.LoopCount, d.Background, d.FrameCount,
			a.Width, a.Height, muxAnimFlags(a, meta), a.LoopCount, bg, len(a.Frames))
	}
	for i, f := range d.Frames {
		g := &a.Frames[i]
		tag := "VP8 "
		if g.Lossless {
			tag = "VP8L"
		}
		fragment := append(muxTestChunk("ALPH", g.ALPH), muxTestChunk(tag, g.Image)...)
		alpha := g.ALPH != nil || g.Lossless && g.Image[4]&0x10 != 0
		if f.X != g.X || f.Y != g.Y || f.Width != g.Width || f.Height != g.Height || f.Duration != g.Duration ||
			f.Blend != g.Blend || f.DisposeBackground != g.DisposeBackground || f.HasAlpha != alpha || !bytes.Equal(f.Fragment, fragment) {
			return fmt.Errorf("frame %d: demuxed %+v, want %+v", i+1, f, *g)
		}
	}
	var m utils.Metadata
	if meta != nil {
		m = *meta
	}
	icc, exif, xmp := MetadataChunks(data)
	if !bytes.Equal(icc, m.ICCProfile) || !bytes.Equal(exif, m.EXIF) || !bytes.Equal(xmp, m.XMP) {
		return fmt.Errorf("metadata %d/%d/%d bytes, want %d/%d/%d", len(icc), len(exif), len(xmp), len(m.ICCProfile), len(m.EXIF), len(m.XMP))
	}
	if b, ok := AnimBackground(data); !ok || b != bg {
		return fmt.Errorf("AnimBackground = %#x, %v; want %#x", b, ok, bg)
	}
	return nil
}

// muxAnimBase returns an animation that the tests change: two frames on a
// 9×7 canvas, a lossless 3×3 one at (2, 2) and a lossy 4×5 one with an
// ALPH chunk at (4, 2), at the bottom of the canvas.
func muxAnimBase() *Animation {
	return &Animation{
		Width: 9, Height: 7, LoopCount: 3,
		Background: color.NRGBA{R: 0x11, G: 0x22, B: 0x33, A: 0x44},
		Frames: []AnimFrame{
			{X: 2, Y: 2, Width: 3, Height: 3, Duration: 100, Blend: true, Lossless: true, Image: vp8lOf(3, 3, false, 1, 2, 3)},
			{X: 4, Y: 2, Width: 4, Height: 5, Duration: 70, DisposeBackground: true, Image: vp8Of(4, 5, 9), ALPH: []byte{0, 7, 8}},
		},
	}
}

// muxAnimTests returns animations that WriteAnimation takes.
func muxAnimTests() []*Animation {
	one := &Animation{Width: 1, Height: 1, Frames: []AnimFrame{{Width: 1, Height: 1, Lossless: true, Image: dmxVP8L1}}}
	mixed := &Animation{
		Width: 7, Height: 9, LoopCount: 65535,
		Background: color.NRGBA{R: 1, G: 2, B: 3, A: 4},
		Frames: []AnimFrame{
			{X: 2, Y: 4, Width: 3, Height: 5, Duration: 0, Image: vp8Of(3, 5, 1), ALPH: []byte{1, 2, 3, 4, 5}},
			{Width: 4, Height: 4, Duration: 1<<24 - 1, Blend: true, Lossless: true, Image: vp8lOf(4, 4, true, 5, 6)},
			{X: 6, Y: 8, Width: 1, Height: 1, Duration: 20, DisposeBackground: true, Image: dmxVP81},
			{X: 0, Y: 0, Width: 7, Height: 9, Duration: 30, Blend: true, DisposeBackground: true, Image: vp8Of(7, 9), ALPH: []byte{0, 1}},
		},
	}
	opaque := &Animation{
		Width: 16, Height: 16, LoopCount: 1, Background: color.NRGBA{A: 255},
		Frames: []AnimFrame{
			{Width: 16, Height: 16, Duration: 40, Image: vp8Of(16, 16, 1, 2, 3)},
			{X: 4, Y: 4, Width: 3, Height: 2, Duration: 40, Lossless: true, Image: vp8lOf(3, 2, false)},
		},
	}
	forced := &Animation{Width: 16, Height: 16, HasAlpha: true, Frames: opaque.Frames}
	// Canvases at the limits, with a frame at the far edge.
	wide := &Animation{Width: 1 << 24, Height: 1, Frames: []AnimFrame{{X: 1<<24 - 2, Width: 1, Height: 1, Lossless: true, Image: dmxVP8L1}}}
	tall := &Animation{Width: 3, Height: 1 << 24, Frames: []AnimFrame{{Y: 1<<24 - 4, Width: 3, Height: 4, Image: vp8Of(3, 4)}}}
	area := &Animation{Width: 1 << 24, Height: 255, Frames: []AnimFrame{{X: 1<<24 - 16384, Y: 254, Width: 16384, Height: 1, Lossless: true, Image: vp8lOf(16384, 1, false)}}}
	// The largest area, 2^32 - 1 pixels (65537 × 65535).
	maxArea := &Animation{Width: 65537, Height: 65535, Frames: []AnimFrame{{X: 65536, Y: 65534, Width: 1, Height: 1, Image: dmxVP81}}}
	return []*Animation{one, muxAnimBase(), mixed, opaque, forced, wide, tall, area, maxArea}
}

// TestWriteAnimation checks the files WriteAnimation writes against
// files assembled chunk by chunk, for animations of each kind of frame
// with every combination of metadata, and that they demux to what was
// written, as with libwebp's demuxer.
func TestWriteAnimation(t *testing.T) {
	for i, a := range muxAnimTests() {
		if err := checkWriteAnimation(a, nil); err != nil {
			t.Errorf("animation %d without metadata: %v", i, err)
		}
		for j, m := range muxTestMetadata() {
			if err := checkWriteAnimation(a, &m); err != nil {
				t.Errorf("animation %d, metadata %d (%d/%d/%d bytes): %v", i, j, len(m.ICCProfile), len(m.EXIF), len(m.XMP), err)
			}
		}
	}
}

// TestWriteAnimationLayout checks the bytes of the file WriteAnimation
// writes for muxAnimBase as the container specification lays them out,
// and its chunks in the order of WebPMuxAssemble with and without each
// metadata chunk.
func TestWriteAnimationLayout(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteAnimation(context.Background(), &buf, muxAnimBase(), nil); err != nil {
		t.Fatal(err)
	}
	want := "RIFF" + "\x84\x00\x00\x00" + "WEBP" +
		"VP8X" + "\x0a\x00\x00\x00" + "\x12\x00\x00\x00" + "\x08\x00\x00" + "\x06\x00\x00" + // alpha | animation, 9×7
		"ANIM" + "\x06\x00\x00\x00" + "\x33\x22\x11\x44" + "\x03\x00" + // blue, green, red, alpha; loop
		"ANMF" + "\x20\x00\x00\x00" + "\x01\x00\x00" + "\x01\x00\x00" + "\x02\x00\x00" + "\x02\x00\x00" + "\x64\x00\x00" + "\x00" +
		"VP8L" + "\x08\x00\x00\x00" + string(vp8lOf(3, 3, false, 1, 2, 3)) +
		"ANMF" + "\x30\x00\x00\x00" + "\x02\x00\x00" + "\x01\x00\x00" + "\x03\x00\x00" + "\x04\x00\x00" + "\x46\x00\x00" + "\x03" + // dispose, no blend
		"ALPH" + "\x03\x00\x00\x00" + "\x00\x07\x08\x00" +
		"VP8 " + "\x0b\x00\x00\x00" + string(vp8Of(4, 5, 9)) + "\x00"
	if got := buf.String(); got != want {
		t.Errorf("WriteAnimation wrote\n%q\nwant\n%q", got, want)
	}
	// The VP8X chunk is 10 bytes, without reserved bits, and the RIFF
	// chunk is the whole file.
	if binary.LittleEndian.Uint32(buf.Bytes()[16:]) != 10 || buf.Bytes()[20]&^0x3e != 0 || buf.Bytes()[21]|buf.Bytes()[22]|buf.Bytes()[23] != 0 {
		t.Errorf("VP8X chunk %x", buf.Bytes()[12:30])
	}
	if n := binary.LittleEndian.Uint32(buf.Bytes()[4:]); int(n)+8 != buf.Len() {
		t.Errorf("RIFF size %d in a file of %d bytes", n, buf.Len())
	}

	for _, m := range muxTestMetadata() {
		var buf bytes.Buffer
		if err := WriteAnimation(context.Background(), &buf, muxAnimBase(), &m); err != nil {
			t.Fatal(err)
		}
		tags, _ := muxTestChunks(t, buf.Bytes())
		want := []string{"VP8X"}
		flags := byte(0x12)
		if len(m.ICCProfile) > 0 {
			want = append(want, "ICCP")
			flags |= 0x20
		}
		want = append(want, "ANIM", "ANMF", "ANMF")
		if len(m.EXIF) > 0 {
			want = append(want, "EXIF")
			flags |= 0x08
		}
		if len(m.XMP) > 0 {
			want = append(want, "XMP ")
			flags |= 0x04
		}
		if !slices.Equal(tags, want) || buf.Bytes()[20] != flags {
			t.Errorf("metadata %d/%d/%d bytes: chunks %q, flags %#x; want %q, %#x",
				len(m.ICCProfile), len(m.EXIF), len(m.XMP), tags, buf.Bytes()[20], want, flags)
		}
	}
}

// TestWriteAnimationAlphaFlag checks the VP8X alpha flag: set by
// HasAlpha, an ALPH chunk or the alpha bit of a VP8L header, in any
// frame; clear otherwise.
func TestWriteAnimationAlphaFlag(t *testing.T) {
	vp8 := AnimFrame{Width: 1, Height: 1, Image: dmxVP81}
	alph := AnimFrame{Width: 1, Height: 1, Image: dmxVP81, ALPH: dmxALPH1}
	vp8l := AnimFrame{Width: 1, Height: 1, Lossless: true, Image: vp8lOf(1, 1, false)}
	vp8la := AnimFrame{Width: 1, Height: 1, Lossless: true, Image: vp8lOf(1, 1, true)}
	for _, c := range []struct {
		frames   []AnimFrame
		hasAlpha bool
		want     bool
	}{
		{[]AnimFrame{vp8}, false, false},
		{[]AnimFrame{vp8}, true, true},
		{[]AnimFrame{vp8l, vp8}, false, false},
		{[]AnimFrame{vp8l, vp8}, true, true},
		{[]AnimFrame{alph}, false, true},
		{[]AnimFrame{vp8, vp8l, alph}, false, true},
		{[]AnimFrame{vp8la}, false, true},
		{[]AnimFrame{vp8, vp8la}, false, true},
	} {
		var buf bytes.Buffer
		a := &Animation{Width: 1, Height: 1, HasAlpha: c.hasAlpha, Frames: c.frames}
		if err := WriteAnimation(context.Background(), &buf, a, nil); err != nil {
			t.Fatal(err)
		}
		if got := buf.Bytes()[20]; got != 0x02|byte(b2i(c.want))<<4 {
			t.Errorf("%d frames, HasAlpha %v: flags %#x, want alpha %v", len(c.frames), c.hasAlpha, got, c.want)
		}
		if err := checkMuxDemux(a, nil, buf.Bytes()); err != nil {
			t.Error(err)
		}
	}
}

// TestWriteAnimationInvalid checks each check of WriteAnimation at its
// boundary: the error, and that nothing is written; and that the value
// on the other side of the boundary is taken.
func TestWriteAnimationInvalid(t *testing.T) {
	riff := readFixture(t, "grad_17x33_q70.webp")
	for _, c := range []struct {
		name   string
		change func(a *Animation, f1, f2 *AnimFrame)
		want   string // "" for none
	}{
		{"base", func(a *Animation, f1, f2 *AnimFrame) {}, ""},
		{"canvas width 0", func(a *Animation, f1, f2 *AnimFrame) { a.Width = 0 }, "invalid canvas dimensions"},
		{"canvas height 0", func(a *Animation, f1, f2 *AnimFrame) { a.Height = 0 }, "invalid canvas dimensions"},
		{"canvas width -1", func(a *Animation, f1, f2 *AnimFrame) { a.Width = -1 }, "invalid canvas dimensions"},
		{"canvas 1×1", func(a *Animation, f1, f2 *AnimFrame) {
			a.Width, a.Height, a.Frames = 1, 1, []AnimFrame{{Width: 1, Height: 1, Lossless: true, Image: dmxVP8L1}}
		}, ""},
		{"canvas width 2^24", func(a *Animation, f1, f2 *AnimFrame) { a.Width = 1 << 24 }, ""},
		{"canvas width 2^24+1", func(a *Animation, f1, f2 *AnimFrame) { a.Width = 1<<24 + 1 }, "invalid canvas dimensions"},
		{"canvas height 2^24", func(a *Animation, f1, f2 *AnimFrame) { a.Height = 1 << 24 }, ""},
		{"canvas height 2^24+1", func(a *Animation, f1, f2 *AnimFrame) { a.Height = 1<<24 + 1 }, "invalid canvas dimensions"},
		{"canvas width MaxInt", func(a *Animation, f1, f2 *AnimFrame) { a.Width = math.MaxInt }, "invalid canvas dimensions"},
		{"canvas 2^24×255", func(a *Animation, f1, f2 *AnimFrame) { a.Width, a.Height = 1<<24, 255 }, ""},
		{"canvas 2^24×256", func(a *Animation, f1, f2 *AnimFrame) { a.Width, a.Height = 1<<24, 256 }, "canvas too large"},
		{"canvas 65536×65535", func(a *Animation, f1, f2 *AnimFrame) { a.Width, a.Height = 65536, 65535 }, ""},
		{"canvas 65536×65536", func(a *Animation, f1, f2 *AnimFrame) { a.Width, a.Height = 65536, 65536 }, "canvas too large"},
		// The area at its boundary: 2^32 - 1 and 2^32 + 1 pixels.
		{"canvas 65537×65535", func(a *Animation, f1, f2 *AnimFrame) { a.Width, a.Height = 65537, 65535 }, ""},
		{"canvas 641×6700417", func(a *Animation, f1, f2 *AnimFrame) { a.Width, a.Height = 641, 6700417 }, "canvas too large"},
		{"canvas 2^24×2^24", func(a *Animation, f1, f2 *AnimFrame) { a.Width, a.Height = 1<<24, 1<<24 }, "canvas too large"},
		{"loop 0", func(a *Animation, f1, f2 *AnimFrame) { a.LoopCount = 0 }, ""},
		{"loop 65535", func(a *Animation, f1, f2 *AnimFrame) { a.LoopCount = 65535 }, ""},
		{"loop 65536", func(a *Animation, f1, f2 *AnimFrame) { a.LoopCount = 65536 }, "loop count out of range"},
		{"loop -1", func(a *Animation, f1, f2 *AnimFrame) { a.LoopCount = -1 }, "loop count out of range"},
		{"no frames", func(a *Animation, f1, f2 *AnimFrame) { a.Frames = nil }, "animation without frames"},
		{"empty frames", func(a *Animation, f1, f2 *AnimFrame) { a.Frames = a.Frames[:0] }, "animation without frames"},
		{"one frame", func(a *Animation, f1, f2 *AnimFrame) { a.Frames = a.Frames[:1] }, ""},
		{"nil VP8L", func(a *Animation, f1, f2 *AnimFrame) { f1.Image = nil }, "frame 1: empty VP8L payload"},
		{"nil VP8", func(a *Animation, f1, f2 *AnimFrame) { f2.Image = nil }, "frame 2: empty VP8 payload"},
		{"empty VP8", func(a *Animation, f1, f2 *AnimFrame) { f2.Image = []byte{} }, "frame 2: empty VP8 payload"},
		{"VP8L with ALPH", func(a *Animation, f1, f2 *AnimFrame) { f1.ALPH = []byte{0, 1} }, "frame 1: ALPH chunk with a VP8L payload"},
		{"VP8L with empty ALPH", func(a *Animation, f1, f2 *AnimFrame) { f1.ALPH = []byte{} }, "frame 1: ALPH chunk with a VP8L payload"},
		{"empty ALPH", func(a *Animation, f1, f2 *AnimFrame) { f2.ALPH = []byte{} }, "frame 2: empty ALPH payload"},
		{"1-byte ALPH", func(a *Animation, f1, f2 *AnimFrame) { f2.ALPH = []byte{0} }, ""},
		{"no ALPH", func(a *Animation, f1, f2 *AnimFrame) { f2.ALPH = nil }, ""},
		{"VP8 of 10 bytes", func(a *Animation, f1, f2 *AnimFrame) { f2.Image = vp8Of(4, 5) }, ""},
		{"VP8 of 9 bytes", func(a *Animation, f1, f2 *AnimFrame) { f2.Image = vp8Of(4, 5)[:9] }, "frame 2: invalid VP8 frame header"},
		{"VP8 signature", func(a *Animation, f1, f2 *AnimFrame) { f2.Image[5] = 0x2b }, "frame 2: invalid VP8 frame header"},
		{"VP8 inter frame", func(a *Animation, f1, f2 *AnimFrame) { f2.Image[0] |= 1 }, "frame 2: invalid VP8 frame header"},
		{"VP8 profile 3", func(a *Animation, f1, f2 *AnimFrame) { f2.Image[0] |= 3 << 1 }, ""},
		{"VP8 profile 4", func(a *Animation, f1, f2 *AnimFrame) { f2.Image[0] |= 4 << 1 }, "frame 2: invalid VP8 frame header"},
		{"VP8 invisible", func(a *Animation, f1, f2 *AnimFrame) { f2.Image[0] &^= 0x10 }, "frame 2: invalid VP8 frame header"},
		{"VP8 partition of 10 bytes", func(a *Animation, f1, f2 *AnimFrame) { putLE24(f2.Image, 0x10|10<<5) }, ""},
		{"VP8 partition of 11 bytes", func(a *Animation, f1, f2 *AnimFrame) { putLE24(f2.Image, 0x10|11<<5) }, "frame 2: invalid VP8 frame header"},
		{"VP8 width 0", func(a *Animation, f1, f2 *AnimFrame) { f2.Image = vp8Of(0, 5); f2.Width = 0 }, "frame 2: invalid VP8 frame header"},
		{"VP8 height 0", func(a *Animation, f1, f2 *AnimFrame) { f2.Image = vp8Of(4, 0); f2.Height = 0 }, "frame 2: invalid VP8 frame header"},
		{"VP8 scale bits", func(a *Animation, f1, f2 *AnimFrame) { f2.Image[7] |= 0xc0; f2.Image[9] |= 0x40 }, ""},
		{"WebP file for VP8", func(a *Animation, f1, f2 *AnimFrame) { f2.Image = riff }, "frame 2: invalid VP8 frame header"},
		{"VP8X chunk for VP8", func(a *Animation, f1, f2 *AnimFrame) { f2.Image = vp8xOf(0x12, 4, 5) }, "frame 2: invalid VP8 frame header"},
		{"VP8L for VP8", func(a *Animation, f1, f2 *AnimFrame) { f2.Image, f2.ALPH = vp8lOf(4, 5, false, 0, 0, 0, 0, 0), nil }, "frame 2: invalid VP8 frame header"},
		{"VP8L of 5 bytes", func(a *Animation, f1, f2 *AnimFrame) { f1.Image = vp8lOf(3, 3, false) }, ""},
		{"VP8L of 4 bytes", func(a *Animation, f1, f2 *AnimFrame) { f1.Image = vp8lOf(3, 3, false)[:4] }, "frame 1: invalid VP8L header"},
		{"VP8L signature", func(a *Animation, f1, f2 *AnimFrame) { f1.Image[0] = 0x2e }, "frame 1: invalid VP8L header"},
		{"VP8L version", func(a *Animation, f1, f2 *AnimFrame) { f1.Image[4] |= 0x20 }, "frame 1: invalid VP8L header"},
		{"WebP file for VP8L", func(a *Animation, f1, f2 *AnimFrame) { f1.Image = riff }, "frame 1: invalid VP8L header"},
		{"VP8X chunk for VP8L", func(a *Animation, f1, f2 *AnimFrame) { f1.Image = vp8xOf(0x12, 3, 3) }, "frame 1: invalid VP8L header"},
		{"VP8 for VP8L", func(a *Animation, f1, f2 *AnimFrame) { f1.Image = vp8Of(3, 3, 0, 0, 0) }, "frame 1: invalid VP8L header"},
		{"width + 1", func(a *Animation, f1, f2 *AnimFrame) { f2.Width++ }, "frame 2: frame size differs from the bitstream's"},
		{"width - 1", func(a *Animation, f1, f2 *AnimFrame) { f1.Width-- }, "frame 1: frame size differs from the bitstream's"},
		{"height + 1", func(a *Animation, f1, f2 *AnimFrame) { f1.Height++ }, "frame 1: frame size differs from the bitstream's"},
		{"height - 1", func(a *Animation, f1, f2 *AnimFrame) { f2.Height-- }, "frame 2: frame size differs from the bitstream's"},
		{"size 0", func(a *Animation, f1, f2 *AnimFrame) { f2.Width, f2.Height = 0, 0 }, "frame 2: frame size differs from the bitstream's"},
		{"x 0", func(a *Animation, f1, f2 *AnimFrame) { f1.X = 0 }, ""},
		{"x 1", func(a *Animation, f1, f2 *AnimFrame) { f1.X = 1 }, "frame 1: odd frame offset"},
		{"y 3", func(a *Animation, f1, f2 *AnimFrame) { f2.Y = 3 }, "frame 2: odd frame offset"},
		{"x -1", func(a *Animation, f1, f2 *AnimFrame) { f1.X = -1 }, "frame 1: odd frame offset"},
		{"y 1", func(a *Animation, f1, f2 *AnimFrame) { f2.Y = 1 }, "frame 2: odd frame offset"},
		{"y -1", func(a *Animation, f1, f2 *AnimFrame) { f2.Y = -1 }, "frame 2: odd frame offset"},
		{"x -2", func(a *Animation, f1, f2 *AnimFrame) { f1.X = -2 }, "frame 1: frame outside the canvas"},
		{"y -2", func(a *Animation, f1, f2 *AnimFrame) { f2.Y = -2 }, "frame 2: frame outside the canvas"},
		{"x + w = canvas", func(a *Animation, f1, f2 *AnimFrame) { a.Width, f2.X = 10, 6 }, ""},
		{"x + w = canvas + 1", func(a *Animation, f1, f2 *AnimFrame) { f2.X = 6 }, "frame 2: frame outside the canvas"},
		{"y + h = canvas", func(a *Animation, f1, f2 *AnimFrame) { f1.Y = 4 }, ""},
		{"y + h = canvas + 1", func(a *Animation, f1, f2 *AnimFrame) { a.Height = 6 }, "frame 2: frame outside the canvas"},
		{"x 2^30", func(a *Animation, f1, f2 *AnimFrame) { f1.X = 1 << 30 }, "frame 1: frame outside the canvas"},
		{"x MaxInt32-1", func(a *Animation, f1, f2 *AnimFrame) { f1.X = math.MaxInt32 - 1 }, "frame 1: frame outside the canvas"},
		{"y MinInt32", func(a *Animation, f1, f2 *AnimFrame) { f2.Y = math.MinInt32 }, "frame 2: frame outside the canvas"},
		{"y 2^30", func(a *Animation, f1, f2 *AnimFrame) { f2.Y = 1 << 30 }, "frame 2: frame outside the canvas"},
		// y + h overflows int32, as x + w does for "x MaxInt32-1".
		{"y MaxInt32-1", func(a *Animation, f1, f2 *AnimFrame) { f2.Y = math.MaxInt32 - 1 }, "frame 2: frame outside the canvas"},
		{"x 2^24-2", func(a *Animation, f1, f2 *AnimFrame) { a.Width, f2.X = 1<<24, 1<<24-4 }, ""},
		{"x 2^24", func(a *Animation, f1, f2 *AnimFrame) { a.Width, f2.X = 1<<24, 1<<24 }, "frame 2: frame outside the canvas"},
		{"duration 0", func(a *Animation, f1, f2 *AnimFrame) { f1.Duration = 0 }, ""},
		{"duration 2^24-1", func(a *Animation, f1, f2 *AnimFrame) { f2.Duration = 1<<24 - 1 }, ""},
		{"duration 2^24", func(a *Animation, f1, f2 *AnimFrame) { f2.Duration = 1 << 24 }, "frame 2: frame duration out of range"},
		{"duration -1", func(a *Animation, f1, f2 *AnimFrame) { f1.Duration = -1 }, "frame 1: frame duration out of range"},
		{"duration MaxInt32", func(a *Animation, f1, f2 *AnimFrame) { f1.Duration = math.MaxInt32 }, "frame 1: frame duration out of range"},
		// The order of the checks.
		{"canvas before loop", func(a *Animation, f1, f2 *AnimFrame) { a.Width, a.LoopCount = 0, -1 }, "invalid canvas dimensions"},
		{"area before loop", func(a *Animation, f1, f2 *AnimFrame) { a.Width, a.Height, a.LoopCount = 1<<24, 1<<24, -1 }, "canvas too large"},
		{"loop before frames", func(a *Animation, f1, f2 *AnimFrame) { a.LoopCount, a.Frames = -1, nil }, "loop count out of range"},
		{"frame 1 before frame 2", func(a *Animation, f1, f2 *AnimFrame) { f1.Duration, f2.Image = -1, nil }, "frame 1: frame duration out of range"},
		// Within a frame: the image payload, then the ALPH chunk, then
		// the header of the bitstream.
		{"empty VP8L before ALPH", func(a *Animation, f1, f2 *AnimFrame) { f1.Image, f1.ALPH = nil, []byte{0} }, "frame 1: empty VP8L payload"},
		{"ALPH before VP8L header", func(a *Animation, f1, f2 *AnimFrame) { f1.ALPH, f1.Image[0] = []byte{0}, 0x2e }, "frame 1: ALPH chunk with a VP8L payload"},
		{"empty VP8 before empty ALPH", func(a *Animation, f1, f2 *AnimFrame) { f2.Image, f2.ALPH = nil, []byte{} }, "frame 2: empty VP8 payload"},
		{"empty ALPH before VP8 header", func(a *Animation, f1, f2 *AnimFrame) { f2.ALPH, f2.Image[5] = []byte{}, 0x2b }, "frame 2: empty ALPH payload"},
		{"payload before size", func(a *Animation, f1, f2 *AnimFrame) { f2.Width, f2.ALPH = 0, []byte{} }, "frame 2: empty ALPH payload"},
		{"header before size", func(a *Animation, f1, f2 *AnimFrame) { f1.Width, f1.Image[0] = 0, 0x2e }, "frame 1: invalid VP8L header"},
		{"VP8 header before size", func(a *Animation, f1, f2 *AnimFrame) { f2.Width, f2.Image[5] = 5, 0x2b }, "frame 2: invalid VP8 frame header"},
		{"size before offset", func(a *Animation, f1, f2 *AnimFrame) { f1.Width, f1.X = 2, 1 }, "frame 1: frame size differs from the bitstream's"},
		{"offset before canvas", func(a *Animation, f1, f2 *AnimFrame) { f1.X = 9 }, "frame 1: odd frame offset"},
		{"canvas before duration", func(a *Animation, f1, f2 *AnimFrame) { f1.X, f1.Duration = 8, -1 }, "frame 1: frame outside the canvas"},
	} {
		a := muxAnimBase()
		c.change(a, &a.Frames[0], &a.Frames[1])
		if got := muxAnimError(a, nil); got != c.want {
			t.Fatalf("%s: the model gives %q, want %q", c.name, got, c.want)
		}
		for _, m := range []*utils.Metadata{nil, {EXIF: []byte("e")}} {
			if err := checkWriteAnimation(a, m); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		}
	}
}

// TestWriteAnimationWrites checks that a failing writer stops
// WriteAnimation, which returns its error.
func TestWriteAnimationWrites(t *testing.T) {
	a := muxAnimBase()
	m := utils.Metadata{ICCProfile: muxTestPayload(3), EXIF: muxTestPayload(5), XMP: muxTestPayload(7)}
	// RIFF+VP8X+ICCP header, ICCP, pad+ANIM+ANMF+VP8L header, VP8L,
	// ANMF+ALPH header, ALPH, pad+VP8 header, VP8, pad+EXIF header, EXIF,
	// pad+XMP header, XMP, pad.
	const calls = 13
	var rw recordWriter
	if err := WriteAnimation(context.Background(), &rw, a, &m); err != nil || len(rw.calls) != calls {
		t.Fatalf("%d Write calls, error %v; want %d calls", len(rw.calls), err, calls)
	}
	for n := range calls {
		w := failAfter{n: n}
		if err := WriteAnimation(context.Background(), &w, a, &m); !errors.Is(err, errBoom) || w.calls != n+1 {
			t.Errorf("writer that fails after %d writes: %d calls, error %v; want %d calls, %v", n, w.calls, err, n+1, errBoom)
		}
	}
	// A short write is an error too.
	if err := WriteAnimation(context.Background(), shortWriter{}, a, &m); err != io.ErrShortWrite {
		t.Errorf("short writer: error %v, want %v", err, io.ErrShortWrite)
	}
}

var errBoom = errors.New("boom")

// failAfter fails at Write call n+1, and counts the calls.
type failAfter struct{ n, calls int }

func (w *failAfter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls > w.n {
		return 0, errBoom
	}
	return len(p), nil
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

// TestWriteAnimationContext checks that a done context stops
// WriteAnimation before the first Write, with ctx.Err() itself, after the
// checks of the animation.
func TestWriteAnimationContext(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancel2 := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel2()
	for _, ctx := range []context.Context{canceled, expired} {
		var w countWriter
		if err := WriteAnimation(ctx, &w, muxAnimBase(), nil); err != ctx.Err() || w.writes != 0 {
			t.Errorf("WriteAnimation with a done context: error %v, %d writes; want %v and none", err, w.writes, ctx.Err())
		}
		bad := muxAnimBase()
		bad.LoopCount = -1
		if err := WriteAnimation(ctx, &w, bad, nil); code(err) != utils.Vp8StatusInvalidParam || w.writes != 0 {
			t.Errorf("WriteAnimation of an invalid animation with a done context: error %v, %d writes; want INVALID_PARAM", err, w.writes)
		}
	}
}

// TestWriteAnimationAllocs checks that WriteAnimation allocates once
// (its header buffer), whatever the number of frames, and AnimationSize
// not at all.
func TestWriteAnimationAllocs(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector allocates")
	}
	for _, n := range []int{1, 100} {
		a := muxAnimBase()
		for len(a.Frames) < n {
			a.Frames = append(a.Frames, a.Frames[len(a.Frames)%2])
		}
		a.Frames = a.Frames[:n]
		m := utils.Metadata{ICCProfile: muxTestPayload(3), XMP: muxTestPayload(4)}
		if allocs := testing.AllocsPerRun(10, func() { _ = WriteAnimation(context.Background(), io.Discard, a, &m) }); allocs > 1 {
			t.Errorf("WriteAnimation of %d frames: %v allocations, want 1 at most", n, allocs)
		}
		if allocs := testing.AllocsPerRun(10, func() { _, _ = AnimationSize(a, &m) }); allocs != 0 {
			t.Errorf("AnimationSize of %d frames: %v allocations, want 0", n, allocs)
		}
	}
}

// TestAnimFrameSize checks that a frame description takes 72 bytes on
// 64-bit platforms, 48 on 32-bit ones: the encoder keeps one per frame
// until the file is written.
func TestAnimFrameSize(t *testing.T) {
	want := uintptr(72)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 48
	}
	if s := unsafe.Sizeof(AnimFrame{}); s != want {
		t.Errorf("AnimFrame is %d bytes, want %d", s, want)
	}
}

// splitFragment returns the payloads of the chunks of a demuxed frame:
// its ALPH chunk (nil if none) and its image chunk.
func splitFragment(b []byte) (alph, img []byte, lossless bool) {
	payload := func() []byte {
		n := uint64(binary.LittleEndian.Uint32(b[4:]))
		p := b[chunkHeaderSize : chunkHeaderSize+n]
		b = b[min(uint64(len(b)), chunkHeaderSize+n+n&1):]
		return p
	}
	if tagIs(b, "ALPH") {
		alph = payload()
	}
	lossless = tagIs(b, "VP8L")
	return alph, payload(), lossless
}

// remuxOf returns the description of the animation data, if Demux takes
// it, as WriteAnimation takes it (remuxDescription). It returns nil for
// still images.
func remuxOf(data []byte) (*Animation, *utils.Metadata) {
	d, err := Demux(data, nil)
	if err != nil || !d.HasAnimation() {
		return nil, nil
	}
	return remuxDescription(&d, data)
}

// remuxDescription returns the description of the animation data, which
// Demux takes as d, as WriteAnimation takes it: the canvas, loop count,
// background and the frames of d, the alpha flag (HasAlpha), and the
// metadata that MetadataChunks gives.
func remuxDescription(d *Demuxed, data []byte) (*Animation, *utils.Metadata) {
	bg := d.Background
	a := &Animation{
		Width: d.CanvasWidth, Height: d.CanvasHeight, LoopCount: d.LoopCount,
		Background: color.NRGBA{R: uint8(bg >> 16), G: uint8(bg >> 8), B: uint8(bg), A: uint8(bg >> 24)},
		HasAlpha:   d.Flags&alphaFlag != 0,
	}
	for _, f := range d.Frames {
		alph, img, lossless := splitFragment(f.Fragment)
		a.Frames = append(a.Frames, AnimFrame{
			X: f.X, Y: f.Y, Width: f.Width, Height: f.Height, Duration: f.Duration,
			Blend: f.Blend, DisposeBackground: f.DisposeBackground, Lossless: lossless, Image: img, ALPH: alph,
		})
	}
	var m utils.Metadata
	m.ICCProfile, m.EXIF, m.XMP = MetadataChunks(data)
	return a, &m
}

// remuxRefusal returns the error, without its status, that WriteAnimation
// must return for a, the description of an animation that Demux takes
// (remuxOf), or "" if it must take a. libwebp's demuxer takes two kinds
// of lossy frame that its muxer or its decoder refuses, and so does Demux;
// WriteAnimation refuses both:
//   - an empty ALPH chunk, which decoders reject;
//   - a 9-byte VP8 payload, whose padding byte completes the 10-byte frame
//     header: the demuxer reads the header from the padded chunk
//     (demux.c:233-236, webp_dec.c:375), libwebp's muxer from the payload
//     alone (muxread.c:94), and VP8GetInfo refuses fewer than 10 bytes
//     (vp8_dec.c:120). A VP8L header is 5 bytes: a padding byte cannot
//     complete it, as a 4-byte payload has none.
//
// The first such frame gives the error, and within a frame the ALPH check
// comes first, as in checkAnimFrame.
func remuxRefusal(a *Animation) string {
	for i, f := range a.Frames {
		switch {
		case f.Lossless:
		case f.ALPH != nil && len(f.ALPH) == 0:
			return fmt.Sprintf("frame %d: empty ALPH payload", i+1)
		case len(f.Image) < vp8FrameHeaderSize:
			return fmt.Sprintf("frame %d: invalid VP8 frame header", i+1)
		}
	}
	return ""
}

// remuxFlags returns the VP8X flags of the remux of data, an animation
// that Demux takes as d: the animation flag; the alpha flag if data has
// it or a frame of d has alpha; and the flag of each metadata chunk that
// MetadataChunks gives with a payload, the chunks the remux holds. So the
// remux can gain the alpha flag, never lose it, and it loses a metadata
// flag without its chunk, or with an empty one (as it loses a metadata
// chunk without its flag, which MetadataChunks does not give).
func remuxFlags(d *Demuxed, data []byte) byte {
	flags := d.Flags & (animationFlag | alphaFlag)
	for _, f := range d.Frames {
		if f.HasAlpha {
			flags |= alphaFlag
		}
	}
	icc, exif, xmp := MetadataChunks(data)
	for _, c := range []struct {
		p    []byte
		flag byte
	}{{icc, iccpFlag}, {exif, exifFlag}, {xmp, xmpFlag}} {
		if len(c.p) > 0 {
			flags |= c.flag
		}
	}
	return flags
}

// checkRemux checks mux∘demux on data: if Demux takes data as an
// animation, WriteAnimation takes what Demux and MetadataChunks report,
// or refuses it, before any write, with the error remuxRefusal gives; it
// writes a file that demuxes to it, with the canvas, frames, background,
// loop count and metadata of data; and the remux of that file is that
// file. The VP8X flags of the remux are not always those of data but
// those of remuxFlags: the alpha flag is set if data has it or a frame
// has alpha, and a metadata flag only for a metadata chunk written.
func checkRemux(data []byte) error {
	d, err := Demux(data, nil)
	if err != nil || !d.HasAnimation() {
		return nil
	}
	a, m := remuxDescription(&d, data)
	var buf bytes.Buffer
	if err := WriteAnimation(context.Background(), &buf, a, m); err != nil {
		want := remuxRefusal(a)
		if want == "" {
			return fmt.Errorf("remux: %v", err)
		}
		if want = "VP8_STATUS_INVALID_PARAM: " + want; err.Error() != want || buf.Len() != 0 {
			return fmt.Errorf("remux: %v after %d bytes, want %q before any", err, buf.Len(), want)
		}
		return nil
	}
	if want := remuxRefusal(a); want != "" {
		return fmt.Errorf("remux: WriteAnimation takes the animation, want %q", want)
	}
	if err := checkMuxDemux(a, m, buf.Bytes()); err != nil {
		return fmt.Errorf("remux: %v", err)
	}
	// checkMuxDemux has found the flags of muxAnimFlags on the remux.
	if got, want := muxAnimFlags(a, m), remuxFlags(&d, data); got != want {
		return fmt.Errorf("remux: flags %#x from %#x, want %#x", got, d.Flags, want)
	}
	a2, m2 := remuxOf(buf.Bytes())
	var again bytes.Buffer
	if err := WriteAnimation(context.Background(), &again, a2, m2); err != nil || !bytes.Equal(again.Bytes(), buf.Bytes()) {
		return fmt.Errorf("the remux of the remux differs: %v\n%x\n%x", err, again.Bytes(), buf.Bytes())
	}
	return nil
}

// remuxRefusalCase is an animation that Demux takes and WriteAnimation,
// given what Demux reports of it, refuses with err (remuxRefusal).
type remuxRefusalCase struct {
	name string
	data []byte
	err  string
}

// remuxRefusals returns animations of the two kinds of frame that
// remuxRefusal names, on dmxAnim's 4×4 canvas, two frames each. They are
// among demuxInputs, so the demuxer's sweep and fuzzer and
// TestWriteAnimationRemux run checkRemux on them.
func remuxRefusals() []remuxRefusalCase {
	// A 4×4 VP8 payload of 9 bytes: its padding byte, 0, is the high
	// byte of the frame's height.
	vp8x9 := chunkSized("VP8 ", 9, vp8Of(4, 4)...)
	alph0 := metaChunk("ALPH", nil)
	return []remuxRefusalCase{
		{"vp8_9_bytes", dmxAnim(anmfOf(0, 0, 4, 4, 100, 0, vp8x9), dmxF(0, 0)), "frame 1: invalid VP8 frame header"},
		{"vp8_9_bytes_alph", dmxAnim(dmxF(0, 0), anmfOf(0, 0, 4, 4, 100, 0, dmxA1, vp8x9)), "frame 2: invalid VP8 frame header"},
		{"alph_empty", dmxAnim(dmxF(0, 0), anmfOf(0, 0, 1, 1, 50, 2, alph0, dmxV1)), "frame 2: empty ALPH payload"},
		{"alph_empty_vp8_9_bytes", dmxAnim(anmfOf(0, 0, 4, 4, 100, 0, alph0, vp8x9), anmfOf(0, 0, 1, 1, 50, 2, alph0, dmxV1)), "frame 1: empty ALPH payload"},
		{"vp8_9_bytes_then_alph_empty", dmxAnim(anmfOf(0, 0, 4, 4, 100, 0, vp8x9), anmfOf(0, 0, 1, 1, 50, 2, alph0, dmxV1)), "frame 1: invalid VP8 frame header"},
	}
}

// TestWriteAnimationRemuxRefusals checks the animations of remuxRefusals:
// Demux takes them, as libwebp's demuxer does (TestInteropRemuxRefusals),
// WriteAnimation refuses what Demux reports of them with the expected
// error and writes nothing, and checkRemux passes them. remuxRefusal
// names that error, and no other: none for frames the writer takes, a
// short VP8L payload among them.
func TestWriteAnimationRemuxRefusals(t *testing.T) {
	for _, c := range remuxRefusals() {
		d, err := Demux(c.data, nil)
		if err != nil || d.FrameCount != 2 {
			t.Errorf("%s: Demux: %d frames, %v; want 2", c.name, d.FrameCount, err)
			continue
		}
		if err := checkDemux(c.data); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		a, m := remuxOf(c.data)
		var w countWriter
		if err := WriteAnimation(context.Background(), &w, a, m); code(err) != utils.Vp8StatusInvalidParam || err.Error() != "VP8_STATUS_INVALID_PARAM: "+c.err || w.writes != 0 {
			t.Errorf("%s: WriteAnimation: %v after %d writes, want %q before any", c.name, err, w.writes, c.err)
		}
		if got := remuxRefusal(a); got != c.err {
			t.Errorf("%s: remuxRefusal %q, want %q", c.name, got, c.err)
		}
		if err := checkRemux(c.data); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// remuxRefusal of edits of muxAnimBase, and WriteAnimation's error.
	for _, tt := range []struct {
		name        string
		edit        func(f1, f2 *AnimFrame)
		want, write string
	}{
		{"base", func(f1, f2 *AnimFrame) {}, "", ""},
		{"VP8 of 10 bytes", func(f1, f2 *AnimFrame) { f2.Image = vp8Of(4, 5) }, "", ""},
		{"VP8 of 9 bytes", func(f1, f2 *AnimFrame) { f2.Image = vp8Of(4, 5)[:9] }, "frame 2: invalid VP8 frame header", "frame 2: invalid VP8 frame header"},
		{"VP8 of 9 bytes, empty ALPH", func(f1, f2 *AnimFrame) { f2.Image, f2.ALPH = vp8Of(4, 5)[:9], []byte{} }, "frame 2: empty ALPH payload", "frame 2: empty ALPH payload"},
		// Demux never reports one: a VP8L header is 5 bytes.
		{"VP8L of 4 bytes", func(f1, f2 *AnimFrame) { f1.Image = f1.Image[:4] }, "", "frame 1: invalid VP8L header"},
	} {
		a := muxAnimBase()
		tt.edit(&a.Frames[0], &a.Frames[1])
		if got := remuxRefusal(a); got != tt.want {
			t.Errorf("remuxRefusal of %s: %q, want %q", tt.name, got, tt.want)
		}
		err := WriteAnimation(context.Background(), io.Discard, a, nil)
		if want := "VP8_STATUS_INVALID_PARAM: " + tt.write; tt.write == "" && err != nil || tt.write != "" && (err == nil || err.Error() != want) {
			t.Errorf("WriteAnimation of %s: %v, want %q", tt.name, err, tt.write)
		}
	}
}

// TestWriteAnimationRemux checks mux∘demux on the animations among the
// inputs of the demuxer's tests (checkRemux), and that the animated
// fixtures that libwebp's muxer wrote, through webpmux, gif2webp or
// img2webp, come back byte for byte.
func TestWriteAnimationRemux(t *testing.T) {
	n := 0
	for _, data := range demuxInputs(t) {
		if a, _ := remuxOf(data); a != nil {
			n++
		}
		if err := checkRemux(data); err != nil {
			t.Errorf("%v\ninput: %x", err, data)
		}
	}
	if n < 40 {
		t.Errorf("%d animations among the inputs, want 40 at least", n)
	}
	names, err := filepath.Glob(filepath.Join(animFixtureDir, "*.webp"))
	if err != nil {
		t.Fatal(err)
	}
	names = append(names, "testdata/anim.webp", "../../decoder/testdata/webpmux_anim.webp")
	same := 0
	for _, name := range names {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		a, m := remuxOf(data)
		base := filepath.Base(name)
		canonical := !strings.HasPrefix(base, "craft_")
		if a == nil {
			if canonical {
				t.Errorf("%s: not an animation the demuxer takes", base)
			}
			continue
		}
		var buf bytes.Buffer
		if err := WriteAnimation(context.Background(), &buf, a, m); err != nil {
			t.Errorf("%s: %v", base, err)
			continue
		}
		if canonical {
			if !bytes.Equal(buf.Bytes(), data) {
				t.Errorf("%s: the remux differs from the file", base)
			}
			same++
		}
	}
	if same < 15 {
		t.Errorf("%d fixtures remuxed, want 15 at least", same)
	}
	t.Logf("%d animations among the inputs; %d fixtures remuxed byte for byte", n, same)
}

// TestWriteAnimationRemuxFlags checks the VP8X flags of remuxes
// (remuxFlags): the remux keeps the alpha flag and gains it from frames
// with alpha, and keeps a metadata flag only with its chunk, which must
// not be empty.
func TestWriteAnimationRemuxFlags(t *testing.T) {
	const anim, alpha, icc, exif, xmp = animationFlag, alphaFlag, iccpFlag, exifFlag, xmpFlag
	// 4×4 animations of a 1×1 lossy frame without alpha (dmxF has
	// alpha: its VP8L header has the alpha bit).
	opaque := anmfOf(0, 0, 1, 1, 100, 0, dmxV1)
	file := func(flags byte, chunks ...[]byte) []byte {
		return riffOf(append([][]byte{vp8xOf(flags, 4, 4), animOf(0, 0)}, chunks...)...)
	}
	fixture := readFixture(t, "anim.webp")
	withFlag := func(flag byte) []byte {
		b := bytes.Clone(fixture)
		b[riffHeaderSize+chunkHeaderSize] |= flag
		return b
	}
	craft, err := os.ReadFile(filepath.Join(animFixtureDir, "craft_vp8x_alpha_flag_off.webp"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name        string
		data        []byte
		flags, want byte
	}{
		{"opaque", file(anim, opaque), anim, anim},
		{"alpha flag without alpha", file(anim|alpha, opaque), anim | alpha, anim | alpha},
		{"alpha without the flag", file(anim, opaque, dmxF(0, 0)), anim, anim | alpha},
		{"lossy alpha without the flag", file(anim, dmxFL()), anim, anim | alpha},
		{"EXIF flag without EXIF", file(anim|exif, opaque), anim | exif, anim},
		{"EXIF flag with empty EXIF", file(anim|exif, opaque, metaChunk("EXIF", nil)), anim | exif, anim},
		{"EXIF flag with EXIF", file(anim|exif, opaque, metaChunk("EXIF", []byte("ex"))), anim | exif, anim | exif},
		{"XMP without the flag", file(anim, opaque, metaChunk("XMP ", []byte("x"))), anim, anim},
		{"ICC flag without ICCP", file(anim|icc, opaque), anim | icc, anim},
		{"ICC flag with empty ICCP", riffOf(vp8xOf(anim|icc, 4, 4), metaChunk("ICCP", nil), animOf(0, 0), opaque), anim | icc, anim},
		{"every flag, no chunks", file(anim|alpha|icc|exif|xmp, opaque), anim | alpha | icc | exif | xmp, anim | alpha},
		{"every flag, every chunk", riffOf(vp8xOf(anim|icc|exif|xmp, 4, 4), metaChunk("ICCP", []byte("i")), animOf(0, 0), opaque,
			metaChunk("EXIF", []byte("e")), metaChunk("XMP ", []byte("x"))), anim | icc | exif | xmp, anim | icc | exif | xmp},
		{"anim.webp", fixture, anim | alpha, anim | alpha},
		{"anim.webp, EXIF flag", withFlag(exif), anim | alpha | exif, anim | alpha},
		{"anim.webp, ICC flag", withFlag(icc), anim | alpha | icc, anim | alpha},
		{"anim.webp, XMP flag", withFlag(xmp), anim | alpha | xmp, anim | alpha},
		{"craft_vp8x_alpha_flag_off.webp", craft, anim, anim | alpha},
	} {
		d, err := Demux(c.data, nil)
		if err != nil || d.Flags != c.flags {
			t.Errorf("%s: Demux: flags %#x, %v; want %#x", c.name, d.Flags, err, c.flags)
			continue
		}
		if got := remuxFlags(&d, c.data); got != c.want {
			t.Errorf("%s: remuxFlags %#x, want %#x", c.name, got, c.want)
		}
		a, m := remuxOf(c.data)
		var buf bytes.Buffer
		if err := WriteAnimation(context.Background(), &buf, a, m); err != nil {
			t.Errorf("%s: WriteAnimation: %v", c.name, err)
			continue
		}
		if r, err := Demux(buf.Bytes(), nil); err != nil || r.Flags != c.want {
			t.Errorf("%s: the remux has flags %#x, %v; want %#x", c.name, r.Flags, err, c.want)
		}
		if err := checkRemux(c.data); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
