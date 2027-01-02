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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/internal/bufpool"
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

var _ = assertComparable[AnimationOptions]

// The invariants of the behaviour contract that concern AnimationEncoder
// (K6 and K9 of the design) are checked by the tests that carry their
// number:
//   - K6, the same bytes on amd64, arm64 and purego and at any
//     ThreadLevel: TestContractK6Identity (pinned hashes) and
//     TestContractK6Determinism (ThreadLevel and GOMAXPROCS). The round
//     trip keeps the durations, the loop count and the pixels, exactly
//     for lossless: TestContractK6LosslessRoundTrip (lossy pixels:
//     TestAnimationEncoderLossyDrift and TestAnimationEncoderDriftLong).
//     Identical frames merge into one with the sum of their durations:
//     TestContractK6Durations. One frame gives a still picture, Encoder's
//     file of an NRGBA frame: TestContractK6Still.
//   - K9, the VP8X alpha flag is set once an input frame has an alpha
//     below 255: TestContractK9AlphaFlag and TestContractK9HasAlpha.

// animFrames is the input of an animation: frames and their durations.
type animFrames struct {
	imgs []image.Image
	durs []time.Duration
}

func (f *animFrames) add(img image.Image, d time.Duration) {
	f.imgs = append(f.imgs, img)
	f.durs = append(f.durs, d)
}

// encodeAnim encodes in with o and a on a w x h canvas and returns the
// file, the encoder (released by the test's cleanup) and, for each frame
// of the file, the indices of the input frames it shows (one, and those
// merged into it). Fillers are not expected.
func encodeAnim(t *testing.T, w, h int, o *Options, a *AnimationOptions, in *animFrames) ([]byte, *AnimationEncoder, [][]int) {
	t.Helper()
	e, err := NewAnimationEncoder(w, h, o, a)
	if err != nil {
		t.Fatalf("NewAnimationEncoder: %v", err)
	}
	t.Cleanup(e.Release)
	var groups [][]int
	for i, img := range in.imgs {
		n := len(e.frames)
		if err := e.AddFrame(img, in.durs[i]); err != nil {
			t.Fatalf("AddFrame %d: %v", i, err)
		}
		checkAnimSize(t, e)
		switch len(e.frames) - n {
		case 1:
			groups = append(groups, []int{i})
		case 0:
			groups[len(groups)-1] = append(groups[len(groups)-1], i)
		default:
			t.Fatalf("AddFrame %d added %d frames", i, len(e.frames)-n)
		}
	}
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	return buf.Bytes(), e, groups
}

// checkAnimSize fails t unless e.riff is the RIFF payload of the
// animation of e's frames, as container.AnimationSize counts it.
func checkAnimSize(t *testing.T, e *AnimationEncoder) {
	t.Helper()
	a := container.Animation{Width: e.width, Height: e.height, LoopCount: e.loopCount, HasAlpha: e.hasAlpha, Frames: e.frames}
	if n, err := container.AnimationSize(&a, e.meta); err != nil || uint64(n) != e.riff+8 {
		t.Fatalf("%d frames: AnimationSize = %d, %v; the encoder counts %d bytes", len(e.frames), n, err, e.riff+8)
	}
}

// TestAnimRIFFLimit checks the bound of the RIFF payload of an
// animation: the RIFF size field, and on 32-bit platforms and wasm the
// allocation cap that package decoder checks too.
func TestAnimRIFFLimit(t *testing.T) {
	want := container.MaxRIFFPayload
	if c := pipeline.AddressSpaceCap(); c != 0 {
		want = min(want, c)
	}
	if animRIFFLimit != want {
		t.Errorf("animRIFFLimit = %d, want %d", animRIFFLimit, want)
	}
}

// decodedAnim is what AnimationDecoder returns for a file.
type decodedAnim struct {
	info   decoder.AnimationInfo
	frames []*image.NRGBA // copies
	infos  []decoder.FrameInfo
	meta   utils.Metadata
}

func decodeAnim(t *testing.T, data []byte) *decodedAnim {
	t.Helper()
	d, err := decoder.NewAnimationDecoder(bytes.NewReader(data), nil)
	if err != nil {
		t.Fatalf("NewAnimationDecoder: %v", err)
	}
	defer d.Release()
	out := &decodedAnim{info: d.Info(), meta: d.Metadata()}
	for {
		img, fi, err := d.Next()
		if err != nil {
			if err.Error() == "EOF" {
				break
			}
			t.Fatalf("Next: %v", err)
		}
		out.frames = append(out.frames, cloneNRGBA(img))
		out.infos = append(out.infos, fi)
	}
	return out
}

// visibleEqual reports whether a and b show the same picture: the same
// alpha everywhere and the same colors where alpha is not 0.
func visibleEqual(a, b *image.NRGBA) bool {
	if a.Rect.Size() != b.Rect.Size() {
		return false
	}
	for y := range a.Rect.Dy() {
		ra := a.Pix[a.PixOffset(a.Rect.Min.X, a.Rect.Min.Y+y):][:4*a.Rect.Dx()]
		rb := b.Pix[b.PixOffset(b.Rect.Min.X, b.Rect.Min.Y+y):][:4*b.Rect.Dx()]
		for i := 0; i < len(ra); i += 4 {
			if ra[i+3] != rb[i+3] || ra[i+3] != 0 && !bytes.Equal(ra[i:i+3], rb[i:i+3]) {
				return false
			}
		}
	}
	return true
}

// roundedEnds returns the end of each frame of durs, the running total
// rounded to the millisecond (a half up).
func roundedEnds(durs []time.Duration) []int64 {
	var ends []int64
	var total time.Duration
	for _, d := range durs {
		total += d
		ends = append(ends, int64((total+time.Millisecond/2)/time.Millisecond))
	}
	return ends
}

// checkLosslessRoundTrip checks the decoded animation out of in, encoded
// with groups: each frame shows its input frames exactly (exact) or their
// visible pixels, lasts the rounded schedule, and the loop count and the
// background are a's.
func checkLosslessRoundTrip(t *testing.T, in *animFrames, groups [][]int, out *decodedAnim, a *AnimationOptions, exact bool) {
	t.Helper()
	if len(out.frames) != len(groups) {
		t.Fatalf("%d frames decoded, %d encoded", len(out.frames), len(groups))
	}
	ends := roundedEnds(in.durs)
	start := int64(0)
	for k, g := range groups {
		for _, i := range g {
			want := toNRGBA(in.imgs[i])
			if exact && !bytesEqualNRGBA(out.frames[k], want) || !exact && !visibleEqual(out.frames[k], want) {
				t.Fatalf("frame %d (input %d of %v): the decoded canvas is not the input", k, i, g)
			}
		}
		end := ends[g[len(g)-1]]
		if got := out.infos[k].Duration; len(groups) > 1 && got != time.Duration(end-start)*time.Millisecond {
			t.Errorf("frame %d: duration %v, want %d ms", k, got, end-start)
		}
		start = end
	}
	var opt AnimationOptions
	if a != nil {
		opt = *a
	}
	if len(groups) > 1 && (out.info.LoopCount != opt.LoopCount || out.info.Background != opt.Background) {
		t.Errorf("loop %d, background %v; want %d, %v", out.info.LoopCount, out.info.Background, opt.LoopCount, opt.Background)
	}
}

// randomAnim returns n random w x h frames, each the previous one changed
// as changeCanvas changes a case, a third of them of another image type,
// with durations of whole and fractional milliseconds, 0 included.
func randomAnim(seed uint64, w, h, n int) *animFrames {
	rng := rand.New(rand.NewPCG(seed, 5))
	c := refineCase{w: w, h: h, prev: make([]byte, 4*w*h), quality: 75}
	randomCanvas(rng, c.prev, w, h)
	in := &animFrames{}
	durs := []time.Duration{0, time.Millisecond, 40 * time.Millisecond, time.Second / 30, 1500 * time.Microsecond, 499999, 500000}
	for range n {
		c.curr = append([]byte(nil), c.prev...)
		changeCanvas(rng, &c)
		img := &image.NRGBA{Pix: c.curr, Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
		var frame image.Image = img
		if rng.IntN(3) == 0 {
			// The same pixels in an *image.NRGBA64 or at another origin.
			if rng.IntN(2) == 0 {
				n := image.NewNRGBA64(image.Rect(-3, 5, w-3, h+5))
				for y := range h {
					for x := range w {
						n.Set(x-3, y+5, img.At(x, y))
					}
				}
				frame = n
			} else {
				big := image.NewNRGBA(image.Rect(-1, -2, w+3, h+4))
				for y := range h {
					copy(big.Pix[big.PixOffset(1, y+2):], img.Pix[y*img.Stride:][:4*w])
				}
				frame = big.SubImage(image.Rect(1, 2, w+1, h+2))
			}
		}
		in.add(frame, durs[rng.IntN(len(durs))])
		c.prev = c.curr
	}
	return in
}

// TestContractK6LosslessRoundTrip encodes random animations
// losslessly and decodes them: every frame is the input, bit for bit with
// Exact (colors under alpha 0 included), and in its visible pixels
// without; the durations are the rounded schedule; the loop count and
// the background are kept.
func TestContractK6LosslessRoundTrip(t *testing.T) {
	sizes := [][2]int{{1, 1}, {2, 3}, {17, 9}, {64, 48}, {97, 61}}
	n := 30
	if testing.Short() {
		n = 12
	}
	a := &AnimationOptions{LoopCount: 3, Background: color.NRGBA{10, 20, 30, 40}}
	for k, s := range sizes {
		for _, exact := range []bool{true, false} {
			o, _ := NewLosslessEncoderOptions(PresetDefault, k%3)
			if exact {
				o.Exact = 1
			}
			in := randomAnim(uint64(k), s[0], s[1], n)
			data, _, groups := encodeAnim(t, s[0], s[1], o, a, in)
			checkLosslessRoundTrip(t, in, groups, decodeAnim(t, data), a, exact)
		}
	}
}

// TestAnimationEncoderFixtureRoundTrip re-encodes the animated fixtures of
// package decoder losslessly, with Exact, from the canvases
// AnimationDecoder returns (passed as they are, borrowed), and decodes the
// result: every frame is the fixture's.
func TestAnimationEncoderFixtureRoundTrip(t *testing.T) {
	files, err := filepath.Glob("../decoder/testdata/anim/*.webp")
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	done := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		d, err := decoder.NewAnimationDecoder(bytes.NewReader(data), nil)
		if err != nil {
			continue // a fixture that the decoder rejects
		}
		info := d.Info()
		o, _ := NewLosslessEncoderOptions(PresetDefault, 1)
		o.Exact = 1
		a := &AnimationOptions{LoopCount: info.LoopCount, Background: info.Background}
		e, err := NewAnimationEncoder(info.Width, info.Height, o, a)
		if err != nil {
			t.Fatal(err)
		}
		in := &animFrames{}
		var groups [][]int
		ok := true
		for i := 0; ; i++ {
			img, fi, err := d.Next()
			if err != nil {
				ok = err.Error() == "EOF"
				break
			}
			n := len(e.frames)
			if err := e.AddFrame(img, fi.Duration); err != nil { // borrowed
				t.Fatalf("%s: AddFrame %d: %v", f, i, err)
			}
			if len(e.frames) > n {
				groups = append(groups, []int{i})
			} else {
				groups[len(groups)-1] = append(groups[len(groups)-1], i)
			}
			in.add(cloneNRGBA(img), fi.Duration)
		}
		d.Release()
		if !ok {
			e.Release()
			continue // a fixture with a broken frame
		}
		var buf bytes.Buffer
		if err := e.Encode(&buf); err != nil {
			t.Fatalf("%s: Encode: %v", f, err)
		}
		e.Release()
		t.Run(filepath.Base(f), func(t *testing.T) {
			checkLosslessRoundTrip(t, in, groups, decodeAnim(t, buf.Bytes()), a, true)
		})
		done++
	}
	if done < 10 {
		t.Errorf("only %d fixtures re-encoded", done)
	}
}

// corpusBackground returns the w x h center of test_data/images/source.jpg
// (960x1280), the background of the prototype corpus of the design (§7.5),
// tiled when it is larger.
func corpusBackground(t testing.TB, w, h int) *image.NRGBA {
	t.Helper()
	f, err := os.Open("../test_data/images/source.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	src, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	b := src.Bounds()
	bg := image.NewNRGBA(image.Rect(0, 0, w, h))
	if w <= b.Dx() && h <= b.Dy() {
		off := image.Pt(b.Min.X+(b.Dx()-w)/2, b.Min.Y+(b.Dy()-h)/2)
		draw.Draw(bg, bg.Rect, src, off, draw.Src)
		return bg
	}
	for y := 0; y < h; y += b.Dy() {
		for x := 0; x < w; x += b.Dx() {
			draw.Draw(bg, image.Rect(x, y, x+b.Dx(), y+b.Dy()), src, b.Min, draw.Src)
		}
	}
	return bg
}

// spriteFadeFrames returns a spritefade like that of the prototype corpus
// (protoSpriteFadeFrames, which the gate of TestAnimationEncoderLossyDrift
// encodes): a 60x60 square moving by (7, 5) a frame over a background
// that brightens by 1 a frame, here everywhere (the prototype keeps the
// pixels of blue 200 and alpha 255 of the background too); fade without
// the sprite, which is protoFadeFrames.
func spriteFadeFrames(bg *image.NRGBA, n int, sprite bool) []*image.NRGBA {
	w, h := bg.Rect.Dx(), bg.Rect.Dy()
	var fs []*image.NRGBA
	for i := range n {
		f := cloneNRGBA(bg)
		for p := 0; p < len(f.Pix); p += 4 {
			for c := range 3 {
				f.Pix[p+c] = byte(min(255, int(bg.Pix[p+c])+i))
			}
		}
		if sprite {
			x0, y0 := 13+7*i, 21+5*i
			for y := y0; y < min(y0+60, h); y++ {
				for x := x0; x < min(x0+60, w); x++ {
					copy(f.Pix[f.PixOffset(x, y):], []byte{byte(4 * (x - x0)), byte(4 * (y - y0)), 200, 255})
				}
			}
		}
		fs = append(fs, f)
	}
	return fs
}

// psnrRGB returns the PSNR of the colors of b against a, of the same size.
func psnrRGB(a, b *image.NRGBA) float64 {
	var se float64
	n := 0
	for y := range a.Rect.Dy() {
		ra := a.Pix[a.PixOffset(a.Rect.Min.X, a.Rect.Min.Y+y):][:4*a.Rect.Dx()]
		rb := b.Pix[b.PixOffset(b.Rect.Min.X, b.Rect.Min.Y+y):][:4*b.Rect.Dx()]
		for i := 0; i < len(ra); i += 4 {
			for c := range 3 {
				d := float64(ra[i+c]) - float64(rb[i+c])
				se += d * d
				n++
			}
		}
	}
	if se == 0 {
		return math.Inf(1)
	}
	return 10 * math.Log10(255*255*float64(n)/se)
}

// lossyShown returns the PSNR of what the decoded animation shows during
// each input frame (the frame of its group) against the input.
func lossyShown(t *testing.T, in *animFrames, groups [][]int, out *decodedAnim) []float64 {
	t.Helper()
	if len(out.frames) != len(groups) {
		t.Fatalf("%d frames decoded, %d encoded", len(out.frames), len(groups))
	}
	ps := make([]float64, len(in.imgs))
	for k, g := range groups {
		for _, i := range g {
			ps[i] = psnrRGB(toNRGBA(in.imgs[i]), out.frames[k])
		}
	}
	return ps
}

// TestAnimationEncoderLossyDrift encodes the spritefade of the prototype
// corpus (protoSpriteFadeFrames) lossy at quality 75, the gate of row 4.4:
// every input frame is shown at 30 dB or more, and the error does not
// grow along the animation, as it does with the reference libwebp keeps
// (the source instead of what the frames painted, 19.97 dB at the end of
// the 30 frames of the corpus, §7.5), and the file is the prototype's,
// 61,930 bytes. The fade alone collapses into a few frames.
func TestAnimationEncoderLossyDrift(t *testing.T) {
	const n = 30 // the corpus's, also with -short
	bg := corpusBackground(t, 480, 320)
	o, _ := NewLossyEncoderOptions(PresetDefault, 75)
	in := &animFrames{}
	for _, f := range protoSpriteFadeFrames(bg, n) {
		in.add(f, 100*time.Millisecond)
	}
	data, _, groups := encodeAnim(t, 480, 320, o, nil, in)
	out := decodeAnim(t, data)
	ps := lossyShown(t, in, groups, out)
	lowest := func(ps []float64) float64 {
		lo := math.Inf(1)
		for _, p := range ps {
			lo = min(lo, p)
		}
		return lo
	}
	lo := lowest(ps)
	t.Logf("spritefade q75, %d frames: %d bytes, %d frames kept, min PSNR %.2f dB; by frame %.1f", n, len(data), len(groups), lo, ps)
	if lo < 30 {
		t.Errorf("min PSNR %.2f dB along the spritefade, want at least 30 dB", lo)
	}
	if len(data) != 61930 {
		t.Errorf("%d bytes, the prototype's file has 61930 (§7.5)", len(data))
	}
	// The background is kept for 6 frames, while it drifts by up to the
	// tolerance, then coded again: the PSNR goes down and up with that
	// period (36.5 to 32.7 dB), and its lows stay where they were.
	if first, last := lowest(ps[:6]), lowest(ps[n-6:]); last < first-0.5 {
		t.Errorf("min PSNR %.2f dB over the last 6 frames, %.2f over the first 6: the error grows", last, first)
	}

	fade := &animFrames{}
	for _, f := range protoFadeFrames(bg, n) {
		fade.add(f, 100*time.Millisecond)
	}
	_, _, fg := encodeAnim(t, 480, 320, o, nil, fade)
	// The tolerance of quality 75 is 5: the background changes by 1 a
	// frame, so a frame is kept every 6.
	if want := (n + 5) / 6; len(fg) != want {
		t.Errorf("the fade of %d frames kept %d frames, want %d", n, len(fg), want)
	}
}

// encoderFile returns Encoder's file of img with o.
func encoderFile(t *testing.T, img image.Image, o *Options) []byte {
	t.Helper()
	e, err := NewEncoder(img, o)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Release()
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// isAnimated reports whether data is an animated WebP file.
func isAnimated(t *testing.T, data []byte) bool {
	t.Helper()
	d, err := decoder.NewDecoderBytes(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d.GetFeatures().HasAnimation
}

// TestContractK6Still checks the animations that reduce to one
// frame: they are written as still pictures, Encoder's file of that frame
// with the same options (metadata included), byte for byte, however many
// identical frames follow it. When the frame's changed rectangle covers
// only part of the canvas (narrower, shorter or both, with transparent
// black or other colors under alpha 0 around it), the still is coded again
// from the reference, and must decode to the canvas. Encode writes the
// same bytes again.
func TestContractK6Still(t *testing.T) {
	opaque := frameCanvas(61, 37, false, 3)
	alpha := frameCanvas(61, 37, true, 4)
	for i := 3; i < len(alpha.Pix); i += 4 {
		alpha.Pix[i] = max(alpha.Pix[i], 1) // no pixel is transparent black
	}
	offset := cloneNRGBA(alpha)
	offset.Rect = offset.Rect.Add(image.Pt(-7, 9))
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 3)
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 60)
	threads, _ := NewLossyEncoderOptions(PresetPhoto, 80)
	threads.ThreadLevel = true
	meta := &utils.Metadata{ICCProfile: []byte("icc profile"), EXIF: []byte("exif!"), XMP: []byte("<xmp/>")}
	withMeta, _ := NewLossyEncoderOptions(PresetDefault, 75)
	withMeta.Metadata = meta
	losslessMeta, _ := NewLosslessEncoderOptions(PresetDefault, 1)
	losslessMeta.Metadata = meta
	for _, c := range []struct {
		name string
		img  *image.NRGBA
		o    *Options
	}{
		{"nil options", opaque, nil},
		{"lossless", opaque, lossless},
		{"lossless alpha", alpha, lossless},
		{"lossy", opaque, lossy},
		{"lossy alpha", alpha, lossy},
		{"lossy alpha threads", alpha, threads},
		{"origin", offset, lossy},
		{"metadata", alpha, withMeta},
		{"lossless metadata", opaque, losslessMeta},
	} {
		t.Run(c.name, func(t *testing.T) {
			want := encoderFile(t, c.img, c.o)
			for _, n := range []int{1, 4} {
				in := &animFrames{}
				for range n {
					in.add(c.img, 50*time.Millisecond)
				}
				got, e, _ := encodeAnim(t, 61, 37, c.o, nil, in)
				if !bytes.Equal(got, want) {
					t.Fatalf("%d frames: %d bytes, Encoder %d", n, len(got), len(want))
				}
				var again bytes.Buffer
				if err := e.Encode(&again); err != nil || !bytes.Equal(again.Bytes(), want) {
					t.Fatalf("%d frames: Encode again: %v, %d bytes", n, err, again.Len())
				}
			}
		})
	}

	// Frames whose changed rectangle is part of the canvas: Encode codes
	// the still picture again from the reference, which must be the frame,
	// even where it has colors under alpha 0 (a transparent margin that is
	// not black, which Encoder keeps with Exact, as the lossy rectangle
	// leaves it out: any two pixels of alpha 0 are similar).
	lossyExact, _ := NewLossyEncoderOptions(PresetDefault, 75)
	lossyExact.Exact = 1
	losslessExact, _ := NewLosslessEncoderOptions(PresetDefault, 6)
	losslessExact.Exact = 1
	partFrame := func(r image.Rectangle, margin color.NRGBA) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, 61, 37))
		for i := 0; i < len(img.Pix); i += 4 {
			// Not draw.Draw: it premultiplies the color, to black.
			copy(img.Pix[i:], []byte{margin.R, margin.G, margin.B, margin.A})
		}
		draw.Draw(img, r, alpha, image.Point{}, draw.Src)
		return img
	}
	opaqueBox := func(r image.Rectangle, margin color.NRGBA) *image.NRGBA {
		img := partFrame(r, margin)
		draw.Draw(img, r, opaque, image.Point{}, draw.Src)
		return img
	}
	black, coloured := color.NRGBA{}, color.NRGBA{200, 100, 50, 0}
	canvas := image.Rect(0, 0, 61, 37)
	for _, c := range []struct {
		name  string
		img   *image.NRGBA
		o     []*Options
		rects [2]image.Rectangle // of the frame: lossy, lossless
	}{
		{"part", partFrame(image.Rect(9, 5, 40, 30), black), []*Options{lossless, lossy},
			[2]image.Rectangle{image.Rect(8, 4, 40, 30), image.Rect(8, 4, 40, 30)}},
		{"full width", opaqueBox(image.Rect(0, 11, 61, 37), black), []*Options{lossless, lossy},
			[2]image.Rectangle{image.Rect(0, 10, 61, 37), image.Rect(0, 10, 61, 37)}},
		{"full height", opaqueBox(image.Rect(13, 0, 61, 37), black), []*Options{lossless, lossy},
			[2]image.Rectangle{image.Rect(12, 0, 61, 37), image.Rect(12, 0, 61, 37)}},
		{"margin", opaqueBox(image.Rect(8, 8, 53, 29), coloured), []*Options{lossless, losslessExact, lossy, lossyExact},
			[2]image.Rectangle{image.Rect(8, 8, 53, 29), canvas}},
		{"margin full width", opaqueBox(image.Rect(0, 9, 61, 30), coloured), []*Options{lossy, lossyExact},
			[2]image.Rectangle{image.Rect(0, 8, 61, 30), canvas}},
	} {
		for _, o := range c.o {
			name := fmt.Sprintf("%s lossless=%v exact=%d", c.name, o.Lossless, o.Exact)
			in := &animFrames{}
			in.add(c.img, time.Second)
			in.add(c.img, time.Second)
			got, e, _ := encodeAnim(t, 61, 37, o, nil, in)
			want := c.rects[0]
			if o.Lossless {
				want = c.rects[1]
			}
			if f := e.frames[0]; image.Rect(int(f.X), int(f.Y), int(f.X+f.Width), int(f.Y+f.Height)) != want {
				t.Fatalf("%s: frame at %d,%d %dx%d, want the changed rectangle %v", name, f.X, f.Y, f.Width, f.Height, want)
			}
			if isAnimated(t, got) {
				t.Fatalf("%s: an animation, want a still picture", name)
			}
			if want := encoderFile(t, c.img, o); !bytes.Equal(got, want) {
				t.Errorf("%s: %d bytes, Encoder %d", name, len(got), len(want))
			}
			var again bytes.Buffer
			if err := e.Encode(&again); err != nil || !bytes.Equal(again.Bytes(), got) {
				t.Errorf("%s: Encode again: %v, %d bytes, want %d", name, err, again.Len(), len(got))
			}
			out := decodeAnim(t, got)
			if len(out.frames) != 1 || out.frames[0].Rect != canvas {
				t.Fatalf("%s: the still is not a picture of the canvas", name)
			}
			dec := out.frames[0]
			if o.Lossless && (o.Exact != 0 && !bytesEqualNRGBA(dec, c.img) || !visibleEqual(dec, c.img)) {
				t.Errorf("%s: the still is not the frame", name)
			}
			if o.Exact != 0 && c.img.Pix[3] == 0 && c.img.Pix[0] != 0 {
				// Exact keeps the colors of the margin, lossy too (up to the
				// loss of the codec).
				for i, v := range dec.Pix[:3] {
					if absDiff(v, c.img.Pix[i]) > 8 {
						t.Errorf("%s: pixel (0, 0) is %v, want about %v", name, dec.Pix[:4], c.img.Pix[:4])
						break
					}
				}
			}
		}
	}
}

// TestAnimationEncoderMetadataCopy checks that NewAnimationEncoder copies
// the bytes of Metadata, as NewEncoder does (TestMetadataCopy): changing the
// caller's Metadata, its bytes or its Options once NewAnimationEncoder has
// returned changes nothing, and the copies do not alias them. The files,
// an animation and a still picture, carry the chunks as they were given
// (AnimationDecoder.Metadata).
func TestAnimationEncoderMetadataCopy(t *testing.T) {
	fs := spriteSeqFrames(32, 24, 2, 8, 1, 1, 3, 2)
	given := utils.Metadata{ICCProfile: []byte("icc profile"), EXIF: []byte("Exif\x00\x00MM exif data"), XMP: []byte("<xmp/>")}
	clone := func() *utils.Metadata {
		return &utils.Metadata{ICCProfile: bytes.Clone(given.ICCProfile), EXIF: bytes.Clone(given.EXIF), XMP: bytes.Clone(given.XMP)}
	}
	for _, lossless := range []bool{false, true} {
		for _, n := range []int{1, 2} { // a still picture, an animation
			name := fmt.Sprintf("lossless=%v frames=%d", lossless, n)
			encode := func(o *Options, edit func()) []byte {
				e, err := NewAnimationEncoder(32, 24, o, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer e.Release()
				if edit != nil {
					edit()
				}
				for _, f := range fs[:n] {
					if err := e.AddFrame(f, 100*time.Millisecond); err != nil {
						t.Fatal(err)
					}
				}
				data := cloneFile(t, e)
				if again := cloneFile(t, e); !bytes.Equal(again, data) {
					t.Errorf("%s: Encode again gives other bytes", name)
				}
				return data
			}
			o := lossyOrLossless(t, lossless)
			o.Metadata = clone()
			want := encode(o, nil)
			if isAnimated(t, want) != (n > 1) {
				t.Fatalf("%s: animated %v", name, n > 1)
			}
			if got := decodeAnim(t, want).meta; !bytes.Equal(got.ICCProfile, given.ICCProfile) || !bytes.Equal(got.EXIF, given.EXIF) ||
				!bytes.Equal(got.XMP, given.XMP) {
				t.Errorf("%s: the file has the metadata %q, want %q", name, got, given)
			}

			m := clone()
			o = lossyOrLossless(t, lossless)
			o.Metadata = m
			got := encode(o, func() {
				for _, p := range [][]byte{m.ICCProfile, m.EXIF, m.XMP} {
					for i := range p {
						p[i] = 'X'
					}
				}
				m.EXIF, m.XMP = nil, []byte("other")
				o.Metadata = &utils.Metadata{ICCProfile: []byte("other")}
			})
			if !bytes.Equal(got, want) {
				t.Errorf("%s: the caller's changes to Metadata after NewAnimationEncoder change the file", name)
			}
		}
	}

	// The copy does not alias the caller's bytes.
	m := clone()
	o := lossyOrLossless(t, false)
	o.Metadata = m
	e, err := NewAnimationEncoder(32, 24, o, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Release()
	overlap := func(a, b []byte) bool {
		pa, pb := uintptr(unsafe.Pointer(unsafe.SliceData(a))), uintptr(unsafe.Pointer(unsafe.SliceData(b)))
		return pa < pb+uintptr(cap(b)) && pb < pa+uintptr(cap(a))
	}
	for _, p := range [][]byte{e.meta.ICCProfile, e.meta.EXIF, e.meta.XMP} {
		for _, q := range [][]byte{m.ICCProfile, m.EXIF, m.XMP} {
			if overlap(p, q) {
				t.Fatal("the AnimationEncoder's copy of Metadata aliases the caller's bytes")
			}
		}
	}
}

// TestContractK9HasAlpha checks the VP8X alpha flag of the
// animations (K9: set once an input pixel had an alpha below 255), which
// AddFrame keeps in e.hasAlpha from a scan of the kept rectangles only:
// random sequences of small frames, lossless and lossy at random
// qualities, that start opaque, transparent black, transparent under
// colors, with random alphas, or transparent with an opaque box (whose
// rectangle leaves out the transparent pixels), and then change the colors
// of random rectangles (often within the lossy tolerance), the alpha of a
// pixel by one, or nothing.
func TestContractK9HasAlpha(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 9))
	transparent := func(f *image.NRGBA) bool {
		for i := 3; i < len(f.Pix); i += 4 {
			if f.Pix[i] != 0xff {
				return true
			}
		}
		return false
	}
	starts := []string{"opaque", "transparent black", "transparent colors", "random alphas", "opaque box"}
	for seq := range 40 {
		lossless := seq%2 == 0
		var o *Options
		if lossless {
			o, _ = NewLosslessEncoderOptions(PresetDefault, 0)
		} else {
			o, _ = NewLossyEncoderOptions(PresetDefault, float32(rng.IntN(101)))
		}
		start := starts[seq/2%len(starts)]
		w, h := 4+rng.IntN(13), 4+rng.IntN(9)
		name := fmt.Sprintf("seq %d (%s, lossless=%v, q=%v, %dx%d)", seq, start, lossless, o.Quality, w, h)
		f := image.NewNRGBA(image.Rect(0, 0, w, h))
		switch start {
		case "opaque":
			for i := range f.Pix {
				f.Pix[i] = byte(rng.IntN(256)) | byte(i%4/3*0xff)
			}
		case "transparent colors":
			for i := range f.Pix {
				f.Pix[i] = byte(rng.IntN(256)) &^ byte(i%4/3*0xff)
			}
		case "random alphas":
			for i := range f.Pix {
				f.Pix[i] = byte(rng.IntN(256))
				if i%4 == 3 {
					f.Pix[i] = []byte{0, 1, 128, 254, 255, 255}[rng.IntN(6)]
				}
			}
		case "opaque box":
			// At even offsets, so that the rectangle is the box.
			for y := 2; y < h-1; y++ {
				for x := 2; x < w-1; x++ {
					copy(f.Pix[f.PixOffset(x, y):], []byte{byte(rng.IntN(256)), byte(rng.IntN(256)), byte(rng.IntN(256)), 0xff})
				}
			}
		}
		e, err := NewAnimationEncoder(w, h, o, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := false
		for i := range 10 {
			if i > 0 {
				x0, y0 := rng.IntN(w), rng.IntN(h)
				x1, y1 := x0+1+rng.IntN(w-x0), y0+1+rng.IntN(h-y0)
				switch rng.IntN(4) {
				case 0: // colors, by a little
					d := byte(rng.IntN(4))
					for y := y0; y < y1; y++ {
						for x := x0; x < x1; x++ {
							p := f.Pix[f.PixOffset(x, y):]
							p[0], p[1], p[2] = p[0]+d, p[1]-d, p[2]+d
						}
					}
				case 1: // colors, opaque
					for y := y0; y < y1; y++ {
						for x := x0; x < x1; x++ {
							copy(f.Pix[f.PixOffset(x, y):], []byte{byte(rng.IntN(256)), byte(rng.IntN(256)), byte(rng.IntN(256)), 0xff})
						}
					}
				case 2: // the alpha of one pixel, by one
					if a := &f.Pix[f.PixOffset(x0, y0)+3]; *a == 0xff {
						*a--
					} else {
						*a++
					}
				}
			}
			want = want || transparent(f)
			if err := e.AddFrame(f, 40*time.Millisecond); err != nil {
				t.Fatalf("%s, frame %d: %v", name, i, err)
			}
			if e.hasAlpha != want {
				t.Fatalf("%s, frame %d (%d kept): hasAlpha %v, want %v", name, i, len(e.frames), e.hasAlpha, want)
			}
		}
		var buf bytes.Buffer
		if err := e.Encode(&buf); err != nil {
			t.Fatal(err)
		}
		e.Release()
		if d, err := decoder.NewDecoderBytes(buf.Bytes(), nil); err != nil {
			t.Fatal(err)
		} else if ft := d.GetFeatures(); ft.HasAnimation && ft.HasAlpha != want {
			t.Errorf("%s: the file's alpha flag is %v, want %v", name, ft.HasAlpha, want)
		}
	}
}

// TestContractK6Durations checks the durations of the frames: the
// boundaries are the running total rounded to the millisecond, so 30
// frames of a thirtieth of a second last one second; a frame that changes
// nothing adds its duration to the previous one; a frame that changes
// something is kept with a duration of 0.
func TestContractK6Durations(t *testing.T) {
	fs := spriteSeqFrames(96, 64, 30, 10, 1, 1, 2, 1)
	o, _ := NewLosslessEncoderOptions(PresetDefault, 0)
	in := &animFrames{}
	for _, f := range fs {
		in.add(f, time.Second/30)
	}
	_, e, groups := encodeAnim(t, 96, 64, o, nil, in)
	if len(groups) != 30 {
		t.Fatalf("%d frames kept, want 30", len(groups))
	}
	var total int32
	for i, f := range e.frames {
		total += f.Duration
		if want := int32((int64(i+1)*1000+15)/30 - (int64(i)*1000+15)/30); f.Duration != want {
			t.Errorf("frame %d: %d ms, want %d", i, f.Duration, want)
		}
	}
	if total != 1000 {
		t.Errorf("30 frames of 1/30 s last %d ms, want 1000", total)
	}

	in = &animFrames{}
	in.add(fs[0], 10*time.Millisecond)
	in.add(fs[0], 1400*time.Microsecond) // merged: 10 + 1.4 ends at 11
	in.add(fs[1], 0)                     // kept, 0 ms
	in.add(fs[2], 0)                     // kept, 0 ms
	in.add(fs[2], 600*time.Microsecond)  // merged: ends at 12
	in.add(fs[3], 7*time.Millisecond)
	_, e, groups = encodeAnim(t, 96, 64, o, nil, in)
	var durs []int32
	for _, f := range e.frames {
		durs = append(durs, f.Duration)
	}
	if want := []int32{11, 0, 1, 7}; !slicesEqual(durs, want) || len(groups) != 4 {
		t.Errorf("durations %v, want %v", durs, want)
	}
}

func slicesEqual[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// vp8xFlags returns the flags of data's VP8X chunk, which must come first.
func vp8xFlags(t *testing.T, data []byte) byte {
	t.Helper()
	if len(data) < 21 || string(data[12:16]) != "VP8X" {
		t.Fatalf("no VP8X chunk first")
	}
	return data[20]
}

// TestContractK9AlphaFlag checks the alpha flag of the VP8X chunk: it
// is set when an input frame has a pixel with alpha below 0xff, even when
// no frame's payload has alpha (an opaque box on a transparent canvas,
// which the frames cut out: K9 of the design, where libwebp leaves the
// flag off), and not for opaque frames.
func TestContractK9AlphaFlag(t *testing.T) {
	// The box changes color in place: the frames are inside it.
	box := func(r byte) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
		draw.Draw(img, image.Rect(20, 12, 44, 30), image.NewUniform(color.NRGBA{r, 100, 50, 255}), image.Point{}, draw.Src)
		return img
	}
	opaque := spriteSeqFrames(64, 48, 3, 9, 2, 2, 5, 3)
	for _, lossless := range []bool{true, false} {
		o, _ := NewLossyEncoderOptions(PresetDefault, 75)
		if lossless {
			o, _ = NewLosslessEncoderOptions(PresetDefault, 1)
		}
		in := &animFrames{}
		for _, r := range []byte{200, 100, 50} {
			in.add(box(r), 100*time.Millisecond)
		}
		data, e, _ := encodeAnim(t, 64, 48, o, nil, in)
		for i, f := range e.frames {
			if f.ALPH != nil || f.Lossless && f.Image[4]&0x10 != 0 {
				t.Fatalf("lossless=%v: frame %d has alpha in its payload; the test wants none", lossless, i)
			}
		}
		if vp8xFlags(t, data)&0x10 == 0 {
			t.Errorf("lossless=%v: no alpha flag for frames with transparency", lossless)
		}
		d, _ := decoder.NewDecoderBytes(data, nil)
		if !d.GetFeatures().HasAlpha {
			t.Errorf("lossless=%v: HasAlpha = false", lossless)
		}

		in = &animFrames{}
		for _, f := range opaque {
			in.add(f, 100*time.Millisecond)
		}
		data, e, _ = encodeAnim(t, 64, 48, o, nil, in)
		if vp8xFlags(t, data)&0x10 != 0 || e.hasAlpha {
			t.Errorf("lossless=%v: the alpha flag is set for opaque frames", lossless)
		}

		// Transparency in a later frame only: in its payload, and in
		// e.hasAlpha (which the payload makes redundant here; it is not
		// once the frames may be blended).
		late := cloneNRGBA(opaque[2])
		late.Pix[late.PixOffset(40, 30)+3] = 254
		in.add(late, 100*time.Millisecond)
		data, e, _ = encodeAnim(t, 64, 48, o, nil, in)
		if vp8xFlags(t, data)&0x10 == 0 || !e.hasAlpha {
			t.Errorf("lossless=%v: alpha flag %#x, hasAlpha %v for transparency in the last frame", lossless, vp8xFlags(t, data)&0x10, e.hasAlpha)
		}
	}
}

// TestAnimationEncoderFiller checks what happens when a merged duration
// would not fit in a frame (2^24 ms): as in libwebp, the previous frame
// keeps its duration and a 1x1 transparent frame, blended at (0, 0), lasts
// the new duration, and then takes the durations of the frames merged
// after it; lossless (VP8L) for a lossless configuration, lossy (ALPH and
// VP8) otherwise.
func TestAnimationEncoderFiller(t *testing.T) {
	fs := spriteSeqFrames(32, 24, 2, 8, 1, 1, 3, 2)
	const maxMs = 16777215 * time.Millisecond
	for _, lossless := range []bool{true, false} {
		o, _ := NewLossyEncoderOptions(PresetDefault, 75)
		if lossless {
			o, _ = NewLosslessEncoderOptions(PresetDefault, 0)
		}
		in := &animFrames{}
		in.add(fs[0], maxMs-time.Millisecond)
		in.add(fs[0], time.Millisecond) // fits: 16777215 ms
		in.add(fs[0], 2*time.Millisecond)
		in.add(fs[0], 3*time.Millisecond)
		in.add(fs[1], 10*time.Millisecond)
		data, e, _ := encodeAnim(t, 32, 24, o, nil, in)
		if len(e.frames) != 3 {
			t.Fatalf("lossless=%v: %d frames, want 3", lossless, len(e.frames))
		}
		f := e.frames[1]
		if f.X != 0 || f.Y != 0 || f.Width != 1 || f.Height != 1 || !f.Blend || f.DisposeBackground || f.Lossless != lossless {
			t.Errorf("lossless=%v: filler %+v", lossless, f)
		}
		// The chunks of lossless_1x1_bytes and lossy_1x1_bytes of
		// anim_encode.c.
		const (
			vp8l = "2f00000010888808"
			vp8  = "3001009d012a0100010002003425a400037000fefbfd5000"
		)
		if image, alph := fmt.Sprintf("%x", f.Image), fmt.Sprintf("%x", f.ALPH); lossless && (image != vp8l || alph != "") ||
			!lossless && (image != vp8 || alph != "0000") {
			t.Errorf("lossless=%v: filler payloads %s, %s", lossless, image, alph)
		}
		var durs []int32
		for _, f := range e.frames {
			durs = append(durs, f.Duration)
		}
		if want := []int32{16777215, 5, 10}; !slicesEqual(durs, want) {
			t.Errorf("lossless=%v: durations %v, want %v", lossless, durs, want)
		}
		out := decodeAnim(t, data)
		if len(out.frames) != 3 || !visibleEqual(out.frames[1], out.frames[0]) {
			t.Errorf("lossless=%v: the filler changes the canvas", lossless)
		}
	}
}

// countdownCtx is a context that is done from the n+1-th call of Err on,
// counted over every goroutine that polls it (the helpers of a frame's
// encode do).
type countdownCtx struct {
	context.Context
	left atomic.Int64
	done chan struct{}
}

func newCountdown(n int) *countdownCtx {
	c := &countdownCtx{Context: context.Background(), done: make(chan struct{})}
	c.left.Store(int64(n))
	return c
}

func (c *countdownCtx) Done() <-chan struct{} { return c.done }

func (c *countdownCtx) Err() error {
	if c.left.Add(-1) >= 0 {
		return nil
	}
	return context.Canceled
}

// errWriter fails every Write.
type errWriter struct{}

var errWrite = errors.New("write failed")

func (errWriter) Write([]byte) (int, error) { return 0, errWrite }

// wantInvalidParam fails t unless err carries VP8_STATUS_INVALID_PARAM.
func wantInvalidParam(t *testing.T, what string, err error) {
	t.Helper()
	if code, ok := status.Lookup(err); err == nil || !ok || code != utils.Vp8StatusInvalidParam {
		t.Errorf("%s: %v, want a VP8_STATUS_INVALID_PARAM error", what, err)
	}
}

// TestNewAnimationEncoderErrors checks the arguments NewAnimationEncoder
// refuses, with VP8_STATUS_INVALID_PARAM.
func TestNewAnimationEncoderErrors(t *testing.T) {
	target, _ := NewLossyEncoderOptions(PresetDefault, 75)
	target.TargetSize = 1000
	psnr, _ := NewLossyEncoderOptions(PresetDefault, 75)
	psnr.TargetPsnr = 40
	bad, _ := NewLossyEncoderOptions(PresetDefault, 75)
	bad.Method = 7
	huge, _ := NewLossyEncoderOptions(PresetDefault, 75)
	if !raceEnabled {
		// Metadata that no file can hold, as in TestMetadataTooLarge: the
		// race detector's pointer checks reject the slice, longer than its
		// memory.
		var mem [8]byte
		huge.Metadata = &utils.Metadata{EXIF: unsafe.Slice(&mem[0], uint64(min(math.MaxUint32-1, uint64(math.MaxInt))))}
	}
	for _, c := range []struct {
		name string
		w, h int
		o    *Options
		a    *AnimationOptions
	}{
		{"width 0", 0, 10, nil, nil},
		{"width 16384", 16384, 10, nil, nil},
		{"height 0", 10, 0, nil, nil},
		{"height 16384", 10, 16384, nil, nil},
		{"negative", -1, 10, nil, nil},
		{"negative height", 10, -1, nil, nil},
		{"TargetSize", 10, 10, target, nil},
		{"TargetPsnr", 10, 10, psnr, nil},
		{"Method", 10, 10, bad, nil},
		{"loop -1", 10, 10, nil, &AnimationOptions{LoopCount: -1}},
		{"loop 65536", 10, 10, nil, &AnimationOptions{LoopCount: 65536}},
		{"metadata", 10, 10, huge, nil},
	} {
		if c.name == "metadata" && raceEnabled {
			continue
		}
		e, err := NewAnimationEncoder(c.w, c.h, c.o, c.a)
		if e != nil {
			t.Errorf("%s: an encoder", c.name)
		}
		wantInvalidParam(t, c.name, err)
	}
	for _, c := range [][2]int{{1, 1}, {16383, 1}, {1, 16383}} {
		e, err := NewAnimationEncoder(c[0], c[1], nil, &AnimationOptions{LoopCount: 65535})
		if err != nil {
			t.Errorf("%dx%d: %v", c[0], c[1], err)
		}
		e.Release()
	}
}

// TestAnimationEncoderErrors checks the errors of AddFrame and Encode:
// invalid arguments, a call out of order and a failed Write change nothing
// and are not sticky, but an Encode that fails to write, the first one
// included, still makes the frames final; a codec error fails the encoder
// for good; Release is safe on nil and idempotent, and makes every call
// return ErrReleased.
func TestAnimationEncoderErrors(t *testing.T) {
	fs := spriteSeqFrames(32, 24, 3, 8, 1, 1, 3, 2)
	o, _ := NewLossyEncoderOptions(PresetDefault, 75)
	e, err := NewAnimationEncoder(32, 24, o, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Release()
	if err := e.Encode(io.Discard); err == nil {
		t.Error("Encode before AddFrame: no error")
	} else {
		wantInvalidParam(t, "Encode before AddFrame", err)
	}
	for _, c := range []struct {
		name string
		img  image.Image
		d    time.Duration
	}{
		{"nil", nil, 0},
		{"typed nil", (*image.NRGBA)(nil), 0},
		{"size", image.NewNRGBA(image.Rect(0, 0, 32, 23)), 0},
		{"d < 0", fs[0], -1},
		{"d too long", fs[0], 16777216 * time.Millisecond},
	} {
		if c.name == "typed nil" {
			continue // its Bounds panics, as with Encoder
		}
		wantInvalidParam(t, c.name, e.AddFrame(c.img, c.d))
	}
	if err := e.AddFrame(fs[0], 16777215*time.Millisecond); err != nil {
		t.Fatalf("AddFrame after invalid arguments: %v", err)
	}
	if err := e.AddFrame(fs[1], 0); err != nil {
		t.Fatal(err)
	}
	// The file of these two frames, from another encoder.
	two := &animFrames{}
	two.add(fs[0], 16777215*time.Millisecond)
	two.add(fs[1], 0)
	want, _, _ := encodeAnim(t, 32, 24, o, nil, two)
	// The first Encode fails to write; the frames are final all the same.
	if err := e.Encode(errWriter{}); !errors.Is(err, errWrite) {
		t.Errorf("Encode to a failing writer: %v", err)
	}
	if err := e.AddFrame(fs[2], 0); err != errAddAfterEncode {
		t.Errorf("AddFrame after a failed Encode: %v, want %v", err, errAddAfterEncode)
	}
	if got := cloneFile(t, e); !bytes.Equal(got, want) {
		t.Error("Encode after a failed Write: other bytes")
	}
	if err := e.Encode(errWriter{}); !errors.Is(err, errWrite) {
		t.Errorf("Encode to a failing writer again: %v", err)
	}
	if got := cloneFile(t, e); !bytes.Equal(got, want) {
		t.Error("Encode after another failed Write: other bytes")
	}
	wantInvalidParam(t, "AddFrame after Encode", e.AddFrame(fs[2], 0))
	if got := cloneFile(t, e); !bytes.Equal(got, want) {
		t.Error("Encode after AddFrame after Encode: other bytes")
	}
	e.Release()
	e.Release()
	if err := e.AddFrame(fs[2], 0); err != ErrReleased {
		t.Errorf("AddFrame after Release: %v", err)
	}
	if err := e.Encode(io.Discard); err != ErrReleased {
		t.Errorf("Encode after Release: %v", err)
	}
	(*AnimationEncoder)(nil).Release()

	// A codec error, of a frame or of the still picture, is sticky.
	boom := errors.New("boom")
	defer func(f func(*image.NRGBA, *Config, func() bool) (payload, error)) { animEncodeFrame = f }(animEncodeFrame)
	for _, still := range []bool{false, true} {
		e, err := NewAnimationEncoder(32, 24, o, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.AddFrame(fs[0], time.Second); err != nil {
			t.Fatal(err)
		}
		calls := 0
		animEncodeFrame = func(*image.NRGBA, *Config, func() bool) (payload, error) {
			calls++
			return payload{}, boom
		}
		var err1 error
		if still {
			// fs[0] covers the canvas; a frame on part of it needs the
			// still picture coded again.
			e.frames[0].Width--
			err1 = e.Encode(io.Discard)
		} else {
			err1 = e.AddFrame(fs[1], time.Second)
		}
		if !errors.Is(err1, boom) || calls != 1 {
			t.Fatalf("still=%v: %v after %d encodes, want boom after 1", still, err1, calls)
		}
		if still && err1.Error() != "encoder: still picture: boom" || !still && err1.Error() != "encoder: frame 1: boom" {
			t.Errorf("still=%v: error %q", still, err1)
		}
		if err := e.AddFrame(fs[2], time.Second); err != err1 && !(still && errors.Is(err, boom)) {
			t.Errorf("still=%v: AddFrame after a codec error: %v", still, err)
		}
		if err := e.Encode(io.Discard); err != err1 {
			t.Errorf("still=%v: Encode after a codec error: %v", still, err)
		}
		if calls != 1 {
			t.Errorf("still=%v: %d encodes after the error", still, calls)
		}
		animEncodeFrame = encodeFrame
		e.Release()
		if err := e.Encode(io.Discard); err != ErrReleased {
			t.Errorf("still=%v: Encode after Release: %v", still, err)
		}
	}
}

// TestAnimationEncoderFrameIndex checks the N of "encoder: frame N: ..."
// (README, "Telling errors apart"): the number of earlier AddFrame and
// AddFrameContext calls that succeeded, a frame merged into the previous
// one included. The calls rejected without failing the encoder (a nil
// frame, a wrong size, an invalid duration, a context done before any
// work) do not count. It is checked on the three errors that name a
// frame: a failed encode, and the RIFF size limit reached by a kept frame
// and by the filler of a merge.
func TestAnimationEncoderFrameIndex(t *testing.T) {
	o, _ := NewLosslessEncoderOptions(PresetDefault, 0)
	f0, f1 := image.NewNRGBA(image.Rect(0, 0, 16, 16)), image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for i := range f1.Pix {
		f1.Pix[i] = byte(i)
	}
	done, cancel := context.WithCancel(context.Background())
	cancel()
	defer func(f func(*image.NRGBA, *Config, func() bool) (payload, error)) { animEncodeFrame = f }(animEncodeFrame)
	limit := animRIFFLimit
	defer func() { animRIFFLimit = limit }()
	tooLarge := func() string {
		return "VP8_STATUS_OUT_OF_MEMORY: animation too large (its file would exceed " + strconv.FormatUint(animRIFFLimit+8, 10) + " bytes)"
	}
	for _, c := range []struct {
		name string
		fail func(e *AnimationEncoder) (cause string, err error)
	}{
		{"encode", func(e *AnimationEncoder) (string, error) {
			animEncodeFrame = func(*image.NRGBA, *Config, func() bool) (payload, error) { return payload{}, errors.New("boom") }
			return "boom", e.AddFrame(f1, time.Second)
		}},
		{"RIFF limit, kept frame", func(e *AnimationEncoder) (string, error) {
			animRIFFLimit = e.riff
			return tooLarge(), e.AddFrame(f1, time.Second)
		}},
		{"RIFF limit, filler", func(e *AnimationEncoder) (string, error) {
			animRIFFLimit = e.riff
			return tooLarge(), e.AddFrame(f0, maxFrameDuration*time.Millisecond)
		}},
	} {
		e, err := NewAnimationEncoder(16, 16, o, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.AddFrame(f0, 30*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		for i, err := range []error{
			e.AddFrame(nil, 0),
			e.AddFrame(image.NewNRGBA(image.Rect(0, 0, 1, 1)), 0),
			e.AddFrameContext(context.Background(), f1, -1),
			e.AddFrameContext(done, f1, time.Second),
		} {
			if err == nil || e.err != nil {
				t.Fatalf("%s: rejected call %d: %v, sticky error %v", c.name, i, err, e.err)
			}
		}
		if err := e.AddFrame(f0, 30*time.Millisecond); err != nil || len(e.frames) != 1 {
			t.Fatalf("%s: a frame to merge: %v, %d frames", c.name, err, len(e.frames))
		}
		cause, err := c.fail(e)
		if want := "encoder: frame 2: " + cause; err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", c.name, err, want)
		}
		animEncodeFrame, animRIFFLimit = encodeFrame, limit
		e.Release()
	}
}

// cloneFile returns the bytes e.Encode writes.
func cloneFile(t *testing.T, e *AnimationEncoder) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// atCounter is a frame of an image type of its own, which AddFrame converts
// through At (see rowConverter); it counts the calls.
type atCounter struct {
	*image.RGBA
	calls int
}

func (c *atCounter) At(x, y int) color.Color {
	c.calls++
	return c.RGBA.At(x, y)
}

// TestAnimationEncoderCancel checks cancellation through the context of the
// internal addFrame and encode, which AddFrameContext and EncodeContext
// will be: done before any work, it changes nothing; done during the
// conversion of a frame, between the searches of the changed rectangle or
// in the frame's encode, it fails the encoder; during the encode of the
// still picture of Encode, it changes nothing either. An Encode cancelled
// before any work leaves the frames open to AddFrame; one cancelled later
// leaves them final, as any Encode past that check. Each poll is checked
// where it is: the conversion stops within the 16 rows after the poll that
// sees ctx done, and neither it nor the poll between the two searches
// (lossy) lets the frame's encode start.
func TestAnimationEncoderCancel(t *testing.T) {
	defer func(f func(*image.NRGBA, *Config, func() bool) (payload, error)) { animEncodeFrame = f }(animEncodeFrame)
	fs := spriteSeqFrames(64, 48, 3, 8, 1, 1, 3, 2)
	rgba := image.NewRGBA(fs[1].Rect)
	copy(rgba.Pix, fs[1].Pix) // opaque: the same pixels
	for _, lossless := range []bool{false, true} {
		o, _ := NewLossyEncoderOptions(PresetDefault, 75)
		if lossless {
			o, _ = NewLosslessEncoderOptions(PresetDefault, 6)
		}
		// The bytes without cancellation.
		in := &animFrames{}
		in.add(fs[0], time.Second)
		in.add(rgba, time.Second)
		want, _, _ := encodeAnim(t, 64, 48, o, nil, in)

		for _, c := range []struct {
			name    string
			img     image.Image // nil: an atCounter of rgba
			n       int         // calls of Err before ctx is done
			sticky  bool
			rows    int  // rows converted before the cancel; -1: no conversion
			encodes bool // the frame's encode starts before the cancel
		}{
			{"before", fs[1], 0, false, -1, false},
			{"conversion", nil, 1, true, 0, false},
			{"conversion row 16", nil, 2, true, 16, false},
			// Lossless has one search: the poll after it is the encoder's.
			{"search", fs[1], 1, true, -1, lossless},
			{"encode", fs[1], 3, true, -1, true},
		} {
			e, err := NewAnimationEncoder(64, 48, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.AddFrame(fs[0], time.Second); err != nil {
				t.Fatal(err)
			}
			img, counter := c.img, &atCounter{RGBA: rgba}
			if img == nil {
				img = counter
			}
			encodes := 0
			animEncodeFrame = func(img *image.NRGBA, cfg *Config, interrupt func() bool) (payload, error) {
				encodes++
				return encodeFrame(img, cfg, interrupt)
			}
			err = e.addFrame(newCountdown(c.n), img, time.Second)
			animEncodeFrame = encodeFrame
			if err != context.Canceled {
				t.Fatalf("lossless=%v, %s: %v, want context.Canceled", lossless, c.name, err)
			}
			if c.encodes != (encodes > 0) {
				t.Errorf("lossless=%v, %s: %d frame encodes before the cancel", lossless, c.name, encodes)
			}
			if c.rows >= 0 && counter.calls != 64*c.rows {
				t.Errorf("lossless=%v, %s: %d rows converted before the cancel, want %d", lossless, c.name, counter.calls/64, c.rows)
			}
			err = e.AddFrame(rgba, time.Second)
			if c.sticky && err != context.Canceled || !c.sticky && err != nil {
				t.Errorf("lossless=%v, %s: AddFrame after the cancel: %v", lossless, c.name, err)
			}
			if !c.sticky {
				if got := cloneFile(t, e); !bytes.Equal(got, want) {
					t.Errorf("lossless=%v, %s: other bytes after the cancel", lossless, c.name)
				}
			} else if err := e.Encode(io.Discard); err != context.Canceled {
				t.Errorf("lossless=%v, %s: Encode after the cancel: %v", lossless, c.name, err)
			}
			e.Release()
		}

		// Encode: before any work, and in the encode of the still picture.
		part := image.NewNRGBA(fs[0].Rect)
		draw.Draw(part, image.Rect(9, 5, 40, 30), fs[0], image.Point{}, draw.Src)
		for _, img := range []*image.NRGBA{fs[0], part} {
			e, err := NewAnimationEncoder(64, 48, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.AddFrame(img, time.Second); err != nil {
				t.Fatal(err)
			}
			for _, n := range []int{0, 1, 2} {
				var buf bytes.Buffer
				if err := e.encode(newCountdown(n), &buf); err != context.Canceled || buf.Len() != 0 {
					if img == fs[0] && n > 0 {
						continue // nothing to code: no other check
					}
					t.Errorf("lossless=%v, %d checks: %v, %d bytes written", lossless, n, err, buf.Len())
				}
			}
			if got, want := cloneFile(t, e), encoderFile(t, img, o); !bytes.Equal(got, want) {
				t.Errorf("lossless=%v: other bytes after the cancels", lossless)
			}
			e.Release()
		}

		// A ctx done once the still picture is coded (a deadline that
		// passes as its encode ends): EncodeContext returns ctx.Err() and
		// writes nothing, but keeps the still, which a later Encode writes
		// without coding it again.
		{
			e, err := NewAnimationEncoder(64, 48, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.AddFrame(part, time.Second); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			encodes := 0
			animEncodeFrame = func(img *image.NRGBA, cfg *Config, interrupt func() bool) (payload, error) {
				encodes++
				p, err := encodeFrame(img, cfg, interrupt)
				cancel()
				return p, err
			}
			var buf bytes.Buffer
			if err := e.EncodeContext(ctx, &buf); err != context.Canceled || buf.Len() != 0 {
				t.Errorf("lossless=%v, ctx done after the still: %v, %d bytes written", lossless, err, buf.Len())
			}
			got := cloneFile(t, e)
			animEncodeFrame = encodeFrame
			if encodes != 1 || !bytes.Equal(got, encoderFile(t, part, o)) {
				t.Errorf("lossless=%v, ctx done after the still: %d encodes of the still, Encoder's bytes %v", lossless, encodes, bytes.Equal(got, encoderFile(t, part, o)))
			}
			e.Release()
		}

		// Encode of an animation: cancelled before any work, it leaves the
		// frames open, and a later Encode writes the frame added after it
		// too; past that check (WriteAnimation's), the frames are final.
		in.add(fs[2], time.Second)
		want3, _, _ := encodeAnim(t, 64, 48, o, nil, in)
		for _, n := range []int{0, 1} {
			e, err := NewAnimationEncoder(64, 48, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range fs[:2] {
				if err := e.AddFrame(f, time.Second); err != nil {
					t.Fatal(err)
				}
			}
			var buf bytes.Buffer
			if err := e.encode(newCountdown(n), &buf); err != context.Canceled || buf.Len() != 0 {
				t.Errorf("lossless=%v, animation, %d checks: %v, %d bytes written", lossless, n, err, buf.Len())
			}
			err = e.AddFrame(fs[2], time.Second)
			if n == 0 {
				if err != nil {
					t.Errorf("lossless=%v: AddFrame after a cancel before work: %v", lossless, err)
				}
				if got := cloneFile(t, e); !bytes.Equal(got, want3) {
					t.Errorf("lossless=%v: other bytes than those of the 3 frames", lossless)
				}
			} else {
				if err != errAddAfterEncode {
					t.Errorf("lossless=%v: AddFrame after a cancel in WriteAnimation: %v, want %v", lossless, err, errAddAfterEncode)
				}
				if got := cloneFile(t, e); !bytes.Equal(got, want) {
					t.Errorf("lossless=%v: other bytes than those of the 2 frames", lossless)
				}
			}
			e.Release()
		}
	}
}

// TestAnimationEncoderInputTypes checks that a frame of any image type is
// coded as its *image.NRGBA conversion (convertNRGBA, Encoder's), at any
// origin of its bounds: the same bytes. One frame alone is Encoder's file
// of that conversion, so the options that Encoder skips for an
// *image.YCbCr or *image.NYCbCrA source (UseSharpYuv, the dithering of
// PresetPhoto) apply to such a frame, and Exact keeps the converted
// colors under alpha 0 (see Config.Preprocessing).
func TestAnimationEncoderInputTypes(t *testing.T) {
	a, b := sourceImages(37, 21, 1), sourceImages(37, 21, 2)
	sharp, _ := NewLossyEncoderOptions(PresetDefault, 75)
	sharp.UseSharpYuv = true
	photo, _ := NewLossyEncoderOptions(PresetPhoto, 75) // Preprocessing bit 1
	exact, _ := NewLossyEncoderOptions(PresetDefault, 75)
	exact.Exact = 1
	exactLossless, _ := NewLosslessEncoderOptions(PresetDefault, 6)
	exactLossless.Exact = 1
	for i, o := range append(lossyLossless(t), sharp, photo, exact, exactLossless) {
		for k := range a {
			name := fmt.Sprintf("options %d (lossless=%v), %T", i, o.Lossless, a[k])
			in, conv := &animFrames{}, &animFrames{}
			for _, img := range []image.Image{a[k], b[k], a[k], a[k]} {
				in.add(img, 30*time.Millisecond)
				conv.add(toNRGBA(img), 30*time.Millisecond)
			}
			got, _, _ := encodeAnim(t, 37, 21, o, nil, in)
			want, _, _ := encodeAnim(t, 37, 21, o, nil, conv)
			if !bytes.Equal(got, want) {
				t.Errorf("%s: other bytes than for its conversion", name)
			}
			one := &animFrames{}
			one.add(a[k], 30*time.Millisecond)
			got, _, _ = encodeAnim(t, 37, 21, o, nil, one)
			if want := encoderFile(t, toNRGBA(a[k]), o); !bytes.Equal(got, want) {
				t.Errorf("%s: one frame: other bytes than Encoder's file of its conversion", name)
			}
		}
	}
}

// TestAnimationEncoderFrameReuse checks that AddFrame reads its frame
// during the call only, and that the work Encode does for the frames (the
// still picture of a frame on part of the canvas) reads only the
// encoder's own memory: the frames are passed in one image, overwritten
// after each AddFrame as decoder.AnimationDecoder reuses its canvas, and
// the file must be that of the frames passed in images of their own.
func TestAnimationEncoderFrameReuse(t *testing.T) {
	const w, h = 48, 32
	part := image.NewNRGBA(image.Rect(0, 0, w, h)) // a box on transparent black
	box := image.Rect(6, 4, 30, 22)
	draw.Draw(part, box, frameCanvas(w, h, true, 5), box.Min, draw.Src)
	sprite := spriteSeqFrames(w, h, 4, 8, 1, 1, 3, 2)
	for _, lossless := range []bool{false, true} {
		o, _ := NewLossyEncoderOptions(PresetDefault, 75)
		if lossless {
			o, _ = NewLosslessEncoderOptions(PresetDefault, 1)
		}
		for _, c := range []struct {
			name    string
			frames  []*image.NRGBA
			partial bool // one frame on box: Encode codes the still picture
		}{
			{"partial", []*image.NRGBA{part}, true},
			{"partial merged", []*image.NRGBA{part, part}, true},
			{"animation", sprite, false},
		} {
			name := fmt.Sprintf("%s, lossless=%v", c.name, lossless)
			in := &animFrames{}
			for _, f := range c.frames {
				in.add(f, 40*time.Millisecond)
			}
			want, _, _ := encodeAnim(t, w, h, o, nil, in)
			e, err := NewAnimationEncoder(w, h, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			buf := image.NewNRGBA(image.Rect(0, 0, w, h))
			for _, f := range c.frames {
				copy(buf.Pix, f.Pix)
				if err := e.AddFrame(buf, 40*time.Millisecond); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				for i := range buf.Pix {
					buf.Pix[i] = 0xa5
				}
			}
			if c.partial && (len(e.frames) != 1 || animRectOf(&e.frames[0]) != box) {
				t.Errorf("%s: %d frames, the first at %v, want one at %v", name, len(e.frames), animRectOf(&e.frames[0]), box)
			}
			if got := cloneFile(t, e); !bytes.Equal(got, want) {
				t.Errorf("%s: other bytes than for frames of their own", name)
			}
			e.Release()
		}
	}
}

// animRectOf returns the rectangle of the canvas that f covers.
func animRectOf(f *container.AnimFrame) image.Rectangle {
	return image.Rect(int(f.X), int(f.Y), int(f.X+f.Width), int(f.Y+f.Height))
}

// determinismFrames returns frames of a w x h animation with alpha whose
// frames change most of the canvas: a background that brightens by 9 a
// frame, translucent in a band, with a moving opaque square.
func determinismFrames(t testing.TB, w, h, n int) []*image.NRGBA {
	bg := corpusBackground(t, w, h)
	for y := range h {
		for x := range w {
			if (x+2*y)%97 < 40 {
				bg.Pix[bg.PixOffset(x, y)+3] = byte(60 + x%150)
			}
		}
	}
	fs := spriteFadeFrames(bg, n, true)
	for i, f := range fs {
		for p := 0; p < len(f.Pix); p += 4 {
			for c := range 3 {
				f.Pix[p+c] = byte(min(255, int(bg.Pix[p+c])+9*i))
			}
		}
	}
	return fs
}

// TestContractK6Determinism checks that the bytes do not depend on
// ThreadLevel nor on GOMAXPROCS, for lossy frames with alpha large enough
// for the parallel alpha encode (at least 64K pixels, and 256K without
// -short), method 4 and, without -short, method 6 and lossless frames
// large enough for the parallel lossless stages.
func TestContractK6Determinism(t *testing.T) {
	m4, _ := NewLossyEncoderOptions(PresetDefault, 75)
	m6, _ := NewLossyEncoderOptions(PresetPicture, 60)
	m6.Method = 6
	ll, _ := NewLosslessEncoderOptions(PresetDefault, 1)
	type run struct {
		w, h int
		o    *Options
	}
	// 288x240 is 69120 pixels; the lossless stages split from 1<<18
	// pixels (640x480).
	runs, procsList := []run{{288, 240, m4}}, []int{1, 8}
	if !testing.Short() {
		runs, procsList = []run{{640, 480, m4}, {320, 240, m6}, {640, 480, ll}}, []int{1, 3, 8}
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	for _, r := range runs {
		in := &animFrames{}
		for _, f := range determinismFrames(t, r.w, r.h, 2) {
			in.add(f, 70*time.Millisecond)
		}
		o := *r.o
		runtime.GOMAXPROCS(1)
		want, e, _ := encodeAnim(t, r.w, r.h, &o, nil, in)
		if len(e.frames) != 2 || !o.Lossless && (e.frames[1].ALPH == nil || int(e.frames[1].Width*e.frames[1].Height) < minParallelAlphaPixels) {
			t.Fatalf("%dx%d: %d frames; want 2, lossy ones with an alpha plane of at least %d pixels", r.w, r.h, len(e.frames), minParallelAlphaPixels)
		}
		for _, procs := range procsList {
			runtime.GOMAXPROCS(procs)
			for _, threads := range []bool{false, true} {
				o.ThreadLevel = threads
				if got, _, _ := encodeAnim(t, r.w, r.h, &o, nil, in); !bytes.Equal(got, want) {
					t.Errorf("%dx%d, lossless=%v method %d: other bytes with GOMAXPROCS=%d, ThreadLevel=%v", r.w, r.h, o.Lossless, o.Method, procs, threads)
				}
			}
		}
	}
}

// TestAnimationEncoderLowMemory checks that LowMemory applies to each
// frame as for Encoder, which the README says changes the bytes where it
// changes Encoder's: with Partitions at Method >= 3, and in the searches
// of the lossless encoder. A frame that covers the canvas is Encoder's
// file with the same options, with LowMemory and without, and the two
// files differ. -short leaves the lossless case out.
func TestAnimationEncoderLowMemory(t *testing.T) {
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 75)
	lossy.Partitions = 3
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 6)
	// The bottom half repeats the top half, 300 x 250 = 75000 pixels
	// further, past the 65536 pixels within which LowMemory looks for
	// matches.
	img := determinismFrames(t, 300, 250, 1)[0]
	img.Pix = append(img.Pix, img.Pix...)
	img.Rect.Max.Y *= 2
	for _, o := range []*Options{lossy, lossless} {
		if o.Lossless && testing.Short() {
			continue
		}
		var files [2][]byte
		for k, low := range []bool{false, true} {
			oo := *o
			oo.LowMemory = low
			one := &animFrames{}
			one.add(img, time.Second)
			files[k], _, _ = encodeAnim(t, 300, 500, &oo, nil, one)
			if want := encoderFile(t, img, &oo); !bytes.Equal(files[k], want) {
				t.Errorf("lossless=%v LowMemory=%v: %d bytes, Encoder's %d", o.Lossless, low, len(files[k]), len(want))
			}
		}
		if bytes.Equal(files[0], files[1]) {
			t.Errorf("lossless=%v: the same bytes with LowMemory", o.Lossless)
		}
	}
}

// TestAnimationEncoderBuffers checks how the canvases of an
// AnimationEncoder meet the budget of SetBufferLimit: they are not counted
// while the encoder holds them, Release hands both back (the reference and
// the conversion canvas), ReleaseBuffers drops them, and with a budget of 0
// nothing is kept after Release.
func TestAnimationEncoderBuffers(t *testing.T) {
	freshBuffers(t)
	const w, h = 96, 80
	fs := spriteSeqFrames(w, h, 4, 8, 1, 1, 3, 2)
	o, _ := NewLosslessEncoderOptions(PresetDefault, 0)
	run := func() *AnimationEncoder {
		e, err := NewAnimationEncoder(w, h, o, nil)
		if err != nil {
			t.Fatal(err)
		}
		for i, f := range fs {
			var img image.Image = f
			if i%2 == 1 {
				rgba := image.NewRGBA(f.Rect) // opaque: the same pixels
				copy(rgba.Pix, f.Pix)
				img = rgba
			}
			if err := e.AddFrame(img, 40*time.Millisecond); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.Encode(io.Discard); err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := run()
	held := RetainedBuffers()
	e.Release()
	if got := RetainedBuffers() - held; got < 2*4*w*h {
		t.Errorf("Release handed back %d bytes, want at least the two canvases, %d", got, 2*4*w*h)
	}
	if e.ref != nil || e.conv != nil || e.frames != nil {
		t.Error("Release kept the canvases or the frames")
	}
	// The next encoder reuses them.
	e = run()
	if got := RetainedBuffers(); got > held {
		t.Errorf("RetainedBuffers = %d while an encoder holds the canvases, %d before", got, held)
	}
	e.Release()
	ReleaseBuffers()
	if r := RetainedBuffers(); r != 0 {
		t.Errorf("RetainedBuffers = %d after ReleaseBuffers", r)
	}

	SetBufferLimit(0)
	run().Release()
	if r := RetainedBuffers(); r != 0 {
		t.Errorf("RetainedBuffers = %d after Release with a budget of 0", r)
	}
}

// TestAnimationEncoderBuffersNRGBA checks what an AnimationEncoder fed
// *image.NRGBA frames only (as decoder.AnimationDecoder's are) holds: the
// reference, one canvas, and no conversion canvas, which only a frame of
// another type adds. Release hands back exactly the canvases held: the
// pools are emptied before each canvas is taken, so that each is
// allocated at its size, and before Release, of what the frames' encodes
// put there.
func TestAnimationEncoderBuffersNRGBA(t *testing.T) {
	freshBuffers(t)
	const w, h = 96, 80
	fs := spriteSeqFrames(w, h, 4, 8, 1, 1, 3, 2)
	o, _ := NewLosslessEncoderOptions(PresetDefault, 0)
	add := func(e *AnimationEncoder, img image.Image) {
		t.Helper()
		if err := e.AddFrame(img, 40*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	handedBack := func(e *AnimationEncoder) int64 {
		t.Helper()
		if err := e.Encode(io.Discard); err != nil {
			t.Fatal(err)
		}
		ReleaseBuffers()
		e.Release()
		return RetainedBuffers()
	}
	e, err := NewAnimationEncoder(w, h, o, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		add(e, f)
	}
	if e.conv != nil || e.convPix != nil || len(e.frames) < 2 {
		t.Errorf("NRGBA frames: a conversion canvas held (%v) or %d frames", e.conv != nil || e.convPix != nil, len(e.frames))
	}
	if got := handedBack(e); got != 4*w*h {
		t.Errorf("NRGBA frames: Release handed back %d bytes, want one canvas, %d", got, 4*w*h)
	}

	// An *image.RGBA frame after NRGBA ones adds the conversion canvas.
	ReleaseBuffers()
	e, err = NewAnimationEncoder(w, h, o, nil)
	if err != nil {
		t.Fatal(err)
	}
	add(e, fs[0])
	if e.conv != nil {
		t.Error("a conversion canvas before a frame to convert")
	}
	rgba := image.NewRGBA(fs[1].Rect) // opaque: the same pixels
	copy(rgba.Pix, fs[1].Pix)
	ReleaseBuffers()
	add(e, rgba)
	if e.conv == nil || len(e.convPix) != 4*w*h {
		t.Error("an *image.RGBA frame: no conversion canvas")
	}
	add(e, fs[2])
	if got := handedBack(e); got != 2*4*w*h {
		t.Errorf("NRGBA and RGBA frames: Release handed back %d bytes, want two canvases, %d", got, 2*4*w*h)
	}
}

// heldShapes are the shapes of animation whose holdings
// TestAnimationEncoderEncodeInPlace and TestAnimationEncoderHeld check
// (see heldFrames).
var heldShapes = []string{"animation", "covering", "partial", "nrgba"}

// heldFrames returns the frames of shape: for "animation", frames; for
// "covering", the first of them alone, which must cover the canvas; for
// "partial", the box of the first one on transparent black, alone, whose
// still picture Encode codes again from the reference. The first frame is
// an *image.RGBA, so that the encoder holds its conversion canvas too,
// except for "nrgba", frames as they are: the encoder then holds the
// reference only.
func heldFrames(shape string, frames []*image.NRGBA, box image.Rectangle) []image.Image {
	if shape == "nrgba" {
		imgs := make([]image.Image, len(frames))
		for i, f := range frames {
			imgs[i] = f
		}
		return imgs
	}
	first := image.NewRGBA(frames[0].Rect)
	r := first.Rect
	if shape == "partial" {
		r = box
	}
	draw.Draw(first, r, frames[0], r.Min, draw.Src)
	imgs := []image.Image{first}
	if shape == "animation" {
		for _, f := range frames[1:] {
			imgs = append(imgs, f)
		}
	}
	return imgs
}

// maxHeaderRun bounds the Write calls of Encode that are not payloads:
// the longest run of headers between two payloads is 76 bytes, at the
// start of an animation (container's animHeaderRun).
const maxHeaderRun = 128

// writeLog is a writer that records the slice of each Write call (not a
// copy: it tells a payload written in place) and hashes the bytes.
type writeLog struct {
	writes [][]byte
	sum    hash.Hash
}

func (l *writeLog) Write(p []byte) (int, error) {
	l.writes = append(l.writes, p)
	l.sum.Write(p)
	return len(p), nil
}

// checkInPlace checks that the Write calls of l were each non-empty
// slice of payloads once, as it is, and runs of headers of at most
// maxHeaderRun bytes: that the file was not put together before it was
// written.
func (l *writeLog) checkInPlace(t *testing.T, name string, payloads [][]byte) {
	t.Helper()
	seen := make([]int, len(payloads))
	for _, p := range l.writes {
		k := slices.IndexFunc(payloads, func(q []byte) bool {
			return len(q) == len(p) && len(q) > 0 && unsafe.SliceData(q) == unsafe.SliceData(p)
		})
		switch {
		case k >= 0:
			seen[k]++
		case len(p) > maxHeaderRun:
			t.Errorf("%s: a Write of %d bytes that is no payload of the encoder", name, len(p))
		}
	}
	for k, q := range payloads {
		if len(q) > 0 && seen[k] != 1 {
			t.Errorf("%s: payload %d (%d bytes) written in place %d times, want once", name, k, len(q), seen[k])
		}
	}
}

// TestAnimationEncoderEncodeInPlace checks what Encode adds to what an
// AnimationEncoder holds, and what Release drops, for an animation, a
// frame that covers the canvas, one on part of it and an animation of
// *image.NRGBA frames only, which holds no conversion canvas
// (heldFrames), lossy and lossless, with metadata. The still picture is
// coded for the frame on part of the canvas only, and once, by the first
// of two Encode calls. Each Encode writes the payloads the encoder holds
// (those of the frames, or of that still picture, and of the metadata) in
// place, each once, and only runs of headers between them. Release drops
// the canvases, the frames, the still picture and the metadata.
// TestAnimationEncoderHeld measures the same holdings.
func TestAnimationEncoderEncodeInPlace(t *testing.T) {
	const w, h = 64, 48
	var frames []*image.NRGBA
	for i := range 4 {
		f := frameCanvas(w, h, true, int64(i))
		for p := 0; p < len(f.Pix); p += 4 {
			f.Pix[p] += byte(40 * i) // past the lossy tolerance
		}
		frames = append(frames, f)
	}
	box := image.Rect(8, 6, 40, 30)
	meta := &utils.Metadata{ICCProfile: []byte("icc profile"), EXIF: bytes.Repeat([]byte("exif"), 100), XMP: []byte("<xmp/>")}
	defer func(f func(*image.NRGBA, *Config, func() bool) (payload, error)) { animEncodeFrame = f }(animEncodeFrame)
	encodes := 0
	animEncodeFrame = func(img *image.NRGBA, c *Config, interrupt func() bool) (payload, error) {
		encodes++
		return encodeFrame(img, c, interrupt)
	}
	for _, lossless := range []bool{false, true} {
		for _, shape := range heldShapes {
			name := fmt.Sprintf("%s, lossless=%v", shape, lossless)
			o, _ := NewLossyEncoderOptions(PresetDefault, 75)
			if lossless {
				o, _ = NewLosslessEncoderOptions(PresetDefault, 1)
			}
			o.Metadata = meta
			e, err := NewAnimationEncoder(w, h, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, img := range heldFrames(shape, frames, box) {
				if err := e.AddFrame(img, 40*time.Millisecond); err != nil {
					t.Fatal(err)
				}
			}
			partial, animated := shape == "partial", shape == "animation" || shape == "nrgba"
			f := e.frames[0]
			covers := f.X == 0 && f.Y == 0 && int(f.Width) == w && int(f.Height) == h
			if (len(e.frames) > 1) != animated || !animated && covers == partial {
				t.Fatalf("%s: %d frames, the first %dx%d at (%d, %d)", name, len(e.frames), f.Width, f.Height, f.X, f.Y)
			}
			if (e.conv != nil || e.convPix != nil) != (shape != "nrgba") {
				t.Errorf("%s: a conversion canvas held: %v", name, e.conv != nil || e.convPix != nil)
			}
			var first []byte
			for k := range 2 {
				encodes = 0
				l := writeLog{sum: sha256.New()}
				if err := e.Encode(&l); err != nil {
					t.Fatalf("%s: Encode: %v", name, err)
				}
				want := 0
				if partial && k == 0 {
					want = 1
				}
				if encodes != want {
					t.Errorf("%s: Encode %d coded %d pictures, want %d", name, k+1, encodes, want)
				}
				if e.stillSet != partial {
					t.Errorf("%s: Encode %d: a still picture held: %v", name, k+1, e.stillSet)
				}
				var payloads [][]byte
				if partial {
					payloads = append(payloads, e.still.image(), e.still.alph)
				} else {
					for _, f := range e.frames {
						payloads = append(payloads, f.Image, f.ALPH)
					}
				}
				payloads = append(payloads, e.meta.ICCProfile, e.meta.EXIF, e.meta.XMP)
				l.checkInPlace(t, fmt.Sprintf("%s, Encode %d", name, k+1), payloads)
				if sum := l.sum.Sum(nil); k == 0 {
					first = sum
				} else if !bytes.Equal(sum, first) {
					t.Errorf("%s: Encode again wrote other bytes", name)
				}
			}
			e.Release()
			if e.ref != nil || e.refPix != nil || e.conv != nil || e.convPix != nil || e.frames != nil ||
				e.meta != nil || e.stillSet || e.still.buf != nil || e.still.alph != nil {
				t.Errorf("%s: Release kept the canvases, the frames, the metadata or the still picture", name)
			}
		}
	}
}

// TestAnimationEncoderHeld checks what an AnimationEncoder documents it
// holds, by the live heap: between AddFrame calls, the two canvases of 4
// bytes per pixel (one, the reference, for *image.NRGBA frames only), the
// encoded frames and the metadata, and nothing more that grows with the
// frames; during and after two Encode calls the same, and the still
// picture for a frame on part of the canvas, but no copy of the file;
// after Release, nothing. It runs the shapes of heldFrames, with an EXIF
// chunk larger than the slack, so that a copy of the file or one of the
// metadata kept after Release shows.
func TestAnimationEncoderHeld(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector's allocations")
	}
	// slack is for what the test itself allocates; a canvas is 768 KiB.
	const w, h, slack = 512, 384, 256 << 10
	n := 24
	if testing.Short() {
		n = 8
	}
	sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	live := func() int64 { // without the pools, as a full collection finds it
		bufpool.Trim()
		runtime.GC() // the sync.Pools take two
		runtime.GC()
		metrics.Read(sample)
		return int64(sample[0].Value.Uint64())
	}
	// above returns the live heap over base, measured up to twice more
	// while it is over bound, at its lowest. Now and then (a few runs in a
	// thousand, on an M5 Pro shared with other work) a measurement finds
	// one or two canvases more than the next one does, with no other
	// goroutine running. A collection never finds less than is reachable,
	// so the lowest hides nothing the encoder holds; base is the lowest of
	// three too, lest an inflated one hide a leak.
	above := func(base, bound int64) int64 {
		got := live() - base
		for k := 0; got > bound && k < 2; k++ {
			got = min(got, live()-base)
		}
		return got
	}
	defer debug.SetGCPercent(debug.SetGCPercent(100))
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(math.MaxInt64))
	bg := corpusBackground(t, w, h)
	frames := spriteFadeFrames(bg, n, true)
	box := image.Rect(64, 48, 448, 336)
	shapes := map[string][]image.Image{}
	for _, shape := range heldShapes {
		shapes[shape] = heldFrames(shape, frames, box)
	}
	meta := &utils.Metadata{EXIF: make([]byte, 512<<10)}
	for _, lossless := range []bool{false, true} {
		for _, shape := range heldShapes {
			name := fmt.Sprintf("%s, lossless=%v", shape, lossless)
			o, _ := NewLossyEncoderOptions(PresetDefault, 75)
			if lossless {
				o, _ = NewLosslessEncoderOptions(PresetDefault, 1)
			}
			o.Metadata = meta
			partial := shape == "partial"
			canvases := 2 // the reference, and the conversion canvas
			if shape == "nrgba" {
				canvases = 1
			}
			base := min(live(), live(), live())
			e, err := NewAnimationEncoder(w, h, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			// bound is what e documents it holds, and the slack.
			bound := func() int64 {
				n := int64(canvases*4*w*h) + int64(len(meta.EXIF)) + int64(cap(e.frames))*int64(unsafe.Sizeof(container.AnimFrame{}))
				for _, f := range e.frames {
					n += int64(cap(f.Image) + cap(f.ALPH))
				}
				if partial {
					n += int64(cap(e.still.buf) + cap(e.still.alph))
				}
				return n + slack
			}
			for i, img := range shapes[shape] {
				if err := e.AddFrame(img, 50*time.Millisecond); err != nil {
					t.Fatal(err)
				}
				if got, b := above(base, bound()), bound(); got > b {
					t.Fatalf("%s, after %d frames: %d KiB live, want at most %d KiB", name, i+1, got>>10, b>>10)
				}
			}
			// The first Encode measures at its first Write, once the still
			// picture is coded and before the file is written.
			during := int64(-1)
			fw := &firstWrite{f: func() { during = above(base, bound()) }}
			for k, out := range []io.Writer{fw, io.Discard} {
				if err := e.Encode(out); err != nil {
					t.Fatal(err)
				}
				if got, b := above(base, bound()), bound(); got > b {
					t.Errorf("%s, after Encode %d: %d KiB live, want at most %d KiB", name, k+1, got>>10, b>>10)
				}
			}
			if b := bound(); during < 0 || during > b {
				t.Errorf("%s, at the first Write of Encode: %d KiB live, want at most %d KiB", name, during>>10, b>>10)
			}
			if e.stillSet != partial {
				t.Errorf("%s: a still picture held: %v", name, e.stillSet)
			}
			e.Release()
			if got := above(base, slack); got > slack {
				t.Errorf("%s: %d KiB still live after Release", name, got>>10)
			}
			runtime.KeepAlive(e)
		}
	}
}

// firstWrite is a writer that calls f before its first Write.
type firstWrite struct {
	f    func()
	done bool
}

func (w *firstWrite) Write(p []byte) (int, error) {
	if !w.done {
		w.done = true
		w.f()
	}
	return len(p), nil
}

// animIdentityCase is an animation whose file TestContractK6Identity
// pins.
type animIdentityCase struct {
	name  string
	w, h  int
	o     *Options
	a     *AnimationOptions
	in    *animFrames
	large bool // not with -short
}

func animIdentityCases(t testing.TB) []animIdentityCase {
	exact, _ := NewLosslessEncoderOptions(PresetDefault, 2)
	exact.Exact = 1
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 6)
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 75)
	photo, _ := NewLossyEncoderOptions(PresetPhoto, 50)
	photo.Method = 6
	threads, _ := NewLossyEncoderOptions(PresetDefault, 75)
	threads.ThreadLevel = true
	meta := &utils.Metadata{ICCProfile: []byte("icc"), EXIF: []byte("exif"), XMP: []byte("<x/>")}
	withMeta, _ := NewLossyEncoderOptions(PresetDefault, 75)
	withMeta.Metadata = meta
	a := &AnimationOptions{LoopCount: 2, Background: color.NRGBA{1, 2, 3, 4}}
	var cs []animIdentityCase
	for _, o := range []*Options{exact, lossless, lossy, photo} {
		cs = append(cs, animIdentityCase{fmt.Sprintf("random lossless=%v exact=%d method=%d", o.Lossless, o.Exact, o.Method), 64, 48, o, a, randomAnim(7, 64, 48, 12), false})
	}
	fs := spriteSeqFrames(32, 24, 2, 8, 1, 1, 3, 2)
	fill := &animFrames{}
	fill.add(fs[0], 16777215*time.Millisecond)
	fill.add(fs[0], 2*time.Millisecond)
	fill.add(fs[1], 10*time.Millisecond)
	part := image.NewNRGBA(image.Rect(0, 0, 32, 24))
	draw.Draw(part, image.Rect(5, 3, 20, 17), fs[0], image.Point{}, draw.Src)
	still := &animFrames{}
	still.add(part, time.Second)
	cs = append(cs,
		animIdentityCase{"filler lossless", 32, 24, lossless, nil, fill, false},
		animIdentityCase{"filler lossy", 32, 24, lossy, nil, fill, false},
		animIdentityCase{"metadata", 32, 24, withMeta, nil, fill, false},
		animIdentityCase{"still lossless", 32, 24, lossless, nil, still, false},
		animIdentityCase{"still lossy metadata", 32, 24, withMeta, nil, still, false},
	)
	big := &animFrames{}
	for _, f := range determinismFrames(t, 288, 240, 2) {
		big.add(f, 70*time.Millisecond)
	}
	cs = append(cs, animIdentityCase{"alpha threads", 288, 240, threads, nil, big, true})
	return cs
}

// animIdentityHashes holds the SHA-256 of the files of animIdentityCases,
// the same on every platform, with and without assembly.
var animIdentityHashes = map[string]string{
	"random lossless=true exact=1 method=2":  "36460c2aaa53ca1723239357b29f8135cce988c10d89d4479b207c4e8b090c8a",
	"random lossless=true exact=0 method=4":  "a093701098df89b3360d9decb6af8af12cb27cdf6426d15ff7e8b2bc4ef40152",
	"random lossless=false exact=0 method=4": "60774fd61d9008d87f8abd846d0dfe53c947a7e164a3dd1259b282a9e172aade",
	"random lossless=false exact=0 method=6": "4d8f3e62f8d26cc450f5cc86632287ccc0be862456905720750283294f127877",
	"filler lossless":                        "4ee9b1b4a42d6358e5ddf0021ef2902f75c3354ba93b16f2dd77c1c3c32c0fbb",
	"filler lossy":                           "e17fc50d33a8f98d6cf6b381debff847e92e8ba7ce9e6b5f0ecfb60c40b71161",
	"metadata":                               "d42691b809eab2a3b13c24a8741f2d038f8b48f1bacb817630af185f78eee514",
	"still lossless":                         "810ed4819643ac708d9a882ff13379d58d1072fe66f5acbc57eb6c1d49a3b169",
	"still lossy metadata":                   "f095c53ae88234ad3ea4c567893663d20f036821b6180441e1c2d26986c50dcf",
	"alpha threads":                          "6ef315fe317cd0f70e377ac8b589a39abdf183bdef665efb659b384beaf477d4",
}

// TestContractK6Identity pins the files of a few animations
// (animIdentityCases): lossless and lossy, fillers, metadata, stills and
// a lossy animation with alpha whose frames code their alpha alongside
// with ThreadLevel. The same hashes must come out of every build: amd64
// (SSE4.1, AVX2, AVX-512), arm64 (NEON) and purego. Set
// ENCODER_PRINT_ANIM_HASHES to print them.
func TestContractK6Identity(t *testing.T) {
	print := os.Getenv("ENCODER_PRINT_ANIM_HASHES") != ""
	for _, c := range animIdentityCases(t) {
		if c.large && testing.Short() && !print {
			continue
		}
		data, _, _ := encodeAnim(t, c.w, c.h, c.o, c.a, c.in)
		sum := sha256.Sum256(data)
		got := hex.EncodeToString(sum[:])
		if print {
			fmt.Printf("\t%q: %q,\n", c.name, got)
			continue
		}
		if want, ok := animIdentityHashes[c.name]; !ok || got != want {
			t.Errorf("%s: %d bytes, SHA-256 %s, want %s", c.name, len(data), got, want)
		}
	}
}
