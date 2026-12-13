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
	"fmt"
	"image"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/status"
)

// Tests of the options of AnimationDecoder on every frame. The codec
// options (BypassFiltering, NoFancyUpsampling, DitheringStrength and
// AlphaDitheringStrength) act on the decode of each frame, as libwebp's
// WebPDecode of the frame alone with the same option, and the frames are
// then composed as WebPAnimDecoder composes them: the reference model with
// the option is the definition here, and the interop tests hold it to
// dwebp (animation_interop_test.go). Crop, Scale and Flip act on the
// composed canvas.

// animCodecMode is a set of codec options, with the flags that set the
// same WebPDecoderOptions in dwebp and in anim_opts (testdata/anim).
type animCodecMode struct {
	flags string
	o     Options
}

// animCodecModes are the codec options of the tests: none, each option
// alone, dithering at half and above its range (libwebp clamps it to
// 100), and all of them with threads.
var animCodecModes = []animCodecMode{
	{"", Options{}},
	{"-nofancy", Options{NoFancyUpsampling: true}},
	{"-nofilter", Options{BypassFiltering: true}},
	{"-dither 100", Options{DitheringStrength: 100}},
	{"-dither 50", Options{DitheringStrength: 50}},
	{"-dither 250", Options{DitheringStrength: 250}},
	{"-alpha_dither", Options{AlphaDitheringStrength: 100}},
	{"-nofancy -nofilter -dither 30 -alpha_dither -mt", Options{NoFancyUpsampling: true, BypassFiltering: true, DitheringStrength: 30, AlphaDitheringStrength: 100, UseThreads: true}},
}

// animDitherFile returns an animation of 4 frames on a 257 x 129 canvas
// that every codec option acts on; no fixture is such a file (libwebp
// dithers a VP8 picture only where its uv quantizer index is below 12,
// and an alpha plane only when its levels were quantized). Frame 1 is a
// lossy picture of 129 x 65 that "-dither" changes, not blended; frame 2
// a lossy picture of 64 x 64 at (10, 10) with an alpha plane of quantized
// levels, blended and disposed to the background; frame 3 a lossy
// picture with such an alpha plane on the whole canvas, blended (not a
// keyframe: frame 2 is neither full nor one), partly over the disposed
// rectangle; frame 4 the bitstream of frame 1 again, at (128, 64), so
// that its pixels show whether dithering starts afresh on each frame.
func animDitherFile(t testing.TB) []byte {
	t.Helper()
	grad := stillImageChunks(readPath(t, filepath.Join("..", "internal", "vp8", "testdata", "grad_129x65_o7.webp")))
	a64 := stillImageChunks(readPath(t, filepath.Join("..", "internal", "vp8l", "testdata", "alpha", "alpha_64x64_aq30.webp")))
	pal := stillImageChunks(readPath(t, filepath.Join("..", "internal", "vp8l", "testdata", "alpha", "pal4_257x129_aq10.webp")))
	data := animFile(257, 129,
		animFrame{0, 0, 129, 65, grad},
		animFrame{10, 10, 64, 64, a64},
		animFrame{0, 0, 257, 129, pal},
		animFrame{128, 64, 129, 65, grad})
	animSetMethod(data, 0, 2)
	animSetMethod(data, 1, 1)
	return data
}

// animDitherName is the name of animDitherFile in animOptionFiles.
const animDitherName = "dither"

// animOptionFiles returns the inputs of the tests of options on every
// frame: the fixtures that libwebp's demuxer accepts (some fail on a
// frame) and animDitherFile.
func animOptionFiles(t testing.TB) map[string][]byte {
	t.Helper()
	files := map[string][]byte{animDitherName: animDitherFile(t)}
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame != -1 {
			files[e.Name] = readPath(t, filepath.Join(animDir, e.Name))
		}
	}
	return files
}

// sortedNames returns the keys of files in order.
func sortedNames(files map[string][]byte) []string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// animCanvases is what an animation decoder made of a file: the canvas of
// each frame (RGBA, w x h), then the error of the frame after the last,
// nil when every frame decoded.
type animCanvases struct {
	w, h   int
	frames [][]byte
	err    error
}

// refAnimCanvases composes data with the reference model, with the codec
// options of cfg, or with decode standing for WebPDecode when it is not
// nil (see refAnimDecoder.decode). The demuxer must accept data.
func refAnimCanvases(t testing.TB, data []byte, cfg *Config, decode func(frameNum int, parsed *container.Image, sink *refRGBASink) error) animCanvases {
	t.Helper()
	ref, err := newRefAnimDecoder(data, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ref.decode = decode
	c := animCanvases{w: ref.canvasWidth, h: ref.canvasHeight}
	for ref.hasMoreFrames() {
		buf, _, err := ref.getNext()
		if err != nil {
			c.err = err
			break
		}
		c.frames = append(c.frames, bytes.Clone(buf))
	}
	return c
}

// sequential returns the Config of the codec options of o without
// threads: the reference decodes without them, so that a codec whose
// threaded path differs from its sequential one fails the tests.
func sequential(t testing.TB, o *Options) *Config {
	t.Helper()
	c, err := o.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	c.UseThreads = false
	return c
}

// decodeAnimation decodes every frame of data through NewDecoderBytes and
// Animation(o), and returns copies of the images and the error after the
// last (io.EOF when all decode).
func decodeAnimation(t testing.TB, data []byte, o *Options) ([]*image.NRGBA, error) {
	t.Helper()
	d, err := NewDecoderBytes(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := d.Animation(o)
	if err != nil {
		t.Fatalf("Animation(%+v): %v", o, err)
	}
	imgs, _, err := animFrames(a)
	return imgs, err
}

// checkAnimFrames requires the frames of an AnimationDecoder, imgs, then
// err, to be want: each image the canvas of want transformed by def (nil
// for the canvas itself), and the decoder to fail on the frame where want
// fails, with the same status code (if want has one) and the prefix
// "decoder: frame K" (K counted from 0). With cropped, a frame that fails
// may fail later or not at all, as only the rows of the crop are decoded;
// the frames up to it must still be equal.
func checkAnimFrames(t testing.TB, msg string, imgs []*image.NRGBA, err error, want animCanvases, cropped bool, def func(canvas *image.NRGBA) *image.NRGBA) {
	t.Helper()
	if len(imgs) < len(want.frames) {
		t.Fatalf("%s: %d frames, then %v; want %d", msg, len(imgs), err, len(want.frames))
	}
	for k, canvas := range want.frames {
		w := &image.NRGBA{Pix: canvas, Stride: 4 * want.w, Rect: image.Rect(0, 0, want.w, want.h)}
		if def != nil {
			w = def(w)
		}
		if imgs[k].Rect != w.Rect || !bytes.Equal(imgs[k].Pix, w.Pix[:4*w.Rect.Dx()*w.Rect.Dy()]) {
			t.Fatalf("%s: frame %d differs", msg, k)
		}
	}
	switch {
	case want.err == nil:
		if err != io.EOF || len(imgs) != len(want.frames) {
			t.Fatalf("%s: %d frames, then %v; want %d, then io.EOF", msg, len(imgs), err, len(want.frames))
		}
	case cropped && len(imgs) > len(want.frames):
		// The frame that fails was decoded in the crop.
	default:
		// An oracle that reports no status code (anim_raw) has the code of
		// none checked.
		prefix := fmt.Sprintf("decoder: frame %d: ", len(want.frames))
		code, ok := status.Lookup(want.err)
		if err == io.EOF || len(imgs) != len(want.frames) || ok && status.CodeOf(err) != code || !strings.HasPrefix(err.Error(), prefix) {
			t.Fatalf("%s: %d frames, then %v; want %d, then %q (%v)", msg, len(imgs), err, len(want.frames), prefix, want.err)
		}
	}
}

// TestAnimationCodecOptions checks the codec options on every frame of
// the fixtures and of animDitherFile: the frames of AnimationDecoder are
// those of the reference model with the same options, and fail where
// they fail. Every option must change some frame: an AnimationDecoder
// that dropped it would pass otherwise.
func TestAnimationCodecOptions(t *testing.T) {
	files := animOptionFiles(t)
	changed := make([]int, len(animCodecModes)) // frames each mode changes
	compared := 0
	for _, name := range sortedNames(files) {
		data := files[name]
		var plain animCanvases
		for i, m := range animCodecModes {
			want := refAnimCanvases(t, data, sequential(t, &m.o), nil)
			imgs, err := decodeAnimation(t, data, &m.o)
			checkAnimFrames(t, fmt.Sprintf("%s %q", name, m.flags), imgs, err, want, false, nil)
			compared += len(want.frames)
			if i == 0 {
				plain = want
				continue
			}
			for k := range want.frames {
				if !bytes.Equal(want.frames[k], plain.frames[k]) {
					changed[i]++
				}
			}
		}
	}
	t.Logf("%d canvases compared; frames each mode changed: %v", compared, changed)
	for i, m := range animCodecModes[1:] {
		if changed[i+1] == 0 {
			t.Errorf("%q changed no frame: it checks nothing", m.flags)
		}
	}
}

// TestAnimationDitherFrames checks that dithering starts afresh on each
// frame, as in separate WebPDecode calls: in animDitherFile, the
// rectangles of frames 1 and 4, which hold the same bitstream (opaque, not
// blended), are each the picture that Decode makes of that bitstream as a
// still file with the same options, with or without threads. A random
// generator that went on from one frame to the next would dither frame 4
// otherwise.
func TestAnimationDitherFrames(t *testing.T) {
	data := animDitherFile(t)
	still := readPath(t, filepath.Join("..", "internal", "vp8", "testdata", "grad_129x65_o7.webp"))
	plain := decode(t, still, nil)
	for _, o := range []Options{
		{DitheringStrength: 100},
		{DitheringStrength: 50, UseThreads: true},
		{DitheringStrength: 100, NoFancyUpsampling: true, UseThreads: true},
	} {
		want := decode(t, still, &o)
		if bytes.Equal(want.Pix, plain.Pix) {
			t.Fatalf("%+v: dithering does not change the picture", o)
		}
		imgs, err := decodeAnimation(t, data, &o)
		if err != io.EOF || len(imgs) != 4 {
			t.Fatalf("%+v: %d frames, then %v", o, len(imgs), err)
		}
		for _, c := range []struct {
			frame int
			at    image.Point
		}{{0, image.Pt(0, 0)}, {3, image.Pt(128, 64)}} {
			got := subImage(imgs[c.frame], image.Rectangle{Min: c.at, Max: c.at.Add(want.Rect.Size())})
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Errorf("%+v: frame %d is not the still picture of its bitstream", o, c.frame+1)
			}
		}
	}
}

// TestAnimationDitherRange checks that the dithering strengths are not
// checked by Animation but clamped to [0, 100], as by libwebp and Decode:
// above 100 they act as 100, below 0 as 0.
func TestAnimationDitherRange(t *testing.T) {
	data := animDitherFile(t)
	for _, c := range []struct{ o, as Options }{
		{Options{DitheringStrength: 1000}, Options{DitheringStrength: 100}},
		{Options{DitheringStrength: -5}, Options{}},
		{Options{AlphaDitheringStrength: 300}, Options{AlphaDitheringStrength: 100}},
		{Options{AlphaDitheringStrength: -1}, Options{}},
	} {
		got, err := decodeAnimation(t, data, &c.o)
		want, wantErr := decodeAnimation(t, data, &c.as)
		if err != io.EOF || wantErr != io.EOF || len(got) != len(want) {
			t.Fatalf("%+v: %d frames, then %v; %+v: %d, then %v", c.o, len(got), err, c.as, len(want), wantErr)
		}
		for k := range got {
			if !bytes.Equal(got[k].Pix, want[k].Pix) {
				t.Errorf("%+v: frame %d differs from %+v", c.o, k, c.as)
			}
		}
	}
}

// animTransform returns the definition of the Crop (x, y, w, h; empty for
// none), Scale (zero for none) and Flip of an animation's canvas: the part
// of it inside crop, as a lossless still picture of it is scaled (on
// premultiplied RGBA), then flipped.
func animTransform(t testing.TB, crop image.Rectangle, scale image.Point, flip bool) func(canvas *image.NRGBA) *image.NRGBA {
	return func(canvas *image.NRGBA) *image.NRGBA {
		img := canvas
		if !crop.Empty() {
			img = subImage(canvas, crop)
		}
		switch {
		case scale.X > 0:
			return scaledByDecode(t, img, scale.X, scale.Y, flip)
		case flip:
			return flipped(img)
		}
		return img
	}
}

// TestAnimationOptionsTransforms checks Crop, Scale and Flip on every
// frame together with the codec options, on the fixtures that fail on a
// frame too (TestAnimationTransforms has only those that decode whole)
// and on animDitherFile: each frame is its canvas in the reference model
// with the codec options, cropped (odd corners, crops that cut the frames
// and the rectangles disposed on any side), scaled up or down as a
// lossless still picture of it is, and flipped. A frame that fails fails
// on the same frame without Crop, and on the same frame, later or never
// with it. With -short, only every third set of options runs.
func TestAnimationOptionsTransforms(t *testing.T) {
	files := animOptionFiles(t)
	sets := 0
	for fi, name := range sortedNames(files) {
		data := files[name]
		refs := map[int]animCanvases{}
		dm, err := container.Demux(data, nil)
		if err != nil {
			t.Fatal(err)
		}
		cw, ch := dm.CanvasWidth, dm.CanvasHeight
		crops := append([]image.Rectangle{{}}, animCrops(cw, ch)...)
		for j, crop := range crops {
			c := crop
			if c.Empty() {
				c = image.Rect(0, 0, cw, ch)
			}
			for ti, tr := range []struct {
				scale image.Point
				flip  bool
			}{{}, {flip: true}, {scale: image.Pt(c.Dx()+c.Dx()/2+1, 2*c.Dy()+1)}, {scale: image.Pt((c.Dx()+2)/3, (c.Dy()+1)/2), flip: true}} {
				n := fi + 4*j + ti
				if testing.Short() && n%3 != 0 {
					continue
				}
				mi := n % len(animCodecModes)
				m := animCodecModes[mi]
				o := m.o
				o.Scale, o.Flip = image.Rectangle{Max: tr.scale}, tr.flip
				if !crop.Empty() {
					o.Crop = cropOpt(c.Min.X, c.Min.Y, c.Dx(), c.Dy())
				}
				want, ok := refs[mi]
				if !ok {
					want = refAnimCanvases(t, data, sequential(t, &m.o), nil)
					refs[mi] = want
				}
				imgs, err := decodeAnimation(t, data, &o)
				checkAnimFrames(t, fmt.Sprintf("%s %+v", name, o), imgs, err, want, !crop.Empty(), animTransform(t, crop, tr.scale, tr.flip))
				sets++
			}
		}
	}
	t.Logf("%d files, %d option sets", len(files), sets)
}
