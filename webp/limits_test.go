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

package webp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// animBomb is an 84-byte animation: one 1x1 lossless frame on a canvas of
// 65536x65535 pixels, whose RGBA image would take 16 GiB.
func animBomb(t *testing.T) []byte {
	t.Helper()
	b, err := hex.DecodeString("524946464c00000057454250565038580a00000012000000ffff00feff00414e494d06" +
		"000000000000000000414e4d4620000000000000000000000000000000640000005650" +
		"384c080000002f00000000888808")
	if err != nil || len(b) != 84 {
		t.Fatal(len(b), err)
	}
	return b
}

// streamReader delivers data in pieces of 1 to 7 bytes, without a Len
// method: NewDecoder reads it as a stream.
type streamReader struct {
	r   *bytes.Reader
	rnd *rand.Rand
}

func newStream(data []byte) io.Reader {
	return &streamReader{r: bytes.NewReader(data), rnd: rand.New(rand.NewPCG(3, 4))}
}

func (s *streamReader) Read(p []byte) (int, error) {
	if n := 1 + s.rnd.IntN(7); len(p) > n {
		p = p[:n]
	}
	return s.r.Read(p)
}

// limitsInput is a picture of TestContractK10Limits: DecodeConfig gives
// w x h, and ycbcr, nycbcra tell whether DecodeYCbCr and DecodeNYCbCrA
// decode it (they refuse the others, at any limit, before the limits);
// frames is the count of frames of an animation, 0 for a still picture.
type limitsInput struct {
	name           string
	data           []byte
	w, h           int
	ycbcr, nycbcra bool
	frames         int
}

// limitsEntry is an entry point that decodes pixels, either a method of a
// Decoder (dec) or a function reading r (read). nrgba is false for the
// Y'CbCr methods; defaults marks image.Decode, which takes no options;
// anim marks the animation decoder (its first frame), which checks
// MaxFrames and MaxTotalPixels too.
type limitsEntry struct {
	name     string
	dec      func(d *decoder.Decoder) (image.Image, error)
	read     func(r io.Reader, o *decoder.Options) (image.Image, error)
	ycbcr    bool
	nycbcra  bool
	defaults bool
	anim     bool
}

// firstFrame returns the first frame of a, or the error of its making
// or of the frame.
func firstFrame(a *decoder.AnimationDecoder, err error) (image.Image, error) {
	if err != nil {
		return nil, err
	}
	img, _, err := a.Next()
	return asImage(img, err)
}

// asImage returns img as an image.Image, nil on error (not a typed nil).
func asImage[T image.Image](img T, err error) (image.Image, error) {
	if err != nil {
		return nil, err
	}
	return img, nil
}

// warm returns a dirty image large enough for the outputs of the table,
// to decode into.
func warm() *image.NRGBA {
	pix := make([]byte, 1<<16)
	for i := range pix {
		pix[i] = byte(i*7 + 1)
	}
	return &image.NRGBA{Pix: pix[:100], Stride: 20, Rect: image.Rect(0, 0, 5, 5)}
}

func limitsEntries() []limitsEntry {
	ctx := context.Background()
	return []limitsEntry{
		{name: "Decoder.Decode", dec: (*decoder.Decoder).Decode},
		{name: "Decoder.DecodeInto", dec: func(d *decoder.Decoder) (image.Image, error) { return asImage(d.DecodeInto(nil)) }},
		{name: "Decoder.DecodeInto warm", dec: func(d *decoder.Decoder) (image.Image, error) { return asImage(d.DecodeInto(warm())) }},
		{name: "Decoder.DecodeContext", dec: func(d *decoder.Decoder) (image.Image, error) { return d.DecodeContext(ctx) }},
		{name: "Decoder.DecodeIntoContext warm", dec: func(d *decoder.Decoder) (image.Image, error) {
			return asImage(d.DecodeIntoContext(ctx, warm()))
		}},
		{name: "Decoder.DecodeYCbCr", ycbcr: true, dec: func(d *decoder.Decoder) (image.Image, error) { return asImage(d.DecodeYCbCr()) }},
		{name: "Decoder.DecodeNYCbCrA", nycbcra: true, dec: func(d *decoder.Decoder) (image.Image, error) { return asImage(d.DecodeNYCbCrA()) }},
		{name: "webp.Decode", read: Decode},
		{name: "webp.DecodeInto", read: func(r io.Reader, o *decoder.Options) (image.Image, error) {
			return asImage(DecodeInto(r, nil, o))
		}},
		{name: "webp.DecodeInto warm", read: func(r io.Reader, o *decoder.Options) (image.Image, error) {
			return asImage(DecodeInto(r, warm(), o))
		}},
		{name: "webp.DecodeContext", read: func(r io.Reader, o *decoder.Options) (image.Image, error) {
			return DecodeContext(ctx, r, o)
		}},
		{name: "webp.DecodeIntoContext warm", read: func(r io.Reader, o *decoder.Options) (image.Image, error) {
			return asImage(DecodeIntoContext(ctx, r, warm(), o))
		}},
		{name: "image.Decode", defaults: true, read: func(r io.Reader, _ *decoder.Options) (image.Image, error) {
			img, _, err := image.Decode(r)
			return img, err
		}},
		{name: "Decoder.Animation", anim: true, dec: func(d *decoder.Decoder) (image.Image, error) { return firstFrame(d.Animation(nil)) }},
		{name: "decoder.NewAnimationDecoder", anim: true, read: func(r io.Reader, o *decoder.Options) (image.Image, error) {
			return firstFrame(decoder.NewAnimationDecoder(r, o))
		}},
	}
}

// limitsCtors are the ways of reading an input: NewDecoder (or the webp
// function) with an input in memory and with a stream, and NewDecoderBytes
// (Decoder methods only).
var limitsCtors = []string{"bytes.Reader", "stream", "NewDecoderBytes"}

// run decodes data with e through ctor; ok is false when e cannot take
// that constructor.
func (e limitsEntry) run(ctor string, data []byte, o *decoder.Options) (img image.Image, err error, ok bool) {
	var r io.Reader
	switch ctor {
	case "bytes.Reader":
		r = bytes.NewReader(data)
	case "stream":
		r = newStream(data)
	case "NewDecoderBytes":
		if e.dec == nil {
			return nil, nil, false
		}
		d, err := decoder.NewDecoderBytes(data, o)
		if err != nil {
			return nil, err, true
		}
		img, err := e.dec(d)
		return img, err, true
	}
	if e.read != nil {
		img, err := e.read(r, o)
		return img, err, true
	}
	d, err := decoder.NewDecoder(r, o)
	if err != nil {
		return nil, err, true
	}
	img, err = e.dec(d)
	return img, err, true
}

// outcome describes the result of a decode: the type, bounds and a hash
// of the pixels, or the error with its code.
func outcome(img image.Image, err error) string {
	if err != nil {
		code, ok := StatusCode(err)
		return fmt.Sprintf("error %q (%v %v)", err, code, ok)
	}
	h := sha256.New()
	switch m := img.(type) {
	case *image.NRGBA:
		h.Write(m.Pix[:m.Rect.Dy()*m.Stride])
	case *image.NYCbCrA:
		h.Write(m.Y)
		h.Write(m.Cb)
		h.Write(m.Cr)
		h.Write(m.A)
	case *image.YCbCr:
		h.Write(m.Y)
		h.Write(m.Cb)
		h.Write(m.Cr)
	default:
		return fmt.Sprintf("unexpected %T", img)
	}
	return fmt.Sprintf("%T %v %x", img, img.Bounds(), h.Sum(nil)[:8])
}

// TestContractK10Limits is the table test of the limits (contract K10):
// every entry point that decodes pixels (the Decoder methods of NewDecoder
// and NewDecoderBytes, the webp functions, image.Decode, and the first
// frame of Decoder.Animation and NewAnimationDecoder), every way of
// reading the input (in memory, a stream, NewDecoderBytes) and every kind
// of picture (lossy with and without alpha, lossless, animated) give
//   - a *LimitError for LimitPixels with the exact area as Value when the
//     area exceeds MaxPixels by one pixel, whatever Crop and Scale are,
//     after only the refusals of the Y'CbCr methods (lossless, animated,
//     and alpha for DecodeYCbCr: VP8_STATUS_UNSUPPORTED_FEATURE at any
//     limit);
//   - the result of NoLimit when the area equals MaxPixels, with the
//     default limits, and with MaxFrames and MaxTotalPixels at 1 (only
//     the animation decoder checks them), also when Scale makes the output
//     larger than MaxPixels; the animation decoder refuses the animation
//     with these: a *LimitError for LimitTotalPixels (exceeded by the
//     first frame, before MaxFrames by the second), whose Value counts
//     every frame at the larger of the canvas and the output.
//
// image.Decode takes the defaults: the 84-byte animation of a 65536x65535
// canvas fails through it, as through every other entry point. DecodeConfig,
// GetFeatures and the constructors apply no limit: they report the size.
func TestContractK10Limits(t *testing.T) {
	inputs := []limitsInput{
		{"lossy", readPath(t, "../internal/container/testdata/grad_17x33_q70.webp"), 17, 33, true, true, 0},
		{"lossy with alpha", readPath(t, "../internal/container/testdata/grada_17x33_q70.webp"), 17, 33, false, true, 0},
		{"lossless", readPath(t, "../internal/container/testdata/grada_17x33_ll.webp"), 17, 33, false, false, 0},
		{"animated", readPath(t, "../internal/container/testdata/anim.webp"), 3, 7, false, false, 2},
	}
	noLimit := decoder.Limits{MaxPixels: decoder.NoLimit, MaxFrames: decoder.NoLimit, MaxTotalPixels: decoder.NoLimit}
	for _, in := range inputs {
		area := int64(in.w * in.h)
		passes := []decoder.Limits{{}, {MaxPixels: area}, {MaxPixels: area, MaxFrames: 1, MaxTotalPixels: 1}, {MaxPixels: decoder.NoLimit}}
		over := decoder.LimitError{Limit: decoder.LimitPixels, Value: area, Max: area - 1}
		for _, opts := range []decoder.Options{
			{},
			{Crop: image.Rect(1, 2, 1, 1)},
			{Scale: image.Rect(0, 0, 4*in.w, 4*in.h), UseThreads: true},
		} {
			for _, e := range limitsEntries() {
				for _, ctor := range limitsCtors {
					msg := fmt.Sprintf("%s %+v %s %s", in.name, opts, e.name, ctor)
					o := opts
					o.Limits = noLimit
					refImg, refErr, ok := e.run(ctor, in.data, &o)
					if !ok {
						continue
					}
					ref := outcome(refImg, refErr)
					refused := e.ycbcr && !in.ycbcr || e.nycbcra && !in.nycbcra
					if code, _ := StatusCode(refErr); refused != (code == utils.Vp8StatusUnsupportedFeature) {
						t.Errorf("%s: %s", msg, ref)
					}
					passes := passes // image.Decode replaces them for itself only
					if e.defaults {
						// image.Decode: the defaults, no options.
						if opts != (decoder.Options{}) {
							continue
						}
						passes = []decoder.Limits{{}}
					}
					for _, l := range passes {
						o.Limits = l
						img, err, _ := e.run(ctor, in.data, &o)
						if e.anim && in.frames > 0 && l.MaxTotalPixels == 1 {
							cost := max(area, int64(o.Scale.Dx()*o.Scale.Dy()))
							checkLimitError(t, msg, err, decoder.LimitError{Limit: decoder.LimitTotalPixels, Value: int64(in.frames) * cost, Max: 1})
							continue
						}
						if got := outcome(img, err); got != ref {
							t.Errorf("%s %+v: %s, want %s as with NoLimit", msg, l, got, ref)
						}
					}
					if e.defaults {
						continue
					}
					o.Limits = decoder.Limits{MaxPixels: area - 1}
					img, err, _ := e.run(ctor, in.data, &o)
					if img != nil {
						t.Errorf("%s: decoded above MaxPixels", msg)
						continue
					}
					if refused {
						if got := outcome(img, err); got != ref {
							t.Errorf("%s over: %s, want %s at any limit", msg, got, ref)
						}
						continue
					}
					checkLimitError(t, msg, err, over)
				}
			}
		}
	}

	// The animation of a 65536x65535 canvas, 84 bytes: a *LimitError
	// through every entry point, image.Decode included, with the default
	// limits and lower ones. (NoLimit would ask for 16 GiB.) The canvas
	// is checked right after VP8X, so the same holds when the rest of the
	// file is refused by the parser of still pictures but not by libwebp's
	// demux (bytes after the RIFF chunk: webpinfo finds no error), or by
	// both (an ANMF chunk larger than the RIFF chunk).
	bomb := animBomb(t)
	trailing := append(bytes.Clone(bomb), make([]byte, 8)...)
	anmfOver := bytes.Clone(bomb)
	binary.LittleEndian.PutUint32(anmfOver[bytes.Index(anmfOver, []byte("ANMF"))+4:], 0x1000)
	bombs := []limitsInput{
		{name: "bomb", data: bomb, w: 65536, h: 65535},
		{name: "bomb with bytes after RIFF", data: trailing, w: 65536, h: 65535},
		{name: "bomb with ANMF over RIFF", data: anmfOver, w: 65536, h: 65535},
	}
	area := int64(65536 * 65535)
	for _, b := range bombs {
		for _, l := range []decoder.Limits{{}, {MaxPixels: 4096 * 4096}, {MaxPixels: area - 1, MaxFrames: decoder.NoLimit}} {
			want := decoder.LimitError{Limit: decoder.LimitPixels, Value: area, Max: l.Effective().MaxPixels}
			for _, e := range limitsEntries() {
				if e.ycbcr || e.nycbcra || e.defaults && l != (decoder.Limits{}) {
					continue
				}
				for _, ctor := range limitsCtors {
					img, err, ok := e.run(ctor, b.data, &decoder.Options{Limits: l})
					if !ok {
						continue
					}
					msg := fmt.Sprintf("%s %+v %s %s", b.name, l, e.name, ctor)
					if img != nil {
						t.Fatalf("%s: decoded", msg)
					}
					checkLimitError(t, msg, err, want)
				}
			}
		}
	}

	// K4: DecodeConfig, GetFeatures and both constructors apply no limit.
	inputs = append(inputs, bombs...)
	for _, in := range inputs {
		o := &decoder.Options{Limits: decoder.Limits{MaxPixels: 1, MaxFrames: 1, MaxTotalPixels: 1}}
		for _, r := range []io.Reader{bytes.NewReader(in.data), newStream(in.data)} {
			if c, err := DecodeConfig(r, o); err != nil || c.Width != in.w || c.Height != in.h {
				t.Errorf("%s: DecodeConfig %dx%d, %v", in.name, c.Width, c.Height, err)
			}
		}
		if f, err := GetFeatures(newStream(in.data)); err != nil || f.Width != in.w || f.Height != in.h {
			t.Errorf("%s: GetFeatures %dx%d, %v", in.name, f.Width, f.Height, err)
		}
		if c, _, err := image.DecodeConfig(bytes.NewReader(in.data)); err != nil || c.Width != in.w || c.Height != in.h {
			t.Errorf("%s: image.DecodeConfig %dx%d, %v", in.name, c.Width, c.Height, err)
		}
		d1, err1 := decoder.NewDecoder(newStream(in.data), o)
		d2, err2 := decoder.NewDecoderBytes(in.data, o)
		if err1 != nil || err2 != nil {
			t.Fatalf("%s: NewDecoder %v, NewDecoderBytes %v", in.name, err1, err2)
		}
		for _, f := range []utils.BitstreamFeatures{d1.GetFeatures(), d2.GetFeatures()} {
			if f.Width != in.w || f.Height != in.h {
				t.Errorf("%s: GetFeatures %dx%d", in.name, f.Width, f.Height)
			}
		}
	}
}

// checkLimitError checks that err is the error of a decode refused by a
// limit: want as its *LimitError, matched by ErrLimitExceeded, with
// VP8_STATUS_OUT_OF_MEMORY and the text that names the limit.
func checkLimitError(t *testing.T, msg string, err error, want decoder.LimitError) {
	t.Helper()
	le, ok := errors.AsType[*decoder.LimitError](err)
	if !ok {
		t.Errorf("%s: %v, want a *LimitError", msg, err)
		return
	}
	if *le != want {
		t.Errorf("%s: %+v, want %+v", msg, *le, want)
	}
	if !errors.Is(err, ErrLimitExceeded) || !errors.Is(err, decoder.ErrLimitExceeded) {
		t.Errorf("%s: %v does not match ErrLimitExceeded", msg, err)
	}
	if code, ok := StatusCode(err); code != utils.Vp8StatusOutOfMemory || !ok {
		t.Errorf("%s: StatusCode %v, %v", msg, code, ok)
	}
	text := "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits." + string(want.Limit) +
		" (" + strconv.FormatInt(want.Value, 10) + " > " + strconv.FormatInt(want.Max, 10) + ")"
	if err.Error() != text {
		t.Errorf("%s: text %q, want %q", msg, err, text)
	}
}

func readPath(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestLimitsDecodeIntoUnchanged checks that a DecodeInto refused by
// MaxPixels leaves dst as it was, its fields and its bytes, also when dst
// shares a buffer with the input of NewDecoderBytes, which stays as it was
// too: the limit comes before any pixel is written.
func TestLimitsDecodeIntoUnchanged(t *testing.T) {
	data := readPath(t, "../internal/container/testdata/grada_17x33_ll.webp")
	bomb := animBomb(t)
	o := &decoder.Options{Limits: decoder.Limits{MaxPixels: 17*33 - 1}}
	for _, in := range [][]byte{data, bomb} {
		for _, layout := range [][2]int{{0, 0}, {0, len(in) / 2}, {4096, 0}, {0, len(in)}} {
			buf := make([]byte, 8192)
			for i := range buf {
				buf[i] = byte(i*13 + 5)
			}
			copy(buf[layout[0]:], in)
			input := buf[layout[0] : layout[0]+len(in)]
			was := bytes.Clone(buf)
			d, err := decoder.NewDecoderBytes(input, o)
			if err != nil {
				t.Fatal(err)
			}
			for i, decodeInto := range []func(*image.NRGBA) (*image.NRGBA, error){
				d.DecodeInto,
				func(dst *image.NRGBA) (*image.NRGBA, error) { return d.DecodeIntoContext(context.Background(), dst) },
				func(dst *image.NRGBA) (*image.NRGBA, error) { return DecodeInto(bytes.NewReader(input), dst, o) },
				func(dst *image.NRGBA) (*image.NRGBA, error) {
					return DecodeIntoContext(context.Background(), newStream(input), dst, o)
				},
			} {
				pix := buf[layout[1] : layout[1]+40 : len(buf)]
				dst := &image.NRGBA{Pix: pix, Stride: 8, Rect: image.Rect(0, 0, 2, 5)}
				got, err := decodeInto(dst)
				msg := fmt.Sprintf("%d bytes at %d, dst at %d, call %d", len(in), layout[0], layout[1], i)
				if got != nil {
					t.Fatalf("%s: decoded", msg)
				}
				if _, ok := errors.AsType[*decoder.LimitError](err); !ok {
					t.Fatalf("%s: %v, want a *LimitError", msg, err)
				}
				if &dst.Pix[0] != &pix[0] || len(dst.Pix) != len(pix) || cap(dst.Pix) != cap(pix) ||
					dst.Stride != 8 || dst.Rect != image.Rect(0, 0, 2, 5) {
					t.Fatalf("%s: dst changed", msg)
				}
				if !bytes.Equal(buf, was) {
					t.Fatalf("%s: the buffer of dst and of the input changed", msg)
				}
			}
		}
	}
}

// invalidLimits are Limits that GetConfig refuses, with the field it names.
var invalidLimits = []struct {
	l     decoder.Limits
	field decoder.Limit
	value int64
}{
	{decoder.Limits{MaxPixels: -2}, decoder.LimitPixels, -2},
	{decoder.Limits{MaxPixels: math.MinInt64, MaxFrames: -2}, decoder.LimitPixels, math.MinInt64},
	{decoder.Limits{MaxFrames: -2}, decoder.LimitFrames, -2},
	{decoder.Limits{MaxFrames: math.MinInt, MaxTotalPixels: -5}, decoder.LimitFrames, math.MinInt},
	{decoder.Limits{MaxPixels: decoder.NoLimit, MaxTotalPixels: -2}, decoder.LimitTotalPixels, -2},
	{decoder.Limits{MaxTotalPixels: math.MinInt64}, decoder.LimitTotalPixels, math.MinInt64},
}

// TestLimitsInvalid checks that a field of Limits negative other than
// NoLimit is VP8_STATUS_INVALID_PARAM from every entry point that takes
// options, DecodeConfig included, whatever the input (the first field
// that is wrong is named), and the order of that refusal (contract K7): a
// ctx done before the call and an error of the reader come first, then
// the empty input (ErrEmptyInput itself, except from DecodeConfig, which
// checks the options before reading), then the options, then the headers.
func TestLimitsInvalid(t *testing.T) {
	lossy := readTestFile(t, "m4_q75.webp")
	broken := bytes.Clone(lossy[:200])
	broken[bytes.Index(broken, []byte{0x9d, 0x01, 0x2a})] = 0 // the VP8 start code
	if _, err := decoder.NewDecoderBytes(broken, nil); err == nil {
		t.Fatal("the broken header is accepted")
	}
	bomb := animBomb(t)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	decodeConfig := func(r io.Reader, o *decoder.Options) (image.Image, error) {
		_, err := DecodeConfig(r, o)
		return nil, err
	}
	newDecoder := func(r io.Reader, o *decoder.Options) (image.Image, error) {
		_, err := decoder.NewDecoder(r, o)
		return nil, err
	}
	for _, c := range invalidLimits {
		o := &decoder.Options{Limits: c.l}
		want := "VP8_STATUS_INVALID_PARAM: invalid Limits." + string(c.field) + " " + strconv.FormatInt(c.value, 10) +
			" (want 0 for the default, NoLimit, or a positive bound)"
		entries := limitsEntries()
		entries = append(entries,
			limitsEntry{name: "DecodeConfig", read: decodeConfig},
			limitsEntry{name: "decoder.NewDecoder", read: newDecoder})
		for _, e := range entries {
			if e.defaults {
				continue
			}
			for _, ctor := range limitsCtors {
				for name, data := range map[string][]byte{"m4_q75.webp": lossy, "broken header": broken, "bomb": bomb, "empty": nil} {
					msg := fmt.Sprintf("%+v %s %s %s", c.l, e.name, ctor, name)
					img, err, ok := e.run(ctor, data, o)
					if !ok {
						continue
					}
					if img != nil {
						t.Fatalf("%s: decoded", msg)
					}
					if len(data) == 0 && e.name != "DecodeConfig" {
						if err != ErrEmptyInput {
							t.Errorf("%s: %v, want ErrEmptyInput itself", msg, err)
						}
						continue
					}
					if code, ok := StatusCode(err); code != utils.Vp8StatusInvalidParam || !ok || err.Error() != want {
						t.Errorf("%s: %v (%v), want %q", msg, err, code, want)
					}
				}
			}
			if e.read == nil {
				continue
			}
			// An error of the reader before the end of the headers
			// comes first, but for DecodeConfig.
			msg := fmt.Sprintf("%+v %s", c.l, e.name)
			_, err := e.read(errAfter(lossy[:20], errReaderFailed), o)
			if e.name == "DecodeConfig" {
				if code, _ := StatusCode(err); code != utils.Vp8StatusInvalidParam {
					t.Errorf("%s, reader error: %v, want VP8_STATUS_INVALID_PARAM", msg, err)
				}
			} else if err != errReaderFailed {
				t.Errorf("%s, reader error: %v, want it itself", msg, err)
			}
		}
		// A ctx done before the call comes first: ctx.Err() itself.
		for name, data := range map[string][]byte{"m4_q75.webp": lossy, "empty": nil} {
			if _, err := DecodeContext(canceled, bytes.NewReader(data), o); err != context.Canceled {
				t.Errorf("%+v DecodeContext, canceled, %s: %v", c.l, name, err)
			}
			if _, err := DecodeIntoContext(canceled, bytes.NewReader(data), warm(), o); err != context.Canceled {
				t.Errorf("%+v DecodeIntoContext, canceled, %s: %v", c.l, name, err)
			}
		}
		// image.Decode cannot pass options, and GetConfig refuses them.
		if _, err := o.GetConfig(); err == nil || err.Error() != want {
			t.Errorf("%+v GetConfig: %v", c.l, err)
		}
		// Animation takes options of its own: the same refusal, of
		// animations and still pictures alike, before the limits.
		for name, data := range map[string][]byte{"m4_q75.webp": lossy, "bomb": bomb} {
			d, err := decoder.NewDecoderBytes(data, nil)
			if err != nil {
				t.Fatal(err)
			}
			a, err := d.Animation(o)
			if code, ok := StatusCode(err); a != nil || code != utils.Vp8StatusInvalidParam || !ok || err.Error() != want {
				t.Errorf("%+v Animation %s: %v (%v), want %q", c.l, name, err, code, want)
			}
		}
	}
}
