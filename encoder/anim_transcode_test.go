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

package encoder_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"io"
	"os"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// The tests of transcodeWebP and gifToWebP, the functions of
// ExampleAnimationEncoder_transcode and ExampleAnimationEncoder_gif that
// services copy, on the inputs their checks are there for.

// stillPayload returns the image payload of Encoder's file of img with o,
// for an ANMF frame.
func stillPayload(t *testing.T, img image.Image, o *encoder.Options) []byte {
	t.Helper()
	e, err := encoder.NewEncoder(img, o)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Release()
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	p, err := container.Parse(buf.Bytes())
	if err != nil || p.ALPH != nil {
		t.Fatalf("Parse: %v, ALPH %d bytes", err, len(p.ALPH))
	}
	return p.Chunk()
}

// writeAnimation returns the file of a.
func writeAnimation(t *testing.T, a *container.Animation) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := container.WriteAnimation(context.Background(), &buf, a, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestTranscodeWebPStill checks that a still picture that already fits is
// decoded without Scale: its file is Encoder's file of the plain decode,
// whose translucent pixels a resampling at the same size would change.
func TestTranscodeWebPStill(t *testing.T) {
	data, err := os.ReadFile("../decoder/testdata/webpmux_alpha.webp") // 17x33, lossy with alpha
	if err != nil {
		t.Fatal(err)
	}
	d, err := decoder.NewDecoderBytes(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	img, err := d.Decode()
	if err != nil {
		t.Fatal(err)
	}
	opts, _ := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	e, err := encoder.NewEncoder(img, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Release()
	var want, got bytes.Buffer
	if err := e.Encode(&want); err != nil {
		t.Fatal(err)
	}
	if err := transcodeWebP(context.Background(), data, 4096, &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Errorf("a still that fits: %d bytes, not Encoder's %d of the picture as decoded", got.Len(), want.Len())
	}
}

// TestTranscodeWebPWideCanvas checks that an animated canvas wider than
// NewAnimationEncoder takes, within the decoder's MaxPixels, is refused as
// too large.
func TestTranscodeWebPWideCanvas(t *testing.T) {
	o, _ := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	px := stillPayload(t, image.NewNRGBA(image.Rect(0, 0, 1, 1)), o)
	data := writeAnimation(t, &container.Animation{Width: 20000, Height: 2, Frames: []container.AnimFrame{
		{Width: 1, Height: 1, Duration: 100, Lossless: true, Image: px},
		{X: 2, Width: 1, Height: 1, Duration: 100, Lossless: true, Image: px},
	}})
	if err := transcodeWebP(context.Background(), data, 30000, io.Discard); !errors.Is(err, errTooLarge) {
		t.Errorf("a 20000x2 canvas: %v, want errTooLarge", err)
	}
}

// TestTranscodeWebPStillGrows checks the case where Size is not the file:
// an animation whose frames reduce to one that does not cover the canvas,
// here a 32x32 picture on a 1024x1024 canvas, is written as a still
// picture of the whole canvas, larger than the original although Size
// stays below it. transcodeWebP must serve the original.
func TestTranscodeWebPStillGrows(t *testing.T) {
	f, err := os.Open("../test_data/images/source.jpg")
	if err != nil {
		t.Fatal(err)
	}
	src, err := jpeg.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	sticker := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	draw.Draw(sticker, sticker.Rect, src, src.Bounds().Min.Add(image.Pt(400, 600)), draw.Src)
	o, _ := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	const side = 1024
	data := writeAnimation(t, &container.Animation{Width: side, Height: side, Frames: []container.AnimFrame{
		{X: 64, Y: 64, Width: 32, Height: 32, Duration: 500, Lossless: true, Image: stillPayload(t, sticker, o)},
	}})

	// The premise: AnimationEncoder, as transcodeWebP runs it, reports a
	// Size below the original and writes a file above it.
	canvas := image.NewNRGBA(image.Rect(0, 0, side, side))
	draw.Draw(canvas, image.Rect(64, 64, 96, 96), sticker, image.Point{}, draw.Src)
	lossy, _ := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	enc, err := encoder.NewAnimationEncoder(side, side, lossy, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Release()
	if err := enc.AddFrame(canvas, 500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	var file bytes.Buffer
	if err := enc.Encode(&file); err != nil {
		t.Fatal(err)
	}
	t.Logf("original %d bytes; Size %d, still %d bytes", len(data), enc.Size(), file.Len())
	if enc.Size() >= int64(len(data)) || file.Len() <= len(data) {
		t.Fatalf("original %d bytes, Size %d, still %d bytes: not the case of this test", len(data), enc.Size(), file.Len())
	}

	var out bytes.Buffer
	if err := transcodeWebP(context.Background(), data, 4096, &out); !errors.Is(err, errNoGain) || out.Len() != 0 {
		t.Errorf("transcodeWebP: %v, %d bytes written; want errNoGain and nothing written", err, out.Len())
	}
}

// TestTranscodeWebPLimits checks that an animation past any of the
// decoder's limits that transcodeWebP sets is refused as errTooLarge, not
// with the decoder's *LimitError. The frames times the canvas are bounded
// by MaxTotalPixels: 17 frames on a 4096x4096 canvas are past 1<<28.
func TestTranscodeWebPLimits(t *testing.T) {
	o, _ := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	px := stillPayload(t, image.NewNRGBA(image.Rect(0, 0, 1, 1)), o)
	frames := func(n int) []container.AnimFrame {
		fs := make([]container.AnimFrame, n)
		for i := range fs {
			fs[i] = container.AnimFrame{X: int32(2 * (i % 2)), Width: 1, Height: 1, Duration: 100, Lossless: true, Image: px}
		}
		return fs
	}
	for _, c := range []struct {
		limit decoder.Limit
		a     *container.Animation
	}{
		{decoder.LimitFrames, &container.Animation{Width: 3, Height: 1, Frames: frames(2001)}},
		{decoder.LimitPixels, &container.Animation{Width: 4097, Height: 4096, Frames: frames(2)}},
		{decoder.LimitTotalPixels, &container.Animation{Width: 4096, Height: 4096, Frames: frames(17)}},
	} {
		data := writeAnimation(t, c.a)
		// The premise: the decoder refuses the file for that limit.
		d, err := decoder.NewDecoderBytes(data, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.Animation(&decoder.Options{Limits: decoder.Limits{MaxPixels: 4096 * 4096, MaxFrames: 2000, MaxTotalPixels: 1 << 28}})
		var le *decoder.LimitError
		if !errors.As(err, &le) || le.Limit != c.limit {
			t.Fatalf("%dx%d, %d frames: %v, want a *LimitError for %s", c.a.Width, c.a.Height, len(c.a.Frames), err, c.limit)
		}
		if err := transcodeWebP(context.Background(), data, 4096, io.Discard); !errors.Is(err, errTooLarge) {
			t.Errorf("%dx%d, %d frames (past %s): %v, want errTooLarge", c.a.Width, c.a.Height, len(c.a.Frames), c.limit, err)
		}
	}
}

// TestTranscodeWebPKeeps checks that transcodeWebP keeps the ICC profile,
// the background and the loop count of the original.
func TestTranscodeWebPKeeps(t *testing.T) {
	f, err := os.Open("../test_data/images/source.jpg")
	if err != nil {
		t.Fatal(err)
	}
	src, err := jpeg.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	icc := bytes.Repeat([]byte{1, 2, 3, 4}, 16)
	bg := color.NRGBA{10, 20, 30, 128}
	o, _ := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	o.Metadata = &utils.Metadata{ICCProfile: icc}
	const w, h = 128, 96
	e, err := encoder.NewAnimationEncoder(w, h, o, &encoder.AnimationOptions{LoopCount: 3, Background: bg})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Release()
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range 3 {
		draw.Draw(canvas, canvas.Rect, src, src.Bounds().Min.Add(image.Pt(300+8*i, 500)), draw.Src)
		if err := e.AddFrame(canvas, 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	var in, out bytes.Buffer
	if err := e.Encode(&in); err != nil {
		t.Fatal(err)
	}
	if err := transcodeWebP(context.Background(), in.Bytes(), 64, &out); err != nil {
		t.Fatal(err)
	}
	a, err := decoder.NewAnimationDecoder(&out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	info := a.Info()
	if info.Width != 64 || info.Height != 48 || info.FrameCount != 3 {
		t.Errorf("%dx%d, %d frames, want 64x48 and 3", info.Width, info.Height, info.FrameCount)
	}
	if info.Background != bg || info.LoopCount != 3 {
		t.Errorf("background %v, loop count %d, want %v and 3", info.Background, info.LoopCount, bg)
	}
	if got := a.Metadata().ICCProfile; !bytes.Equal(got, icc) {
		t.Errorf("ICC profile of %d bytes, want the original's %d", len(got), len(icc))
	}
}

// TestWebPLoopCount checks the loop counts of gifToWebP, as gif2webp
// converts them, at their edges.
func TestWebPLoopCount(t *testing.T) {
	for _, c := range [][2]int{{0, 0}, {-1, 1}, {1, 2}, {2, 3}, {65534, 65535}, {65535, 65535}} {
		if got := webpLoopCount(c[0]); got != c[1] {
			t.Errorf("webpLoopCount(%d) = %d, want %d", c[0], got, c[1])
		}
	}
}

// TestGIFToWebPLoopCount converts GIFs of two frames whose loop counts are
// at the edges of webpLoopCount: no loop extension (one play), forever,
// and 65535 more plays, which the WebP file cannot count past 65535.
func TestGIFToWebPLoopCount(t *testing.T) {
	pal := color.Palette{color.Black, color.White}
	a := image.NewPaletted(image.Rect(0, 0, 4, 4), pal)
	b := image.NewPaletted(image.Rect(0, 0, 4, 4), pal)
	b.SetColorIndex(1, 2, 1)
	for _, c := range [][2]int{{-1, 1}, {0, 0}, {65535, 65535}} {
		name := fmt.Sprintf("GIF LoopCount %d", c[0])
		var file bytes.Buffer
		if err := gif.EncodeAll(&file, &gif.GIF{Image: []*image.Paletted{a, b}, Delay: []int{10, 10}, LoopCount: c[0]}); err != nil {
			t.Fatal(err)
		}
		g, err := gif.DecodeAll(&file)
		if err != nil || g.LoopCount != c[0] {
			t.Fatalf("%s: decoded with LoopCount %v (%v)", name, g.LoopCount, err)
		}
		var out bytes.Buffer
		if err := gifToWebP(g, &out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		d, err := decoder.NewAnimationDecoder(&out, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if info := d.Info(); info.FrameCount != 2 || info.LoopCount != c[1] {
			t.Errorf("%s: %d frames, loop count %d, want 2 and %d", name, info.FrameCount, info.LoopCount, c[1])
		}
		d.Release()
	}
}
