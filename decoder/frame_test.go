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
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/internal/vp8l"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// anmfFragments returns the fragment of each ANMF frame of an animated
// file as libwebp 1.6.0's demuxer hands it to WebPDecode
// (iter.fragment): from the frame's first ALPH chunk, if any, to the end
// of its image chunk with the padding byte (StoreFrame and
// GetFramePayload, src/demux/demux.c:213-292, 812-834), cut with a full
// slice expression. A frame without an image chunk, or with ALPH before
// VP8L, which the demuxer rejects, gets a nil fragment. Only the chunk
// sizes needed to find the fragments are checked: the file should be one
// the demuxer accepts.
func anmfFragments(data []byte) ([][]byte, error) {
	var frags [][]byte
	for off := 12; off+8 <= len(data); {
		tag := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4:]))
		end := off + 8 + size
		if end > len(data) {
			return nil, fmt.Errorf("chunk %q at %d: bad size %d", tag, off, size)
		}
		if tag == "ANMF" {
			if size < 16 {
				return nil, fmt.Errorf("ANMF at %d: bad size %d", off, size)
			}
			start, stop := -1, -1
		sub:
			for s := off + 8 + 16; s+8 <= end; {
				n := int(binary.LittleEndian.Uint32(data[s+4:]))
				padded := min(8+n+n&1, len(data)-s)
				switch string(data[s : s+4]) {
				case "ALPH":
					if start >= 0 {
						break sub
					}
					start = s
				case "VP8L":
					if start >= 0 {
						break sub // ALPH before VP8L: rejected
					}
					fallthrough
				case "VP8 ":
					if start < 0 {
						start = s
					}
					stop = s + padded
					break sub
				default:
					break sub
				}
				s += padded
			}
			var frag []byte
			if stop >= 0 {
				frag = data[start:stop:stop]
			}
			frags = append(frags, frag)
		}
		off = end + size&1
	}
	return frags, nil
}

// decodeFrameNRGBA decodes parsed with decodeFrame into the sink a
// caller builds for a frame: the frame's whole size, premultiplied
// rescaling for VP8L (no Scale here, so it changes nothing).
func decodeFrameNRGBA(parsed *container.Image, c *Config, cl call) (*image.NRGBA, error) {
	sink, result, err := pipeline.NewSink(pipeline.Params{SrcW: parsed.Width, SrcH: parsed.Height, Premultiply: true})
	if err != nil {
		return nil, err
	}
	if err := decodeFrame(parsed, sink, c, cl); err != nil {
		return nil, err
	}
	return result(), nil
}

// TestDecodeFrameAnim decodes the frames of the animated fixtures the way
// the animation decoder will: container.ParseInto of each frame's
// fragment, then decodeFrame into a sink of the frame's size. Each
// fragment has the size libwebp's demuxer reports (manifest.txt) and
// parses to the frame's size; the frame on which libwebp's
// WebPAnimDecoderGetNext fails (and only that one) fails; and a frame
// that libwebp draws on a cleared canvas without blending (a keyframe,
// frame 1 among them), placed at its offset on a transparent canvas, is
// the canvas libwebp returns, byte for byte. Threads and a context that
// can be cancelled change nothing.
func TestDecodeFrameAnim(t *testing.T) {
	configs := []struct {
		name string
		c    Config
		cl   func() (call, func())
	}{
		{"default", Config{}, func() (call, func()) { return call{}, func() {} }},
		{"threads", Config{UseThreads: true}, func() (call, func()) { return call{}, func() {} }},
		{"context", Config{}, func() (call, func()) {
			ctx, cancel := context.WithCancel(context.Background())
			return call{ctx: ctx}, cancel
		}},
	}
	var keyframes, lossless, alpha, opaque, offset, failures int
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame == -1 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(animDir, e.Name))
		if err != nil {
			t.Fatal(err)
		}
		frags, err := anmfFragments(data)
		if err != nil {
			t.Fatalf("%s: %v", e.Name, err)
		}
		if len(frags) != len(e.Frames) {
			t.Fatalf("%s: %d ANMF frames, libwebp demuxes %d", e.Name, len(frags), len(e.Frames))
		}
		key := animKeyFrames(e)
		var parsed container.Image
		for k, f := range e.Frames {
			if e.ErrFrame >= 0 && k > e.ErrFrame {
				break
			}
			frag := frags[k]
			if len(frag) != f.Size {
				t.Fatalf("%s: frame %d: fragment of %d bytes, libwebp's has %d", e.Name, k+1, len(frag), f.Size)
			}
			if err := container.ParseInto(frag, &parsed); err != nil {
				t.Fatalf("%s: frame %d: ParseInto: %v", e.Name, k+1, err)
			}
			if parsed.Width != f.W || parsed.Height != f.H {
				t.Fatalf("%s: frame %d: %dx%d, libwebp's is %dx%d", e.Name, k+1, parsed.Width, parsed.Height, f.W, f.H)
			}
			payload := parsed.VP8
			if payload == nil {
				payload = parsed.VP8L
			}
			if len(payload) == 0 || &payload[len(payload)-1] != &frag[len(frag)-1] || cap(payload) != len(payload) {
				t.Fatalf("%s: frame %d: the bitstream does not end where the fragment does", e.Name, k+1)
			}
			var first *image.NRGBA
			for _, cfg := range configs {
				cl, cancel := cfg.cl()
				img, err := decodeFrameNRGBA(&parsed, &cfg.c, cl)
				cancel()
				if k == e.ErrFrame {
					if err == nil {
						t.Errorf("%s: frame %d (%s): decoded, libwebp fails", e.Name, k+1, cfg.name)
					} else if status.CodeOf(err) == utils.Vp8StatusOk {
						t.Errorf("%s: frame %d (%s): error without a status code: %v", e.Name, k+1, cfg.name, err)
					}
					continue
				}
				if err != nil {
					t.Fatalf("%s: frame %d (%s): %v", e.Name, k+1, cfg.name, err)
				}
				if img.Rect != image.Rect(0, 0, f.W, f.H) {
					t.Fatalf("%s: frame %d (%s): image %v, want %dx%d", e.Name, k+1, cfg.name, img.Rect, f.W, f.H)
				}
				if first == nil {
					first = img
				} else if string(img.Pix) != string(first.Pix) {
					t.Errorf("%s: frame %d: %s gives other pixels than %s", e.Name, k+1, cfg.name, configs[0].name)
				}
			}
			if k == e.ErrFrame {
				failures++
				continue
			}
			if !key[k] {
				continue
			}
			canvas := make([]byte, 4*e.CanvasW*e.CanvasH)
			for y := range f.H {
				copy(canvas[4*((f.Y+y)*e.CanvasW+f.X):], first.Pix[y*first.Stride:][:4*f.W])
			}
			if got := animSHA256(canvas); got != e.Outputs[k].SHA256 {
				t.Errorf("%s: keyframe %d on a cleared canvas: sha256 %s, libwebp's canvas %s", e.Name, k+1, got, e.Outputs[k].SHA256)
			}
			keyframes++
			switch {
			case parsed.VP8L != nil:
				lossless++
			case parsed.ALPH != nil:
				alpha++
			default:
				opaque++
			}
			if f.X > 0 || f.Y > 0 {
				offset++
			}
		}
	}
	t.Logf("checked %d keyframes (%d lossless, %d lossy with alpha, %d lossy opaque, %d at an offset) and %d failures",
		keyframes, lossless, alpha, opaque, offset, failures)
	// The fixtures must keep covering lossless, lossy with and without
	// alpha, frames at an offset and a frame that libwebp cannot decode.
	if keyframes < 20 || lossless == 0 || alpha == 0 || opaque == 0 || offset == 0 || failures < 2 {
		t.Errorf("checked %d keyframes (%d lossless, %d lossy with alpha, %d lossy opaque, %d at an offset) and %d failures",
			keyframes, lossless, alpha, opaque, offset, failures)
	}
}

// TestDecodeFrameCancel checks that decodeFrame stops with the context's
// error on a lossless frame and on a lossy one with alpha.
func TestDecodeFrameCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, name := range []string{"mux_keyframe_dispose.webp", "mux_wide_lossy_full.webp"} {
		data, err := os.ReadFile(filepath.Join(animDir, name))
		if err != nil {
			t.Fatal(err)
		}
		frags, err := anmfFragments(data)
		if err != nil {
			t.Fatal(err)
		}
		var parsed container.Image
		if err := container.ParseInto(frags[0], &parsed); err != nil {
			t.Fatal(err)
		}
		for _, threads := range []bool{false, true} {
			_, err := decodeFrameNRGBA(&parsed, &Config{UseThreads: threads}, call{ctx: ctx})
			if !errors.Is(err, context.Canceled) || status.CodeOf(err) != utils.Vp8StatusUserAbort {
				t.Errorf("%s threads=%v: %v, want the context's error", name, threads, err)
			}
		}
	}
}

// TestParseIntoFragmentAllocs checks that ParseInto parses the fragments
// of the animated fixtures without allocating.
func TestParseIntoFragmentAllocs(t *testing.T) {
	n := 0
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame == -1 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(animDir, e.Name))
		if err != nil {
			t.Fatal(err)
		}
		frags, err := anmfFragments(data)
		if err != nil {
			t.Fatal(err)
		}
		var parsed container.Image
		for k, frag := range frags {
			if a := testing.AllocsPerRun(10, func() {
				if err := container.ParseInto(frag, &parsed); err != nil {
					t.Fatalf("%s: frame %d: %v", e.Name, k+1, err)
				}
			}); a != 0 {
				t.Errorf("%s: frame %d: ParseInto made %v allocations, want 0", e.Name, k+1, a)
			}
			n++
		}
	}
	if n < 50 {
		t.Errorf("only %d fragments", n)
	}
}

// helperSink records the most helper slots in use while rows were
// committed: with UseThreads, the helpers of the lossy and lossless
// decoders commit the rows themselves.
type helperSink struct {
	pipeline.Sink
	most int
}

func (s *helperSink) Commit(y, n int) error {
	s.most = max(s.most, workers.InUse())
	return s.Sink.Commit(y, n)
}

// AcceptPremultiplied forwards pipeline.PremultipliedSink, as ctxSink does.
func (s *helperSink) AcceptPremultiplied() bool {
	p, ok := s.Sink.(pipeline.PremultipliedSink)
	return ok && p.AcceptPremultiplied()
}

// TestDecodeFrameThreads checks that decodeFrame hands UseThreads to the
// codecs: the rows of a lossy picture of more than 1024 macroblocks and
// those of a large lossless one are committed while a helper slot is
// taken with UseThreads, and never without.
//
// The lossless decoder starts its helper at once here
// (vp8l.SetAsyncForTest). Otherwise it times its first 32K pixels and
// starts it only if the rest projects to enough work: for the logo,
// whose first rows take a few microseconds, that depends on the clock
// and the machine (on a Windows runner of GitHub's the helper once did
// not start).
func TestDecodeFrameThreads(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("helpers need GOMAXPROCS >= 2")
	}
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	defer vp8l.SetAsyncForTest()()
	for _, file := range []string{"m4_q75.webp", "webp-logo-lossless.webp"} {
		parsed, err := container.Parse(readFile(t, file))
		if err != nil {
			t.Fatal(err)
		}
		for _, threads := range []bool{false, true} {
			sink, _, err := pipeline.NewSink(pipeline.Params{SrcW: parsed.Width, SrcH: parsed.Height, Premultiply: true})
			if err != nil {
				t.Fatal(err)
			}
			hs := &helperSink{Sink: sink}
			base := workers.InUse()
			if err := decodeFrame(parsed, hs, &Config{UseThreads: threads}, call{}); err != nil {
				t.Fatalf("%s threads=%v: %v", file, threads, err)
			}
			if helped := hs.most > base; helped != threads {
				t.Errorf("%s threads=%v: %d helper slots taken while committing rows, %d before", file, threads, hs.most, base)
			}
		}
	}
}
