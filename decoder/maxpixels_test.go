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
	"image"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// bitWriter writes the LSB-first bit stream of VP8L.
type bitWriter struct {
	b    []byte
	nbit uint
}

func (w *bitWriter) put(v uint32, n uint) {
	for i := range n {
		if w.nbit%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[len(w.b)-1] |= byte(v>>i&1) << (w.nbit % 8)
		w.nbit++
	}
}

// vp8lSolid returns the VP8L bitstream of an opaque black w x h picture:
// its five Huffman codes have one symbol each, so the pixels cost no bits
// and a 16384x16384 picture takes 9 bytes.
func vp8lSolid(w, h int) []byte { return vp8lFill(w, h, true) }

// vp8lClear is vp8lSolid for a transparent picture: 8 bytes, as alpha 0
// is a 1-bit symbol.
func vp8lClear(w, h int) []byte { return vp8lFill(w, h, false) }

func vp8lFill(w, h int, opaque bool) []byte {
	var bw bitWriter
	bw.put(0x2f, 8)
	bw.put(uint32(w-1), 14)
	bw.put(uint32(h-1), 14)
	bw.put(0, 1) // alpha hint
	bw.put(0, 3) // version
	bw.put(0, 1) // no transform
	bw.put(0, 1) // no color cache
	bw.put(0, 1) // no meta Huffman codes

	// The five codes (green, red, blue, alpha, distance).
	for code := range 5 {
		bw.put(1, 1) // simple code
		bw.put(0, 1) // of one symbol
		if code == 3 && opaque {
			bw.put(1, 1) // 8-bit symbol: alpha 255
			bw.put(0xff, 8)
		} else {
			bw.put(0, 1) // 1-bit symbol: 0
			bw.put(0, 1)
		}
	}
	return bw.b
}

// vp8xChunk returns a VP8X chunk with the given flags and canvas size.
func vp8xChunk(flags uint32, w, h int) []byte {
	p := binary.LittleEndian.AppendUint32(nil, flags)
	p = append(p, byte(w-1), byte((w-1)>>8), byte((w-1)>>16), byte(h-1), byte((h-1)>>8), byte((h-1)>>16))
	return riffChunk("VP8X", p)
}

// animBomb returns an animation of one transparent 1x1 lossless frame on a
// w x h canvas: 84 bytes that would ask for 4*w*h bytes of canvas (the
// file of T1 in the design, 16 GiB at 65536x65535).
func animBomb(w, h int) []byte {
	anim := riffChunk("ANIM", []byte{0, 0, 0, 0, 0, 0})
	anmf := []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 100, 0, 0, 0}
	anmf = append(anmf, riffChunk("VP8L", vp8lClear(1, 1))...)
	return riffFile(vp8xChunk(0x02|0x10, w, h), anim, riffChunk("ANMF", anmf))
}

// animParseRefused returns animations of a w x h canvas (w x h other than
// 1x1) that GetFeatures accepts, as it stops after VP8X, and that
// container.Parse, walking the rest of the file, refuses with
// VP8_STATUS_BITSTREAM_ERROR. libwebp's demux accepts the first one: it
// drops the bytes after the RIFF chunk.
func animParseRefused(w, h int) []struct {
	name string
	data []byte
} {
	bomb := animBomb(w, h)
	trailing := append(bytes.Clone(bomb), make([]byte, 8)...)
	anmfOver := bytes.Clone(bomb)
	binary.LittleEndian.PutUint32(anmfOver[bytes.Index(anmfOver, []byte("ANMF"))+4:], 0x1000)
	topLevel := riffFile(vp8xChunk(0x02|0x10, w, h), riffChunk("ANIM", make([]byte, 6)), riffChunk("VP8L", vp8lClear(1, 1)))
	return []struct {
		name string
		data []byte
	}{
		{"bytes after the RIFF chunk", trailing},
		{"ANMF larger than the RIFF chunk", anmfOver},
		{"VP8L frame of 1x1 out of ANMF", topLevel},
	}
}

// limitCalls are the methods of Decoder that decode pixels. yuv marks the
// Y'CbCr ones, which refuse some inputs before checking the limits.
var limitCalls = []struct {
	name string
	yuv  bool
	call func(d *Decoder) (image.Image, error)
}{
	{"Decode", false, (*Decoder).Decode},
	{"DecodeInto", false, func(d *Decoder) (image.Image, error) { return asImage(d.DecodeInto(nil)) }},
	{"DecodeInto warm", false, func(d *Decoder) (image.Image, error) {
		return asImage(d.DecodeInto(&image.NRGBA{Pix: make([]byte, 64<<10)}))
	}},
	{"DecodeContext", false, func(d *Decoder) (image.Image, error) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		return d.DecodeContext(ctx)
	}},
	{"DecodeIntoContext", false, func(d *Decoder) (image.Image, error) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		return asImage(d.DecodeIntoContext(ctx, nil))
	}},
	{"DecodeYCbCr", true, func(d *Decoder) (image.Image, error) { return asImage(d.DecodeYCbCr()) }},
	{"DecodeNYCbCrA", true, func(d *Decoder) (image.Image, error) { return asImage(d.DecodeNYCbCrA()) }},
}

// asImage returns img as an image.Image, nil on error (not a typed nil).
func asImage[T image.Image](img T, err error) (image.Image, error) {
	if err != nil {
		return nil, err
	}
	return img, nil
}

// limitErr returns the *LimitError in err, failing the test without one.
func limitErr(t *testing.T, err error) *LimitError {
	t.Helper()
	le, ok := errors.AsType[*LimitError](err)
	if !ok {
		t.Fatalf("error %v, want a *LimitError", err)
	}
	return le
}

// TestMaxPixelsBeforeAllocation decodes tiny files that declare huge
// pictures (the canvas of an animation; a lossless frame that costs no
// bits per pixel; lossy frames, with and without alpha) through every
// constructor and every call that decodes pixels: each fails with a
// *LimitError naming the area, allocating less than 1 MB where decoding
// would take gigabytes; NewDecoder and GetFeatures still report the size.
// The Y'CbCr calls refuse what they cannot decode (animations, lossless,
// alpha for DecodeYCbCr) first, as before, at any limit.
func TestMaxPixelsBeforeAllocation(t *testing.T) {
	type unsupported int
	const (
		none unsupported = iota
		ycbcrOnly
		both
	)
	files := []struct {
		name string
		data []byte
		w, h int
		yuv  unsupported
	}{
		{"animation 65536x65535", animBomb(65536, 65535), 65536, 65535, both},
		{"lossless 16384x16384", riffFile(riffChunk("VP8L", vp8lSolid(16384, 16384))), 16384, 16384, both},
		{"huge_lossy_patched.webp", readPath(t, "testdata/huge_lossy_patched.webp"), 16383, 16383, none},
		{"huge_alpha.webp", readPath(t, "testdata/huge_alpha.webp"), 16383, 16383, ycbcrOnly},
	}
	for _, f := range files {
		area := int64(f.w) * int64(f.h)
		for _, limits := range []Limits{{}, {MaxPixels: 4096 * 4096}, {MaxPixels: area - 1}} {
			o := &Options{Limits: limits, UseThreads: true}
			max := limits.Effective().MaxPixels
			if area <= max {
				continue
			}
			for _, ctor := range limitCtors {
				d, err := ctor.new(f.data, o)
				if err != nil {
					t.Fatalf("%s %s: %v", f.name, ctor.name, err)
				}
				if ft := d.GetFeatures(); ft.Width != f.w || ft.Height != f.h {
					t.Fatalf("%s %s: GetFeatures %dx%d", f.name, ctor.name, ft.Width, ft.Height)
				}
				for _, c := range limitCalls {
					runtime.GC()
					var m0, m1 runtime.MemStats
					runtime.ReadMemStats(&m0)
					img, err := c.call(d)
					runtime.ReadMemStats(&m1)
					msg := f.name + " " + ctor.name + " " + c.name
					if img != nil {
						t.Fatalf("%s: decoded", msg)
					}
					if a := m1.TotalAlloc - m0.TotalAlloc; a >= 1<<20 {
						t.Errorf("%s: allocated %d bytes, want < 1 MB", msg, a)
					}
					if c.yuv && (f.yuv == both || f.yuv == ycbcrOnly && c.name == "DecodeYCbCr") {
						if code, _ := StatusCode(err); code != utils.Vp8StatusUnsupportedFeature || errors.Is(err, ErrLimitExceeded) {
							t.Errorf("%s: %v, want VP8_STATUS_UNSUPPORTED_FEATURE", msg, err)
						}
						continue
					}
					if le := limitErr(t, err); *le != (LimitError{LimitPixels, area, max}) {
						t.Errorf("%s: %+v, want %d > %d", msg, *le, area, max)
					}
					want := "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxPixels (" +
						strconv.FormatInt(area, 10) + " > " + strconv.FormatInt(max, 10) + ")"
					if err.Error() != want {
						t.Errorf("%s: text %q, want %q", msg, err, want)
					}
				}
			}
		}
	}
}

// TestMaxPixelsNoAllocation checks that the MaxPixels check allocates
// nothing when the input passes (§6.2: a *LimitError is made only on
// refusal): checkPixels itself, under, at and without the bound, and the
// whole of NewDecoderBytes and DecodeInto into a warm image, whose count
// of allocations is pinned. The counts are the same on arm64, amd64 at
// the SSE4.1 and AVX2 levels, 386 and js/wasm, with and without purego.
func TestMaxPixelsNoAllocation(t *testing.T) {
	var err error
	for _, l := range []Limits{{}, {MaxPixels: 1 << 28}, {MaxPixels: 1<<28 + 1}, {MaxPixels: NoLimit}} {
		d := &Decoder{limits: l.Effective()}
		if a := testing.AllocsPerRun(100, func() { err = d.checkPixels(16384, 16384) }); a != 0 || err != nil {
			t.Errorf("%+v: checkPixels allocates %v times, %v", l, a, err)
		}
	}
	d := &Decoder{limits: Limits{MaxPixels: 1}.Effective()}
	if a := testing.AllocsPerRun(100, func() { err = d.checkPixels(2, 1) }); a != 1 || !errors.Is(err, ErrLimitExceeded) {
		t.Errorf("refusal: checkPixels allocates %v times, %v; want 1, the *LimitError", a, err)
	}

	if raceEnabled {
		return // sync.Pool drops the decoders' state at random
	}
	for _, c := range []struct {
		file string
		want float64
	}{
		// NewDecoderBytes: the Decoder, which holds a copy of the
		// options, and its Config. DecodeInto: the sink and its result,
		// the *image.NRGBA; the container.Image stays on the stack, as
		// container.Parse, a wrapper of ParseInto, is inlined. The alpha
		// plane adds its lazy decoder, the method value that hands it to
		// VP8 and its VP8L decoder.
		{"../internal/container/testdata/grad_17x33_q70.webp", 5},
		{"../internal/container/testdata/grada_17x33_q70.webp", 8},
		{"../internal/container/testdata/grada_17x33_ll.webp", 5},
	} {
		data := readPath(t, c.file)
		var dst image.NRGBA
		decode := func() {
			d, err := NewDecoderBytes(data, nil)
			if err == nil {
				_, err = d.DecodeInto(&dst)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		decode() // the output and the pools
		if a := testing.AllocsPerRun(100, decode); a != c.want {
			t.Errorf("%s: NewDecoderBytes and DecodeInto allocate %v times per call, want %v", c.file, a, c.want)
		}
	}
}

// TestMaxPixelsDefault checks that the default MaxPixels, 1<<28 inclusive,
// rejects no still picture: a 16384x16384 one, the largest, decodes (here
// windows of it: MaxPixels counts the input whatever Crop is), while a
// bound one pixel lower rejects it and NoLimit does not; and no file of
// the test corpora is rejected by the defaults.
func TestMaxPixelsDefault(t *testing.T) {
	data := riffFile(riffChunk("VP8L", vp8lSolid(16384, 16384)))
	if len(data) > 36 {
		t.Fatalf("%d bytes", len(data))
	}
	for _, limits := range []Limits{{}, {MaxPixels: 1 << 28}, {MaxPixels: NoLimit}, {MaxPixels: 1<<28 - 1}} {
		// Crop.Max is the size of the window.
		opts := []Options{{Crop: image.Rectangle{Max: image.Pt(2, 3)}}, {Crop: image.Rectangle{Max: image.Pt(4, 1)}, UseThreads: true}}
		if limits == (Limits{}) && !testing.Short() {
			// The last rows: all rows down to the window are decoded.
			opts = append(opts, Options{Crop: image.Rectangle{Min: image.Pt(16368, 16368), Max: image.Pt(16, 16)}})
		}
		for _, opt := range opts {
			opt.Limits = limits
			for _, ctor := range limitCtors {
				d, err := ctor.new(data, &opt)
				if err != nil {
					t.Fatal(err)
				}
				img, err := d.Decode()
				msg := ctor.name
				if limits.MaxPixels == 1<<28-1 {
					if le := limitErr(t, err); *le != (LimitError{LimitPixels, 1 << 28, 1<<28 - 1}) {
						t.Errorf("%s: %+v", msg, *le)
					}
					continue
				}
				if err != nil {
					t.Fatalf("%s %+v: %v", msg, opt, err)
				}
				n := img.(*image.NRGBA)
				if n.Rect != image.Rect(0, 0, opt.Crop.Max.X, opt.Crop.Max.Y) {
					t.Fatalf("%s %+v: bounds %v", msg, opt, n.Rect)
				}
				for i, v := range n.Pix {
					if v != [4]byte{0, 0, 0, 0xff}[i%4] {
						t.Fatalf("%s %+v: pixel byte %d is %d", msg, opt, i, v)
					}
				}
			}
		}
	}

	// The corpora, through a 1x1 window (MaxPixels counts the input):
	// whatever else fails, no limit does.
	var files []string
	for _, pattern := range []string{"../test_data/images/*.webp", "testdata/*.webp", "../internal/container/testdata/*.webp"} {
		m, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	if len(files) < 20 {
		t.Fatalf("%d files", len(files))
	}
	for _, name := range files {
		d, err := NewDecoderBytes(readPath(t, name), &Options{Crop: image.Rectangle{Max: image.Pt(1, 1)}})
		if err != nil {
			continue
		}
		for _, call := range limitCalls {
			if _, err := call.call(d); errors.Is(err, ErrLimitExceeded) {
				t.Errorf("%s %s: %v", name, call.name, err)
			}
		}
	}
}

// TestMaxPixelsOrder checks where MaxPixels comes among the refusals of a
// decode: for a still picture, after the errors of the headers
// (container.Parse: a truncated still picture keeps
// VP8_STATUS_NOT_ENOUGH_DATA, the one exception to "DecodeConfig's size
// above MaxPixels gives a *LimitError"); for an animation, right after
// VP8X, before container.Parse; then before the options checked later
// (Crop, Scale) and before the bitstream errors.
func TestMaxPixelsOrder(t *testing.T) {
	lossy := readFile(t, "m4_q75.webp")
	lossless := readFile(t, "webp-logo-lossless.webp")
	if a, b := newDec(t, lossy, nil).GetFeatures(), newDec(t, lossless, nil).GetFeatures(); a.Width*a.Height != 675*900 || b.Width*b.Height <= 675*900 {
		t.Fatalf("sizes %dx%d, %dx%d", a.Width, a.Height, b.Width, b.Height)
	}
	tight := Limits{MaxPixels: 675*900 - 1}
	// The headers of a VP8X file without an image chunk end the input:
	// GetFeatures accepts it, Decode needs the frame.
	noImage := riffFile(vp8xChunk(0, 65536, 65535))
	corrupt := bytes.Clone(lossless)
	for i := 30; i < len(corrupt); i++ {
		corrupt[i] = 0x55
	}
	for _, c := range []struct {
		name  string
		data  []byte
		o     Options
		calls string // "nrgba", "yuv", or "all"
		code  utils.VP8StatusCode
		limit bool
	}{
		{"no image chunk", noImage, Options{Limits: Limits{MaxPixels: 1}}, "all", utils.Vp8StatusNotEnoughData, false},
		{"no image chunk, default", noImage, Options{}, "all", utils.Vp8StatusNotEnoughData, false},
		{"truncated frame", lossy[:len(lossy)-20], Options{Limits: Limits{MaxPixels: 1}}, "all", utils.Vp8StatusNotEnoughData, false},
		{"Crop outside, lossy", lossy, Options{Crop: image.Rect(670, 0, 20, 20), Limits: tight}, "all", 0, true},
		{"Crop outside, lossy, at the bound", lossy, Options{Crop: image.Rect(670, 0, 20, 20), Limits: Limits{MaxPixels: 675 * 900}}, "all", utils.Vp8StatusInvalidParam, false},
		{"Crop outside, lossless", lossless, Options{Crop: image.Rect(1<<14, 0, 20, 20), Limits: tight}, "nrgba", 0, true},
		{"Scale of Y'CbCr", lossy, Options{Scale: image.Rect(0, 0, 50, 75), Limits: tight}, "yuv", 0, true},
		{"Scale of Y'CbCr, at the bound", lossy, Options{Scale: image.Rect(0, 0, 50, 75), Limits: Limits{MaxPixels: 675 * 900}}, "yuv", utils.Vp8StatusInvalidParam, false},
		{"Scale above the cap", lossy, Options{Scale: image.Rect(0, 0, 1<<20, 1<<20), Limits: tight}, "nrgba", 0, true},
		{"Scale above the cap, at the bound", lossy, Options{Scale: image.Rect(0, 0, 1<<20, 1<<20), Limits: Limits{MaxPixels: 675 * 900}}, "nrgba", utils.Vp8StatusOutOfMemory, false},
		{"corrupt lossless data", corrupt, Options{Limits: Limits{MaxPixels: 1}}, "nrgba", 0, true},
		{"corrupt lossless data, no limit", corrupt, Options{Limits: Limits{MaxPixels: NoLimit}}, "nrgba", utils.Vp8StatusBitstreamError, false},
	} {
		for _, ctor := range limitCtors {
			d, err := ctor.new(c.data, &c.o)
			if err != nil {
				t.Fatalf("%s %s: %v", c.name, ctor.name, err)
			}
			f := d.GetFeatures()
			limit := LimitError{LimitPixels, int64(f.Width) * int64(f.Height), c.o.Limits.Effective().MaxPixels}
			for _, call := range limitCalls {
				if c.calls == "nrgba" && call.yuv || c.calls == "yuv" && !call.yuv {
					continue
				}
				_, err := call.call(d)
				msg := c.name + " " + ctor.name + " " + call.name
				if c.limit {
					if le := limitErr(t, err); *le != limit {
						t.Errorf("%s: %+v, want %+v", msg, *le, limit)
					}
					continue
				}
				if code, ok := StatusCode(err); code != c.code || !ok || errors.Is(err, ErrLimitExceeded) {
					t.Errorf("%s: %v, want %v", msg, err, c.code)
				}
			}
		}
	}
	// An animation: the canvas, right after VP8X, before the demuxer
	// walks the rest of the file (which may refuse it; container.Parse,
	// which the poster does not use, refuses all of these). An animation
	// without frames is no exception either: the truncated file of K4 is
	// a still picture. At or under the bound, the result is that of
	// NoLimit (but for the 65536x65535 canvas, whose poster would take
	// 16 GiB).
	for _, size := range []image.Point{{65536, 65535}, {3, 2}} {
		files := animParseRefused(size.X, size.Y)
		files = append(files, struct {
			name string
			data []byte
		}{"no frame", riffFile(vp8xChunk(0x02|0x10, size.X, size.Y))})
		area := int64(size.X) * int64(size.Y)
		for _, f := range files {
			if _, err := container.Parse(f.data); f.name != "no frame" && status.CodeOf(err) != utils.Vp8StatusBitstreamError {
				t.Fatalf("%s %v: container.Parse %v, want VP8_STATUS_BITSTREAM_ERROR", f.name, size, err)
			}
			for _, ctor := range limitCtors {
				msg := f.name + " " + size.String() + " " + ctor.name
				ref := map[string]string{}
				for _, l := range []Limits{{MaxPixels: NoLimit}, {MaxPixels: area}, {}, {MaxPixels: 4096 * 4096}, {MaxPixels: area - 1}} {
					max := l.Effective().MaxPixels
					if area > 1<<28 && max >= area {
						continue
					}
					d, err := ctor.new(f.data, &Options{Limits: l})
					if err != nil {
						t.Fatalf("%s: %v", msg, err)
					}
					if ft := d.GetFeatures(); ft.Width != size.X || ft.Height != size.Y || !ft.HasAnimation {
						t.Fatalf("%s: GetFeatures %+v", msg, ft)
					}
					for _, call := range limitCalls {
						if call.yuv {
							continue
						}
						_, err := call.call(d)
						if area > max {
							if le := limitErr(t, err); *le != (LimitError{LimitPixels, area, max}) {
								t.Errorf("%s %+v %s: %+v", msg, l, call.name, *le)
							}
							continue
						}
						if l.MaxPixels == NoLimit {
							ref[call.name] = errText(err)
						} else if errText(err) != ref[call.name] {
							t.Errorf("%s %+v %s: %v, want %q as with NoLimit", msg, l, call.name, err, ref[call.name])
						}
					}
				}
			}
		}
	}

	// A VP8X canvas of 65536x65535 over a 1x1 frame fails in NewDecoder
	// already, whatever the limits.
	over := riffFile(vp8xChunk(0, 65536, 65535), riffChunk("VP8L", vp8lSolid(1, 1)))
	for _, ctor := range limitCtors {
		for _, l := range []Limits{{}, {MaxPixels: 1}, {MaxPixels: NoLimit}} {
			_, err := ctor.new(over, &Options{Limits: l})
			if code, ok := StatusCode(err); code != utils.Vp8StatusBitstreamError || !ok || errors.Is(err, ErrLimitExceeded) {
				t.Errorf("%s %+v: %v, want VP8_STATUS_BITSTREAM_ERROR", ctor.name, l, err)
			}
		}
	}
}

// TestLimitsTakenAtCreation checks that a Decoder keeps the limits its
// options had when it was made, like the rest of its configuration.
func TestLimitsTakenAtCreation(t *testing.T) {
	data := readFile(t, "100x150_lossless.webp")
	for _, ctor := range limitCtors {
		o := &Options{Limits: Limits{MaxPixels: 10}}
		d, err := ctor.new(data, o)
		if err != nil {
			t.Fatal(err)
		}
		o.Limits.MaxPixels = NoLimit
		if _, err := d.Decode(); !errors.Is(err, ErrLimitExceeded) {
			t.Errorf("%s: %v, want the limit of creation", ctor.name, err)
		}
		o.Limits.MaxPixels = 10
		d, err = ctor.new(data, o)
		if err != nil {
			t.Fatal(err)
		}
		o.Limits.MaxPixels = -5
		if _, err := d.Decode(); !errors.Is(err, ErrLimitExceeded) {
			t.Errorf("%s: %v, want the limit of creation", ctor.name, err)
		}
		if d.limits != (Limits{10, 1 << 16, 1 << 30}) {
			t.Errorf("%s: limits %+v", ctor.name, d.limits)
		}
	}
}
