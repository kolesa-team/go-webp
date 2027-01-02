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
	"image/color/palette"
	"image/draw"
	"image/gif"
	"io"
	"os"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// Encoding an animation: each frame is the whole canvas, shown for its
// duration. The encoder keeps only what changes from the frame before, so
// a frame may be one image that the caller redraws between the calls.
func ExampleAnimationEncoder() {
	canvas := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	draw.Draw(canvas, canvas.Rect, image.NewUniform(color.NRGBA{40, 80, 120, 255}), image.Point{}, draw.Src)
	square := image.NewUniform(color.NRGBA{250, 200, 0, 255})

	opts, err := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	if err != nil {
		panic(err)
	}
	e, err := encoder.NewAnimationEncoder(64, 48, opts, &encoder.AnimationOptions{LoopCount: 0}) // 0: forever
	if err != nil {
		panic(err)
	}
	defer e.Release()
	for i := range 3 {
		draw.Draw(canvas, image.Rect(8+16*i, 16, 24+16*i, 32), square, image.Point{}, draw.Src)
		if err := e.AddFrame(canvas, 200*time.Millisecond); err != nil {
			panic(err)
		}
	}
	size := e.Size() // the bytes Encode writes, for two frames or more
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		panic(err)
	}
	fmt.Println("Size before Encode is the file:", size == int64(buf.Len()))

	a, err := decoder.NewAnimationDecoder(&buf, nil)
	if err != nil {
		panic(err)
	}
	defer a.Release()
	info := a.Info()
	fmt.Printf("%dx%d, %d frames, %v\n", info.Width, info.Height, info.FrameCount, info.Duration)
	for {
		_, frame, err := a.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			panic(err)
		}
		fmt.Println(frame.Index, frame.Start, frame.Duration, frame.Rect)
	}
	// Output:
	// Size before Encode is the file: true
	// 64x48, 3 frames, 600ms
	// 0 0s 200ms (0,0)-(64,48)
	// 1 200ms 200ms (24,16)-(40,32)
	// 2 400ms 200ms (40,16)-(56,32)
}

var (
	errTooLarge = errors.New("too large")
	errNoGain   = errors.New("no smaller than the original")
)

// fit returns the size of a w x h picture scaled down to fit in a square
// of side maxSide, or w x h if it fits.
func fit(w, h, maxSide int) (int, int) {
	if w <= maxSide && h <= maxSide {
		return w, h
	}
	if w >= h {
		return maxSide, max(1, (h*maxSide+w/2)/w)
	}
	return max(1, (w*maxSide+h/2)/h), maxSide
}

// resizeStill is the path of a still picture: decoded, scaled unless scale
// is empty, and encoded by Encoder, which also takes TargetSize and
// TargetPsnr.
func resizeStill(ctx context.Context, data []byte, scale image.Rectangle, out io.Writer) error {
	d, err := decoder.NewDecoderBytes(data, &decoder.Options{Scale: scale})
	if err != nil {
		return err
	}
	img, err := d.DecodeContext(ctx)
	if err != nil {
		return err
	}
	opts, _ := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	e, err := encoder.NewEncoder(img, opts)
	if err != nil {
		return err
	}
	defer e.Release()
	return e.EncodeContext(ctx, out)
}

// transcodeWebP scales a WebP file down to fit in maxSide x maxSide,
// keeping its animation, with the limits and the deadline of a service.
func transcodeWebP(ctx context.Context, data []byte, maxSide int, out io.Writer) error {
	d, err := decoder.NewDecoderBytes(data, nil) // data is not copied
	if err != nil {
		return err // decoder.StatusCode(err) tells a truncated file from a corrupt one
	}
	f := d.GetFeatures()
	w, h := fit(f.Width, f.Height, maxSide)
	var scale image.Rectangle // empty: no scaling
	if w != f.Width || h != f.Height {
		// Not at the same size: resampling would change the colors of
		// translucent pixels for nothing.
		scale = image.Rect(0, 0, w, h)
	}
	if !f.HasAnimation {
		// AnimationDecoder would take a still picture as one frame, but
		// Encoder takes TargetSize and TargetPsnr, which an animation does
		// not.
		return resizeStill(ctx, data, scale, out)
	}
	if w > 16383 || h > 16383 {
		// A canvas may be wider, within MaxPixels: NewAnimationEncoder
		// takes sides up to 16383.
		return errTooLarge
	}
	// The limits bound the encoder's work too: MaxTotalPixels counts the
	// frames times the larger of the canvas and the Scale output, and
	// each frame the encoder takes is the output canvas.
	a, err := d.Animation(&decoder.Options{Scale: scale, Limits: decoder.Limits{
		MaxPixels: 4096 * 4096, MaxFrames: 2000, MaxTotalPixels: 1 << 28,
	}})
	if errors.Is(err, decoder.ErrLimitExceeded) {
		return errTooLarge
	} else if err != nil {
		return err
	}
	defer a.Release()
	in := a.Info()
	encOpts, _ := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	encOpts.Metadata = &utils.Metadata{ICCProfile: a.Metadata().ICCProfile}
	enc, err := encoder.NewAnimationEncoder(in.Width, in.Height, encOpts, &encoder.AnimationOptions{
		LoopCount:  in.LoopCount,
		Background: in.Background,
	})
	if err != nil {
		return err
	}
	defer enc.Release()
	for {
		img, fi, err := a.NextContext(ctx)
		if err == io.EOF {
			break
		} else if err != nil {
			return err // the frames so far are dropped
		}
		// img is the decoder's canvas, valid until the next call: the
		// encoder does not keep it.
		if err := enc.AddFrameContext(ctx, img, fi.Duration); err != nil {
			return err
		}
		if enc.Size() >= int64(len(data)) {
			return errNoGain // serve the original
		}
	}
	// Size is the file for two frames or more. When the frames reduce to
	// one that does not cover the canvas, Encode codes the whole canvas as
	// a still picture, which can be larger: check the file itself.
	var buf bytes.Buffer
	if err := enc.EncodeContext(ctx, &buf); err != nil {
		return err
	}
	if buf.Len() >= len(data) {
		return errNoGain
	}
	_, err = buf.WriteTo(out)
	return err
}

// Transcoding an animated WebP file, scaled down, with a deadline: the
// frames go from the decoder to the encoder one at a time, the loop stops
// as soon as the output reaches the size of the original, and the file is
// served only if it is smaller. data may be reused once transcodeWebP has
// returned.
func ExampleAnimationEncoder_transcode() {
	data, err := os.ReadFile("../decoder/testdata/anim/gif_lossy.webp")
	if err != nil {
		panic(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := transcodeWebP(ctx, data, 32, &out); err != nil {
		panic(err)
	}
	a, err := decoder.NewAnimationDecoder(&out, nil)
	if err != nil {
		panic(err)
	}
	defer a.Release()
	info := a.Info()
	fmt.Printf("%dx%d, %d frames, %d plays, %v, smaller: %v\n", info.Width, info.Height, info.FrameCount, info.LoopCount, info.Duration, out.Len() < len(data))
	// Output:
	// 32x26, 5 frames, 4 plays, 550ms, smaller: true
}

// webpLoopCount returns the loop count of a WebP file for that of a GIF
// (gif.GIF.LoopCount), as gif2webp converts it: 0 (forever) stays 0, -1
// (no loop extension) plays once, and n more plays are n+1, up to 65535.
func webpLoopCount(gifLoop int) int {
	switch {
	case gifLoop == 0:
		return 0
	case gifLoop < 0:
		return 1
	}
	return min(gifLoop+1, 65535)
}

// gifToWebP encodes a decoded GIF as an animated WebP file, losslessly: its
// frames are drawn on a canvas the size of the logical screen, transparent
// where no frame has drawn, then disposed of as each frame asks. A delay
// of 10 ms or less is shown for 100 ms, as browsers and gif2webp do.
func gifToWebP(g *gif.GIF, out io.Writer) error {
	w, h := g.Config.Width, g.Config.Height
	opts, _ := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	enc, err := encoder.NewAnimationEncoder(w, h, opts, &encoder.AnimationOptions{LoopCount: webpLoopCount(g.LoopCount)})
	if err != nil {
		return err
	}
	defer enc.Release()
	canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
	var saved *image.NRGBA
	for i, frame := range g.Image {
		r := frame.Bounds().Intersect(canvas.Rect)
		disposal := byte(gif.DisposalNone)
		if i < len(g.Disposal) {
			disposal = g.Disposal[i]
		}
		if disposal == gif.DisposalPrevious {
			saved = image.NewNRGBA(r)
			draw.Draw(saved, r, canvas, r.Min, draw.Src)
		}
		draw.Draw(canvas, r, frame, r.Min, draw.Over) // the transparent index keeps the canvas
		delay := time.Duration(g.Delay[i]) * 10 * time.Millisecond
		if delay <= 10*time.Millisecond {
			delay = 100 * time.Millisecond
		}
		if err := enc.AddFrame(canvas, delay); err != nil {
			return err
		}
		switch disposal {
		case gif.DisposalBackground:
			draw.Draw(canvas, r, image.Transparent, image.Point{}, draw.Src)
		case gif.DisposalPrevious:
			draw.Draw(canvas, r, saved, r.Min, draw.Src)
		}
	}
	return enc.Encode(out)
}

// Converting a GIF: image/gif gives the frames as they are stored, each a
// part of the screen to draw over what is there, and AnimationEncoder takes
// the whole canvas after each one.
func ExampleAnimationEncoder_gif() {
	// A GIF of four frames: a background with a box and a transparent
	// corner; a square moved over it and then taken away (disposal to
	// the previous frame); the box grown, in a frame of its own, and then
	// cleared (disposal to the background); a mark in another place,
	// shown over the cleared box.
	pal := color.Palette{color.Transparent, palette.WebSafe[5], palette.WebSafe[180], color.White}
	full := image.NewPaletted(image.Rect(0, 0, 40, 30), pal)
	draw.Draw(full, full.Rect, image.NewUniform(pal[1]), image.Point{}, draw.Src)
	draw.Draw(full, image.Rect(5, 5, 15, 15), image.NewUniform(pal[3]), image.Point{}, draw.Src)
	draw.Draw(full, image.Rect(30, 0, 40, 10), image.NewUniform(pal[0]), image.Point{}, draw.Src)
	moved := image.NewPaletted(image.Rect(20, 10, 32, 22), pal) // index 0: transparent
	draw.Draw(moved, image.Rect(22, 12, 30, 20), image.NewUniform(pal[2]), image.Point{}, draw.Src)
	box := image.NewPaletted(image.Rect(3, 3, 17, 17), pal)
	draw.Draw(box, box.Rect, image.NewUniform(pal[3]), image.Point{}, draw.Src)
	mark := image.NewPaletted(image.Rect(32, 22, 38, 28), pal)
	draw.Draw(mark, mark.Rect, image.NewUniform(pal[2]), image.Point{}, draw.Src)
	var file bytes.Buffer
	err := gif.EncodeAll(&file, &gif.GIF{
		Image:     []*image.Paletted{full, moved, box, mark},
		Delay:     []int{50, 0, 120, 30}, // hundredths of a second
		Disposal:  []byte{gif.DisposalNone, gif.DisposalPrevious, gif.DisposalBackground, gif.DisposalNone},
		LoopCount: 2, // three plays
	})
	if err != nil {
		panic(err)
	}

	g, err := gif.DecodeAll(&file)
	if err != nil {
		panic(err)
	}
	var out bytes.Buffer
	if err := gifToWebP(g, &out); err != nil {
		panic(err)
	}
	a, err := decoder.NewAnimationDecoder(&out, nil)
	if err != nil {
		panic(err)
	}
	defer a.Release()
	info := a.Info()
	fmt.Printf("%dx%d, %d frames, %d plays\n", info.Width, info.Height, info.FrameCount, info.LoopCount)
	for {
		img, frame, err := a.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			panic(err)
		}
		fmt.Println(frame.Index, frame.Duration, frame.Rect, img.NRGBAAt(4, 4), img.NRGBAAt(25, 15), img.NRGBAAt(35, 5))
	}
	// Output:
	// 40x30, 4 frames, 3 plays
	// 0 500ms (0,0)-(40,30) {0 0 255 255} {0 0 255 255} {0 0 0 0}
	// 1 100ms (22,12)-(30,20) {0 0 255 255} {255 0 0 255} {0 0 0 0}
	// 2 1.2s (2,2)-(30,20) {255 255 255 255} {0 0 255 255} {0 0 0 0}
	// 3 300ms (2,2)-(38,28) {0 0 0 0} {0 0 255 255} {0 0 0 0}
}
