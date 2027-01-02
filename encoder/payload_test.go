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
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"math/rand"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
	"github.com/kolesa-team/go-webp/v2/internal/vp8lenc"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
)

// frameCanvas returns a w x h picture like an animation's canvas: smooth
// gradients with some noise and, if alpha is set, blocks of 8x8 pixels
// that are transparent (with colors under them), opaque or translucent.
func frameCanvas(w, h int, alpha bool, seed int64) *image.NRGBA {
	rnd := rand.New(rand.NewSource(seed))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			p := img.Pix[y*img.Stride+4*x:][:4:4]
			p[0] = uint8((x + y + rnd.Intn(8)) / 2)
			p[1] = uint8((2*x + rnd.Intn(8)) / 3)
			p[2] = uint8((3*y + rnd.Intn(8)) / 4)
			p[3] = 0xff
			if alpha {
				switch (x/8*7 + y/8*3) % 5 {
				case 0:
					p[3] = 0
				case 1:
					p[3] = uint8(64 + x%128)
				}
			}
		}
	}
	return img
}

// frameRect is the rectangle of frameCanvas(300, 290, ...) that the tests
// code as a frame: 262x251 (65762 pixels) at an odd origin, at least
// minParallelAlphaPixels, so that with ThreadLevel its alpha plane is
// coded on a helper goroutine.
var frameRect = image.Rect(13, 7, 275, 258)

// stillOf returns the still WebP file of the frame payload p of a w x h
// picture, as Encode would write it.
func stillOf(t *testing.T, p payload, w, h int, lossless bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	still := container.Still{Width: w, Height: h, Lossless: lossless, Image: p.image(), ALPH: p.alph}
	if err := container.WriteExtended(&buf, &still, nil); err != nil {
		t.Fatalf("WriteExtended: %v", err)
	}
	return buf.Bytes()
}

// TestEncodeFrameSubImage checks the entry of an animation's frames: a
// sub-image of a canvas, coded without headroom, gives the chunk payloads
// of the Encoder's file of the same pixels at the origin (so its bytes
// are those of v2.1.0, see TestFileIdentity), which decode to the
// sub-image (exactly for lossless, within the codec's tolerance for
// lossy), with and without alpha and ThreadLevel (whose alpha plane is
// then coded on a helper), and are kept at their length. Without -short,
// a larger frame has ThreadLevel also code its VP8 frame as a wavefront
// (1056 macroblocks at method 4) and split its lossless encodes among
// helpers (256K pixels or more), which the test checks start; none starts
// without ThreadLevel.
func TestEncodeFrameSubImage(t *testing.T) {
	checkNoLeak(t)
	defer restoreHooks()
	var onHelper atomic.Bool
	alphaEncode = func(src alphaSource, c *Config, interrupt func() bool, gates alphaGates) ([]byte, error) {
		if onHelperGoroutine() {
			onHelper.Store(true)
		}
		return encodeAlpha(src, c, interrupt, gates)
	}
	for _, g := range []struct {
		canvasW, canvasH int
		rect             image.Rectangle
		budget           string
	}{
		{300, 290, frameRect, "1"},
		{600, 560, image.Rect(13, 7, 541, 519), "8"}, // 528x512
	} {
		if testing.Short() && g.canvasW > 300 {
			continue
		}
		testEncodeFrameSubImage(t, g.canvasW, g.canvasH, g.rect, g.budget, &onHelper)
	}
}

// testEncodeFrameSubImage is TestEncodeFrameSubImage for the rect of a
// canvasW x canvasH canvas, coded with the helper budget.
func testEncodeFrameSubImage(t *testing.T, canvasW, canvasH int, rect image.Rectangle, budget string, onHelper *atomic.Bool) {
	w, h := rect.Dx(), rect.Dy()
	for _, alpha := range []bool{false, true} {
		canvas := frameCanvas(canvasW, canvasH, alpha, 1)
		sub := canvas.SubImage(rect).(*image.NRGBA)
		if sub.Stride == 4*w {
			t.Fatal("the sub-image must have a stride above 4*Dx()")
		}
		// The same pixels, at the origin and without padding.
		at0 := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			copy(at0.Pix[y*at0.Stride:][:4*w], sub.Pix[y*sub.Stride:][:4*w])
		}
		for _, lossless := range []bool{false, true} {
			for _, exact := range []int{0, 1} {
				for _, threads := range []bool{false, true} {
					if testing.Short() && (lossless && threads || !lossless && exact == 1) {
						// ThreadLevel splits lossless encodes from 256K
						// pixels only; TestFileIdentity has lossy with
						// Exact.
						continue
					}
					name := fmt.Sprintf("%dx%d alpha %v lossless %v exact %d threads %v", w, h, alpha, lossless, exact, threads)
					var o *Options
					var err error
					if lossless {
						o, err = NewLosslessEncoderOptions(PresetDefault, 2)
					} else {
						o, err = NewLossyEncoderOptions(PresetDefault, 75)
					}
					if err != nil {
						t.Fatal(err)
					}
					o.Exact, o.ThreadLevel = exact, threads
					c, err := o.GetConfig()
					if err != nil {
						t.Fatal(err)
					}
					onHelper.Store(false)
					var p payload
					var started int64
					withBudget(t, budget, func() {
						before := workers.Started()
						if p, err = encodeFrame(sub, c, nil); err != nil {
							t.Fatalf("%s: encodeFrame: %v", name, err)
						}
						started = workers.Started() - before
					})
					wantHelper := alpha && !lossless && threads
					if got := onHelper.Load(); got != wantHelper {
						t.Fatalf("%s: alpha coded on a helper = %v, want %v", name, got, wantHelper)
					}
					// No helper starts without ThreadLevel, and the
					// lossless encoder gets it: its parallel stages take
					// helpers from 1<<18 pixels, from the budget alone
					// (whatever GOMAXPROCS is).
					switch {
					case !threads && started != 0:
						t.Fatalf("%s: %d helper goroutines started without ThreadLevel", name, started)
					case threads && lossless && w*h >= 1<<18 && started == 0:
						t.Fatalf("%s: no helper goroutine started for a lossless frame of %d pixels with ThreadLevel", name, w*h)
					}
					checkFramePayload(t, name, p, lossless, alpha)

					// The Encoder's file of the same pixels has the same
					// chunk payloads.
					file := encodeBytes(t, at0, o)
					parsed, err := container.Parse(file)
					if err != nil {
						t.Fatalf("%s: container.Parse of the Encoder's file: %v", name, err)
					}
					if !bytes.Equal(parsed.Chunk(), p.image()) || !bytes.Equal(parsed.ALPH, p.alph) {
						t.Fatalf("%s: the frame's payloads (%d+%d bytes) differ from the Encoder's (%d+%d bytes)",
							name, len(p.image()), len(p.alph), len(parsed.Chunk()), len(parsed.ALPH))
					}

					d, err := decoder.NewDecoderBytes(stillOf(t, p, w, h, lossless), &decoder.Options{})
					if err != nil {
						t.Fatalf("%s: NewDecoderBytes: %v", name, err)
					}
					got, err := d.DecodeInto(nil)
					if err != nil {
						t.Fatalf("%s: DecodeInto: %v", name, err)
					}
					checkDecodedFrame(t, name, got, sub, lossless, exact == 1)
				}
			}
		}
	}
}

// checkFramePayload checks the payloads of encodeFrame (see
// framePayloadError).
func checkFramePayload(t *testing.T, name string, p payload, lossless, alpha bool) {
	t.Helper()
	if err := framePayloadError(p, lossless, alpha); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// framePayloadError checks the payloads of encodeFrame: no headroom, the
// chunk's signature, ALPH exactly when a lossy picture has alpha, and the
// spare capacity encodeFrame leaves: for VP8L either exactly one byte (the
// lossless encoder's buffer, kept) or exactly what a copy of the payload
// has (the size class of its length), for VP8 exactly one byte, for ALPH
// none.
func framePayloadError(p payload, lossless, alpha bool) error {
	if p.headroom != 0 {
		return fmt.Errorf("headroom %d, want 0", p.headroom)
	}
	img := p.image()
	if lossless {
		if len(img) < 5 || img[0] != 0x2f {
			return errors.New("the payload does not start with the VP8L signature")
		}
		if got := img[4]&0x10 != 0; got != alpha {
			return fmt.Errorf("VP8L alpha bit %v, want %v", got, alpha)
		}
		if p.alph != nil {
			return errors.New("a lossless frame has an ALPH payload")
		}
		// The lossless encoder leaves at least one spare byte, and
		// encodeFrame keeps its buffer only when it has exactly one: it
		// copies the others, and the copy's capacity is the allocator's
		// rounding of the length, up to 8 KiB above 32 KiB. Any other
		// capacity is a buffer neither kept nor copied, such as a reslice
		// to the length, which keeps the encoder's whole array (sized
		// from an estimate) alive. Only a reslice whose length is a size
		// class looks like a copy here.
		if c, copied := cap(img), cap(slices.Clone(img)); c != len(img)+1 && c != copied {
			return fmt.Errorf("the VP8L payload has capacity %d for %d bytes, neither a copy's (%d) nor one spare byte", c, len(img), copied)
		}
		return nil
	}
	if len(img) < 10 || img[3] != 0x9d || img[4] != 0x01 || img[5] != 0x2a {
		return errors.New("the payload does not start with a VP8 key frame")
	}
	if cap(img) != len(img)+1 {
		return fmt.Errorf("the VP8 payload has capacity %d for %d bytes, want one spare byte", cap(img), len(img))
	}
	if (p.alph != nil) != alpha {
		return fmt.Errorf("ALPH payload %v, want %v", p.alph != nil, alpha)
	}
	if cap(p.alph) != len(p.alph) {
		return fmt.Errorf("the ALPH payload has capacity %d for %d bytes", cap(p.alph), len(p.alph))
	}
	return nil
}

// TestFramePayloadCapacity checks the capacities framePayloadError allows
// a VP8L frame payload, which the tests of row 4.3 apply to frames of
// every size: a payload trimmed as encodeFrame trims it, or kept with one
// spare byte, passes at every length, including those where the allocator
// rounds up by more than an eighth (just above a size class, and above
// 32 KiB, where it rounds to 8 KiB); the untrimmed buffer of the lossless
// encoder fails, and so does a buffer neither kept nor copied: resliced to
// its length, or kept with two spare bytes.
func TestFramePayloadCapacity(t *testing.T) {
	vp8l := func(n, c int) payload {
		b := make([]byte, n, c)
		b[0], b[4] = 0x2f, 0
		return payload{buf: b}
	}
	lengths := []int{
		5, 4096, 21843, 24577, 28673, 32768, 32769, 33000, 35076, 36000,
		40961, 43281, 50000, 57400, 59096, 65537, 1 << 20,
	}
	for n := 5; n < 70000; n += 997 {
		lengths = append(lengths, n)
	}
	for _, n := range lengths {
		// encodeFrame's trim, and the buffer it keeps.
		if err := framePayloadError(payload{buf: slices.Clone(vp8l(n, 2*n).buf)}, true, false); err != nil {
			t.Errorf("trimmed to %d bytes: %v", n, err)
		}
		if err := framePayloadError(vp8l(n, n+1), true, false); err != nil {
			t.Errorf("%d bytes with one spare: %v", n, err)
		}
		// The encoder's buffer, sized from an estimate.
		trimmed := cap(slices.Clone(vp8l(n, n).buf))
		if err := framePayloadError(vp8l(n, max(trimmed, n+1)+1), true, false); err == nil {
			t.Errorf("%d bytes, capacity %d: no error", n, max(trimmed, n+1)+1)
		}
		// Neither kept nor copied: resliced to the length (whatever
		// array it keeps alive), or kept with two spare bytes. Unless a
		// copy would have the same capacity.
		for _, c := range []int{n, n + 2} {
			if c == trimmed {
				continue
			}
			if err := framePayloadError(vp8l(n, c), true, false); err == nil {
				t.Errorf("%d bytes, capacity %d (a copy's is %d): no error", n, c, trimmed)
			}
		}
	}

	// A frame whose trimmed payload keeps more than an eighth of its
	// length: the 180x150 rectangle at the origin of frameCanvas(300, 290,
	// false, 1), 21843 bytes in a buffer of 32768, trimmed to 24576.
	o, err := NewLosslessEncoderOptions(PresetDefault, 2)
	if err != nil {
		t.Fatal(err)
	}
	c, err := o.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	sub := frameCanvas(300, 290, false, 1).SubImage(image.Rect(0, 0, 180, 150)).(*image.NRGBA)
	p, err := encodeFrame(sub, c, nil)
	if err != nil {
		t.Fatalf("encodeFrame: %v", err)
	}
	checkFramePayload(t, "180x150 frame", p, true, false)
	// The same payload before the trim.
	raw, err := encodePayload(&payloadSource{img: sub, bounds: sub.Rect}, c, nil, 0)
	if err != nil {
		t.Fatalf("encodePayload: %v", err)
	}
	t.Logf("180x150 frame: %d bytes, capacity %d, %d trimmed", len(raw.buf), cap(raw.buf), cap(p.buf))
	if err := framePayloadError(raw, true, false); err == nil {
		t.Errorf("180x150 frame: no error before the trim (%d bytes, capacity %d)", len(raw.buf), cap(raw.buf))
	}
	// The same buffer resliced to its length instead of copied.
	resliced := raw
	resliced.buf = raw.buf[:len(raw.buf):len(raw.buf)]
	if err := framePayloadError(resliced, true, false); err == nil {
		t.Errorf("180x150 frame: no error for the buffer resliced to its %d bytes", len(raw.buf))
	}
}

// checkDecodedFrame compares the decoded frame got with the source want:
// exactly for lossless (but for the colors of transparent pixels, unless
// exact), the alpha exactly and the colors at a PSNR of at least 28 dB
// (over the pixels that are not transparent) for lossy. (The frames of
// the tests come out at 30 to 39 dB, one read with the stride of a
// picture of its own width at 13 dB.)
func checkDecodedFrame(t *testing.T, name string, got, want *image.NRGBA, lossless, exact bool) {
	t.Helper()
	w, h := want.Rect.Dx(), want.Rect.Dy()
	if got.Rect.Dx() != w || got.Rect.Dy() != h {
		t.Fatalf("%s: decoded %v, want %dx%d", name, got.Rect, w, h)
	}
	var sse, n float64
	for y := range h {
		g := got.Pix[got.PixOffset(got.Rect.Min.X, got.Rect.Min.Y+y):][:4*w]
		s := want.Pix[want.PixOffset(want.Rect.Min.X, want.Rect.Min.Y+y):][:4*w]
		for x := 0; x < 4*w; x += 4 {
			wp, gp := [4]byte(s[x:x+4]), [4]byte(g[x:x+4])
			if !exact && wp[3] == 0 {
				// The encoders may change the colors of transparent
				// pixels.
				wp, gp = [4]byte{}, [4]byte{3: gp[3]}
			}
			if lossless {
				if gp != wp {
					t.Fatalf("%s: pixel (%d, %d) = %v, want %v", name, x/4, y, gp, wp)
				}
				continue
			}
			if gp[3] != wp[3] {
				t.Fatalf("%s: alpha at (%d, %d) = %d, want %d", name, x/4, y, gp[3], wp[3])
			}
			if wp[3] == 0 {
				continue
			}
			for c := range 3 {
				d := float64(gp[c]) - float64(wp[c])
				sse += d * d
			}
			n += 3
		}
	}
	if lossless {
		return
	}
	if psnr := 10 * math.Log10(255*255*n/max(sse, 1)); psnr < 28 {
		t.Fatalf("%s: PSNR %.2f dB, want at least 28", name, psnr)
	}
}

// TestEncodeFrameErrors checks that encodeFrame reports a picture of no
// valid size, and the errors of the encoders.
func TestEncodeFrameErrors(t *testing.T) {
	defer restoreHooks()
	oo := lossyLossless(t)
	c, err := oo[1].GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []image.Rectangle{image.Rect(0, 0, 0, 4), image.Rect(0, 0, 16384, 1)} {
		if _, err := encodeFrame(&image.NRGBA{Rect: r}, c, nil); err == nil {
			t.Fatalf("%v: encodeFrame succeeded", r)
		}
	}
	img := frameCanvas(20, 10, true, 2)
	if _, err := encodeFrame(img, c, func() bool { return true }); !errors.Is(err, vp8lenc.ErrInterrupted) {
		t.Fatalf("lossless, interrupted: %v, want %v", err, vp8lenc.ErrInterrupted)
	}
	if c, err = oo[0].GetConfig(); err != nil {
		t.Fatal(err)
	}
	errVP8 := errors.New("vp8 failure")
	vp8Encode = func(*vp8enc.Picture, *vp8enc.Config, int) ([]byte, error) { return nil, errVP8 }
	if _, err := encodeFrame(img, c, nil); !errors.Is(err, errVP8) {
		t.Fatalf("lossy: %v, want %v", err, errVP8)
	}
}

// TestEncodeFrameNoLateRead checks that encodeFrame, and so encodePayload,
// reads its picture only until it returns (an animation's AddFrame lets
// the caller reuse the frame once it has returned), when the alpha plane
// is coded on a helper goroutine (ThreadLevel): on success, on a failure
// or a panic of the VP8 frame, on cancellation (while the frame is coded,
// or once it is, when the helper must see the caller's interrupt itself)
// and on a panic of the helper. The helper reads the whole picture again
// some time after it has been told to stop, and records whether
// encodeFrame has returned by then; right after it returns, the test
// overwrites the canvas, which the race detector reports if the helper is
// still reading it.
func TestEncodeFrameNoLateRead(t *testing.T) {
	checkNoLeak(t)
	defer restoreHooks()
	errVP8 := errors.New("vp8 failure")
	o, err := NewLossyEncoderOptions(PresetDefault, 75)
	if err != nil {
		t.Fatal(err)
	}
	o.ThreadLevel = true
	c, err := o.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		// vp8 codes the frame once the alpha helper has started.
		vp8         func(pic *vp8enc.Picture, cfg *vp8enc.Config, headroom int, cancel *atomic.Bool) ([]byte, error)
		alphaPanics bool
		// mustStop: the helper must be told to stop before encodeFrame
		// returns (it waits 10 s for that, not 200 ms).
		mustStop bool
		check    func(err error, recovered any) error
	}{
		{
			name: "success",
			vp8: func(pic *vp8enc.Picture, cfg *vp8enc.Config, headroom int, _ *atomic.Bool) ([]byte, error) {
				return vp8enc.EncodeWithHeadroom(pic, cfg, headroom)
			},
			check: func(err error, v any) error {
				if err != nil || v != nil {
					return fmt.Errorf("error %v, panic %v, want neither", err, v)
				}
				return nil
			},
		},
		{
			name: "vp8 error",
			vp8: func(*vp8enc.Picture, *vp8enc.Config, int, *atomic.Bool) ([]byte, error) {
				return nil, errVP8
			},
			check: func(err error, v any) error {
				if !errors.Is(err, errVP8) || v != nil {
					return fmt.Errorf("error %v, panic %v, want %v", err, v, errVP8)
				}
				return nil
			},
		},
		{
			name: "canceled",
			vp8: func(pic *vp8enc.Picture, cfg *vp8enc.Config, headroom int, cancel *atomic.Bool) ([]byte, error) {
				cancel.Store(true)
				return vp8enc.EncodeWithHeadroom(pic, cfg, headroom)
			},
			check: func(err error, v any) error {
				if !interrupted(err) || v != nil {
					return fmt.Errorf("error %v, panic %v, want an interruption", err, v)
				}
				return nil
			},
		},
		{
			// The frame is coded when the encode is canceled: only the
			// caller's interrupt, polled by the helper, can stop the
			// alpha plane before it is coded in full.
			name: "canceled after the frame",
			vp8: func(pic *vp8enc.Picture, cfg *vp8enc.Config, headroom int, cancel *atomic.Bool) ([]byte, error) {
				b, err := vp8enc.EncodeWithHeadroom(pic, cfg, headroom)
				cancel.Store(true)
				return b, err
			},
			mustStop: true,
			check: func(err error, v any) error {
				if !interrupted(err) || v != nil {
					return fmt.Errorf("error %v, panic %v, want an interruption", err, v)
				}
				return nil
			},
		},
		{
			name: "vp8 panic",
			vp8: func(*vp8enc.Picture, *vp8enc.Config, int, *atomic.Bool) ([]byte, error) {
				panic("vp8 boom")
			},
			check: func(err error, v any) error {
				if v != "vp8 boom" {
					return fmt.Errorf("error %v, panic %v, want the panic of the frame", err, v)
				}
				return nil
			},
		},
		{
			name: "helper panic",
			vp8: func(pic *vp8enc.Picture, cfg *vp8enc.Config, headroom int, _ *atomic.Bool) ([]byte, error) {
				return vp8enc.EncodeWithHeadroom(pic, cfg, headroom)
			},
			alphaPanics: true,
			check: func(err error, v any) error {
				if pe, ok := v.(*workers.PanicError); !ok || !strings.HasPrefix(fmt.Sprint(pe.Value), "alpha boom") {
					return fmt.Errorf("error %v, panic %v (%T), want the helper's panic re-raised", err, v, v)
				}
				return nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canvas := frameCanvas(300, 290, true, 3)
			sub := canvas.SubImage(frameRect).(*image.NRGBA)
			var cancel, returned, late, told atomic.Bool
			started, helperDone := make(chan struct{}), make(chan struct{})
			alphaEncode = func(src alphaSource, c *Config, interrupt func() bool, gates alphaGates) (b []byte, err error) {
				defer close(helperDone)
				if !onHelperGoroutine() {
					t.Error("the alpha plane is not coded on a helper")
				}
				close(started)
				if tc.name == "success" || tc.alphaPanics {
					b, err = encodeAlpha(src, c, interrupt, gates)
				} else {
					// Until told to stop, or for 200 ms (10 s if it must
					// be told) if encodeFrame returns without telling it.
					wait := 200 * time.Millisecond
					if tc.mustStop {
						wait = 10 * time.Second
					}
					for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
						if interrupt() {
							told.Store(true)
							break
						}
					}
					err = errAlphaInterrupted
				}
				// encodeFrame has had the time to return and the test to
				// overwrite the canvas, if encodeFrame does not wait for
				// the helper: nothing synchronizes the read below with
				// those writes then.
				time.Sleep(20 * time.Millisecond)
				sum := 0
				for _, v := range src.img.Pix {
					sum += int(v)
				}
				if returned.Load() {
					late.Store(true)
				}
				if tc.alphaPanics {
					panic(fmt.Sprintf("alpha boom %d", sum))
				}
				return b, err
			}
			vp8Encode = func(pic *vp8enc.Picture, cfg *vp8enc.Config, headroom int) ([]byte, error) {
				<-started
				return tc.vp8(pic, cfg, headroom, &cancel)
			}
			var (
				err error
				v   any
			)
			withBudget(t, "1", func() {
				func() {
					defer func() {
						v = recover()
						returned.Store(true)
						// Change the frame's alpha samples, one pixel in
						// 16: a race with a reader left behind. (The race
						// detector misses some races with a loop over
						// the whole canvas.)
						for y := frameRect.Min.Y; y < frameRect.Max.Y; y++ {
							for x := frameRect.Min.X; x < frameRect.Max.X; x += 16 {
								canvas.Pix[canvas.PixOffset(x, y)+3] ^= 0xa5
							}
						}
					}()
					_, err = encodeFrame(sub, c, func() bool { return cancel.Load() })
				}()
			})
			if e := tc.check(err, v); e != nil {
				t.Fatal(e)
			}
			if n := workers.InUse(); n != 0 {
				t.Fatalf("workers.InUse() = %d after encodeFrame returned, want 0", n)
			}
			if tc.mustStop && !told.Load() {
				t.Fatal("the alpha helper was not told to stop: it does not poll the caller's interrupt")
			}
			select {
			case <-helperDone:
			case <-time.After(10 * time.Second):
				t.Fatal("the alpha helper did not return")
			}
			if late.Load() {
				t.Fatal("the alpha helper read the picture after encodeFrame returned")
			}
		})
	}
}

// TestEncodeContextCancelAfterFrame is the "canceled after the frame" case
// of TestEncodeFrameNoLateRead for the Encoder: once the VP8 frame of a
// lossy picture with alpha is coded, the alpha plane coded on a helper
// (ThreadLevel) is all that is left, and only the context, which the
// helper polls, can stop it. EncodeContext must then return
// context.Canceled without waiting for the whole plane, write nothing and
// leave no helper behind.
func TestEncodeContextCancelAfterFrame(t *testing.T) {
	checkNoLeak(t)
	defer restoreHooks()
	e := lossyAlphaEncoder(t, true)
	defer e.Release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	var told atomic.Bool
	alphaEncode = func(_ alphaSource, _ *Config, interrupt func() bool, _ alphaGates) ([]byte, error) {
		if !onHelperGoroutine() {
			t.Error("the alpha plane is not coded on a helper")
		}
		close(started)
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if interrupt() {
				told.Store(true)
				break
			}
		}
		return nil, errAlphaInterrupted
	}
	vp8Encode = func(pic *vp8enc.Picture, cfg *vp8enc.Config, headroom int) ([]byte, error) {
		<-started
		b, err := vp8enc.EncodeWithHeadroom(pic, cfg, headroom)
		cancel()
		return b, err
	}
	var cw countWriter
	withBudget(t, "1", func() {
		if err := e.EncodeContext(ctx, &cw); err != context.Canceled {
			t.Fatalf("EncodeContext = %v, want exactly %v", err, context.Canceled)
		}
	})
	if !told.Load() {
		t.Fatal("the alpha helper was not told to stop: it does not poll the context")
	}
	if cw.calls != 0 {
		t.Fatalf("%d Write calls, want 0", cw.calls)
	}
	if n := workers.InUse(); n != 0 {
		t.Fatalf("workers.InUse() = %d after EncodeContext returned, want 0", n)
	}
}

// TestStaticLosslessHelpers checks that the Encoder passes ThreadLevel to
// the lossless encoder, whose parallel stages take helpers from 1<<18
// pixels: the lossless cases of staticSplitCases (an *image.NRGBA in place
// and a one-shot encode) start helper goroutines with it, given a budget,
// and none without. The identity tests cannot tell: the helpers do not
// change the bytes. The budget is set explicitly: the lossless stages take
// their helpers from it alone, whatever GOMAXPROCS is (1 on wasm).
func TestStaticLosslessHelpers(t *testing.T) {
	if testing.Short() {
		t.Skip("lossless encodes of 520x512 pictures")
	}
	checkNoLeak(t)
	n := 0
	for _, c := range staticSplitCases(t) {
		if !c.o.Lossless {
			continue
		}
		n++
		for _, threads := range []bool{false, true} {
			o := *c.o
			o.ThreadLevel = threads
			var started int64
			withBudget(t, "8", func() {
				e, err := NewEncoder(c.src, &o)
				if err != nil {
					t.Fatalf("%s: NewEncoder: %v", c.name, err)
				}
				defer e.Release()
				before := workers.Started()
				if err := e.Encode(io.Discard); err != nil {
					t.Fatalf("%s: Encode: %v", c.name, err)
				}
				started = workers.Started() - before
			})
			t.Logf("%s, ThreadLevel %v: %d helper goroutines", c.name, threads, started)
			if threads && started == 0 {
				t.Errorf("%s: no helper goroutine started with ThreadLevel", c.name)
			} else if !threads && started != 0 {
				t.Errorf("%s: %d helper goroutines started without ThreadLevel", c.name, started)
			}
		}
	}
	if n != 2 {
		t.Fatalf("%d lossless split cases, want 2", n)
	}
}
