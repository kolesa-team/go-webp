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
	"math/rand/v2"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// posterCalls are the methods of Decoder that return a poster, with a dst
// for the DecodeInto ones (nil: Decode allocates).
var posterCalls = []struct {
	name string
	call func(d *Decoder, dst *image.NRGBA) (*image.NRGBA, error)
}{
	{"Decode", func(d *Decoder, _ *image.NRGBA) (*image.NRGBA, error) {
		img, err := d.Decode()
		if err != nil {
			return nil, err
		}
		return img.(*image.NRGBA), nil
	}},
	{"DecodeInto", (*Decoder).DecodeInto},
	{"DecodeContext", func(d *Decoder, _ *image.NRGBA) (*image.NRGBA, error) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		img, err := d.DecodeContext(ctx)
		if err != nil {
			return nil, err
		}
		return img.(*image.NRGBA), nil
	}},
	{"DecodeIntoContext", func(d *Decoder, dst *image.NRGBA) (*image.NRGBA, error) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		return d.DecodeIntoContext(ctx, dst)
	}},
}

// stale returns an image whose Pix holds n bytes of 0xaa, and more
// capacity: a dst for DecodeInto with the bytes of an earlier picture.
func stale(n int) *image.NRGBA {
	pix := bytes.Repeat([]byte{0xaa}, n+7)
	return &image.NRGBA{Pix: pix[:n], Stride: 4, Rect: image.Rect(0, 0, 1, n/4)}
}

// posterAccepted reports whether libwebp's WebPAnimDecoder gives a first
// frame of the fixture e: WebPAnimDecoderNew accepts it, and the first
// WebPAnimDecoderGetNext succeeds.
func posterAccepted(e animManifestEntry) bool { return e.ErrFrame != -1 && e.ErrFrame != 0 }

// TestDecodePoster checks the poster of every fixture of the manifest:
// Decode, DecodeInto (into nothing and into a stale image), DecodeContext
// and DecodeIntoContext, through both constructors, with and without
// threads, give libwebp's first canvas (frame_0000 of anim_raw) when
// libwebp gives one, a canvas-sized *image.NRGBA, and fail exactly when
// libwebp fails (on WebPAnimDecoderNew or on the first frame): with
// VP8_STATUS_NOT_ENOUGH_DATA for a file shorter than its RIFF header
// says, VP8_STATUS_BITSTREAM_ERROR otherwise (craft_anim_flag_off is not
// an animation, and keeps the error of a still picture). An animation is
// never refused as unsupported any more.
func TestDecodePoster(t *testing.T) {
	accepted := 0
	for _, e := range readAnimManifest(t) {
		data := readPath(t, filepath.Join(animDir, e.Name))
		for _, o := range []*Options{nil, {UseThreads: true}} {
			for _, ctor := range limitCtors {
				d, err := ctor.new(data, o)
				if err != nil {
					t.Fatalf("%s %s: %v", e.Name, ctor.name, err)
				}
				for _, call := range posterCalls {
					msg := fmt.Sprintf("%s %s %+v %s", e.Name, ctor.name, o, call.name)
					img, err := call.call(d, stale(4*e.CanvasW*e.CanvasH))
					if !posterAccepted(e) {
						want := utils.Vp8StatusBitstreamError
						if e.Name == "craft_truncated.webp" || e.Name == "craft_anim_flag_off.webp" {
							want = utils.Vp8StatusNotEnoughData
						}
						if code, ok := StatusCode(err); !ok || code != want {
							t.Fatalf("%s: %v, want %v", msg, err, want)
						}
						continue
					}
					if err != nil {
						t.Fatalf("%s: %v", msg, err)
					}
					if img.Rect != image.Rect(0, 0, e.CanvasW, e.CanvasH) || img.Stride != 4*e.CanvasW {
						t.Fatalf("%s: bounds %v, stride %d", msg, img.Rect, img.Stride)
					}
					if animSHA256(img.Pix) != e.Outputs[0].SHA256 {
						t.Fatalf("%s: not libwebp's first canvas", msg)
					}
				}
			}
		}
		if posterAccepted(e) {
			accepted++
		}
	}
	if accepted < 20 {
		t.Fatalf("%d posters, want at least 20", accepted)
	}
}

// firstFrame returns the fragment and the rectangle of frame 1 of an
// animation, as libwebp's demuxer gives them.
func firstFrame(t testing.TB, data []byte) ([]byte, image.Rectangle) {
	t.Helper()
	dm, err := container.DemuxFirst(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := dm.First
	return f.Fragment, image.Rect(int(f.X), int(f.Y), int(f.X+f.Width), int(f.Y+f.Height))
}

// placeFrame returns a w x h transparent image with frame on it at r.
func placeFrame(w, h int, frame *image.NRGBA, r image.Rectangle) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		copy(img.Pix[y*img.Stride+4*r.Min.X:][:4*r.Dx()], frame.Pix[(y-r.Min.Y)*frame.Stride:])
	}
	return img
}

// posterCodecOptions are the option sets of the poster tests that apply to
// the bitstream of frame 1.
var posterCodecOptions = []Options{
	{},
	{NoFancyUpsampling: true},
	{BypassFiltering: true},
	{DitheringStrength: 100},
	{AlphaDitheringStrength: 100},
	{UseThreads: true},
	{NoFancyUpsampling: true, BypassFiltering: true, DitheringStrength: 50, AlphaDitheringStrength: 50},
}

// posterFiles returns the fixtures that have a poster, and the synthetic
// animations of posterSynthetic.
func posterFiles(t *testing.T) map[string][]byte {
	files := map[string][]byte{}
	for _, e := range readAnimManifest(t) {
		if posterAccepted(e) {
			files[e.Name] = readPath(t, filepath.Join(animDir, e.Name))
		}
	}
	files["anim.webp"] = readPath(t, "../internal/container/testdata/anim.webp")
	for name, data := range posterSynthetic(t) {
		files[name] = data
	}
	return files
}

// TestDecodePosterFrame checks the codec options on the poster: with each
// of them, the poster is frame 1 decoded as a still picture (its
// fragment, which NewDecoderBytes takes as WebPDecode does) and placed at
// its offset on a transparent canvas; with Flip too. With frame 1 on the
// whole canvas (the fast path), Crop and Scale also give what the still
// picture gives when frame 1 is lossless.
func TestDecodePosterFrame(t *testing.T) {
	fast := 0
	for name, data := range posterFiles(t) {
		frag, r := firstFrame(t, data)
		f := newDec(t, data, nil).GetFeatures()
		var parsed container.Image
		if err := container.ParseInto(frag, &parsed); err != nil {
			t.Fatal(err)
		}
		lossless := parsed.VP8L != nil
		opts := posterCodecOptions
		if r == image.Rect(0, 0, f.Width, f.Height) {
			fast++
			opts = append(opts, Options{Flip: true}, Options{Flip: true, NoFancyUpsampling: true})
			if lossless {
				opts = append(opts,
					Options{Crop: cropOpt(1, 3, f.Width-2, f.Height-5)},
					Options{Scale: image.Rect(0, 0, f.Width/3+1, f.Height/2+1)},
					Options{Crop: cropOpt(3, 1, f.Width/2, f.Height/2), Scale: image.Rect(0, 0, f.Width*2, f.Height), Flip: true})
			}
		}
		for _, o := range opts {
			got, err := newDec(t, data, &o).Decode()
			if err != nil {
				t.Fatalf("%s %+v: %v", name, o, err)
			}
			d, err := NewDecoderBytes(frag, &o)
			if err != nil {
				t.Fatalf("%s %+v: the fragment: %v", name, o, err)
			}
			still, err := d.Decode()
			if err != nil {
				t.Fatalf("%s %+v: the fragment: %v", name, o, err)
			}
			want := still.(*image.NRGBA)
			if r != image.Rect(0, 0, f.Width, f.Height) {
				want = placeFrame(f.Width, f.Height, want, r)
			}
			if g := got.(*image.NRGBA); g.Rect != want.Rect || !bytes.Equal(g.Pix, want.Pix) {
				t.Fatalf("%s %+v: the poster is not frame 1 decoded alone", name, o)
			}
		}
	}
	if fast < 8 {
		t.Fatalf("%d files with frame 1 on the whole canvas, want at least 8", fast)
	}
}

// transformRef crops, scales and flips img as Decode does a poster:
// pipeline.NewSink on premultiplied RGBA, fed the rows of img.
func transformRef(t *testing.T, img *image.NRGBA, o Options) *image.NRGBA {
	t.Helper()
	c := o.GetConfigOrFail(t)
	p := pipeline.Params{SrcW: img.Rect.Dx(), SrcH: img.Rect.Dy(), Flip: c.Flip, Premultiply: true}
	if c.UseCropping {
		p.Crop = image.Rect(c.CropLeft, c.CropTop, c.CropLeft+c.CropWidth, c.CropTop+c.CropHeight)
	}
	if c.UseScaling {
		p.ScaleW, p.ScaleH = c.ScaledWidth, c.ScaledHeight
	}
	sink, result, err := pipeline.NewSink(p)
	if err != nil {
		t.Fatal(err)
	}
	w4 := 4 * img.Rect.Dx()
	for y := 0; y < sink.NeedRows(); y++ {
		copy(sink.Buffer(y, 1)[:w4], img.Pix[y*img.Stride:])
		if err := sink.Commit(y, 1); err != nil {
			t.Fatal(err)
		}
	}
	return result()
}

// cropOpt returns the Options.Crop of the x, y, w, h crop (Max holds the
// size, which image.Rect would swap with the corner when smaller).
func cropOpt(x, y, w, h int) image.Rectangle {
	return image.Rectangle{Min: image.Pt(x, y), Max: image.Pt(w, h)}
}

// GetConfigOrFail is GetConfig for tests.
func (o *Options) GetConfigOrFail(t *testing.T) *Config {
	t.Helper()
	c, err := o.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// posterTransforms returns the Crop, Scale and Flip options of the poster
// tests for a w x h canvas: crops with odd corners, inside the frames,
// across their edges and outside them, scaling up and down, alone and
// together, with and without Flip, and incomplete ones (ignored).
func posterTransforms(w, h int) []Options {
	crops := []image.Rectangle{
		{},
		cropOpt(1, 1, w-3, h-2),
		cropOpt(w/2+1, h/2+1, w-w/2-1, h-h/2-1),
		cropOpt(0, 0, w/3+1, h/3+1),
		cropOpt(3, h/3, w-5, 5),
		cropOpt(w-1, h-1, 1, 1),
		cropOpt(w/4, 0, 1, h),
	}
	scales := []image.Rectangle{{}, image.Rect(0, 0, 2*w+1, h*3/2), image.Rect(0, 0, w/3+1, h/4+1), image.Rect(0, 0, 7, 5)}
	var opts []Options
	for i, c := range crops {
		for j, s := range scales {
			for _, flip := range []bool{false, true} {
				o := Options{Crop: c, Scale: s, Flip: flip}
				if (i+j)%3 == 0 {
					o.NoFancyUpsampling, o.DitheringStrength, o.AlphaDitheringStrength = true, 30, 30
				}
				opts = append(opts, o)
			}
		}
	}
	// Incomplete Crop and Scale are ignored, as for still pictures.
	return append(opts, Options{Crop: cropOpt(1, 1, 0, 5)}, Options{Scale: image.Rect(0, 0, 9, 0), Flip: true})
}

// TestDecodePosterTransforms checks Crop, Scale and Flip on the poster
// against their definition: the poster without them, then cropped (the
// corner not rounded to even), scaled on premultiplied RGBA and flipped,
// as a lossless still picture is (pipeline.NewSink). Whether frame 1
// covers the canvas (the fast path) or not, cut by the crop or outside
// it, through a canvas of the crop (Crop alone) or row by row (Scale or
// Flip); Decode, and DecodeInto into a stale image, which the poster must
// overwrite around frame 1. dwebp is the oracle of the definition itself
// (row 1.8b).
func TestDecodePosterTransforms(t *testing.T) {
	n := 0
	for name, data := range posterFiles(t) {
		f := newDec(t, data, nil).GetFeatures()
		for _, o := range posterTransforms(f.Width, f.Height) {
			codec := Options{NoFancyUpsampling: o.NoFancyUpsampling, DitheringStrength: o.DitheringStrength, AlphaDitheringStrength: o.AlphaDitheringStrength}
			plain, err := newDec(t, data, &codec).Decode()
			if err != nil {
				t.Fatalf("%s %+v: %v", name, codec, err)
			}
			want := transformRef(t, plain.(*image.NRGBA), o)
			for _, call := range posterCalls[:2] {
				got, err := call.call(newDec(t, data, &o), stale(len(want.Pix)))
				if err != nil {
					t.Fatalf("%s %+v %s: %v", name, o, call.name, err)
				}
				if got.Rect != want.Rect || got.Stride != want.Stride || !bytes.Equal(got.Pix, want.Pix) {
					t.Fatalf("%s %+v %s: the poster differs from its definition", name, o, call.name)
				}
			}
			n++
		}
	}
	t.Logf("%d option sets", n)
}

// posterFrameChunks encodes img as a still picture and returns its image
// chunks, a fragment for an ANMF chunk: ALPH (if any) and VP8, or VP8L.
func posterFrameChunks(t testing.TB, img *image.NRGBA, lossless bool) []byte {
	t.Helper()
	var o *encoder.Options
	var err error
	if lossless {
		o, err = encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	} else {
		o, err = encoder.NewLossyEncoderOptions(encoder.PresetDefault, 80)
	}
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := encodeTo(&buf, img, o); err != nil {
		t.Fatal(err)
	}
	return stillImageChunks(buf.Bytes())
}

// stillImageChunks returns the image chunks of a still WebP file: ALPH (if
// any) and VP8, or VP8L.
func stillImageChunks(data []byte) []byte {
	var out []byte
	for off := 12; off+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[off+4:]))
		end := off + 8 + size + size&1
		switch string(data[off : off+4]) {
		case "ALPH", "VP8 ", "VP8L":
			out = append(out, data[off:end]...)
		}
		off = end
	}
	return out
}

// animFrame is a frame of a test animation: its image chunks (a
// fragment) at an even offset.
type animFrame struct {
	x, y, w, h int
	chunks     []byte
}

// animFile returns an animation of a w x h canvas with the given frames,
// each shown for 100 ms and blended, without dispose.
func animFile(w, h int, frames ...animFrame) []byte {
	chunks := [][]byte{vp8xChunk(0x02|0x10, w, h), riffChunk("ANIM", []byte{0x10, 0x20, 0x30, 0x40, 0, 0})}
	le24 := func(b []byte, v int) []byte { return append(b, byte(v), byte(v>>8), byte(v>>16)) }
	for _, f := range frames {
		p := le24(nil, f.x/2)
		p = le24(p, f.y/2)
		p = le24(p, f.w-1)
		p = le24(p, f.h-1)
		p = le24(p, 100)
		p = append(p, 0)
		chunks = append(chunks, riffChunk("ANMF", append(p, f.chunks...)))
	}
	return riffFile(chunks...)
}

// posterSynthetic returns animations whose frame 1, lossy with and without
// alpha or lossless (also with a palette of translucent colors, which the
// lossless decoder premultiplies once for Scale), 33 to 130 pixels wide,
// lies in a corner of the canvas, inside it, or covers it, under a second
// frame on the whole canvas (which the poster never shows).
func posterSynthetic(t testing.TB) map[string][]byte {
	r := rand.New(rand.NewPCG(3, 4))
	picture := func(w, h int, alpha bool) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				p := img.Pix[y*img.Stride+4*x:]
				p[0], p[1], p[2], p[3] = byte(x*5+y), byte(y*7), byte(r.IntN(64)+x), 255
				if alpha {
					p[3] = byte(x * y * 3)
				}
			}
		}
		return img
	}
	palette := func(w, h int) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		colors := [][4]byte{{255, 0, 0, 255}, {0, 200, 40, 128}, {10, 20, 250, 7}, {90, 90, 90, 0}, {255, 255, 0, 200}}
		for y := range h {
			for x := range w {
				c := colors[(x/3+y/2)%len(colors)]
				copy(img.Pix[y*img.Stride+4*x:], c[:])
			}
		}
		return img
	}
	const cw, ch = 140, 70
	second := animFrame{0, 0, cw, ch, riffChunk("VP8L", vp8lSolid(cw, ch))}
	files := map[string][]byte{}
	for _, c := range []struct {
		name           string
		x, y, w, h     int
		lossless, alph bool
	}{
		{"lossy alpha bottom-right", cw - 66, ch - 34, 66, 34, false, true},
		{"lossy top-left", 0, 0, 65, 33, false, false},
		{"lossy alpha inside", 8, 14, 130, 40, false, true},
		{"lossless bottom-right", cw - 33, ch - 21, 33, 21, true, true},
		{"lossless inside", 40, 2, 34, 61, true, true},
		{"lossless palette inside", 20, 6, 97, 51, true, true},
		{"lossless palette whole", 0, 0, cw, ch, true, true},
		{"lossy alpha whole", 0, 0, cw, ch, false, true},
	} {
		img := picture(c.w, c.h, c.alph)
		if strings.Contains(c.name, "palette") {
			img = palette(c.w, c.h)
		}
		chunks := posterFrameChunks(t, img, c.lossless)
		files["synthetic "+c.name] = animFile(cw, ch, animFrame{c.x, c.y, c.w, c.h, chunks}, second)
	}
	return files
}

// TestDecodePosterTrailing checks the animations that container.Parse
// refuses after VP8X: libwebp's demuxer drops the bytes after the RIFF
// chunk, and so does the poster; the other two are refused by the
// demuxer too. DecodeYCbCr and DecodeNYCbCrA refuse all three as
// animations, before parsing them.
func TestDecodePosterTrailing(t *testing.T) {
	for _, a := range animParseRefused(3, 2) {
		d := newDec(t, a.data, nil)
		img, err := d.Decode()
		if a.name == "bytes after the RIFF chunk" {
			if err != nil || img.Bounds() != image.Rect(0, 0, 3, 2) || !bytes.Equal(img.(*image.NRGBA).Pix, make([]byte, 24)) {
				t.Errorf("%s: %v, want a transparent 3x2 poster", a.name, err)
			}
		} else if code, _ := StatusCode(err); code != utils.Vp8StatusBitstreamError {
			t.Errorf("%s: %v, want VP8_STATUS_BITSTREAM_ERROR", a.name, err)
		}
		for _, f := range []func() error{
			func() error { _, err := d.DecodeYCbCr(); return err },
			func() error { _, err := d.DecodeNYCbCrA(); return err },
		} {
			if code, _ := StatusCode(f()); code != utils.Vp8StatusUnsupportedFeature {
				t.Errorf("%s: DecodeYCbCr: %v, want VP8_STATUS_UNSUPPORTED_FEATURE", a.name, f())
			}
		}
	}
}

// TestDecodePosterErrorOrder checks the order of the poster's errors: the
// canvas limit, then the demuxer, then Crop and Scale against the canvas,
// then frame 1.
func TestDecodePosterErrorOrder(t *testing.T) {
	good := readPath(t, filepath.Join(animDir, "mux_wide_lossy.webp"))
	broken := bytes.Clone(good)
	broken[len(broken)-3] ^= 0xff // in the last frame: the demuxer still accepts it
	badFrame1 := readPath(t, filepath.Join(animDir, "craft_vp8l_garbage_frame1.webp"))
	noFrames := readPath(t, filepath.Join(animDir, "craft_zero_frames.webp"))
	outside := cropOpt(150, 0, 20, 20) // the canvas is 160x96
	for _, c := range []struct {
		name string
		data []byte
		o    Options
		want utils.VP8StatusCode
	}{
		{"limit before the demuxer", noFrames, Options{Limits: Limits{MaxPixels: 1}}, utils.Vp8StatusOutOfMemory},
		{"demuxer before Crop", noFrames, Options{Crop: outside}, utils.Vp8StatusBitstreamError},
		{"Crop outside the canvas", good, Options{Crop: outside}, utils.Vp8StatusInvalidParam},
		{"Crop before frame 1", badFrame1, Options{Crop: cropOpt(60, 0, 10, 10)}, utils.Vp8StatusInvalidParam},
		{"Scale too large", good, Options{Scale: image.Rect(0, 0, 1<<20, 1<<20)}, utils.Vp8StatusOutOfMemory},
		{"frame 1 broken", badFrame1, Options{}, utils.Vp8StatusBitstreamError},
		{"frame 1 outside the crop", badFrame1, Options{Crop: cropOpt(40, 30, 10, 10)}, utils.Vp8StatusOk},
		{"last frame broken", broken, Options{}, utils.Vp8StatusOk},
	} {
		d := newDec(t, c.data, &c.o)
		_, err := d.Decode()
		code, _ := StatusCode(err)
		if err == nil {
			code = utils.Vp8StatusOk
		}
		if code != c.want {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

// TestDecodePosterBounds checks that the poster has the canvas size that
// GetFeatures reports (and webp.DecodeConfig: K4), with Flip too.
func TestDecodePosterBounds(t *testing.T) {
	for name, data := range posterFiles(t) {
		f := newDec(t, data, nil).GetFeatures()
		for _, o := range []*Options{nil, {Flip: true}} {
			img, err := newDec(t, data, o).Decode()
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds() != image.Rect(0, 0, f.Width, f.Height) {
				t.Errorf("%s %+v: Decode bounds %v, GetFeatures %dx%d", name, o, img.Bounds(), f.Width, f.Height)
			}
		}
	}
}

// cancelAt is a context that is cancelled, with err, at the n-th call of
// its Err method (from 1), and counts the calls.
type cancelAt struct {
	context.Context
	n, calls int
	err      error
}

func (c *cancelAt) Done() <-chan struct{} { return make(chan struct{}) } // not nil: it can be cancelled

func (c *cancelAt) Err() error {
	c.calls++
	if c.n > 0 && c.calls >= c.n {
		return c.err
	}
	return nil
}

// TestDecodePosterCancel cancels the poster at each point where it checks
// its context, through a context whose Err fails from its n-th call: at
// the start, in the demuxer (every 1024 ANMF chunks), after the output is
// allocated, while a stale output is cleared (every 64 rows), between the
// rows fed to Scale and Flip and between the batches of rows of frame 1.
// Each gives VP8_STATUS_USER_ABORT with the context's error, and leaves
// the fields of dst as they were; past the last check, the poster is that
// of Decode. The number of checks is exact for each path, frame 1 taking
// as many as its fragment decoded alone (less the one at the start), and
// what a cancelled call has written into dst places each check: nothing
// up to the demuxer's and the one after the allocation, then one more
// batch of 64 cleared rows for each check while clearing.
func TestDecodePosterCancel(t *testing.T) {
	const cw, ch = 300, 1000
	frame := posterFrameChunks(t, func() *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, 130, 600))
		for i := range img.Pix {
			img.Pix[i] = byte(i * 13 / 7)
		}
		return img
	}(), false)
	frames := []animFrame{{100, 200, 130, 600, frame}}
	for range 2100 {
		frames = append(frames, animFrame{0, 0, 1, 1, riffChunk("VP8L", vp8lClear(1, 1))})
	}
	data := animFile(cw, ch, frames...)
	frag, _ := firstFrame(t, data)
	fd, err := NewDecoderBytes(frag, nil)
	if err != nil {
		t.Fatal(err)
	}
	fc := &cancelAt{Context: context.Background()}
	if _, err := fd.DecodeContext(fc); err != nil {
		t.Fatal(err)
	}
	frameChecks := fc.calls - 1 // the batches of the 600 rows of frame 1
	if frameChecks < 600/25 {
		t.Fatalf("%d checks in frame 1", frameChecks)
	}
	const demux = 2 // 2101 ANMF chunks
	for _, c := range []struct {
		o Options
		// The output rows, and the rectangle of frame 1 on them.
		w, h  int
		frame image.Rectangle
		// clears: the checks while clearing dst, after the one after the
		// allocation (the canvas paths); fill: the checks between the
		// transparent rows fed above and below frame 1 (the rows path,
		// Scale or Flip): 4 batches of 64 rows and the call that feeds
		// none, on either side.
		clears, fill int
	}{
		{Options{}, cw, ch, image.Rect(100, 200, 230, 800), (ch + 63) / 64, 0},
		{Options{Crop: cropOpt(10, 10, 280, 900)}, 280, 900, image.Rect(90, 190, 220, 790), (900 + 63) / 64, 0},
		{Options{Scale: image.Rect(0, 0, 150, 900)}, 0, 0, image.Rectangle{}, 0, 2 * (4 + 1)},
		{Options{Flip: true}, 0, 0, image.Rectangle{}, 0, 2 * (4 + 1)},
	} {
		o := c.o
		want, err := newDec(t, data, &o).Decode()
		if err != nil {
			t.Fatal(err)
		}
		n := len(want.(*image.NRGBA).Pix)
		total := 1 + demux + c.fill + frameChecks
		if c.fill == 0 {
			total += 1 + c.clears
		}
		for k := 1; k <= total+1; k++ {
			for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
				d := newDec(t, data, &o)
				dst := stale(n)
				orig := *dst
				ctx := &cancelAt{Context: context.Background(), n: k, err: cause}
				img, err := d.DecodeIntoContext(ctx, dst)
				if k > total {
					// Past the last check.
					if ctx.calls != total || err != nil || img != dst || !bytes.Equal(img.Pix, want.(*image.NRGBA).Pix) {
						t.Fatalf("%+v: %d checks, want %d; %v, or not the poster", o, ctx.calls, total, err)
					}
					continue
				}
				if code, _ := StatusCode(err); code != utils.Vp8StatusUserAbort || !errors.Is(err, cause) ||
					err.Error() != "cannot decode picture: VP8_STATUS_USER_ABORT: "+cause.Error() {
					t.Fatalf("%+v, cancelled at check %d of %d: %v", o, k, total, err)
				}
				if dst.Rect != orig.Rect || dst.Stride != orig.Stride || &dst.Pix[0] != &orig.Pix[0] || len(dst.Pix) != len(orig.Pix) {
					t.Fatalf("%+v, cancelled at check %d: dst changed", o, k)
				}
				switch cleared := k - (1 + demux + 1); {
				case k <= 1+demux+1:
					// The start, the demuxer, and after the allocation or
					// before the first rows fed: nothing written yet.
					if !bytes.Equal(dst.Pix, bytes.Repeat([]byte{0xaa}, n)) {
						t.Fatalf("%+v, cancelled at check %d: dst written", o, k)
					}
				case c.fill > 0 && k == 1+demux+2:
					// One batch of rows fed.
					if bytes.Equal(dst.Pix, bytes.Repeat([]byte{0xaa}, n)) {
						t.Fatalf("%+v, cancelled at check %d: no row fed", o, k)
					}
				case c.fill == 0 && cleared <= c.clears:
					// cleared batches of 64 rows cleared but for frame 1.
					checkCleared(t, dst.Pix, c.w, c.h, c.frame, min(64*cleared, c.h))
				}
			}
		}
		if c.fill == 0 {
			// A new output is not cleared: no check while clearing.
			ctx := &cancelAt{Context: context.Background()}
			if _, err := newDec(t, data, &o).DecodeContext(ctx); err != nil || ctx.calls != total-c.clears {
				t.Fatalf("%+v, new output: %d checks, want %d; %v", o, ctx.calls, total-c.clears, err)
			}
		}
		t.Logf("%+v: %d checks, %d in frame 1", o, total, frameChecks)
	}
	// A context done before the call.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newDec(t, data, nil).DecodeContext(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled before: %v", err)
	}
}

// checkCleared checks that pix, a w x h output over bytes of 0xaa, has its
// first rows rows cleared outside frame, and no other byte written.
func checkCleared(t *testing.T, pix []byte, w, h int, frame image.Rectangle, rows int) {
	t.Helper()
	want := bytes.Repeat([]byte{0xaa}, 4*w*h)
	for y := range rows {
		row := want[4*w*y : 4*w*(y+1)]
		if y < frame.Min.Y || y >= frame.Max.Y {
			clear(row)
			continue
		}
		clear(row[:4*frame.Min.X])
		clear(row[4*frame.Max.X:])
	}
	if !bytes.Equal(pix, want) {
		i := 0
		for pix[i] == want[i] {
			i++
		}
		t.Fatalf("pixel (%d, %d) is %v, want %v: %d rows cleared", i/4%w, i/4/w, pix[i&^3:i&^3+4], want[i&^3:i&^3+4], rows)
	}
}

// TestDecodePosterFrames checks that the poster's cost does not grow with
// the number of frames: animations of 1, 10000 and 65537 frames of 1x1
// (more than the default MaxFrames, which the poster does not apply)
// allocate the same through NewDecoderBytes and DecodeInto into a warm
// image.
func TestDecodePosterFrames(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops the decoders' state at random")
	}
	frame := animFrame{2, 2, 1, 1, riffChunk("VP8L", vp8lSolid(1, 1))}
	var allocs []float64
	var bytesPer []uint64
	for _, n := range []int{1, 10000, 1<<16 + 1} {
		frames := make([]animFrame, n)
		for i := range frames {
			frames[i] = frame
		}
		data := animFile(16, 16, frames...)
		dst := &image.NRGBA{}
		f := func() {
			d, err := NewDecoderBytes(data, nil)
			if err == nil {
				dst, err = d.DecodeInto(dst)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		// The least of a few attempts: a collection during one, which
		// empties the pools, costs a decoder state more (as under the
		// load of go test ./...).
		a, b := testing.AllocsPerRun(5, f), bytesPerCall(5, f)
		for range 3 {
			a, b = min(a, testing.AllocsPerRun(5, f)), min(b, bytesPerCall(5, f))
		}
		allocs, bytesPer = append(allocs, a), append(bytesPer, b)
		if want := placeFrame(16, 16, decode(t, riffFile(riffChunk("VP8L", vp8lSolid(1, 1))), nil), image.Rect(2, 2, 3, 3)); !bytes.Equal(dst.Pix, want.Pix) {
			t.Fatalf("%d frames: wrong poster", n)
		}
	}
	if allocs[0] != allocs[1] || allocs[0] != allocs[2] || bytesPer[1] > bytesPer[0]+256 || bytesPer[2] > bytesPer[0]+256 {
		t.Errorf("1, 10000 and 65537 frames: %v allocations, %v bytes per call", allocs, bytesPer)
	}
	t.Logf("%v allocations, %v bytes per call", allocs, bytesPer)
}

// allocated returns the bytes that a call of f allocates, the pools
// emptied first (two collections), so that their buffers count too.
func allocated(f func()) uint64 {
	runtime.GC()
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	f()
	runtime.ReadMemStats(&m1)
	return m1.TotalAlloc - m0.TotalAlloc
}

// TestDecodePosterWideCanvas checks posters with Scale and Flip on canvases
// far wider than a still picture can be (16383 pixels), whose rows go to
// the output one batch of about 1 MiB at a time, or one row, also those of
// frame 1: their memory is O(width), not that of 64 rows (a batch of
// clearing) or of the 16 to 25 rows of a batch of the frame decoder, 1
// GiB on a canvas 1<<24 pixels wide. The pixels are those of the poster
// without options, cropped, scaled and flipped.
func TestDecodePosterWideCanvas(t *testing.T) {
	picture := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for i := range picture.Pix {
		picture.Pix[i] = byte(i*7/3 + i>>8)
	}
	const w, h = 1 << 17, 48 // 512 KiB a row
	for name, data := range map[string][]byte{
		"lossy":    animFile(w, h, animFrame{w - 72, 4, 40, 40, posterFrameChunks(t, picture, false)}),
		"lossless": animFile(w, h, animFrame{2, 6, 40, 40, posterFrameChunks(t, picture, true)}),
	} {
		poster := decode(t, data, nil)
		for _, o := range []Options{
			{Scale: image.Rect(0, 0, 64, 16)},
			{Crop: cropOpt(w-82, 0, 60, h), Flip: true},
			{Crop: cropOpt(0, 2, 60, 40), Flip: true},
			{Crop: cropOpt(w-90, 2, 80, 40), Scale: image.Rect(0, 0, 30, 20), Flip: true},
			{Flip: true},
		} {
			want := transformRef(t, poster, o)
			var got *image.NRGBA
			a := allocated(func() { got = decode(t, data, &o) })
			if got.Rect != want.Rect || !bytes.Equal(got.Pix, want.Pix) {
				t.Fatalf("%s %+v: not the poster transformed", name, o)
			}
			if limit := uint64(len(want.Pix)) + 4<<20; a > limit {
				t.Errorf("%s %+v: %d bytes allocated, want <= %d (the output and 4 MiB)", name, o, a, limit)
			}
			t.Logf("%s %+v: %d bytes allocated, %d of output", name, o, a, len(want.Pix))
		}
	}

	// A canvas 1<<20 pixels wide, 4 MiB a row, with frame 1 of one pixel.
	const ww, wh = 1 << 20, 32
	data := animFile(ww, wh, animFrame{0, 16, 1, 1, riffChunk("VP8L", vp8lSolid(1, 1))})
	dot := decode(t, riffFile(riffChunk("VP8L", vp8lSolid(1, 1))), nil)
	for _, o := range []Options{{Scale: image.Rect(0, 0, 16, 16)}, {Crop: cropOpt(0, 0, 4, wh), Flip: true}} {
		var got *image.NRGBA
		a := allocated(func() { got = decode(t, data, &o) })
		if o.Flip {
			if want := transformRef(t, placeFrame(4, wh, dot, image.Rect(0, 16, 1, 17)), Options{Flip: true}); !bytes.Equal(got.Pix, want.Pix) {
				t.Fatalf("%+v: not the poster transformed", o)
			}
		} else if got.Rect != image.Rect(0, 0, 16, 16) {
			t.Fatalf("%+v: bounds %v", o, got.Rect)
		}
		if limit := uint64(2*4*ww + 2<<20); a > limit {
			t.Errorf("%+v: %d bytes allocated, want <= %d (2 rows and 2 MiB)", o, a, limit)
		}
		t.Logf("%+v: %d bytes allocated", o, a)
	}
}

// TestDecodePosterCanvasCap checks that a poster is refused with
// VP8_STATUS_OUT_OF_MEMORY when its canvas is above libwebp's allocation
// cap, whatever the options, as WebPAnimDecoderNew allocates the canvas:
// on 32-bit targets and wasm, for a canvas of 1<<30 pixels (4 GiB) under
// MaxPixels NoLimit. Before Crop, this also kept the rows fed to Scale and
// Flip from overflowing int, or from asking wasm for gigabytes of scratch.
// On 64-bit targets the same file has its poster (the demuxer keeps the
// canvas below 1<<32 pixels, 16 GiB, the cap), with Crop and Flip in the
// memory of two of its rows (32 MiB each).
func TestDecodePosterCanvasCap(t *testing.T) {
	const w, h = 1 << 23, 128
	data := animFile(w, h, animFrame{0, 96, 1, 1, riffChunk("VP8L", vp8lSolid(1, 1))})
	capped := strconv.IntSize == 32 || runtime.GOARCH == "wasm"
	dot := decode(t, riffFile(riffChunk("VP8L", vp8lSolid(1, 1))), nil)
	noLimit := Limits{MaxPixels: NoLimit}
	for _, c := range []struct {
		o    Options
		want utils.VP8StatusCode // on 64-bit targets
	}{
		{Options{}, utils.Vp8StatusOk},
		{Options{Crop: cropOpt(0, 0, 4, 100)}, utils.Vp8StatusOk},
		{Options{Crop: cropOpt(0, 0, 4, 100), Flip: true}, utils.Vp8StatusOk},
		{Options{Crop: cropOpt(w-2, 0, 4, 100)}, utils.Vp8StatusInvalidParam},
		{Options{Scale: image.Rect(0, 0, 16, 16)}, utils.Vp8StatusOk},
	} {
		o := c.o
		o.Limits = noLimit
		if !capped && c.want == utils.Vp8StatusOk && o.Crop.Empty() {
			continue // 4 GiB, or a rescaling of 1<<30 pixels
		}
		var img image.Image
		var err error
		a := allocated(func() { img, err = newDec(t, data, &o).Decode() })
		code, _ := StatusCode(err)
		if err == nil {
			code = utils.Vp8StatusOk
		}
		switch {
		case capped:
			if code != utils.Vp8StatusOutOfMemory || a > 1<<20 {
				t.Errorf("%+v: %v, %d bytes allocated, want VP8_STATUS_OUT_OF_MEMORY", o, err, a)
			}
		case code != c.want:
			t.Errorf("%+v: %v, want %v", o, err, c.want)
		case err == nil:
			want := transformRef(t, placeFrame(4, 100, dot, image.Rect(0, 96, 1, 97)), Options{Flip: o.Flip})
			if !bytes.Equal(img.(*image.NRGBA).Pix, want.Pix) {
				t.Errorf("%+v: not the poster", o)
			}
			if limit := uint64(2*4*w + 2<<20); a > limit {
				t.Errorf("%+v: %d bytes allocated, want <= %d (2 rows and 2 MiB)", o, a, limit)
			}
		}
		t.Logf("%+v: %v, %d bytes allocated", o, err, a)
	}
}

// TestContractK5Incomplete checks the part of contract K5 that Decode
// keeps from v1: a Crop or a Scale with a zero width or height is ignored
// (GetConfig sets UseCropping and UseScaling only when both are set), for
// still pictures and for posters alike, so that the options mean the same
// on both. Decode, DecodeInto into a stale image and DecodeContext give
// what the options without them give. (AnimationDecoder, which refuses
// them with VP8_STATUS_INVALID_PARAM, comes with it.)
func TestContractK5Incomplete(t *testing.T) {
	files := posterFiles(t)
	for _, name := range []string{"m4_q75.webp", "100x150_lossless.webp", "webp-logo-lossy.webp"} {
		files[name] = readFile(t, name)
	}
	incomplete := []image.Rectangle{
		{Max: image.Pt(0, 9)}, {Max: image.Pt(9, 0)}, {Min: image.Pt(2, 3), Max: image.Pt(0, 0)}, {Min: image.Pt(1, 1), Max: image.Pt(0, 4)},
	}
	checked := 0
	for name, data := range files {
		bases := []Options{{}, {Flip: true}, {Crop: cropOpt(1, 2, 13, 11)}, {Scale: image.Rect(0, 0, 21, 17)}, {NoFancyUpsampling: true, UseThreads: true}}
		if raceEnabled && (name == "m4_q75.webp" || name == "webp-logo-lossy.webp") {
			// Under the race detector these two large still pictures
			// took 53 of the test's 55 s with -tags purego on an Apple
			// M5 Pro, and CI runners are several times slower: they
			// check every incomplete Crop and Scale on the first base
			// only (20 s in all).
			bases = bases[:1]
		}
		for _, base := range bases {
			want, wantErr := newDec(t, data, &base).Decode()
			var variants []Options
			for _, r := range incomplete {
				if o := base; base.Crop.Empty() {
					o.Crop = r
					variants = append(variants, o)
				}
				if o := base; base.Scale.Empty() {
					o.Scale = r
					variants = append(variants, o)
				}
			}
			for _, o := range variants {
				checked++
				msg := fmt.Sprintf("%s %+v", name, o)
				cfg := o.GetConfigOrFail(t)
				if cfg.UseCropping != !base.Crop.Empty() || cfg.UseScaling != !base.Scale.Empty() {
					t.Fatalf("%s: GetConfig cropping %v, scaling %v", msg, cfg.UseCropping, cfg.UseScaling)
				}
				d := newDec(t, data, &o)
				img, err := d.Decode()
				into, errInto := d.DecodeInto(stale(1 << 16))
				ctxImg, errCtx := d.DecodeContext(context.Background())
				for i, got := range []struct {
					img image.Image
					err error
				}{{img, err}, {into, errInto}, {ctxImg, errCtx}} {
					switch {
					case errText(got.err) != errText(wantErr):
						t.Fatalf("%s, call %d: %v, want %v", msg, i, got.err, wantErr)
					case got.err != nil:
					case got.img.Bounds() != want.Bounds() || !bytes.Equal(got.img.(*image.NRGBA).Pix, want.(*image.NRGBA).Pix):
						t.Fatalf("%s, call %d: %v, not the output of %+v", msg, i, got.img.Bounds(), base)
					}
				}
			}
		}
	}
	if checked < 1000 {
		t.Errorf("%d option sets checked", checked)
	}
}

// TestDecodePosterOwnsOutput checks that a poster shares no memory with
// the internal pools or with another poster: posters of every path (frame
// 1 on the whole canvas or not, lossy and lossless; Crop alone, Flip,
// Scale; with threads or not) are kept, then all are decoded again a few
// times, and the kept ones must not have changed.
func TestDecodePosterOwnsOutput(t *testing.T) {
	type kept struct {
		name string
		img  *image.NRGBA
		pix  []byte
	}
	var all []kept
	decodeAll := func(keep bool) {
		for _, file := range []string{"mux_wide_lossy_full.webp", "mux_wide_lossy.webp", "seq_lossless_exact.webp"} {
			data := readPath(t, filepath.Join(animDir, file))
			for _, o := range []Options{{}, {Crop: cropOpt(5, 3, 51, 41)}, {Flip: true}, {Scale: image.Rect(0, 0, 90, 70)}, {UseThreads: true}, {Scale: image.Rect(0, 0, 90, 70), UseThreads: true}} {
				img, err := newDec(t, data, &o).Decode()
				if err != nil {
					t.Fatalf("%s %+v: %v", file, o, err)
				}
				if keep {
					nrgba := img.(*image.NRGBA)
					name := fmt.Sprintf("%s crop %v scale %v flip %v threads %v", file, o.Crop, o.Scale, o.Flip, o.UseThreads)
					all = append(all, kept{name, nrgba, bytes.Clone(nrgba.Pix)})
				}
			}
		}
	}
	decodeAll(true)
	for range 3 {
		decodeAll(false)
	}
	for i, k := range all {
		if !bytes.Equal(k.img.Pix, k.pix) {
			t.Errorf("%s: the poster changed after other decodes", k.name)
		}
		for _, other := range all[:i] {
			if overlaps(k.img.Pix, other.img.Pix) {
				t.Errorf("%s and %s share memory", k.name, other.name)
			}
		}
	}
}

// overlaps reports whether a and b share memory.
func overlaps(a, b []byte) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	pa, pb := uintptr(unsafe.Pointer(unsafe.SliceData(a))), uintptr(unsafe.Pointer(unsafe.SliceData(b)))
	return pa < pb+uintptr(len(b)) && pb < pa+uintptr(len(a))
}
