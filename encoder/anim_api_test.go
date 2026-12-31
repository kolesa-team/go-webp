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
	"image"
	"image/draw"
	"io"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// apiFrames are the frames of TestAnimationEncoderStates: three NRGBA
// frames of a moving sprite, which no frame merges, and an *image.RGBA
// copy of the second, which AddFrame converts.
type apiFrames struct {
	nrgba []*image.NRGBA
	rgba  *image.RGBA
}

func newAPIFrames() *apiFrames {
	fs := spriteSeqFrames(32, 24, 3, 8, 1, 1, 3, 2)
	rgba := image.NewRGBA(fs[1].Rect)
	copy(rgba.Pix, fs[1].Pix) // opaque: the same pixels
	return &apiFrames{nrgba: fs, rgba: rgba}
}

// apiState is an AnimationEncoder in one of the states of
// TestAnimationEncoderStates, and what is known of it.
type apiState struct {
	e      *AnimationEncoder
	frames int   // frames added (none merge)
	err    error // the sticky error, if failed
	open   bool  // AddFrame may add frames (no Encode past its checks)
}

// apiStateNames lists the states in the order of the table.
var apiStateNames = []string{"fresh", "framed", "failed codec", "failed cancel", "failed still", "encoded", "released"}

var errBoom = errors.New("boom")

// makeAPIState returns a new encoder in state name.
func makeAPIState(t *testing.T, fs *apiFrames, o *Options, name string) *apiState {
	t.Helper()
	e, err := NewAnimationEncoder(32, 24, o, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Release)
	s := &apiState{e: e, open: true}
	add := func(img image.Image) {
		t.Helper()
		if err := e.AddFrame(img, 50*time.Millisecond); err != nil {
			t.Fatalf("%s: AddFrame: %v", name, err)
		}
		s.frames++
	}
	switch name {
	case "fresh":
	case "framed":
		add(fs.nrgba[0])
	case "failed codec":
		add(fs.nrgba[0])
		defer func(f func(*image.NRGBA, *Config, func() bool) (payload, error)) { animEncodeFrame = f }(animEncodeFrame)
		animEncodeFrame = func(*image.NRGBA, *Config, func() bool) (payload, error) { return payload{}, errBoom }
		s.err = e.AddFrame(fs.nrgba[1], time.Second)
		if !errors.Is(s.err, errBoom) {
			t.Fatalf("%s: %v", name, s.err)
		}
	case "failed cancel":
		add(fs.nrgba[0])
		// Done at the first poll of the conversion.
		if s.err = e.AddFrameContext(newCountdown(1), fs.rgba, time.Second); s.err != context.Canceled {
			t.Fatalf("%s: %v", name, s.err)
		}
	case "failed still":
		// One frame on part of the canvas: Encode codes the still picture.
		part := image.NewNRGBA(fs.nrgba[0].Rect)
		draw.Draw(part, image.Rect(4, 2, 20, 18), fs.nrgba[0], image.Point{}, draw.Src)
		add(part)
		defer func(f func(*image.NRGBA, *Config, func() bool) (payload, error)) { animEncodeFrame = f }(animEncodeFrame)
		animEncodeFrame = func(*image.NRGBA, *Config, func() bool) (payload, error) { return payload{}, errBoom }
		s.err = e.Encode(io.Discard)
		if !errors.Is(s.err, errBoom) {
			t.Fatalf("%s: %v", name, s.err)
		}
		s.open = false
	case "encoded":
		add(fs.nrgba[0])
		add(fs.nrgba[1])
		if err := e.Encode(io.Discard); err != nil {
			t.Fatal(err)
		}
		s.open = false
	case "released":
		add(fs.nrgba[0])
		e.Release()
	default:
		t.Fatalf("unknown state %s", name)
	}
	return s
}

// apiCall is a call of TestAnimationEncoderStates and the error it
// returns from each state.
type apiCall struct {
	name string
	// do makes the call on s.e and returns its error, and the bytes
	// written to w for the calls that write.
	do func(s *apiState, fs *apiFrames) (error, []byte)
	// next is the state the call leaves, from the state it starts in, and
	// want checks its error.
	next func(from string, s *apiState) string
	want func(t *testing.T, from string, s *apiState, err error)
}

func canceledCtx() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// addNext returns the state that a call that adds a frame or fails
// leaves: next from an open state, the state it starts in otherwise.
func addNext(next string) func(from string, s *apiState) string {
	return func(from string, s *apiState) string {
		switch from {
		case "fresh", "framed":
			return next
		}
		return from
	}
}

// wantSticky checks the error of a call on a failed or released encoder,
// or calls other if the encoder is open or encoded.
func wantSticky(other func(t *testing.T, from string, s *apiState, err error)) func(t *testing.T, from string, s *apiState, err error) {
	return func(t *testing.T, from string, s *apiState, err error) {
		t.Helper()
		switch {
		case from == "released":
			if err != ErrReleased {
				t.Errorf("%v, want ErrReleased", err)
			}
		case s.err != nil:
			if err != s.err {
				t.Errorf("%v, want the sticky %v", err, s.err)
			}
		default:
			other(t, from, s, err)
		}
	}
}

func wantNil(t *testing.T, from string, s *apiState, err error) {
	t.Helper()
	if from == "encoded" {
		if err != errAddAfterEncode {
			t.Errorf("%v, want %v", err, errAddAfterEncode)
		}
		return
	}
	if err != nil {
		t.Errorf("%v, want nil", err)
	}
}

func apiCalls() []apiCall {
	addInvalid := func(img func(fs *apiFrames) image.Image, d time.Duration) func(s *apiState, fs *apiFrames) (error, []byte) {
		return func(s *apiState, fs *apiFrames) (error, []byte) { return s.e.AddFrame(img(fs), d), nil }
	}
	invalid := wantSticky(func(t *testing.T, from string, s *apiState, err error) {
		t.Helper()
		wantInvalidParam(t, "invalid AddFrame", err)
	})
	// encodeOK calls Encode (ctx 0), EncodeContext with a live ctx (1) or
	// with a done one (2).
	encodeOK := func(ctx int) func(s *apiState, fs *apiFrames) (error, []byte) {
		return func(s *apiState, fs *apiFrames) (error, []byte) {
			var buf bytes.Buffer
			var err error
			switch ctx {
			case 0:
				err = s.e.Encode(&buf)
			case 1:
				c, cancel := context.WithCancel(context.Background())
				err = s.e.EncodeContext(c, &buf)
				cancel()
			default:
				err = s.e.EncodeContext(canceledCtx(), &buf)
			}
			return err, buf.Bytes()
		}
	}
	encodeNext := func(from string, s *apiState) string {
		if from == "framed" {
			return "encoded"
		}
		return from
	}
	wantEncode := wantSticky(func(t *testing.T, from string, s *apiState, err error) {
		t.Helper()
		if from == "fresh" {
			wantInvalidParam(t, "Encode before AddFrame", err)
		} else if err != nil {
			t.Errorf("%v, want nil", err)
		}
	})
	return []apiCall{
		{"AddFrame", func(s *apiState, fs *apiFrames) (error, []byte) {
			return s.e.AddFrame(fs.nrgba[s.frames%3], time.Second), nil
		}, addNext("framed"), wantSticky(wantNil)},
		{"AddFrame converted", func(s *apiState, fs *apiFrames) (error, []byte) {
			return s.e.AddFrame(fs.rgba, time.Second), nil
		}, addNext("framed"), wantSticky(wantNil)},
		{"AddFrame nil", addInvalid(func(*apiFrames) image.Image { return nil }, 0), addNext("same"), invalid},
		{"AddFrame size", addInvalid(func(*apiFrames) image.Image { return image.NewNRGBA(image.Rect(0, 0, 32, 23)) }, 0), addNext("same"), invalid},
		{"AddFrame d<0", addInvalid(func(fs *apiFrames) image.Image { return fs.nrgba[0] }, -1), addNext("same"), invalid},
		{"AddFrame d>max", addInvalid(func(fs *apiFrames) image.Image { return fs.nrgba[0] }, (maxFrameDuration+1)*time.Millisecond), addNext("same"), invalid},
		{"AddFrameContext", func(s *apiState, fs *apiFrames) (error, []byte) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			return s.e.AddFrameContext(ctx, fs.nrgba[s.frames%3], time.Second), nil
		}, addNext("framed"), wantSticky(wantNil)},
		{"AddFrameContext done", func(s *apiState, fs *apiFrames) (error, []byte) {
			return s.e.AddFrameContext(canceledCtx(), fs.nrgba[s.frames%3], time.Second), nil
		}, addNext("same"), wantSticky(func(t *testing.T, from string, s *apiState, err error) {
			t.Helper()
			if from == "encoded" {
				wantNil(t, from, s, err)
			} else if err != context.Canceled {
				t.Errorf("%v, want context.Canceled", err)
			}
		})},
		{"AddFrameContext cancelled", func(s *apiState, fs *apiFrames) (error, []byte) {
			return s.e.AddFrameContext(newCountdown(1), fs.rgba, time.Second), nil
		}, addNext("failed cancel"), wantSticky(func(t *testing.T, from string, s *apiState, err error) {
			t.Helper()
			if from == "encoded" {
				wantNil(t, from, s, err)
			} else if err != context.Canceled {
				t.Errorf("%v, want context.Canceled", err)
			}
		})},
		{"Encode", encodeOK(0), encodeNext, wantEncode},
		{"Encode failed Write", func(s *apiState, fs *apiFrames) (error, []byte) {
			return s.e.Encode(errWriter{}), nil
		}, encodeNext, wantSticky(func(t *testing.T, from string, s *apiState, err error) {
			t.Helper()
			if from == "fresh" {
				wantInvalidParam(t, "Encode before AddFrame", err)
			} else if !errors.Is(err, errWrite) {
				t.Errorf("%v, want the writer's error", err)
			}
		})},
		{"EncodeContext", encodeOK(1), encodeNext, wantEncode},
		{"EncodeContext done", encodeOK(2), func(from string, s *apiState) string { return from }, wantSticky(func(t *testing.T, from string, s *apiState, err error) {
			t.Helper()
			if from == "fresh" {
				wantInvalidParam(t, "EncodeContext before AddFrame", err)
			} else if err != context.Canceled {
				t.Errorf("%v, want context.Canceled", err)
			}
		})},
		{"Size", func(s *apiState, fs *apiFrames) (error, []byte) { s.e.Size(); return nil, nil }, func(from string, s *apiState) string { return from }, func(*testing.T, string, *apiState, error) {}},
		{"Release", func(s *apiState, fs *apiFrames) (error, []byte) { s.e.Release(); return nil, nil }, func(string, *apiState) string { return "released" }, func(*testing.T, string, *apiState, error) {}},
	}
}

// TestAnimationEncoderStates makes every call of the API in every state
// of an AnimationEncoder (fresh; with frames; failed by a codec error, by
// a cancellation of AddFrameContext during its work or by the codec error
// of Encode's still picture; after Encode; after Release) and checks the
// error it returns and the state it leaves, by probing that state (see
// probeAPIState): invalid arguments and calls out of order change
// nothing; a codec error and a cancellation after the work started are
// sticky; a cancellation before any work, a cancelled EncodeContext and a
// failed Write are not; Encode makes the frames final; after Release
// every call returns ErrReleased and Size 0. Release on a nil
// *AnimationEncoder does nothing.
func TestAnimationEncoderStates(t *testing.T) {
	fs := newAPIFrames()
	for _, lossless := range []bool{false, true} {
		o, _ := NewLossyEncoderOptions(PresetDefault, 75)
		if lossless {
			o, _ = NewLosslessEncoderOptions(PresetDefault, 1)
		}
		for _, from := range apiStateNames {
			for _, c := range apiCalls() {
				t.Run(from+"/"+c.name, func(t *testing.T) {
					s := makeAPIState(t, fs, o, from)
					size := s.e.Size()
					err, written := c.do(s, fs)
					c.want(t, from, s, err)
					if err != nil && len(written) != 0 {
						t.Errorf("%d bytes written by a call that failed", len(written))
					}
					next := c.next(from, s)
					switch next {
					case "same":
						next = from
					case "framed":
						if from == "fresh" || from == "framed" {
							s.frames++
						}
					case "failed cancel":
						if from == "fresh" || from == "framed" {
							s.err = err // failed by this call
						}
					}
					if from == "encoded" && next == "encoded" && err == nil && len(written) > 0 {
						// Encode again: the same bytes as the first.
						if want := cloneFile(t, s.e); !bytes.Equal(written, want) {
							t.Error("another Encode wrote other bytes")
						}
					}
					if next == "encoded" && from == "framed" && err == nil {
						if got := int64(len(written)); s.frames > 1 && got != size {
							t.Errorf("Encode wrote %d bytes, Size was %d", got, size)
						}
					}
					probeAPIState(t, fs, s, next, size, from)
				})
			}
		}
	}
	(*AnimationEncoder)(nil).Release()
}

// probeAPIState checks that s.e is in state name, then leaves it
// released. before is Size before the call that led to it, from the
// state the call started in.
func probeAPIState(t *testing.T, fs *apiFrames, s *apiState, name string, before int64, from string) {
	t.Helper()
	e := s.e
	size := e.Size()
	switch name {
	case "released":
		if size != 0 {
			t.Errorf("released: Size %d", size)
		}
		img := fs.nrgba[0]
		for i, err := range []error{
			e.AddFrame(img, 0), e.AddFrame(nil, -1), e.AddFrameContext(canceledCtx(), img, 0),
			e.Encode(io.Discard), e.EncodeContext(canceledCtx(), io.Discard),
		} {
			if err != ErrReleased {
				t.Errorf("released: call %d: %v, want ErrReleased", i, err)
			}
		}
		e.Release()
		if e.Size() != 0 {
			t.Error("Size after a second Release")
		}
		return
	case "fresh":
		if want := int64(container.AnimationHeaderSize(nil)) + 8; size != want || want != 44 {
			t.Errorf("fresh: Size %d, want %d", size, want)
		}
		wantInvalidParam(t, "fresh: Encode", e.Encode(io.Discard))
		if err := e.AddFrame(fs.nrgba[0], 0); err != nil {
			t.Errorf("fresh: AddFrame: %v", err)
		}
	case "framed":
		if s.frames < 1 || size <= 44 || from == "framed" && size < before {
			t.Errorf("framed (%d frames): Size %d, before %d", s.frames, size, before)
		}
		// Open: a frame that changes everything is kept and grows the file.
		inv := image.NewNRGBA(fs.nrgba[0].Rect)
		for i := range inv.Pix {
			inv.Pix[i] = ^fs.nrgba[s.frames%3].Pix[i] | 3
		}
		if err := e.AddFrame(inv, time.Millisecond); err != nil {
			t.Errorf("framed: AddFrame: %v", err)
		}
		if e.Size() <= size {
			t.Errorf("framed: Size %d after a kept frame, %d before", e.Size(), size)
		}
		size = e.Size()
		file := cloneFile(t, e)
		if int64(len(file)) != size {
			t.Errorf("framed: Encode wrote %d bytes, Size %d", len(file), size)
		}
		if err := e.AddFrame(fs.nrgba[0], 0); err != errAddAfterEncode {
			t.Errorf("framed: AddFrame after Encode: %v", err)
		}
	case "failed codec", "failed cancel", "failed still":
		if size != before {
			t.Errorf("%s: Size %d, %d before the call", name, size, before)
		}
		for i, err := range []error{
			e.AddFrame(fs.nrgba[0], 0), e.AddFrame(nil, -1), e.AddFrameContext(canceledCtx(), fs.nrgba[0], 0),
			e.Encode(io.Discard), e.EncodeContext(canceledCtx(), io.Discard), e.Encode(errWriter{}),
		} {
			if err != s.err || err == nil {
				t.Errorf("%s: call %d: %v, want the sticky %v", name, i, err, s.err)
			}
		}
		if e.Size() != size {
			t.Errorf("%s: Size changed by the calls", name)
		}
	case "encoded":
		if from == "encoded" && size != before {
			t.Errorf("encoded: Size %d, %d before", size, before)
		}
		file := cloneFile(t, e)
		if s.frames > 1 && int64(len(file)) != size {
			t.Errorf("encoded: Encode wrote %d bytes, Size %d", len(file), size)
		}
		if err := e.AddFrame(fs.nrgba[0], 0); err != errAddAfterEncode {
			t.Errorf("encoded: AddFrame: %v", err)
		}
		if err := e.EncodeContext(canceledCtx(), io.Discard); err != context.Canceled {
			t.Errorf("encoded: EncodeContext done: %v", err)
		}
		if again := cloneFile(t, e); !bytes.Equal(again, file) || e.Size() != size {
			t.Error("encoded: other bytes or Size from another Encode")
		}
	default:
		t.Fatalf("unknown state %s", name)
	}
	e.Release()
	if e.Size() != 0 {
		t.Errorf("%s: Size after Release", name)
	}
}

// TestAnimationEncoderSize checks Size against the files: it starts at the
// headers (and the metadata), grows by the frame chunk of every kept frame
// and filler and not on a merge, never shrinks, equals the length of the
// file Encode writes for an animation, and is the animation's size, not
// the still picture's, when the frames reduce to one.
func TestAnimationEncoderSize(t *testing.T) {
	meta := &utils.Metadata{ICCProfile: []byte("icc"), EXIF: []byte("exif!"), XMP: []byte("<x/>")}
	fs := spriteSeqFrames(32, 24, 4, 8, 1, 1, 3, 2)
	for _, lossless := range []bool{false, true} {
		for _, withMeta := range []bool{false, true} {
			o, _ := NewLossyEncoderOptions(PresetDefault, 75)
			if lossless {
				o, _ = NewLosslessEncoderOptions(PresetDefault, 1)
			}
			var m *utils.Metadata
			if withMeta {
				o.Metadata, m = meta, meta
			}
			e, err := NewAnimationEncoder(32, 24, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := int64(container.AnimationHeaderSize(m)) + 8
			if e.Size() != want {
				t.Errorf("lossless=%v meta=%v: fresh Size %d, want %d", lossless, withMeta, e.Size(), want)
			}
			// The second frame merges past the longest duration (a
			// filler), the third merges into the filler.
			durs := []time.Duration{time.Second, 16777000 * time.Millisecond, time.Millisecond, 0, 40 * time.Millisecond}
			imgs := []*image.NRGBA{fs[0], fs[0], fs[0], fs[1], fs[2]}
			for i, img := range imgs {
				n, prev := len(e.frames), e.Size()
				if err := e.AddFrame(img, durs[i]); err != nil {
					t.Fatal(err)
				}
				grown := int64(0)
				for k := n; k < len(e.frames); k++ {
					grown += int64(container.AnimFrameChunkSize(&e.frames[k]))
				}
				if e.Size() != prev+grown || len(e.frames) == n && e.Size() != prev {
					t.Errorf("lossless=%v meta=%v: AddFrame %d: Size %d, was %d, frames %d → %d", lossless, withMeta, i, e.Size(), prev, n, len(e.frames))
				}
				checkAnimSize(t, e)
			}
			if len(e.frames) != 4 || !e.frames[1].Blend || e.frames[1].Duration != 16777001 {
				t.Fatalf("lossless=%v: %d frames, want 4 with a filler", lossless, len(e.frames))
			}
			size := e.Size()
			file := cloneFile(t, e)
			if int64(len(file)) != size {
				t.Errorf("lossless=%v meta=%v: %d bytes written, Size %d", lossless, withMeta, len(file), size)
			}
			e.Release()

			// One frame: Size is that of the animation, Encode writes a
			// still picture.
			e, _ = NewAnimationEncoder(32, 24, o, nil)
			if err := e.AddFrame(fs[0], time.Second); err != nil {
				t.Fatal(err)
			}
			a := container.Animation{Width: 32, Height: 24, Frames: e.frames}
			n, _ := container.AnimationSize(&a, m)
			still := cloneFile(t, e)
			if e.Size() != int64(n) || isAnimated(t, still) || int64(len(still)) == e.Size() {
				t.Errorf("lossless=%v meta=%v: one frame: Size %d, animation %d, still %d bytes", lossless, withMeta, e.Size(), n, len(still))
			}
			e.Release()
		}
	}
}

// TestAnimationEncoderSizeBudget runs the loop of the transcoding example
// of the README: a service stops once Size reaches its budget. For two
// frames or more, Size after each AddFrame is the file Encode then writes.
// For frames that reduce to one that does not cover the canvas, it is
// not: Encode codes the whole canvas as a still picture, which Size does
// not count, and which is larger here, as the godoc of Size and the README
// warn.
func TestAnimationEncoderSizeBudget(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	in := randomAnim(rng.Uint64(), 40, 30, 20)
	o, _ := NewLossyEncoderOptions(PresetDefault, 75)
	full, _, groups := encodeAnim(t, 40, 30, o, nil, in)
	if len(groups) < 3 {
		t.Fatalf("%d frames kept", len(groups))
	}
	budget := int64(len(full)) * 2 / 3
	e, _ := NewAnimationEncoder(40, 30, o, nil)
	defer e.Release()
	stopped := -1
	for i, img := range in.imgs {
		if err := e.AddFrameContext(context.Background(), img, in.durs[i]); err != nil {
			t.Fatal(err)
		}
		if e.Size() >= budget {
			stopped = i
			break
		}
	}
	if stopped < 0 {
		t.Fatalf("Size never reached %d of %d bytes", budget, len(full))
	}
	var buf bytes.Buffer
	if err := e.EncodeContext(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if len(e.frames) < 2 || int64(buf.Len()) != e.Size() || buf.Len() >= len(full) {
		t.Errorf("stopped at frame %d: %d bytes written, Size %d, %d for all the frames", stopped, buf.Len(), e.Size(), len(full))
	}

	// Three frames that merge into one 16x16 patch on a 512x384 canvas,
	// lossy: the still codes every macroblock of the canvas. (Lossless, a
	// transparent canvas costs next to nothing.)
	patch := in.imgs[0].(*image.NRGBA).SubImage(image.Rect(0, 0, 16, 16))
	canvas := image.NewNRGBA(image.Rect(0, 0, 512, 384))
	draw.Draw(canvas, image.Rect(200, 100, 216, 116), patch, patch.Bounds().Min, draw.Src)
	e, _ = NewAnimationEncoder(512, 384, o, nil)
	defer e.Release()
	for range 3 {
		if err := e.AddFrame(canvas, 100*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	size := e.Size()
	file := cloneFile(t, e)
	if len(e.frames) != 1 || e.frames[0].Width != 16 || e.Size() != size || int64(len(file)) <= size {
		t.Errorf("one frame on part of the canvas: %d frames, Size %d, a still of %d bytes", len(e.frames), size, len(file))
	}
	t.Logf("one frame on part of the canvas: Size %d, a still of %d bytes", size, len(file))
}
