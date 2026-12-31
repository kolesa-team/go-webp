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
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/alpha"
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/resample"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/internal/vp8"
	"github.com/kolesa-team/go-webp/v2/internal/vp8l"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
	"github.com/kolesa-team/go-webp/v2/utils"
)

var (
	_ = assertComparable[AnimationInfo]
	_ = assertComparable[FrameInfo]
)

// animCtor is a way of making the AnimationDecoder of data with options o.
type animCtor struct {
	name string
	make func(data []byte, o *Options) (*AnimationDecoder, error)
}

// animCtors are the ways of making an AnimationDecoder that must not be
// told apart: Animation(nil) of NewDecoderBytes with the options,
// Animation(o) of NewDecoderBytes without options, and NewAnimationDecoder
// with an input in memory and with a stream.
var animCtors = []animCtor{
	{"NewDecoderBytes+Animation(nil)", func(data []byte, o *Options) (*AnimationDecoder, error) {
		d, err := NewDecoderBytes(data, o)
		if err != nil {
			return nil, err
		}
		return d.Animation(nil)
	}},
	{"NewDecoderBytes+Animation(o)", func(data []byte, o *Options) (*AnimationDecoder, error) {
		d, err := NewDecoderBytes(data, nil)
		if err != nil {
			return nil, err
		}
		return d.Animation(o)
	}},
	{"NewAnimationDecoder", func(data []byte, o *Options) (*AnimationDecoder, error) {
		return NewAnimationDecoder(bytes.NewReader(data), o)
	}},
	{"NewAnimationDecoder stream", func(data []byte, o *Options) (*AnimationDecoder, error) {
		return NewAnimationDecoder(pieces(data), o)
	}},
}

// noLimits sets every field of Limits to NoLimit.
var noLimits = Limits{MaxPixels: NoLimit, MaxFrames: NoLimit, MaxTotalPixels: NoLimit}

// animBackgroundColor is the NRGBA of a manifest background, 0xAARRGGBB.
func animBackgroundColor(bg uint32) color.NRGBA {
	return color.NRGBA{R: uint8(bg >> 16), G: uint8(bg >> 8), B: uint8(bg), A: uint8(bg >> 24)}
}

// checkAnimDecoder checks the AnimationDecoder of a fixture, made with
// options that do not change its images, against its manifest entry: the
// verdict of creation, Info, then every frame (its image, timestamp and
// rectangle) and the error or io.EOF that ends them, twice. setup, if not
// nil, is called on a before the first frame.
func checkAnimDecoder(t *testing.T, msg string, e animManifestEntry, a *AnimationDecoder, err error, setup func(a *AnimationDecoder)) {
	t.Helper()
	if e.ErrFrame == -1 {
		if err == nil {
			t.Fatalf("%s: accepted, libwebp rejects it", msg)
		}
		if a != nil {
			t.Fatalf("%s: an AnimationDecoder with the error %v", msg, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("%s: %v", msg, err)
	}
	var total time.Duration
	for _, f := range e.Frames {
		total += time.Duration(f.Duration) * time.Millisecond
	}
	want := AnimationInfo{
		CanvasWidth: e.CanvasW, CanvasHeight: e.CanvasH, Width: e.CanvasW, Height: e.CanvasH,
		FrameCount: e.FrameCount, LoopCount: e.Loop, Background: animBackgroundColor(e.Background), Duration: total,
	}
	if got := a.Info(); got != want {
		t.Fatalf("%s: Info %+v, want %+v", msg, got, want)
	}
	if setup != nil {
		setup(a)
	}
	for k, o := range e.Outputs {
		img, fi, err := a.Next()
		if err != nil {
			t.Fatalf("%s: frame %d: %v", msg, k, err)
		}
		if img.Rect != image.Rect(0, 0, e.CanvasW, e.CanvasH) || img.Stride != 4*e.CanvasW {
			t.Fatalf("%s: frame %d: bounds %v stride %d", msg, k, img.Rect, img.Stride)
		}
		if got := animSHA256(img.Pix[:4*e.CanvasW*e.CanvasH]); got != o.SHA256 {
			t.Fatalf("%s: frame %d differs from libwebp's", msg, k)
		}
		f := e.Frames[k]
		wantFI := FrameInfo{
			Index:    k,
			Start:    time.Duration(o.Timestamp-f.Duration) * time.Millisecond,
			Duration: time.Duration(f.Duration) * time.Millisecond,
			Rect:     image.Rect(f.X, f.Y, f.X+f.W, f.Y+f.H),
		}
		if fi != wantFI {
			t.Fatalf("%s: frame %d: %+v, want %+v", msg, k, fi, wantFI)
		}
	}
	img, fi, err := a.Next()
	if e.ErrFrame >= 0 {
		prefix := fmt.Sprintf("decoder: frame %d: VP8_STATUS_", e.ErrFrame)
		if err == nil || err == io.EOF || !strings.HasPrefix(err.Error(), prefix) {
			t.Fatalf("%s: frame %d: %v, want an error that starts with %q", msg, e.ErrFrame, err, prefix)
		}
	} else if err != io.EOF {
		t.Fatalf("%s: after the last frame: %v, want io.EOF", msg, err)
	}
	if img != nil || fi != (FrameInfo{}) {
		t.Fatalf("%s: an image or a FrameInfo with %v", msg, err)
	}
	if _, _, again := a.Next(); again != err {
		t.Fatalf("%s: Next after %v: %v", msg, err, again)
	}
	if a.comp != nil || a.still != nil || a.out != nil {
		t.Fatalf("%s: the input or the canvas is still referenced after %v", msg, err)
	}
}

// TestAnimationManifest holds AnimationDecoder to libwebp's WebPAnimDecoder
// on every fixture of the manifest, through every constructor, with every
// field of Limits at NoLimit and with the defaults; with direct decoding
// and with scratch rows forced; on a new canvas and on a lent one full of
// stale bytes. It runs under -short: it is the gate of the row on every
// architecture (TestAnimationThreads adds the helper goroutines).
func TestAnimationManifest(t *testing.T) {
	for _, e := range readAnimManifest(t) {
		data, err := os.ReadFile(filepath.Join(animDir, e.Name))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range animCtors {
			for _, l := range []Limits{noLimits, {}} {
				for _, mode := range []string{"direct", "scratch", "garbage"} {
					msg := fmt.Sprintf("%s %s %+v %s", e.Name, c.name, l, mode)
					a, err := c.make(data, &Options{Limits: l})
					checkAnimDecoder(t, msg, e, a, err, func(a *AnimationDecoder) { setAnimMode(a, mode) })
				}
			}
		}
	}
}

// setAnimMode makes the compositor of a use scratch rows ("scratch") or a
// lent canvas full of stale bytes ("garbage").
func setAnimMode(a *AnimationDecoder, mode string) {
	if a.comp == nil {
		return
	}
	switch mode {
	case "scratch":
		a.comp.forceScratch = true
	case "garbage":
		c := a.comp.crop
		n := 4*c.Dx()*c.Dy() + 12
		a.comp.reuse = &image.NRGBA{Pix: bytes.Repeat([]byte{0xAA}, n), Stride: 4, Rect: image.Rect(0, 0, 1, n/4)}
	}
}

// TestAnimationThreads is TestAnimationManifest with UseThreads and the
// helper goroutines made to start on small frames: the lossy decoder's
// emitter, the alpha helper and the lossless decoder's second stage.
func TestAnimationThreads(t *testing.T) {
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	t.Cleanup(vp8.SetThreadsForTest(1, 0))
	smallBands(t, 4, 64)
	t.Cleanup(vp8l.SetAsyncForTest())
	before := workers.Started()
	for _, e := range readAnimManifest(t) {
		data, err := os.ReadFile(filepath.Join(animDir, e.Name))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range animCtors[:2] {
			for _, mode := range []string{"direct", "scratch"} {
				msg := fmt.Sprintf("%s %s %s", e.Name, c.name, mode)
				a, err := c.make(data, &Options{UseThreads: true, Limits: noLimits})
				checkAnimDecoder(t, msg, e, a, err, func(a *AnimationDecoder) { setAnimMode(a, mode) })
			}
		}
	}
	if workers.Started() == before {
		t.Error("no helper goroutine started")
	}
}

// animFrames returns copies of the images of all the frames of a, and
// the error that ends them (io.EOF when all decode).
func animFrames(a *AnimationDecoder) ([]*image.NRGBA, []FrameInfo, error) {
	var imgs []*image.NRGBA
	var infos []FrameInfo
	for {
		img, fi, err := a.Next()
		if err != nil {
			return imgs, infos, err
		}
		imgs = append(imgs, &image.NRGBA{Pix: bytes.Clone(img.Pix[:4*img.Rect.Dx()*img.Rect.Dy()]), Stride: img.Stride, Rect: img.Rect})
		infos = append(infos, fi)
	}
}

// subImage returns a copy of the part r of img.
func subImage(img *image.NRGBA, r image.Rectangle) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := range r.Dy() {
		copy(out.Pix[y*out.Stride:][:4*r.Dx()], img.Pix[(r.Min.Y+y)*img.Stride+4*r.Min.X:])
	}
	return out
}

// flipped returns a copy of img upside down.
func flipped(img *image.NRGBA) *image.NRGBA {
	h := img.Rect.Dy()
	out := image.NewNRGBA(img.Rect)
	for y := range h {
		copy(out.Pix[y*out.Stride:][:out.Stride], img.Pix[(h-1-y)*img.Stride:])
	}
	return out
}

// scaledByDecode returns img scaled to w x h as a lossless still picture of
// it is: encoded with Exact (every pixel kept, also under alpha 0), then
// decoded with Scale and Flip, which work on premultiplied RGBA for VP8L
// as libwebp does.
func scaledByDecode(t testing.TB, img *image.NRGBA, w, h int, flip bool) *image.NRGBA {
	t.Helper()
	o, err := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 0)
	if err != nil {
		t.Fatal(err)
	}
	o.Exact = 1
	var buf bytes.Buffer
	if err := encodeTo(&buf, img, o); err != nil {
		t.Fatal(err)
	}
	return decode(t, buf.Bytes(), &Options{Scale: image.Rect(0, 0, w, h), Flip: flip})
}

// TestAnimationTransforms checks Crop, Scale and Flip of the animated
// fixtures that libwebp decodes whole on every frame, not only the first
// (TestAnimationPoster): a Crop is that part of each canvas; Flip turns
// each canvas (cropped) upside down; Scale gives each canvas as the
// decoder scales a lossless still picture of it, then Flip applies.
func TestAnimationTransforms(t *testing.T) {
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame != animNoError {
			continue
		}
		data := readPath(t, filepath.Join(animDir, e.Name))
		a, err := NewAnimationDecoder(bytes.NewReader(data), nil)
		if err != nil {
			t.Fatal(err)
		}
		full, fullInfo, err := animFrames(a)
		if err != io.EOF {
			t.Fatal(err)
		}
		crops := append([]image.Rectangle{{}}, animCrops(e.CanvasW, e.CanvasH)...)
		for i, crop := range crops {
			c := crop
			if c.Empty() {
				c = image.Rect(0, 0, e.CanvasW, e.CanvasH)
			}
			for _, tr := range []struct {
				scale image.Point
				flip  bool
			}{{}, {flip: true}, {scale: image.Pt(2*c.Dx()+1, c.Dy()+3)}, {scale: image.Pt((c.Dx()+1)/2, (c.Dy()+2)/3), flip: true}} {
				if i > 2 && tr.scale.X > 0 && testing.Short() {
					continue
				}
				o := &Options{Flip: tr.flip, Scale: image.Rectangle{Max: tr.scale}}
				if !crop.Empty() {
					o.Crop = cropOpt(c.Min.X, c.Min.Y, c.Dx(), c.Dy())
				}
				msg := fmt.Sprintf("%s %+v", e.Name, o)
				d, err := NewDecoderBytes(data, nil)
				if err != nil {
					t.Fatal(err)
				}
				a, err := d.Animation(o)
				if err != nil {
					t.Fatalf("%s: %v", msg, err)
				}
				w, h := c.Dx(), c.Dy()
				if tr.scale.X > 0 {
					w, h = tr.scale.X, tr.scale.Y
				}
				if info := a.Info(); info.Width != w || info.Height != h || info.CanvasWidth != e.CanvasW || info.FrameCount != e.FrameCount {
					t.Fatalf("%s: Info %+v", msg, info)
				}
				got, gotInfo, err := animFrames(a)
				if err != io.EOF || len(got) != len(full) {
					t.Fatalf("%s: %d frames, then %v; want %d", msg, len(got), err, len(full))
				}
				for k := range got {
					want := subImage(full[k], c)
					switch {
					case tr.scale.X > 0:
						want = scaledByDecode(t, want, w, h, tr.flip)
					case tr.flip:
						want = flipped(want)
					}
					if got[k].Rect != want.Rect || !bytes.Equal(got[k].Pix, want.Pix) {
						t.Fatalf("%s: frame %d differs", msg, k)
					}
					if gotInfo[k] != fullInfo[k] {
						t.Fatalf("%s: frame %d: %+v, want %+v", msg, k, gotInfo[k], fullInfo[k])
					}
				}
			}
		}
	}
}

// animPosterOptions are the options of TestAnimationPoster.
func animPosterOptions(w, h int) []*Options {
	return []*Options{
		nil,
		{UseThreads: true},
		{Crop: cropOpt(3, 5, w/2, h/2+1)},
		{Crop: cropOpt(1, 0, w-1, h)},
		{Scale: image.Rect(0, 0, 2*w+3, h+1)},
		{Scale: image.Rect(0, 0, (w+2)/3, (h+1)/2)},
		{Flip: true},
		{Scale: image.Rect(0, 0, w+5, (h+1)/2), Flip: true},
		{Crop: cropOpt(5, 1, w-7, h-2), Scale: image.Rect(0, 0, w/3+1, 2*h), Flip: true},
		{BypassFiltering: true, NoFancyUpsampling: true, DitheringStrength: 50, AlphaDitheringStrength: 100},
	}
}

// TestAnimationPoster checks that the first frame of an AnimationDecoder
// is the image of Decode with the same options (contract K3): the poster
// of an animation, with Crop, Scale and Flip on the canvas and the codec
// options on the frame; the picture of a still file, with Decode's rules
// for lossy pictures. Info gives the size of Decode's image.
func TestAnimationPoster(t *testing.T) {
	files := map[string][]byte{}
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame != -1 && e.ErrFrame != 0 {
			files[e.Name] = readPath(t, filepath.Join(animDir, e.Name))
		}
	}
	for _, name := range []string{"m4_q75.webp", "100x150_lossless.webp", "100x150_lossy.webp"} {
		files[name] = readFile(t, name)
	}
	for name, data := range alphaFiles(t, 67, 45) {
		files[name] = data
	}
	for name, data := range files {
		f := newDec(t, data, nil).GetFeatures()
		for _, o := range animPosterOptions(f.Width, f.Height) {
			msg := fmt.Sprintf("%s %+v", name, o)
			want := decode(t, data, o)
			for _, c := range animCtors {
				a, err := c.make(data, o)
				if err != nil {
					t.Fatalf("%s %s: %v", msg, c.name, err)
				}
				if info := a.Info(); info.Width != want.Rect.Dx() || info.Height != want.Rect.Dy() {
					t.Fatalf("%s %s: Info %+v, want the size of Decode's %v", msg, c.name, info, want.Rect)
				}
				img, fi, err := a.Next()
				if err != nil {
					t.Fatalf("%s %s: %v", msg, c.name, err)
				}
				if img.Rect != want.Rect || !bytes.Equal(img.Pix[:len(want.Pix)], want.Pix) {
					t.Fatalf("%s %s: the first frame is not Decode's image", msg, c.name)
				}
				if fi.Index != 0 || fi.Start != 0 {
					t.Fatalf("%s %s: %+v", msg, c.name, fi)
				}
				a.Release()
			}
		}
	}
}

// TestAnimationStill checks a still picture: one frame, Decode's image,
// then io.EOF; Info gives FrameCount 1, LoopCount 1, no background and no
// duration, whatever the file holds; a bitstream error comes from Next,
// as frame 0, and stays.
func TestAnimationStill(t *testing.T) {
	alpha := alphaFiles(t, 67, 45)
	files := map[string][]byte{
		"m4_q75.webp":           readFile(t, "m4_q75.webp"),
		"100x150_lossless.webp": readFile(t, "100x150_lossless.webp"),
		"alpha":                 alpha["67x45 comp1 filter2"],
		"webpmux_alpha.webp":    readPath(t, "testdata/webpmux_alpha.webp"),
	}
	for name, data := range files {
		f := newDec(t, data, nil).GetFeatures()
		want := decode(t, data, nil)
		for _, c := range animCtors {
			msg := name + " " + c.name
			a, err := c.make(data, nil)
			if err != nil {
				t.Fatalf("%s: %v", msg, err)
			}
			wantInfo := AnimationInfo{CanvasWidth: f.Width, CanvasHeight: f.Height, Width: f.Width, Height: f.Height, FrameCount: 1, LoopCount: 1}
			if info := a.Info(); info != wantInfo {
				t.Fatalf("%s: Info %+v, want %+v", msg, info, wantInfo)
			}
			img, fi, err := a.Next()
			if err != nil || !bytes.Equal(img.Pix, want.Pix) || img.Rect != want.Rect {
				t.Fatalf("%s: %v, or the frame is not Decode's image", msg, err)
			}
			if wantFI := (FrameInfo{Rect: image.Rect(0, 0, f.Width, f.Height)}); fi != wantFI {
				t.Fatalf("%s: %+v, want %+v", msg, fi, wantFI)
			}
			for range 2 {
				if img, _, err := a.Next(); err != io.EOF || img != nil {
					t.Fatalf("%s: after the frame: %v", msg, err)
				}
			}
			if a.still != nil {
				t.Fatalf("%s: the input is still referenced after io.EOF", msg)
			}
			if info := a.Info(); info != wantInfo {
				t.Fatalf("%s: Info after io.EOF %+v", msg, info)
			}
		}
	}

	// A lossless picture whose data after the header is noise: the
	// headers pass, the pixels fail.
	broken := riffFile(animPoolChunks(t, animKindBrokenLossless, 8))
	_, decodeErr := newDec(t, broken, nil).Decode()
	if decodeErr == nil {
		t.Fatal("the broken picture decodes")
	}
	for _, c := range animCtors {
		a, err := c.make(broken, nil)
		if err != nil {
			t.Fatalf("%s: %v, want the error from Next", c.name, err)
		}
		_, _, err = a.Next()
		want := "decoder: frame 0: " + status.CodeOf(decodeErr).String()
		if err == nil || err.Error() != want || status.CodeOf(err) != status.CodeOf(decodeErr) {
			t.Fatalf("%s: %v, want %q", c.name, err, want)
		}
		if code, ok := StatusCode(err); !ok || code != status.CodeOf(decodeErr) {
			t.Fatalf("%s: StatusCode %v %v", c.name, code, ok)
		}
		if _, _, again := a.Next(); again != err {
			t.Fatalf("%s: Next after %v: %v", c.name, err, again)
		}
	}
}

// TestAnimationInvalidOptions checks the VP8_STATUS_INVALID_PARAM errors
// of Animation, for animations and still pictures, through every
// constructor: a Scale or a Crop with one size set, a negative size, a
// field of Limits negative other than NoLimit (the error of GetConfig,
// first), which Decode ignores but for Limits; a Crop not inside the
// canvas of an animation. A still picture gets Decode's verdict on its
// Crop instead, error for error: Decode rounds the corner of a lossy
// picture down to even before it checks the Crop, so some crops past the
// edge of m4_q75.webp (675 pixels wide) and of 100x150_lossy.webp are
// accepted. The corner of a Crop without sizes, and Scale.Min, are
// ignored.
func TestAnimationInvalidOptions(t *testing.T) {
	inputs := map[string][]byte{
		"animation":      readPath(t, filepath.Join(animDir, "mux_keyframe_full.webp")),
		"lossy":          readFile(t, "m4_q75.webp"),
		"lossy, 100x150": readFile(t, "100x150_lossy.webp"),
		"lossless":       readFile(t, "100x150_lossless.webp"),
	}
	for name, data := range inputs {
		f := newDec(t, data, nil).GetFeatures()
		w, h := f.Width, f.Height
		for _, c := range []struct {
			o    Options
			text string
		}{
			{Options{Scale: image.Rect(0, 0, 10, 0)}, "incomplete Scale 10x0 (set both sizes or neither)"},
			{Options{Scale: image.Rect(0, 0, 0, 7)}, "incomplete Scale 0x7 (set both sizes or neither)"},
			{Options{Scale: image.Rectangle{Max: image.Pt(-1, -1)}}, "negative Scale size -1x-1"},
			{Options{Scale: image.Rectangle{Max: image.Pt(5, -3)}}, "negative Scale size 5x-3"},
			{Options{Crop: cropOpt(0, 0, 10, 0)}, "incomplete Crop size 10x0 (set both sizes or neither)"},
			{Options{Crop: cropOpt(2, 2, 0, 4)}, "incomplete Crop size 0x4 (set both sizes or neither)"},
			{Options{Crop: cropOpt(0, 0, -1, -1)}, "negative Crop size -1x-1"},
			{Options{Crop: cropOpt(0, 0, -4, 5)}, "negative Crop size -4x5"},
			// Before the Crop of a still picture, which Decode checks
			// after the headers.
			{Options{Crop: cropOpt(w, h, -4, 5)}, "negative Crop size -4x5"},
			// Limits come first, with the text of GetConfig.
			{Options{Limits: Limits{MaxPixels: -2}, Scale: image.Rect(0, 0, 10, 0)},
				"invalid Limits.MaxPixels -2 (want 0 for the default, NoLimit, or a positive bound)"},
			{Options{Limits: Limits{MaxFrames: math.MinInt}},
				"invalid Limits.MaxFrames " + fmt.Sprint(math.MinInt) + " (want 0 for the default, NoLimit, or a positive bound)"},
			{Options{Limits: Limits{MaxTotalPixels: math.MinInt64}},
				"invalid Limits.MaxTotalPixels -9223372036854775808 (want 0 for the default, NoLimit, or a positive bound)"},
		} {
			for _, ctor := range animCtors {
				msg := fmt.Sprintf("%s %+v %s", name, c.o, ctor.name)
				a, err := ctor.make(data, &c.o)
				want := "VP8_STATUS_INVALID_PARAM: " + c.text
				if a != nil || err == nil || err.Error() != want {
					t.Fatalf("%s: %v, want %q", msg, err, want)
				}
				if code, ok := StatusCode(err); code != utils.Vp8StatusInvalidParam || !ok {
					t.Fatalf("%s: StatusCode %v %v", msg, code, ok)
				}
				if errors.Is(err, ErrLimitExceeded) {
					t.Fatalf("%s: matches ErrLimitExceeded", msg)
				}
			}
			if c.o.Limits == (Limits{}) && c.o.Scale.Max.X >= 0 && c.o.Scale.Max.Y >= 0 && (c.o.Scale.Max.X == 0) != (c.o.Scale.Max.Y == 0) {
				// Decode ignores an incomplete Scale.
				if _, err := newDec(t, data, &c.o).Decode(); err != nil {
					t.Fatalf("%s %+v: Decode: %v", name, c.o, err)
				}
			}
		}

		// Crops past an edge of the canvas: refused for an animation; for
		// a still picture, Decode's verdict.
		var refused, accepted int
		for _, o := range []Options{
			{Crop: cropOpt(-1, 0, 5, 5)},
			{Crop: cropOpt(0, -2, 5, 5)},
			{Crop: cropOpt(w-4, 0, 5, 5)},
			{Crop: cropOpt(w-1, 0, 2, 10)},
			{Crop: cropOpt(0, h-1, 3, 2)},
			{Crop: cropOpt(0, h, 1, 1)},
			{Crop: cropOpt(w, 0, 1, 1)},
			{Crop: cropOpt(w+1, 0, 1, 1)},
			{Crop: cropOpt(0, 0, w+1, 1)},
			{Crop: cropOpt(1, 1, w, h)},
			{Crop: cropOpt(math.MaxInt-1, 0, math.MaxInt, 1)},
			{Crop: cropOpt(1, math.MaxInt, 1, math.MaxInt)},
			// A limit and a Crop past the edge: Decode reports the limit
			// first.
			{Crop: cropOpt(w, 0, 1, 1), Limits: Limits{MaxPixels: 1}},
		} {
			var want image.Image
			var wantErr error
			if f.HasAnimation {
				wantErr = status.InvalidParam("crop rectangle outside of the canvas")
				if o.Limits != (Limits{}) {
					continue
				}
			} else {
				want, wantErr = newDec(t, data, &o).Decode()
			}
			if wantErr != nil {
				refused++
			} else {
				accepted++
			}
			for _, ctor := range animCtors {
				msg := fmt.Sprintf("%s %+v %s", name, o, ctor.name)
				a, err := ctor.make(data, &o)
				if wantErr != nil {
					if a != nil || err == nil || err.Error() != wantErr.Error() || status.CodeOf(err) != status.CodeOf(wantErr) {
						t.Fatalf("%s: %v, want %v", msg, err, wantErr)
					}
					if o.Limits == (Limits{}) && status.CodeOf(err) != utils.Vp8StatusInvalidParam {
						t.Fatalf("%s: %v, want VP8_STATUS_INVALID_PARAM", msg, err)
					}
					if errors.Is(err, ErrLimitExceeded) != (o.Limits != (Limits{})) {
						t.Fatalf("%s: %v, a limit error: %v", msg, err, errors.Is(err, ErrLimitExceeded))
					}
					continue
				}
				if err != nil {
					t.Fatalf("%s: %v; Decode accepts the crop", msg, err)
				}
				img, _, err := a.Next()
				if p := want.(*image.NRGBA); err != nil || img.Rect != p.Rect || !bytes.Equal(img.Pix, p.Pix) {
					t.Fatalf("%s: %v, or not Decode's image", msg, err)
				}
			}
		}
		lossy := !f.HasAnimation && f.Format == utils.FormatLossy
		if refused == 0 || lossy != (accepted > 0) {
			t.Fatalf("%s: %d crops refused, %d accepted", name, refused, accepted)
		}

		// Accepted: the whole canvas as Crop, a corner without sizes, and
		// Scale.Min.
		for _, o := range []Options{
			{Crop: cropOpt(0, 0, w, h)},
			{Crop: cropOpt(w-1, h-1, 1, 1)},
			{Crop: image.Rect(5, 7, 0, 0)},
			{Crop: image.Rectangle{Min: image.Pt(-3, -3)}},
			{Scale: image.Rectangle{Min: image.Pt(-5, 9), Max: image.Pt(3, 4)}},
		} {
			for _, ctor := range animCtors {
				a, err := ctor.make(data, &o)
				if err != nil {
					t.Fatalf("%s %+v %s: %v", name, o, ctor.name, err)
				}
				img, _, err := a.Next()
				if want := decode(t, data, &o); err != nil || !bytes.Equal(img.Pix, want.Pix) {
					t.Fatalf("%s %+v %s: %v, or not Decode's image", name, o, ctor.name, err)
				}
			}
		}
	}

	// The crop of the review: Decode rounds the corner 99 of the lossy
	// picture 100 pixels wide down to 98, where 2 pixels fit.
	lossy := readFile(t, "100x150_lossy.webp")
	o := Options{Crop: cropOpt(99, 0, 2, 10)}
	want := decode(t, lossy, &o)
	if want.Rect != image.Rect(0, 0, 2, 10) {
		t.Fatalf("Decode gives %v", want.Rect)
	}
	for _, ctor := range animCtors {
		a, err := ctor.make(lossy, &o)
		if err != nil {
			t.Fatalf("%s: %v", ctor.name, err)
		}
		if info := a.Info(); info.Width != 2 || info.Height != 10 {
			t.Fatalf("%s: Info %+v", ctor.name, info)
		}
		img, _, err := a.Next()
		if err != nil || img.Rect != want.Rect || !bytes.Equal(img.Pix, want.Pix) {
			t.Fatalf("%s: %v, or not Decode's image", ctor.name, err)
		}
	}
}

// TestAnimationAllocationCap checks the allocation cap (lowered here: it
// is reached only on 32-bit targets and wasm, or with Scale): Animation
// refuses a canvas or an output above it with VP8_STATUS_OUT_OF_MEMORY,
// not a limit, as Decode does, after the limits, so that a limit exceeded
// too is reported instead; at the cap it is accepted.
func TestAnimationAllocationCap(t *testing.T) {
	anim := readPath(t, filepath.Join(animDir, "mux_keyframe_dispose.webp")) // 6 frames of 64x48
	still := readFile(t, "100x150_lossless.webp")
	for _, c := range []struct {
		name string
		data []byte
		o    Options
		cap  int
	}{
		{"animation", anim, Options{}, 4 * 64 * 48},
		{"animation, Crop", anim, Options{Crop: cropOpt(1, 1, 20, 10)}, 4 * 64 * 48},
		{"animation, Scale", anim, Options{Scale: image.Rect(0, 0, 70, 50)}, 4 * 70 * 50},
		{"still", still, Options{}, 4 * 100 * 150},
		{"still, Scale", still, Options{Scale: image.Rect(0, 0, 101, 150)}, 4 * 101 * 150},
	} {
		func() {
			defer pipeline.SetMaxOutputBytesForTest(pipeline.SetMaxOutputBytesForTest(uint64(c.cap - 1)))
			_, want := newDec(t, c.data, &c.o).Decode()
			for _, ctor := range animCtors {
				a, err := ctor.make(c.data, &c.o)
				if a != nil || status.CodeOf(err) != utils.Vp8StatusOutOfMemory || want == nil || err.Error() != want.Error() || errors.Is(err, ErrLimitExceeded) {
					t.Fatalf("%s %s: %v, want %v", c.name, ctor.name, err, want)
				}
			}
			if bytes.Equal(c.data, anim) {
				o := c.o
				o.Limits.MaxFrames = 1
				if _, err := NewAnimationDecoder(bytes.NewReader(c.data), &o); !errors.Is(err, ErrLimitExceeded) {
					t.Fatalf("%s, MaxFrames 1: %v, want the limit first", c.name, err)
				}
			}
			pipeline.SetMaxOutputBytesForTest(uint64(c.cap))
			a, err := NewAnimationDecoder(bytes.NewReader(c.data), &c.o)
			if err != nil {
				t.Fatalf("%s at the cap: %v", c.name, err)
			}
			if _, _, err := a.Next(); err != nil {
				t.Fatalf("%s at the cap: %v", c.name, err)
			}
		}()
	}
}

// TestAnimationAddressSpace checks the bound of the memory that an
// AnimationDecoder plans in all on 32-bit targets and wasm (natively
// there, with pipeline.AddressSpaceCap set to their value elsewhere): a
// 16384x16384 canvas with Scale to 23170x23170, or with Flip, passes the
// allocation cap buffer by buffer but not together, so all 4
// constructors refuse it with VP8_STATUS_OUT_OF_MEMORY, not a limit,
// before any pixel, instead of a fatal out of memory in Next; the same
// canvas alone, or with a crop or a smaller Scale, is accepted. The sum
// is exact: the canvas, the image of Scale or Flip with its scratch rows
// and rescaler, and the working memory that the decoder keeps from frame
// to frame (frameMemory): that of the lossless decoder for the frame that
// needs the most, and the largest alpha plane, of another frame here.
func TestAnimationAddressSpace(t *testing.T) {
	const capBytes = 1<<31 - 1<<16
	native := pipeline.AddressSpaceCap()
	if small := strconv.IntSize == 32 || runtime.GOARCH == "wasm"; small && native != capBytes || !small && native != 0 {
		t.Fatalf("AddressSpaceCap %d on %s", native, runtime.GOARCH)
	}
	defer pipeline.SetAddressSpaceCapForTest(pipeline.SetAddressSpaceCapForTest(capBytes))
	const side = 16384
	big := animFile(side, side, animFrame{0, 0, side, side, riffChunk("VP8L", vp8lSolid(side, side))})
	refused := []Options{
		{Scale: image.Rect(0, 0, 23170, 23170)},
		{Flip: true},
		{Scale: image.Rect(0, 0, 16000, 16000), Flip: true},
		{Limits: noLimits, Flip: true},
	}
	accepted := []Options{
		{},
		{Scale: image.Rect(0, 0, 4096, 4096), Flip: true},
		{Crop: cropOpt(0, 0, side, side/2), Flip: true},
		{Crop: cropOpt(100, 100, 12000, 12000), Scale: image.Rect(0, 0, 16000, 9000)},
	}
	for _, o := range refused {
		for _, ctor := range animCtors {
			a, err := ctor.make(big, &o)
			var se *status.Error
			if a != nil || status.CodeOf(err) != utils.Vp8StatusOutOfMemory || errors.Is(err, ErrLimitExceeded) ||
				err.Error() != "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY" || !errors.As(err, &se) ||
				se.Msg != "canvas, output and working memory too large together" {
				t.Fatalf("%+v %s: %v, want the OUT_OF_MEMORY of the sum", o, ctor.name, err)
			}
		}
	}
	for _, o := range accepted {
		for _, ctor := range animCtors {
			a, err := ctor.make(big, &o)
			if err != nil {
				t.Fatalf("%+v %s: %v", o, ctor.name, err)
			}
			a.Release()
		}
	}
	if native == 0 {
		// 64-bit targets: no bound.
		pipeline.SetAddressSpaceCapForTest(0)
		for _, o := range refused {
			a, err := NewAnimationDecoder(bytes.NewReader(big), &o)
			if err != nil {
				t.Fatalf("%+v without the bound: %v", o, err)
			}
			a.Release()
		}
	}

	// The exact sum, on a small animation of lossless frames and lossy
	// frames with lossless alpha, quantized, to dither: one byte under it
	// is refused, the sum is accepted and decodes. The last frame needs
	// the most memory of the lossless decoder, the second keeps the
	// alpha plane.
	img := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 7 / 5)
	}
	alphaChunks := posterFrameChunks(t, img, false)
	if hdr := alphaChunks[8]; string(alphaChunks[:4]) != "ALPH" || hdr&3 != 1 || hdr>>4&3 != 0 {
		t.Fatalf("no lossless ALPH chunk: %q", alphaChunks[:9])
	}
	alphaChunks[8] |= 1 << 4 // quantized levels: dithering smooths the whole plane
	small := animFile(64, 48,
		animFrame{0, 0, 20, 30, riffChunk("VP8L", vp8lTransformed(20, 30))},
		animFrame{10, 10, 40, 30, alphaChunks},
		animFrame{0, 0, 64, 48, posterFrameChunks(t, image.NewNRGBA(image.Rect(0, 0, 64, 48)), false)},
		animFrame{0, 0, 64, 48, riffChunk("VP8L", vp8lTransformed(64, 48))})
	dm, err := container.Demux(small, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name        string
		o           Options
		canvas, out int // pixels
		cropW       int // of the scratch rows of Scale and Flip
		scaleW      int // of the rescaler
	}{
		{"no option", Options{}, 64 * 48, 0, 0, 0},
		{"Flip", Options{Flip: true}, 64 * 48, 64 * 48, 64, 0},
		{"Crop, Scale", Options{Crop: cropOpt(2, 4, 50, 40), Scale: image.Rect(0, 0, 77, 33)}, 50 * 40, 77 * 33, 50, 77},
		{"alpha dithering", Options{AlphaDitheringStrength: 50}, 64 * 48, 0, 0, 0},
	} {
		dither := c.o.AlphaDitheringStrength > 0
		var lossless, plane uint64
		for i := range dm.Frames {
			l, p := frameMemory(&dm.Frames[i], dither)
			lossless, plane = max(lossless, l), max(plane, p)
		}
		if dither && (plane != 40*30 || lossless != vp8l.MaxWorkingMemory(64, 48)) {
			t.Fatalf("%s: %d bytes of plane, %d of lossless memory", c.name, plane, lossless)
		}
		want := 4*uint64(c.canvas+c.out+posterBatch*c.cropW) + lossless + plane
		if c.scaleW > 0 {
			want += 4 * uint64(resample.BufferSize(c.scaleW, 4))
		}
		pipeline.SetAddressSpaceCapForTest(want - 1)
		if _, err := NewAnimationDecoder(bytes.NewReader(small), &c.o); status.CodeOf(err) != utils.Vp8StatusOutOfMemory {
			t.Fatalf("%s, %d bytes: %v, want OUT_OF_MEMORY", c.name, want-1, err)
		}
		pipeline.SetAddressSpaceCapForTest(want)
		a, err := NewAnimationDecoder(bytes.NewReader(small), &c.o)
		if err != nil {
			t.Fatalf("%s, %d bytes: %v", c.name, want, err)
		}
		if imgs, _, err := animFrames(a); err != io.EOF || len(imgs) != 4 {
			t.Fatalf("%s: %d frames, %v", c.name, len(imgs), err)
		}
	}
}

// TestFrameMemory checks the working memory counted for each kind of
// frame: that of the lossless decoder for a VP8L frame and for a
// lossless alpha plane, the plane for alpha dithering of a quantized
// plane, and nothing for a lossy frame without alpha, a raw alpha plane
// without dithering, an ALPH header that fails the frame, or a fragment
// too short to hold a chunk.
func TestFrameMemory(t *testing.T) {
	const w, h = 300, 200
	bound := vp8l.MaxWorkingMemory(w, h)
	frame := func(tag string, b byte) *container.Frame {
		return &container.Frame{Fragment: append([]byte(tag+"\x09\x00\x00\x00"), b, 0, 0, 0), Width: w, Height: h}
	}
	for _, c := range []struct {
		name            string
		f               *container.Frame
		dither          bool
		lossless, plane uint64
	}{
		{"VP8L", frame("VP8L", 0x2f), false, bound, 0},
		{"VP8L, dithering", frame("VP8L", 0x2f), true, bound, 0},
		{"VP8", frame("VP8 ", 0), true, 0, 0},
		{"ALPH lossless", frame("ALPH", 0x01), false, bound, 0},
		{"ALPH lossless, filter", frame("ALPH", 0x05), true, bound, 0},
		{"ALPH lossless, levels", frame("ALPH", 0x11), false, bound, 0},
		{"ALPH lossless, levels, dithering", frame("ALPH", 0x11), true, bound, w * h},
		{"ALPH raw", frame("ALPH", 0x00), true, 0, 0},
		{"ALPH raw, levels, dithering", frame("ALPH", 0x10), true, 0, w * h},
		{"ALPH invalid", frame("ALPH", 0x41), true, 0, 0},
		{"short", &container.Frame{Fragment: []byte("ALPH\x01\x00\x00\x00"), Width: w, Height: h}, true, 0, 0},
	} {
		if l, p := frameMemory(c.f, c.dither); l != c.lossless || p != c.plane {
			t.Errorf("%s: %d and %d, want %d and %d", c.name, l, p, c.lossless, c.plane)
		}
	}
}

// TestAnimationSaturation checks the arithmetic that saturates instead of
// overflowing: the cost of an output for MaxTotalPixels, and the times of
// AnimationInfo and FrameInfo, which reach the largest time.Duration
// only with about 550 000 frames of the largest duration.
func TestAnimationSaturation(t *testing.T) {
	for _, c := range []struct{ a, b, want int64 }{
		{0, math.MaxInt64, 0},
		{math.MaxInt64, 0, 0},
		{1 << 31, 1 << 31, 1 << 62},
		{1 << 32, 1 << 31, math.MaxInt64},
		{math.MaxInt32, math.MaxInt32, math.MaxInt32 * math.MaxInt32},
		{3, math.MaxInt64/3 + 1, math.MaxInt64},
	} {
		if got := mulSat(c.a, c.b); got != c.want {
			t.Errorf("mulSat(%d, %d) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
	maxMs := int64(math.MaxInt64 / int64(time.Millisecond))
	for _, c := range []struct {
		ms   int64
		want time.Duration
	}{
		{0, 0},
		{1, time.Millisecond},
		{maxMs, time.Duration(maxMs) * time.Millisecond},
		{maxMs + 1, math.MaxInt64},
		{550000 * (1<<24 - 1), math.MaxInt64},
	} {
		if got := milliseconds(c.ms); got != c.want {
			t.Errorf("milliseconds(%d) = %d, want %d", c.ms, got, c.want)
		}
	}
	for l, want := range map[container.Limit]Limit{
		container.LimitPixels:      LimitPixels,
		container.LimitFrames:      LimitFrames,
		container.LimitTotalPixels: LimitTotalPixels,
	} {
		if got := animLimit(l); got != want {
			t.Errorf("animLimit(%v) = %v, want %v", l, got, want)
		}
	}
}

// TestAnimationTimestampsPastInt32 checks what the godoc of FrameInfo and
// AnimationInfo says of the timestamps past 2^31-1 ms, where libwebp's C
// int overflows: 130 frames of the longest duration, 2^24-1 ms, end past
// it from frame 128 on, and Start and Duration keep counting. A decoder
// that wrapped its sum as libwebp does would give frame 129 a negative
// Start.
func TestAnimationTimestampsPastInt32(t *testing.T) {
	const n, longest = 130, 1<<24 - 1
	frame := animFrame{w: 2, h: 2, chunks: riffChunk("VP8L", vp8lSolid(2, 2))}
	frames := make([]animFrame, n)
	for i := range frames {
		frames[i] = frame
	}
	data := animFile(2, 2, frames...)
	// The duration of every frame: bytes 12 to 14 of its ANMF payload.
	set := 0
	for off := 12; off+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[off+4:]))
		if string(data[off:off+4]) == "ANMF" {
			copy(data[off+8+12:], []byte{0xff, 0xff, 0xff})
			set++
		}
		off += 8 + size + size&1
	}
	if set != n {
		t.Fatalf("%d ANMF chunks, want %d", set, n)
	}
	ms := func(v int64) time.Duration { return time.Duration(v) * time.Millisecond }
	for _, ctor := range animCtors {
		a, err := ctor.make(data, nil)
		if err != nil {
			t.Fatalf("%s: %v", ctor.name, err)
		}
		if info := a.Info(); info.FrameCount != n || info.Duration != ms(n*longest) {
			t.Fatalf("%s: Info %+v, want %d frames and %v", ctor.name, info, n, ms(n*longest))
		}
		for i := range n {
			_, fi, err := a.Next()
			if err != nil {
				t.Fatalf("%s: frame %d: %v", ctor.name, i, err)
			}
			if fi.Index != i || fi.Start != ms(int64(i)*longest) || fi.Duration != ms(longest) {
				t.Fatalf("%s: frame %d: %+v, want Start %v and Duration %v", ctor.name, i, fi, ms(int64(i)*longest), ms(longest))
			}
			// libwebp's timestamp of the frame, its end, as a C int.
			end := int64(i+1) * longest
			if wraps := end > math.MaxInt32; wraps != (i >= 128) || (!wraps && int64(int32(end)) != (fi.Start+fi.Duration).Milliseconds()) {
				t.Fatalf("%s: frame %d ends at %d ms", ctor.name, i, end)
			}
		}
		if _, _, err := a.Next(); err != io.EOF {
			t.Fatalf("%s: after the last frame: %v", ctor.name, err)
		}
	}
}

// animLimitErr checks that err is a refusal by a limit of Animation, as
// Decode reports MaxPixels: want as its *LimitError, wrapped with the
// prefix and text of Decode's.
func animLimitErr(t *testing.T, msg string, a *AnimationDecoder, err error, want LimitError) {
	t.Helper()
	if a != nil {
		t.Fatalf("%s: an AnimationDecoder with %v", msg, err)
	}
	le := limitErr(t, err)
	if le == nil {
		t.Fatalf("%s: %v, want a *LimitError", msg, err)
	}
	if *le != want {
		t.Fatalf("%s: %+v, want %+v", msg, *le, want)
	}
	text := fmt.Sprintf("cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.%s (%d > %d)", want.Limit, want.Value, want.Max)
	if err.Error() != text {
		t.Fatalf("%s: %q, want %q", msg, err, text)
	}
}

// TestAnimationLimits checks MaxPixels, MaxFrames and MaxTotalPixels in
// Animation: inclusive bounds, an exact Value (the count of the whole
// file once a limit is exceeded), the cost of a frame (the larger of the
// canvas and the output), the limit exceeded first when two are, and none
// but MaxPixels for still pictures.
func TestAnimationLimits(t *testing.T) {
	data := readPath(t, filepath.Join(animDir, "mux_keyframe_dispose.webp")) // 6 frames of 64x48
	const n, w, h = 6, 64, 48
	area := int64(w * h)
	for _, ctor := range animCtors {
		for _, c := range []struct {
			o    Options
			want *LimitError // nil: accepted
		}{
			{Options{Limits: Limits{MaxFrames: n}}, nil},
			{Options{Limits: Limits{MaxFrames: n - 1}}, &LimitError{LimitFrames, n, n - 1}},
			{Options{Limits: Limits{MaxFrames: 1}}, &LimitError{LimitFrames, n, 1}},
			{Options{Limits: Limits{MaxTotalPixels: n * area}}, nil},
			{Options{Limits: Limits{MaxTotalPixels: n*area - 1}}, &LimitError{LimitTotalPixels, n * area, n*area - 1}},
			{Options{Limits: Limits{MaxTotalPixels: area}}, &LimitError{LimitTotalPixels, n * area, area}},
			// The output costs when it is larger than the canvas.
			{Options{Scale: image.Rect(0, 0, 2*w, 3*h), Limits: Limits{MaxTotalPixels: n * 6 * area}}, nil},
			{Options{Scale: image.Rect(0, 0, 2*w, 3*h), Limits: Limits{MaxTotalPixels: n*6*area - 1}},
				&LimitError{LimitTotalPixels, n * 6 * area, n*6*area - 1}},
			{Options{Scale: image.Rect(0, 0, 8, 8), Limits: Limits{MaxTotalPixels: n * area}}, nil},
			{Options{Crop: cropOpt(1, 1, 8, 8), Limits: Limits{MaxTotalPixels: n*area - 1}},
				&LimitError{LimitTotalPixels, n * area, n*area - 1}},
			// A huge Scale: the cost saturates.
			{Options{Scale: image.Rect(0, 0, math.MaxInt32, math.MaxInt32)}, &LimitError{LimitTotalPixels, math.MaxInt64, 1 << 30}},
			// Both exceeded: MaxTotalPixels by frame 1, MaxFrames by frame 2.
			{Options{Limits: Limits{MaxFrames: 1, MaxTotalPixels: 1}}, &LimitError{LimitTotalPixels, n * area, 1}},
			// Both by frame 2: MaxFrames.
			{Options{Limits: Limits{MaxFrames: 1, MaxTotalPixels: area}}, &LimitError{LimitFrames, n, 1}},
			{Options{Limits: Limits{MaxPixels: area}}, nil},
			{Options{Limits: Limits{MaxPixels: area - 1, MaxFrames: 1}}, &LimitError{LimitPixels, area, area - 1}},
		} {
			msg := fmt.Sprintf("%+v %s", c.o, ctor.name)
			a, err := ctor.make(data, &c.o)
			if c.want == nil {
				if err != nil {
					t.Fatalf("%s: %v", msg, err)
				}
				if a.Info().FrameCount != n {
					t.Fatalf("%s: %+v", msg, a.Info())
				}
				continue
			}
			animLimitErr(t, msg, a, err, *c.want)
		}
	}

	// Without MaxTotalPixels, a huge Scale fails after the demuxer as in
	// Decode: over the allocation cap of the output (OUT_OF_MEMORY, not a
	// limit), or over the size the rescaler takes (INVALID_PARAM).
	for _, size := range []int{1 << 20, math.MaxInt32} {
		o := &Options{Scale: image.Rect(0, 0, size, size), Limits: Limits{MaxTotalPixels: NoLimit}}
		_, want := newDec(t, data, o).Decode()
		a, err := NewAnimationDecoder(bytes.NewReader(data), o)
		if a != nil || want == nil || err == nil || err.Error() != want.Error() || errors.Is(err, ErrLimitExceeded) {
			t.Fatalf("Scale %d: %v, want %v", size, err, want)
		}
	}
	if _, err := NewAnimationDecoder(bytes.NewReader(data), &Options{Scale: image.Rect(0, 0, 1<<20, 1<<20), Limits: Limits{MaxTotalPixels: NoLimit}}); status.CodeOf(err) != utils.Vp8StatusOutOfMemory {
		t.Fatalf("Scale 1<<20: %v", err)
	}

	// Still pictures: MaxPixels only.
	for _, name := range []string{"m4_q75.webp", "100x150_lossless.webp"} {
		data := readFile(t, name)
		f := newDec(t, data, nil).GetFeatures()
		area := int64(f.Width * f.Height)
		for _, ctor := range animCtors {
			a, err := ctor.make(data, &Options{Limits: Limits{MaxPixels: area, MaxFrames: 1, MaxTotalPixels: 1}})
			if err != nil {
				t.Fatalf("%s %s: %v", name, ctor.name, err)
			}
			if _, _, err := a.Next(); err != nil {
				t.Fatalf("%s %s: %v", name, ctor.name, err)
			}
			a, err = ctor.make(data, &Options{Limits: Limits{MaxPixels: area - 1}})
			animLimitErr(t, name+" "+ctor.name, a, err, LimitError{LimitPixels, area, area - 1})
		}
	}
}

// animBomb844 returns an animation of 844 bytes: 20 frames of 16383x16383
// transparent pixels (8 bytes of VP8L each) on a canvas of that size,
// below MaxPixels, 1 GiB of canvas, and 20 times that in pixels to
// composite.
func animBomb844(t testing.TB) []byte {
	frame := []byte{0, 0, 0, 0, 0, 0, 0xfe, 0x3f, 0, 0xfe, 0x3f, 0, 100, 0, 0, 0}
	frame = append(frame, riffChunk("VP8L", vp8lClear(16383, 16383))...)
	chunks := [][]byte{vp8xChunk(0x02|0x10, 16383, 16383), riffChunk("ANIM", make([]byte, 6))}
	for range 20 {
		chunks = append(chunks, riffChunk("ANMF", frame))
	}
	data := riffFile(chunks...)
	if len(data) != 844 {
		t.Fatalf("%d bytes, want 844", len(data))
	}
	return data
}

// TestAnimationBombs checks the small files that ask for much: the
// 844-byte animation of 20 frames of 16383x16383 pixels, refused by
// MaxTotalPixels with the exact demand while its poster decodes; the
// 84-byte animation of a 65536x65535 canvas, refused by MaxPixels; and
// 70 000 frames of 1x1, refused by MaxFrames. None allocates a canvas or
// anything near it: Animation allocates no pixel. With NoLimit the first
// two are accepted, still without a canvas (but for the canvas of the
// second on 32-bit targets, above the allocation cap).
func TestAnimationBombs(t *testing.T) {
	const mb = 1 << 20
	side := int64(16383)
	b844 := animBomb844(t)
	b84 := animBomb(65536, 65535)
	tiny := make([]animFrame, 70000)
	for i := range tiny {
		tiny[i] = animFrame{0, 0, 1, 1, riffChunk("VP8L", vp8lSolid(1, 1))}
	}
	b70k := animFile(1, 1, tiny...)
	for _, c := range []struct {
		name string
		data []byte
		o    Options
		want *LimitError
	}{
		{"844 B", b844, Options{}, &LimitError{LimitTotalPixels, 20 * side * side, 1 << 30}},
		{"844 B, MaxFrames 4", b844, Options{Limits: Limits{MaxFrames: 4}}, &LimitError{LimitFrames, 20, 4}},
		{"844 B, NoLimit", b844, Options{Limits: Limits{MaxTotalPixels: NoLimit}}, nil},
		{"84 B", b84, Options{}, &LimitError{LimitPixels, 65536 * 65535, 1 << 28}},
		{"84 B, MaxPixels NoLimit", b84, Options{Limits: Limits{MaxPixels: NoLimit}}, &LimitError{LimitTotalPixels, 65536 * 65535, 1 << 30}},
		{"84 B, NoLimit", b84, Options{Limits: noLimits}, nil},
		{"70000 frames", b70k, Options{}, &LimitError{LimitFrames, 70000, 1 << 16}},
	} {
		for _, ctor := range animCtors[:3] {
			msg := c.name + " " + ctor.name
			d, err := NewDecoderBytes(c.data, nil)
			if err != nil {
				t.Fatal(err)
			}
			var a *AnimationDecoder
			n := allocated(func() {
				if ctor.name == "NewAnimationDecoder" {
					a, err = NewAnimationDecoder(bytes.NewReader(c.data), &c.o)
				} else {
					a, err = d.Animation(&c.o)
				}
			})
			if n > mb && len(c.data) < 1000 {
				t.Errorf("%s: %d bytes allocated", msg, n)
			}
			if c.want != nil {
				animLimitErr(t, msg, a, err, *c.want)
				continue
			}
			if f := d.GetFeatures(); pipeline.CheckImageSize(f.Width, f.Height) != nil {
				// On 32-bit targets the canvas of the 84-byte file is
				// above the allocation cap: refused as Decode refuses it.
				if a != nil || status.CodeOf(err) != utils.Vp8StatusOutOfMemory {
					t.Fatalf("%s: %v, want VP8_STATUS_OUT_OF_MEMORY", msg, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s: %v", msg, err)
			}
			info := a.Info()
			if info.CanvasWidth*info.CanvasHeight < 1<<28-1<<16 || a.comp.canvas != nil {
				t.Fatalf("%s: Info %+v, canvas %v", msg, info, a.comp.canvas != nil)
			}
			a.Release()
		}
	}

	// The poster of the 844-byte file decodes (its limits are MaxPixels
	// only), here a crop of it.
	img := decode(t, b844, &Options{Crop: cropOpt(0, 0, 16, 16)})
	if img.Rect.Dx() != 16 || !bytes.Equal(img.Pix, make([]byte, 4*16*16)) {
		t.Errorf("the poster of the 844-byte file: %v", img.Rect)
	}

	// The 70 000 frames with MaxFrames above their count: all decode.
	a, err := NewAnimationDecoder(bytes.NewReader(b70k), &Options{Limits: Limits{MaxFrames: 70000}})
	if err != nil {
		t.Fatal(err)
	}
	if info := a.Info(); info.FrameCount != 70000 || info.Duration != 7000*time.Second {
		t.Fatalf("70000 frames: %+v", info)
	}
	if testing.Short() {
		return
	}
	for k := 0; ; k++ {
		img, fi, err := a.Next()
		if err == io.EOF {
			if k != 70000 {
				t.Fatalf("%d frames", k)
			}
			break
		}
		if err != nil || fi.Index != k || fi.Start != time.Duration(k)*100*time.Millisecond || !bytes.Equal(img.Pix, []byte{0, 0, 0, 0xff}) {
			t.Fatalf("frame %d: %v %+v", k, err, fi)
		}
	}
}

// TestAnimationRelease checks Release: Next and NextContext then return
// ErrReleased, Info and Metadata keep their results, the canvas and the
// references to the input go; it is idempotent, also after io.EOF or an
// error, and safe on nil.
func TestAnimationRelease(t *testing.T) {
	if got := ErrReleased.Error(); got != "decoder: AnimationDecoder used after Release" {
		t.Errorf("ErrReleased: %q", got)
	}
	if code, ok := StatusCode(ErrReleased); ok {
		t.Errorf("StatusCode(ErrReleased) = %v", code)
	}
	(*AnimationDecoder)(nil).Release()
	anim := readPath(t, "testdata/webpmux_anim.webp")
	still := readPath(t, "testdata/webpmux_lossy.webp")
	garbage := readPath(t, filepath.Join(animDir, "craft_vp8l_garbage_frame2.webp"))
	for _, c := range []struct {
		name  string
		data  []byte
		after int // Next calls before Release
		o     *Options
	}{
		{"animation, before the first frame", anim, 0, nil},
		{"animation, after a frame", anim, 1, nil},
		{"animation, Scale, after a frame", anim, 1, &Options{Scale: image.Rect(0, 0, 9, 9)}},
		{"animation, after io.EOF", anim, 5, nil},
		{"still, before the frame", still, 0, nil},
		{"still, after io.EOF", still, 3, nil},
		{"animation, after an error", garbage, 4, &Options{UseThreads: true}},
	} {
		for _, ctor := range animCtors {
			msg := c.name + " " + ctor.name
			a, err := ctor.make(c.data, c.o)
			if err != nil {
				t.Fatal(err)
			}
			info, meta := a.Info(), a.Metadata()
			for range c.after {
				a.Next()
			}
			for range 2 {
				a.Release()
				if img, fi, err := a.Next(); err != ErrReleased || img != nil || fi != (FrameInfo{}) {
					t.Fatalf("%s: Next after Release: %v", msg, err)
				}
				if _, _, err := a.NextContext(context.Background()); !errors.Is(err, ErrReleased) {
					t.Fatalf("%s: NextContext after Release: %v", msg, err)
				}
				if a.Info() != info || !sameMetadata(a.Metadata(), meta) {
					t.Fatalf("%s: Info or Metadata changed by Release", msg)
				}
				if a.comp != nil || a.still != nil || a.out != nil || !reflect.ValueOf(&a.codecs).Elem().IsZero() {
					t.Fatalf("%s: Release kept the canvas, the input or the working memory", msg)
				}
			}
		}
	}
}

// TestAnimationCropHidesDamage checks what the godoc says of Crop and
// damaged frames: a frame that does not reach the Crop is not decoded, so
// its damage goes unnoticed. In craft_vp8l_garbage_frame1.webp and
// craft_vp8l_garbage_frame2.webp the frame at (10,8) of 20x16 holds a
// broken VP8L bitstream. Without Crop, Next fails at it; with a Crop of
// one pixel at (0,0) every frame comes, then io.EOF, and the first frame
// of garbage_frame2 is that pixel of the whole one; with a Crop of 2x2 at
// (29,23), which reaches the corner pixel of the frame, Next fails at it
// again.
func TestAnimationCropHidesDamage(t *testing.T) {
	for _, c := range []struct {
		file         string
		frames, at   int
		pixelOfFirst bool // frame 0 decodes without Crop
	}{
		{"craft_vp8l_garbage_frame1.webp", 6, 0, false},
		{"craft_vp8l_garbage_frame2.webp", 5, 1, true},
	} {
		data := readPath(t, filepath.Join(animDir, c.file))
		for _, ctor := range animCtors {
			msg := c.file + " " + ctor.name
			var first *image.NRGBA
			for _, o := range []*Options{nil, {Crop: cropOpt(29, 23, 2, 2)}} {
				a, err := ctor.make(data, o)
				if err != nil {
					t.Fatalf("%s %+v: %v", msg, o, err)
				}
				for i := range c.at {
					img, _, err := a.Next()
					if err != nil {
						t.Fatalf("%s %+v: frame %d: %v", msg, o, i, err)
					}
					if i == 0 && o == nil {
						first = img
					}
				}
				if _, _, err := a.Next(); status.CodeOf(err) != utils.Vp8StatusBitstreamError {
					t.Fatalf("%s %+v: frame %d: %v, want a bitstream error", msg, o, c.at, err)
				}
			}
			a, err := ctor.make(data, &Options{Crop: cropOpt(0, 0, 1, 1)})
			if err != nil {
				t.Fatalf("%s: %v", msg, err)
			}
			for i := range c.frames {
				img, fi, err := a.Next()
				if err != nil || fi.Index != i || img.Rect != image.Rect(0, 0, 1, 1) {
					t.Fatalf("%s: Crop 1x1, frame %d: %v %+v", msg, i, err, fi)
				}
				if i == 0 && c.pixelOfFirst && !bytes.Equal(img.Pix, first.Pix[:4]) {
					t.Fatalf("%s: Crop 1x1, frame 0: %v, want %v", msg, img.Pix, first.Pix[:4])
				}
			}
			if _, _, err := a.Next(); err != io.EOF {
				t.Fatalf("%s: Crop 1x1, after %d frames: %v", msg, c.frames, err)
			}
		}
	}
}

// TestAnimationCancel checks NextContext: a context done before the frame
// fails the call with an error that matches it and USER_ABORT, and leaves
// a unchanged (the next call decodes that frame); one done later, at any
// check, fails a for good. The checks are those of the compositor (see
// TestAnimComposeCancel), and every 64 rows of Scale and Flip.
func TestAnimationCancel(t *testing.T) {
	entries := readAnimManifest(t)
	var e animManifestEntry
	for _, e = range entries {
		if e.Name == "mux_keyframe_dispose.webp" {
			break
		}
	}
	data := readPath(t, filepath.Join(animDir, e.Name))
	done, cancel := context.WithCancel(context.Background())
	cancel()
	deadline, cancel := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancel()
	for _, ctx := range []context.Context{done, deadline} {
		for _, o := range []*Options{nil, {Flip: true}} {
			// Before each frame in turn: the next call decodes it.
			a, err := NewAnimationDecoder(bytes.NewReader(data), o)
			if err != nil {
				t.Fatal(err)
			}
			for k := range e.Outputs {
				img, _, err := a.NextContext(ctx)
				want := fmt.Sprintf("decoder: frame %d: VP8_STATUS_USER_ABORT: %v", k, ctx.Err())
				if img != nil || !errors.Is(err, ctx.Err()) || err.Error() != want {
					t.Fatalf("%+v: frame %d: %v, want %q", o, k, err, want)
				}
				if code, ok := StatusCode(err); code != utils.Vp8StatusUserAbort || !ok {
					t.Fatalf("frame %d: StatusCode %v %v", k, code, ok)
				}
				if img, _, err = a.Next(); err != nil {
					t.Fatalf("frame %d after the cancellation: %v", k, err)
				}
				if o == nil && animSHA256(img.Pix) != e.Outputs[k].SHA256 {
					t.Fatalf("frame %d after the cancellation differs", k)
				}
			}
		}
	}
	// A still picture: the same.
	still := readFile(t, "m4_q75.webp")
	a, err := NewAnimationDecoder(bytes.NewReader(still), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.NextContext(done); !errors.Is(err, context.Canceled) {
		t.Fatalf("still: %v", err)
	}
	if img, _, err := a.NextContext(context.Background()); err != nil || !bytes.Equal(img.Pix, decode(t, still, nil).Pix) {
		t.Fatalf("still after the cancellation: %v", err)
	}
	// And at its second check, in the decode: a is failed.
	a, err = NewAnimationDecoder(bytes.NewReader(still), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &countdownContext{Context: context.Background(), left: 1}
	_, _, err = a.NextContext(ctx)
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "decoder: frame 0: VP8_STATUS_USER_ABORT") {
		t.Fatalf("still, cancelled in the decode: %v", err)
	}
	if _, _, again := a.Next(); again != err || a.still != nil {
		t.Fatalf("still: Next after %v: %v", err, again)
	}

	// At every check of every frame, with and without Scale: at the first
	// check of a call, a is unchanged; at a later one, a is failed, and
	// the next calls return the same error.
	in := animCancelInput()
	for _, o := range []*Options{nil, {Scale: image.Rect(0, 0, 50, 97)}, {Flip: true, Crop: cropOpt(0, 1, 100, 193)}} {
		failed, first := 0, 0
		for left := 0; ; left++ {
			a, err := NewAnimationDecoder(bytes.NewReader(in), o)
			if err != nil {
				t.Fatal(err)
			}
			ctx := &countdownContext{Context: context.Background(), left: left}
			var cancelled error
			k, before := 0, 0
			for ; ; k++ {
				before = ctx.checks
				_, _, err := a.NextContext(ctx)
				if err == io.EOF {
					break
				}
				if err != nil {
					cancelled = err
					break
				}
			}
			if cancelled == nil {
				break // no check left to cancel at
			}
			want := fmt.Sprintf("decoder: frame %d: VP8_STATUS_USER_ABORT", k)
			if !errors.Is(cancelled, context.Canceled) || !strings.HasPrefix(cancelled.Error(), want) {
				t.Fatalf("%+v left=%d: %v, want %q", o, left, cancelled, want)
			}
			if ctx.checks == before+1 {
				// Before the frame.
				if _, fi, err := a.Next(); err != nil || fi.Index != k {
					t.Fatalf("%+v left=%d: Next after %v: %v %+v", o, left, cancelled, err, fi)
				}
				first++
				continue
			}
			if _, _, again := a.Next(); again != cancelled || a.comp != nil {
				t.Fatalf("%+v left=%d: Next after %v: %v", o, left, cancelled, again)
			}
			failed++
		}
		if first != 3 || failed < 3*2 {
			t.Errorf("%+v: cancelled at %d first checks and %d later ones", o, first, failed)
		}
	}

	// Scale and Flip check the context every 64 rows of the canvas:
	// 194 rows make 4 more checks per frame.
	checks := func(o *Options) int {
		a, err := NewAnimationDecoder(bytes.NewReader(in), o)
		if err != nil {
			t.Fatal(err)
		}
		ctx := &countdownContext{Context: context.Background(), left: math.MaxInt}
		if _, _, err := a.NextContext(ctx); err != nil {
			t.Fatal(err)
		}
		return ctx.checks
	}
	if plain, scaled, flipped := checks(nil), checks(&Options{Scale: image.Rect(0, 0, 50, 97)}), checks(&Options{Flip: true}); scaled != plain+4 || flipped != plain+4 {
		t.Errorf("checks on frame 0: %d, with Scale %d, with Flip %d; want 4 more", plain, scaled, flipped)
	}
}

// TestAnimationMetadata checks Metadata: the chunks of the file, as
// Decoder.Metadata returns them, copied by Animation: every call returns
// new copies, which change neither the next result nor the input, and
// Metadata does not read the input.
func TestAnimationMetadata(t *testing.T) {
	for name, want := range metaFiles(t) {
		data := readPath(t, name)
		buf := bytes.Clone(data)
		d, err := NewDecoderBytes(buf, nil)
		if err != nil {
			t.Fatal(err)
		}
		a, err := d.Animation(nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m := a.Metadata()
		if !sameMetadata(m, want) || !sameMetadata(m, d.Metadata()) {
			t.Fatalf("%s: Metadata %+v", name, m)
		}
		for _, s := range [][]byte{m.ICCProfile, m.EXIF, m.XMP} {
			for i := range s {
				s[i] ^= 0xff
			}
		}
		if !bytes.Equal(buf, data) || !sameMetadata(a.Metadata(), want) {
			t.Fatalf("%s: a change to the slices of Metadata shows", name)
		}
		for i := range buf {
			buf[i] ^= 0xff
		}
		if !sameMetadata(a.Metadata(), want) {
			t.Fatalf("%s: Metadata reads the input", name)
		}
		for _, ctor := range animCtors {
			a, err := ctor.make(data, nil)
			if err != nil || !sameMetadata(a.Metadata(), want) {
				t.Fatalf("%s %s: %v, or Metadata differs", name, ctor.name, err)
			}
		}
	}
}

// TestAnimationBytes checks Animation over the data of NewDecoderBytes
// (design §9, item 9f): the AnimationDecoder reads data, never writes to
// it, and its images never share memory with it; once it has returned
// io.EOF or an error, or has been released, nothing refers to data, which
// may hold the next file, while the images it returned and its Info and
// Metadata stay as they were.
func TestAnimationBytes(t *testing.T) {
	files := map[string][]byte{
		"webpmux_anim.webp":   readPath(t, "testdata/webpmux_anim.webp"),
		"webpmux_alpha.webp":  readPath(t, "testdata/webpmux_alpha.webp"),
		"m4_q75.webp":         readFile(t, "m4_q75.webp"),
		"garbage frame 2":     readPath(t, filepath.Join(animDir, "craft_vp8l_garbage_frame2.webp")),
		"mux_wide_lossy.webp": readPath(t, filepath.Join(animDir, "mux_wide_lossy.webp")),
		"seq_lossless_exact":  readPath(t, filepath.Join(animDir, "seq_lossless_exact.webp")),
	}
	buf := make([]byte, 0, 1<<20)
	for name, data := range files {
		f := newDec(t, data, nil).GetFeatures()
		for _, o := range []*Options{nil, {UseThreads: true}, {Scale: image.Rect(0, 0, 40, 30)}, {Flip: true}, {Crop: cropOpt(1, 2, f.Width/2, f.Height-2)}} {
			for _, stop := range []string{"end", "release"} {
				msg := fmt.Sprintf("%s %+v %s", name, o, stop)
				ref, err := NewAnimationDecoder(bytes.NewReader(data), o)
				if err != nil {
					t.Fatal(err)
				}
				want, _, wantErr := animFrames(ref)
				buf = append(buf[:0], data...)
				in := buf[:len(data):cap(buf)]
				orig := bytes.Clone(in[:cap(in)])
				d, err := NewDecoderBytes(in, o)
				if err != nil {
					t.Fatal(err)
				}
				a, err := d.Animation(nil)
				if err != nil {
					t.Fatal(err)
				}
				info, meta := a.Info(), a.Metadata()
				var last *image.NRGBA
				var keep []byte
				for k := 0; ; k++ {
					if stop == "release" && k == 1 {
						a.Release()
					}
					img, _, err := a.Next()
					if err != nil {
						if stop == "end" && (err == io.EOF) != (wantErr == io.EOF) || stop == "release" && err != ErrReleased {
							t.Fatalf("%s: frame %d: %v, want %v", msg, k, err, wantErr)
						}
						break
					}
					if overlaps(img.Pix[:cap(img.Pix)], in[:cap(in)]) {
						t.Fatalf("%s: frame %d shares memory with data", msg, k)
					}
					if !bytes.Equal(img.Pix, want[k].Pix) {
						t.Fatalf("%s: frame %d differs", msg, k)
					}
					last, keep = img, bytes.Clone(img.Pix)
				}
				if !bytes.Equal(in[:cap(in)], orig) {
					t.Fatalf("%s: data changed", msg)
				}
				if a.comp != nil || a.still != nil {
					t.Fatalf("%s: data is still referenced", msg)
				}
				// Done: data may hold anything.
				for i := range in[:cap(in)] {
					in[:cap(in)][i] ^= 0xff
				}
				if a.Info() != info || !sameMetadata(a.Metadata(), meta) || last != nil && !bytes.Equal(last.Pix, keep) {
					t.Fatalf("%s: Info, Metadata or the last image changed with data", msg)
				}
			}
		}
	}
}

// TestAnimationShared decodes the same data with several AnimationDecoders
// on several goroutines at once, of one Decoder and of their own: they
// only read it (go test -race -tags purego also sees the accesses that
// assembly makes otherwise).
func TestAnimationShared(t *testing.T) {
	for _, name := range []string{"mux_wide_lossy.webp", "seq_lossless_exact.webp", "mux_blend_translucent.webp"} {
		data := readPath(t, filepath.Join(animDir, name))
		ref, err := NewAnimationDecoder(bytes.NewReader(data), nil)
		if err != nil {
			t.Fatal(err)
		}
		want, _, _ := animFrames(ref)
		d, err := NewDecoderBytes(data, nil)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error)
		for i := range 4 {
			go func() {
				dd := d
				if i >= 2 {
					var err error
					if dd, err = NewDecoderBytes(data, nil); err != nil {
						done <- err
						return
					}
				}
				a, err := dd.Animation(&Options{UseThreads: i%2 == 1})
				if err != nil {
					done <- err
					return
				}
				got, _, err := animFrames(a)
				if err != io.EOF {
					done <- err
					return
				}
				for k := range got {
					if !bytes.Equal(got[k].Pix, want[k].Pix) {
						done <- fmt.Errorf("goroutine %d: frame %d differs", i, k)
						return
					}
				}
				done <- nil
			}()
		}
		for range 4 {
			if err := <-done; err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
}

// animOutcome describes what an AnimationDecoder gives: the error of its
// creation (text, code and detailed error), or Info, Metadata and the
// first frames (pixels or error) of a canvas up to 1M pixels, as many as
// make 4M pixels of canvas.
func animOutcome(a *AnimationDecoder, err error, frames int) string {
	if err != nil {
		var se *status.Error
		detail := ""
		if errors.As(err, &se) {
			detail = fmt.Sprintf("%+v", *se)
		}
		return fmt.Sprintf("error %q %v %s", err, status.CodeOf(err), detail)
	}
	var b strings.Builder
	info := a.Info()
	fmt.Fprintf(&b, "%+v %+v", info, a.Metadata())
	if area := max(1, info.CanvasWidth*info.CanvasHeight, info.Width*info.Height); area > 1<<20 {
		frames = 0
	} else {
		frames = min(frames, 1<<22/area)
	}
	for range frames {
		img, fi, err := a.Next()
		if err != nil {
			fmt.Fprintf(&b, " %q", err)
			break
		}
		fmt.Fprintf(&b, " %+v %s", fi, animSHA256(img.Pix))
	}
	return b.String()
}

// TestNewAnimationDecoderStream checks that NewAnimationDecoder is
// NewDecoder and Animation(nil) on every input of streamCorpus, read
// through every kind of reader: the same errors (NewDecoder's first, with
// its early stop), or the same Info and Metadata, and through one reader
// the same first frames (the first one only under the race detector).
// The frames are decoded through one reader only: what NewDecoder reads
// does not depend on the reader (TestNewDecoderStopsEarly), and decoding
// them through every reader made this the slowest test of the package
// under the race detector (CI runs it with a timeout of 30 minutes).
func TestNewAnimationDecoderStream(t *testing.T) {
	frames := 3
	if raceEnabled {
		frames = 1
	}
	ref := func(r io.Reader, frames int) string {
		d, err := refNewDecoder(r, nil)
		var a *AnimationDecoder
		if err == nil {
			a, err = d.Animation(nil)
		}
		return animOutcome(a, err, frames)
	}
	for name, data := range streamCorpus(t) {
		want := ref(bytes.NewReader(data), 0)
		wantFail := ref(&failReader{r: bytes.NewReader(data), err: io.ErrUnexpectedEOF}, 0)
		wantFrames := ref(bytes.NewReader(data), frames)
		for _, sr := range streamReaders(data, uint64(len(data))) {
			a, err := NewAnimationDecoder(sr.r, nil)
			w, n := want, 0
			switch {
			case sr.fail != nil && sr.fail.failed:
				w = wantFail
			case sr.kind == "chunks":
				w, n = wantFrames, frames
			}
			if got := animOutcome(a, err, n); got != w {
				t.Fatalf("%s, %s reader: %s, want %s", name, sr.kind, got, w)
			}
		}
	}
}

// TestAnimationLosslessState checks that the working memory of the
// lossless decoder is kept from frame to frame (see vp8l.State and the
// heap test, TestAnimationHeapPeak): the same memory after every frame
// but the last, for lossless frames and for the lossless alpha planes of
// lossy frames, and dropped with the input after the last frame.
func TestAnimationLosslessState(t *testing.T) {
	alpha := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	for i := range alpha.Pix {
		alpha.Pix[i] = byte(i * 7 / 5)
	}
	lossyAlpha := posterFrameChunks(t, alpha, false)
	if string(lossyAlpha[:4]) != "ALPH" || lossyAlpha[8]&3 != 1 {
		t.Fatalf("no lossless ALPH chunk: %q", lossyAlpha[:9])
	}
	for _, c := range []struct {
		name string
		data []byte
	}{
		{"seq_lossless_exact.webp", readPath(t, filepath.Join(animDir, "seq_lossless_exact.webp"))},
		{"lossy+alpha", animFile(40, 30, animFrame{0, 0, 40, 30, lossyAlpha}, animFrame{0, 0, 40, 30, lossyAlpha}, animFrame{0, 0, 40, 30, lossyAlpha})},
	} {
		for _, threads := range []bool{false, true} {
			a, err := NewAnimationDecoder(bytes.NewReader(c.data), &Options{UseThreads: threads})
			if err != nil {
				t.Fatal(err)
			}
			var first any
			for k := range a.Info().FrameCount {
				if _, _, err := a.Next(); err != nil {
					t.Fatal(err)
				}
				if k == a.Info().FrameCount-1 {
					break
				}
				d := vp8l.StateDecoderForTest(&a.codecs.lossless)
				if d == nil {
					t.Fatalf("%s, threads %v: no lossless working memory after frame %d", c.name, threads, k)
				}
				if first == nil {
					first = d
				} else if d != first {
					t.Fatalf("%s, threads %v: new lossless working memory for frame %d", c.name, threads, k)
				}
			}
			if a.codecs.lossless != (vp8l.State{}) {
				t.Errorf("%s, threads %v: the lossless working memory is kept after the last frame", c.name, threads)
			}
		}
	}
}

// TestAnimationReuse checks that an AnimationDecoder reuses its memory
// from frame to frame, on every target and under -short. After the first
// frame of each kind, the frames allocate almost nothing: lossless frames
// with transforms, lossy frames, lossy frames whose alpha plane is coded
// losslessly, raw and filtered, or quantized and dithered, and an
// animation that mixes them, with and without UseThreads (the working
// memory of the codecs is kept, the canvas and the image of Scale or Flip
// are reused, and the pools keep the rest while the collector is off);
// with Scale or Flip every image is the same memory. A decoder that
// allocated the image or the lossless working memory for each frame
// would allocate at least one image (4 to 1024 KiB here) or 300 KiB per
// frame, and one that made a new alpha decoder for each frame 3
// allocations per frame.
//
// The frames are then decoded again with two collections before each,
// which empty the pools: the working memory of the codecs, kept by the
// decoder, still costs nothing (the collections themselves allocate the
// sentinel of package bufpool, which is not counted). Taken from the
// pools, as Decode takes it, it costs 15 allocations and 18 KiB per
// lossy frame, 22 and 83 KiB with a lossless alpha plane. The last frame
// is not counted: its Next gives the memory back to the pools, whose
// bookkeeping allocates a few bytes once the collector has emptied them.
//
// sync.Pool keeps a buffer per P: with several, a frame whose goroutine
// has moved to another P misses the rows that the previous frame gave
// back and allocates them again (64 KiB here, as seen on 386). The test
// runs on one P so that the count is exact. UseThreads starts no helper
// goroutine for frames this small on any number of Ps, so its cases here
// run the code without helpers: TestAnimationReuseThreads measures frames
// that start them. Under the race detector, which makes sync.Pool drop a
// quarter of what it is given, the pooled rows and rescalers come back as
// new memory now and then: the bound is 128 KiB there, and allocations
// are not counted.
func TestAnimationReuse(t *testing.T) {
	const side, frames = 256, 8
	lossless := animTransformed(side, frames)
	pic := func(k int) *image.NRGBA { return lossyAlphaPicture(side, side, k) }
	opaque := pic(0)
	for i := 3; i < len(opaque.Pix); i += 4 {
		opaque.Pix[i] = 255
	}
	// whole returns an animation of frames that cover the canvas, the
	// chunks of each in turn.
	whole := func(chunks ...[]byte) []byte {
		fs := make([][]byte, frames)
		for k := range fs {
			fs[k] = chunks[k%len(chunks)]
		}
		return animWholeFrames(side, true, fs...)
	}
	lossy := posterFrameChunks(t, opaque, false)
	alphaLossless := lossyAlphaChunks(t, pic(1), 1, 1, false)
	alphaRaw := rawAlphaChunks(t, pic(2), alpha.FilterGradient)
	alphaLevels := lossyAlphaChunks(t, pic(3), 1, 0, true)
	mixed := whole(riffChunk("VP8L", vp8lTransformed(side, side)), lossy, alphaLossless, alphaRaw, alphaLevels, alphaLossless, lossy, alphaLevels)
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	// The allocations of the two collections before a frame.
	var g0, g1 runtime.MemStats
	runtime.ReadMemStats(&g0)
	for range frames {
		runtime.GC()
		runtime.GC()
	}
	runtime.ReadMemStats(&g1)
	gcAllocs := float64(g1.Mallocs-g0.Mallocs) / frames
	for _, c := range []struct {
		name string
		data []byte
		o    Options
		warm int  // frames before the measured ones: one of each kind
		emit bool // a Scale or Flip makes the image of each frame from the canvas
	}{
		{"no option", lossless, Options{}, 1, false},
		{"Flip", lossless, Options{Flip: true}, 1, true},
		{"Scale up", lossless, Options{Scale: image.Rect(0, 0, 512, 512)}, 1, true},
		{"Scale down", lossless, Options{Scale: image.Rect(0, 0, 32, 32)}, 1, true},
		{"Crop, Scale, Flip", lossless, Options{Crop: cropOpt(10, 20, 200, 100), Scale: image.Rect(0, 0, 50, 30), Flip: true}, 1, true},
		{"threads, Flip", lossless, Options{UseThreads: true, Flip: true}, 1, true},
		{"lossy", whole(lossy), Options{}, 1, false},
		{"lossy, threads, dithering", whole(lossy), Options{UseThreads: true, DitheringStrength: 50}, 1, false},
		{"lossy+alpha", whole(alphaLossless), Options{}, 1, false},
		{"lossy+alpha, threads", whole(alphaLossless), Options{UseThreads: true}, 1, false},
		{"lossy+alpha raw, filtered", whole(alphaRaw), Options{}, 1, false},
		{"lossy+alpha levels, alpha dithering", whole(alphaLevels), Options{AlphaDitheringStrength: 60, DitheringStrength: 50}, 1, false},
		{"mixed", mixed, Options{}, 5, false},
		{"mixed, threads, alpha dithering", mixed, Options{UseThreads: true, AlphaDitheringStrength: 100}, 5, false},
	} {
		for _, collect := range []bool{false, true} {
			a, err := NewAnimationDecoder(bytes.NewReader(c.data), &c.o)
			if err != nil {
				t.Fatal(err)
			}
			var pix *uint8
			for k := range c.warm {
				img, _, err := a.Next()
				if err != nil {
					t.Fatalf("%s: frame %d: %v", c.name, k, err)
				}
				pix = &img.Pix[0]
			}
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			for k := c.warm; k < frames; k++ {
				if k == frames-1 {
					runtime.ReadMemStats(&m1)
				}
				if collect {
					runtime.GC()
					runtime.GC() // what a pool keeps survives one collection
				}
				img, _, err := a.Next()
				if err != nil {
					t.Fatalf("%s: frame %d: %v", c.name, k, err)
				}
				if &img.Pix[0] != pix {
					t.Fatalf("%s: frame %d in new memory", c.name, k)
				}
			}
			n := uint64(frames - 1 - c.warm)
			perFrame, allocs := (m1.TotalAlloc-m0.TotalAlloc)/n, float64(m1.Mallocs-m0.Mallocs)/float64(n)
			mode := "collector off"
			if collect {
				mode = "collections"
				allocs -= gcAllocs
			}
			t.Logf("%s, %s: %d bytes, %.1f allocations per frame", c.name, mode, perFrame, allocs)
			limit := uint64(4 << 10)
			if raceEnabled {
				limit = 128 << 10
			}
			if collect && c.emit {
				// The scratch rows that feed the image, the rescaler:
				// pooled, not part of the codecs.
				continue
			}
			if perFrame > limit {
				t.Errorf("%s, %s: %d bytes per frame after the first, over %d", c.name, mode, perFrame, limit)
			}
			if !raceEnabled && !c.emit && allocs >= 1 {
				t.Errorf("%s, %s: %.1f allocations per frame after the first", c.name, mode, allocs)
			}
		}
	}
}

// animBenchFile returns an animation of n frames of w x h, lossy (opaque)
// or lossless (with alpha), each a whole canvas of its own pixels.
func animBenchFile(t testing.TB, w, h, n int, lossless bool) []byte {
	frames := make([]animFrame, n)
	for k := range frames {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				p := img.Pix[y*img.Stride+4*x:]
				p[0], p[1], p[2], p[3] = byte(x+3*k), byte(y-k), byte(x*y/97+k), 255
				if lossless && (x+y+5*k)%50 < 9 {
					p[3] = byte(x * 7)
				}
			}
		}
		frames[k] = animFrame{0, 0, w, h, posterFrameChunks(t, img, lossless)}
	}
	return animFile(w, h, frames...)
}

// BenchmarkAnimationDecoder measures AnimationDecoder as a whole, from
// Animation to io.EOF, on animations of lossy frames, of lossless
// frames, of frames that blend (animBlendBench), of a GIF conversion
// whose frames blend with alphas of only 0 and 255 in runs of about 4
// pixels (gif_ticker.webp, the select-only blocks of the SIMD blend
// kernels), and on all the fixtures that libwebp decodes to the end but
// the ticker, which has its own row, reporting the time and the
// allocations per frame: the baseline of the keep rule of SIMD kernels
// (the first level 5% of the whole operation faster than Go, each higher
// one 1% faster than the level below). ANIM_BENCH_BLEND names the kernel
// that blends the frames (one of pipeline.BlendKernels; the default when
// unset), so that runs with "go" and without compare a SIMD kernel with
// the Go one under the same benchmark names.
func BenchmarkAnimationDecoder(b *testing.B) {
	if k := os.Getenv("ANIM_BENCH_BLEND"); k != "" {
		if !slices.Contains(pipeline.BlendKernels(), k) {
			b.Fatalf("ANIM_BENCH_BLEND=%s: not one of %v", k, pipeline.BlendKernels())
		}
		defer pipeline.SetBlendKernelForTest(k)()
	}
	var fixtures [][]byte
	for _, e := range readAnimManifest(b) {
		if e.ErrFrame == animNoError && e.Name != "gif_ticker.webp" {
			fixtures = append(fixtures, readPath(b, filepath.Join(animDir, e.Name)))
		}
	}
	for _, c := range []struct {
		name  string
		files [][]byte
		o     Options
	}{
		{"lossy640x480", [][]byte{animBenchFile(b, 640, 480, 8, false)}, Options{}},
		{"lossless640x480", [][]byte{animBenchFile(b, 640, 480, 8, true)}, Options{}},
		{"blend480x360", [][]byte{animBlendBench(b)}, Options{}},
		{"ticker480x40", [][]byte{readPath(b, filepath.Join(animDir, "gif_ticker.webp"))}, Options{}},
		{"fixtures", fixtures, Options{}},
		{"lossy640x480/scale", [][]byte{animBenchFile(b, 640, 480, 8, false)}, Options{Scale: image.Rect(0, 0, 320, 240)}},
	} {
		for _, threads := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/threads=%v", c.name, threads), func(b *testing.B) {
				o := c.o
				o.UseThreads = threads
				decoders := make([]*Decoder, len(c.files))
				for i, data := range c.files {
					d, err := NewDecoderBytes(data, &o)
					if err != nil {
						b.Fatal(err)
					}
					decoders[i] = d
				}
				frames := 0
				run := func() {
					frames = 0
					for _, d := range decoders {
						a, err := d.Animation(nil)
						if err != nil {
							b.Fatal(err)
						}
						for {
							_, _, err := a.Next()
							if err == io.EOF {
								break
							}
							if err != nil {
								b.Fatal(err)
							}
							frames++
						}
					}
				}
				allocs := testing.AllocsPerRun(5, run)
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					run()
				}
				b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*frames), "ns/frame")
				b.ReportMetric(allocs/float64(frames), "allocs/frame")
			})
		}
	}
}
