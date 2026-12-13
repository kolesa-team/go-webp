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
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/internal/vp8"
	"github.com/kolesa-team/go-webp/v2/internal/vp8l"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// Tests of animCompositor against the reference model
// (anim_reference_test.go), which the manifest holds to libwebp: on every
// fixture and on random animations, with and without threads, with
// direct decoding and with scratch rows forced, on a new canvas and on
// one lent with stale bytes in it, on the whole canvas and on crops of
// it.

// animComposeCase is an animation and the way to compose it.
type animComposeCase struct {
	data []byte
	// crop is the part of the canvas composed; empty for all of it.
	crop image.Rectangle
	// threads sets Config.UseThreads, scratch animCompositor.forceScratch.
	threads, scratch bool
	// garbage lends the compositor a canvas full of stale bytes.
	garbage bool
}

func (c animComposeCase) String() string {
	return fmt.Sprintf("crop=%v threads=%v scratch=%v garbage=%v", c.crop, c.threads, c.scratch, c.garbage)
}

// checkAnimCompose composes c.data with animCompositor and with the
// reference model side by side and requires the same verdicts and
// canvases: the demuxer rejects the file for both or neither; each canvas
// of the compositor is the crop of the reference's, with the same
// timestamp; the compositor fails on the frame where the reference fails,
// with the same error, or, with a crop, on that frame or later or not at
// all (it decodes nothing outside the crop and below it); after the last
// frame it returns io.EOF, and after an error that error, again. The
// reference decodes without threads whatever c.threads, so that a codec
// whose threaded path differs from its sequential one fails too. It
// returns the number of canvases compared.
func checkAnimCompose(t *testing.T, c animComposeCase) int {
	t.Helper()
	cfg := &Config{UseThreads: c.threads}
	ref, refErr := newRefAnimDecoder(c.data, &Config{})
	dm, err := container.Demux(c.data, nil)
	if (err != nil) != (refErr != nil) || err != nil && err.Error() != refErr.Error() {
		t.Fatalf("%v: Demux error %v, the reference's %v", c, err, refErr)
	}
	if err != nil {
		return 0
	}
	crop := c.crop
	if crop.Empty() {
		crop = image.Rect(0, 0, dm.CanvasWidth, dm.CanvasHeight)
	}
	var reuse *image.NRGBA
	if c.garbage {
		// Larger than the canvas, and not of its shape.
		n := 4*crop.Dx()*crop.Dy() + 4*7
		reuse = &image.NRGBA{Pix: bytes.Repeat([]byte{0xAA, 0x55, 0x01, 0xFE, 0x80, 0x00, 0xFF}, n/7+1)[:n], Stride: 4 * 7, Rect: image.Rect(0, 0, 7, n/28)}
	}
	a := newAnimCompositor(&dm, c.crop, reuse)
	a.forceScratch = c.scratch
	compared := 0
	for k := 0; ; k++ {
		got, end, err := a.next(cfg, call{})
		if !ref.hasMoreFrames() {
			if err != io.EOF || got != nil {
				t.Fatalf("%v: after the last frame: %v, want io.EOF", c, err)
			}
			if _, _, err := a.next(cfg, call{}); err != io.EOF {
				t.Fatalf("%v: next again after io.EOF: %v", c, err)
			}
			return compared
		}
		want, ts, refErr := ref.getNext()
		if refErr != nil {
			if err == nil && c.crop.Empty() {
				t.Fatalf("%v: frame %d composed, the reference fails: %v", c, k, refErr)
			}
			if err != nil && status.CodeOf(err) != status.CodeOf(refErr) {
				t.Fatalf("%v: frame %d fails with %v, the reference with %v", c, k, err, refErr)
			}
			if err != nil {
				if _, _, again := a.next(cfg, call{}); again != err {
					t.Fatalf("%v: next after the error %v: %v", c, err, again)
				}
			}
			return compared
		}
		if err != nil {
			t.Fatalf("%v: frame %d: %v; the reference composes it", c, k, err)
		}
		if got.Rect != image.Rect(0, 0, crop.Dx(), crop.Dy()) || got.Stride != 4*crop.Dx() {
			t.Fatalf("%v: frame %d: canvas %v stride %d, want the crop", c, k, got.Rect, got.Stride)
		}
		if reuse != nil && &got.Pix[0] != &reuse.Pix[0] {
			t.Fatalf("%v: the canvas does not use the memory lent", c)
		}
		if int32(end) != ts {
			t.Fatalf("%v: frame %d ends at %d, the reference's timestamp is %d", c, k, end, ts)
		}
		w4 := dm.CanvasWidth * 4
		for y := 0; y < crop.Dy(); y++ {
			g := got.Pix[y*got.Stride:][:4*crop.Dx()]
			w := want[(crop.Min.Y+y)*w4+4*crop.Min.X:][:4*crop.Dx()]
			if !bytes.Equal(g, w) {
				x := 0
				for g[x] == w[x] {
					x++
				}
				t.Fatalf("%v: frame %d differs from the reference first at (%d, %d) of the crop: %v, want %v", c, k, x/4, y, g[x&^3:x&^3+4], w[x&^3:x&^3+4])
			}
		}
		compared++
	}
}

// animCrops returns crops of a w x h canvas: inside it with odd corners,
// across one edge or corner of it, a single pixel, a row, a column.
func animCrops(w, h int) []image.Rectangle {
	crops := []image.Rectangle{
		image.Rect(w/3, h/4, w/3+(w+1)/2, h/4+(h+1)/2),
		image.Rect(0, 0, (w+1)/2, h),
		image.Rect(w/2, h/3, w, h),
		image.Rect(w-1, h-1, w, h),
		image.Rect(0, h/2, w, h/2+1),
		image.Rect(w/2, 0, w/2+1, h),
	}
	if w > 6 && h > 6 {
		crops = append(crops, image.Rect(1, 3, w-3, h-1))
	}
	return crops
}

// TestAnimComposeFixtures holds animCompositor to the reference model on
// every fixture, threads on and off, scratch forced or not, on a new
// canvas and on a lent one full of stale bytes, for the whole canvas and
// for crops of it.
func TestAnimComposeFixtures(t *testing.T) {
	entries := readAnimManifest(t)
	frames := 0
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(animDir, e.Name))
		if err != nil {
			t.Fatal(err)
		}
		crops := []image.Rectangle{{}}
		if e.ErrFrame != -1 {
			crops = append(crops, animCrops(e.CanvasW, e.CanvasH)...)
		}
		t.Run(e.Name, func(t *testing.T) {
			for _, crop := range crops {
				for i := range 8 {
					c := animComposeCase{data: data, crop: crop, threads: i&1 != 0, scratch: i&2 != 0, garbage: i&4 != 0}
					n := checkAnimCompose(t, c)
					if crop.Empty() && e.ErrFrame != -1 && n != len(e.Outputs) {
						t.Fatalf("%v: %d canvases compared, the manifest has %d", c, n, len(e.Outputs))
					}
					frames += n
				}
			}
		})
	}
	if testing.Verbose() {
		t.Logf("%d canvases compared", frames)
	}
}

// Kinds of the frames of random animations.
const (
	animKindLossy          = iota // VP8 alone: opaque
	animKindLossyAlpha            // ALPH and VP8
	animKindLossless              // VP8L with alpha, RGB kept under alpha 0
	animKindOpaque                // VP8L without alpha
	animKindHintOff               // VP8L with alpha and its alpha hint cleared
	animKindBrokenLossless        // VP8L whose data after the header is noise
	animKindBrokenLossy           // ALPH and VP8 whose partitions are noise
	animKinds
)

// animPoolSizes are the sizes of the frames of random animations.
var animPoolSizes = []image.Point{{1, 1}, {2, 2}, {3, 5}, {7, 4}, {8, 8}, {13, 9}, {16, 16}, {21, 14}, {30, 30}, {33, 17}, {40, 40}, {64, 48}}

// animPool holds the image chunks of a frame of each kind and size,
// pool[kind][size].
var animPool struct {
	once sync.Once
	pool [animKinds][][]byte
	err  error
}

// animPoolChunks returns the frame of the given kind and size (index into
// animPoolSizes), made once.
func animPoolChunks(t testing.TB, kind, size int) []byte {
	t.Helper()
	animPool.once.Do(func() { animPool.err = makeAnimPool() })
	if animPool.err != nil {
		t.Fatal(animPool.err)
	}
	return animPool.pool[kind][size]
}

// makeAnimPool encodes the frames of animPool: random pixels whose alpha
// is 0, 255 or anything, in equal shares (255 everywhere for the opaque
// kinds), with random colors under alpha 0 too.
func makeAnimPool() error {
	r := rand.New(rand.NewPCG(21, 22))
	lossy, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 70)
	if err != nil {
		return err
	}
	lossless, err := encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 1)
	if err != nil {
		return err
	}
	lossless.Exact = 1
	for kind := range animKinds {
		for _, sz := range animPoolSizes {
			img := image.NewNRGBA(image.Rect(0, 0, sz.X, sz.Y))
			for i := range img.Pix {
				img.Pix[i] = byte(r.Uint32())
			}
			opaque := kind == animKindLossy || kind == animKindOpaque
			for i := 3; i < len(img.Pix); i += 4 {
				switch {
				case opaque:
					img.Pix[i] = 255
				case r.IntN(3) == 0:
					img.Pix[i] = 0
				case r.IntN(2) == 0:
					img.Pix[i] = 255
				}
			}
			if !opaque {
				img.Pix[3] = 128 // some alpha, whatever the draw
			}
			o := lossless
			if kind == animKindLossy || kind == animKindLossyAlpha || kind == animKindBrokenLossy {
				o = lossy
			}
			var buf bytes.Buffer
			if err := encodeTo(&buf, img, o); err != nil {
				return err
			}
			chunks := stillImageChunks(buf.Bytes())
			switch kind {
			case animKindHintOff:
				chunks[8+4] &^= 0x10
			case animKindBrokenLossless:
				noise(r, chunks[8+5:])
			case animKindBrokenLossy:
				// The VP8 chunk follows ALPH; its frame header is 10 bytes.
				off := bytes.Index(chunks, []byte("VP8 "))
				noise(r, chunks[off+8+10:])
			}
			animPool.pool[kind] = append(animPool.pool[kind], chunks)
		}
	}
	return nil
}

func noise(r *rand.Rand, b []byte) {
	for i := range b {
		b[i] = byte(r.Uint32())
	}
}

// randomAnimComposeCase makes an animation of up to 8 frames on a canvas
// of up to 64 x 64 pixels, and the way to compose it, from next, which
// returns a number in [0, n): random ANMF fields (offsets, durations,
// dispose and blend, and sometimes a size that disagrees with the
// bitstream's, which libwebp ignores), frames of every kind from the
// pool, sometimes one past the canvas (the demuxer rejects the file);
// the VP8X alpha flag, the ANIM background and loop count; a crop. A
// fuzz target can make next from its input.
//
// Frames cover the canvas more often than chance would have them, and
// some animations hold a chain of keyframes that shows only two frames
// late: a frame that covers the canvas, has alpha, is blended and is
// disposed to the background (not a keyframe: the frame before it is not
// disposed); then a smaller frame disposed to the background, a keyframe
// for following the full frame; then a frame with alpha and blending,
// which libwebp does not blend, as a keyframe for following that one.
func randomAnimComposeCase(t testing.TB, next func(n int) int) animComposeCase {
	t.Helper()
	var w, h int
	if next(2) == 0 {
		sz := animPoolSizes[next(len(animPoolSizes))]
		w, h = sz.X, sz.Y // frames of that size cover the canvas
	} else {
		w, h = 1+next(64), 1+next(64)
	}
	flags := uint32(0x02)
	if next(4) != 0 {
		flags |= 0x10
	}
	anim := []byte{byte(next(256)), byte(next(256)), byte(next(256)), byte(next(256)), byte(next(3)), 0}
	chunks := [][]byte{vp8xChunk(flags, w, h), riffChunk("ANIM", anim)}
	le24 := func(b []byte, v int) []byte { return append(b, byte(v), byte(v>>8), byte(v>>16)) }
	var fits, smaller []int
	cover := -1 // the size of the canvas, if in the pool
	for i, sz := range animPoolSizes {
		switch {
		case sz.X == w && sz.Y == h:
			cover = i
		case sz.X <= w && sz.Y <= h:
			smaller = append(smaller, i)
		}
	}
	fits = append(fits, smaller...)
	if cover >= 0 {
		fits = append(fits, cover)
	}
	n := 1 + next(8)
	chain := -1 // the full frame of the chain of keyframes, if any
	if cover >= 0 && len(smaller) > 0 && n >= 4 && next(4) == 0 {
		chain = 1 + next(n-3)
	}
	for i := range n {
		size := fits[next(len(fits))]
		if cover >= 0 && next(4) == 0 {
			size = cover
		}
		inChain := chain >= 0 && i >= chain-1 && i <= chain+2
		switch {
		case i == chain:
			size = cover
		case i == chain+1 && chain >= 0:
			size = smaller[next(len(smaller))]
		}
		sz := animPoolSizes[size]
		x, y := 2*next((w-sz.X)/2+1), 2*next((h-sz.Y)/2+1)
		if next(32) == 0 && !inChain {
			x = w + w&1 // past the canvas
		}
		fw, fh := sz.X, sz.Y
		if next(8) == 0 && !inChain {
			fw, fh = 1+next(64), 1+next(64)
		}
		dur := []int{0, 1, 100, 0xFFFFFF, next(1000)}[next(5)]
		p := le24(nil, x/2)
		p = le24(p, y/2)
		p = le24(p, fw-1)
		p = le24(p, fh-1)
		p = le24(p, dur)
		var method byte // bit 1: no blend; bit 0: dispose to the background
		if next(4) == 0 {
			method |= 2
		}
		if next(3) == 0 {
			method |= 1
		}
		kind := next(animKindBrokenLossless)
		if next(16) == 0 {
			kind = animKindBrokenLossless + next(2)
		}
		if inChain {
			switch i - chain {
			case -1:
				method &^= 1
			case 0:
				method = 1
				kind = []int{animKindLossyAlpha, animKindLossless}[next(2)]
			case 1:
				method |= 1
			case 2:
				method &^= 2
				kind = []int{animKindLossyAlpha, animKindLossless, animKindHintOff}[next(3)]
			}
		}
		p = append(p, method)
		p = append(p, animPoolChunks(t, kind, size)...)
		chunks = append(chunks, riffChunk("ANMF", p))
	}
	c := animComposeCase{data: riffFile(chunks...)}
	if next(3) == 0 {
		x, y := next(w), next(h)
		c.crop = image.Rect(x, y, x+1+next(w-x), y+1+next(h-y))
	}
	c.threads, c.scratch, c.garbage = next(2) == 1, next(2) == 1, next(2) == 1
	return c
}

// TestAnimComposeKeyChain composes a chain of keyframes that shows two
// frames late (see randomAnimComposeCase) on a 16 x 16 canvas, of
// lossless frames with alpha from the pool: frame 1 (3 x 5, not
// disposed); frame 2 (16 x 16, blended: not a keyframe; disposed to the
// background); frame 3 (8 x 8, disposed to the background: a keyframe,
// as frame 2 covers the canvas); frame 4 (7 x 4 at (8, 12), blended: a
// keyframe, as frame 3 is one). libwebp does not blend frame 4, so the
// canvas is frame 4 decoded alone, at its offset, on transparent black,
// with the colors under its alpha 0 that blending over the transparent
// canvas would clear. The test checks that without a model, and holds
// the compositor to the reference model on it in every mode.
func TestAnimComposeKeyChain(t *testing.T) {
	const w, h = 16, 16
	sizes := map[image.Point]int{}
	for i, sz := range animPoolSizes {
		sizes[sz] = i
	}
	frame := func(w, h int) []byte { return animPoolChunks(t, animKindLossless, sizes[image.Pt(w, h)]) }
	data := animFile(w, h,
		animFrame{0, 0, 3, 5, frame(3, 5)},
		animFrame{0, 0, w, h, frame(w, h)},
		animFrame{0, 0, 8, 8, frame(8, 8)},
		animFrame{8, 12, 7, 4, frame(7, 4)})
	animSetMethod(data, 1, 1)
	animSetMethod(data, 2, 1)
	dm, err := container.Demux(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !dm.Frames[1].HasAlpha || !dm.Frames[1].Blend || !dm.Frames[3].Blend {
		t.Fatal("frame 2 or 4 is not blended, or frame 2 has no alpha")
	}

	d, err := NewDecoderBytes(riffFile(frame(7, 4)), nil)
	if err != nil {
		t.Fatal(err)
	}
	img, err := d.Decode()
	if err != nil {
		t.Fatal(err)
	}
	f4 := img.(*image.NRGBA)
	hidden := 0 // pixels of alpha 0 with a color
	for i := 0; i < len(f4.Pix); i += 4 {
		if f4.Pix[i+3] == 0 && f4.Pix[i]|f4.Pix[i+1]|f4.Pix[i+2] != 0 {
			hidden++
		}
	}
	if hidden == 0 {
		t.Fatal("frame 4 has no color under alpha 0")
	}
	want := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range 4 {
		copy(want.Pix[(12+y)*want.Stride+4*8:], f4.Pix[y*f4.Stride:][:4*7])
	}

	a := newAnimCompositor(&dm, image.Rectangle{}, nil)
	var got *image.NRGBA
	for range 4 {
		if got, _, err = a.next(&Config{}, call{}); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(got.Pix, want.Pix) {
		t.Errorf("frame 4: the canvas is not frame 4 alone on transparent black")
	}
	for i := range 8 {
		checkAnimCompose(t, animComposeCase{data: data, threads: i&1 != 0, scratch: i&2 != 0, garbage: i&4 != 0})
	}
}

// TestAnimComposeRandom holds animCompositor to the reference model on
// random animations (randomAnimComposeCase), and checks that they test
// what they are for (animComposeStats). A failing case is logged with its
// index; with ANIM_COMPOSE_DUMP set to a directory, its file is written
// there too, as random_INDEX.webp.
func TestAnimComposeRandom(t *testing.T) {
	n := 10000
	if testing.Short() {
		n = 2000
	}
	r := rand.New(rand.NewPCG(23, 24))
	next := func(n int) int { return r.IntN(n) }
	var st animComposeStats
	for i := range n {
		c := randomAnimComposeCase(t, next)
		func() {
			// checkAnimCompose ends the test with t.Fatal, which runs
			// this on its way out.
			defer logAnimComposeCase(t, i, c)
			st.add(t, c)
			st.compared += checkAnimCompose(t, c)
		}()
	}
	if testing.Verbose() {
		t.Logf("%+v", st)
	}
	for _, v := range []struct {
		name     string
		got, min int
	}{
		{"rejected files", st.rejected, n / 50},
		{"accepted files", n - st.rejected, n * 3 / 4},
		{"crops", st.cropped, n / 5},
		{"canvases compared", st.compared, 2 * n},
		{"keyframes covering the canvas", st.keyFull, n / 10},
		{"keyframes after a disposed keyframe", st.keyDisposed, n / 10},
		{"frames not blended two frames after a disposed full frame", st.keyChain, n / 40},
		{"blended frames", st.blended, n},
		{"blended frames over a disposed rectangle", st.blendedDisposed, n / 15},
		{"blended frames with the alpha hint off", st.blendedHintOff, n / 10},
		{"lossy frames with alpha blended", st.blendedLossy, n / 5},
		{"lossy frames without alpha after the first", st.opaqueLossy, n / 5},
	} {
		if v.got < v.min {
			t.Errorf("%d cases have %d %s, want at least %d", n, v.got, v.name, v.min)
		}
	}
}

// logAnimComposeCase logs random case i, c, if the test has failed, and
// writes its file into the directory named by ANIM_COMPOSE_DUMP, if set.
func logAnimComposeCase(t *testing.T, i int, c animComposeCase) {
	if !t.Failed() {
		return
	}
	t.Logf("random case %d: %d bytes, %v", i, len(c.data), c)
	if dir := os.Getenv("ANIM_COMPOSE_DUMP"); dir != "" {
		file := filepath.Join(dir, fmt.Sprintf("random_%d.webp", i))
		if err := os.WriteFile(file, c.data, 0o644); err != nil {
			t.Log(err)
			return
		}
		t.Logf("written to %s", file)
	}
}

// animComposeStats counts what random animations exercise: in the files
// the demuxer accepts, the frames that libwebp treats as keyframes for
// covering the canvas or for following a keyframe disposed to the
// background, among the latter those that it would blend otherwise and
// that are keyframes only because the frame before them follows a full
// frame (the chains of randomAnimComposeCase), and the frames it blends,
// over the rectangle of a frame disposed to the background, losslessly
// with the alpha hint cleared, or lossy with ALPH.
type animComposeStats struct {
	rejected, cropped, compared  int
	keyFull, keyDisposed         int
	keyChain                     int
	blended, blendedDisposed     int
	blendedHintOff, blendedLossy int
	opaqueLossy                  int
}

func (st *animComposeStats) add(t *testing.T, c animComposeCase) {
	if !c.crop.Empty() {
		st.cropped++
	}
	dm, err := container.Demux(c.data, nil)
	if err != nil {
		st.rejected++
		return
	}
	full := func(f *container.Frame) bool {
		return int(f.Width) == dm.CanvasWidth && int(f.Height) == dm.CanvasHeight
	}
	rect := func(f *container.Frame) image.Rectangle {
		return image.Rect(int(f.X), int(f.Y), int(f.X+f.Width), int(f.Y+f.Height))
	}
	prevKey := false
	// chain reports that the last frame is a keyframe only for following
	// a full frame, not a keyframe, disposed to the background.
	chain := false
	for i := range dm.Frames {
		f := &dm.Frames[i]
		var parsed container.Image
		if err := container.ParseInto(f.Fragment, &parsed); err != nil {
			t.Fatal(err)
		}
		key, keyChain := i == 0, false
		if !key && (!f.HasAlpha || !f.Blend) && full(f) {
			key = true
			st.keyFull++
		}
		if prev := &dm.Frames[max(i-1, 0)]; !key && i > 0 && prev.DisposeBackground && (full(prev) || prevKey) {
			key = true
			st.keyDisposed++
			keyChain = full(prev) && !prevKey
			if chain && !full(prev) && !rect(f).In(rect(prev)) && f.Blend && (parsed.VP8L != nil || parsed.ALPH != nil) {
				// libwebp does not blend this frame because its last
				// frame is a keyframe for the full one before: a frame
				// it would blend otherwise, two frames after the full
				// frame.
				st.keyChain++
			}
		}
		chain = keyChain
		if i > 0 && parsed.VP8L == nil && parsed.ALPH == nil {
			st.opaqueLossy++
		}
		if !key && f.Blend && (parsed.VP8L != nil || parsed.ALPH != nil) {
			st.blended++
			if prev := &dm.Frames[i-1]; prev.DisposeBackground && rect(prev).Overlaps(rect(f)) {
				st.blendedDisposed++
			}
			if parsed.VP8L != nil && !f.HasAlpha {
				st.blendedHintOff++
			}
			if parsed.ALPH != nil {
				st.blendedLossy++
			}
		}
		prevKey = key
	}
}

// TestAnimComposeThreads holds the compositor with threads on to the
// sequential reference model when the codecs really start their helper
// goroutines, so that CanvasSink.Commit, and the blending in it, runs on
// a helper (and under the race detector with -race). The inputs of the
// other tests are too small for that: the helpers start from 256K pixels
// or two batches of 512 macroblocks. Here the helper budget is raised (it
// is 0 with GOMAXPROCS 1) and the thresholds of one codec at a time are
// lowered: the VP8 pipeline with the conversion on the reconstruction
// helper or on an emit helper, the alpha helper of lossy frames, the
// lossless helper; then all of them. Each run composes an animation of
// lossy frames with and without alpha and lossless ones, blended, some
// over a disposed rectangle, with scratch rows forced or not, on a new
// canvas or a lent one, for the whole canvas and crops of it, and
// requires workers.Started to have grown.
func TestAnimComposeThreads(t *testing.T) {
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	data := animThreadsInput(t)
	dm, err := container.Demux(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	crops := append([]image.Rectangle{{}}, animCrops(dm.CanvasWidth, dm.CanvasHeight)...)
	vp8Recon := func(t *testing.T) { t.Cleanup(vp8.SetThreadsForTest(1, -1)) }
	vp8Emit := func(t *testing.T) { t.Cleanup(vp8.SetThreadsForTest(1, 0)) }
	alphaHelper := func(t *testing.T) { smallBands(t, 4, 64) }
	lossless := func(t *testing.T) { t.Cleanup(vp8l.SetAsyncForTest()) }
	for _, c := range []struct {
		name string
		set  []func(*testing.T)
	}{
		{"vp8 recon", []func(*testing.T){vp8Recon}},
		{"vp8 emit", []func(*testing.T){vp8Emit}},
		{"alpha", []func(*testing.T){alphaHelper}},
		{"vp8l", []func(*testing.T){lossless}},
		{"all", []func(*testing.T){vp8Emit, alphaHelper, lossless}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, set := range c.set {
				set(t)
			}
			before := workers.Started()
			for _, crop := range crops {
				for i := range 4 {
					checkAnimCompose(t, animComposeCase{data: data, crop: crop, threads: true, scratch: i&1 != 0, garbage: i&2 != 0})
				}
			}
			if n := workers.Started() - before; n == 0 {
				t.Error("no helper goroutine started")
			} else if testing.Verbose() {
				t.Logf("%d helper goroutines started", n)
			}
		})
	}
}

// animThreadsInput returns an animation of 5 frames on a 96 x 80 canvas:
// an opaque lossy frame over all of it; frames with alpha, lossy and
// lossless, 64 x 48 and 48 x 40, blended over it, the third one disposed
// to the background.
func animThreadsInput(t testing.TB) []byte {
	r := rand.New(rand.NewPCG(29, 30))
	picture := func(w, h int, opaque bool) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				p := img.Pix[y*img.Stride+4*x:]
				p[0], p[1], p[2] = byte(3*x+y), byte(x*y/16), byte(r.IntN(32)+2*y)
				p[3] = byte((5*x + 3*y) % 300)
				if opaque || x/8%3 == 0 {
					p[3] = 255
				}
			}
		}
		return img
	}
	const w, h = 96, 80
	data := animFile(w, h,
		animFrame{0, 0, w, h, posterFrameChunks(t, picture(w, h, true), false)},
		animFrame{8, 8, 64, 48, posterFrameChunks(t, picture(64, 48, false), false)},
		animFrame{24, 16, 64, 48, posterFrameChunks(t, picture(64, 48, false), true)},
		animFrame{16, 24, 64, 48, posterFrameChunks(t, picture(64, 48, false), false)},
		animFrame{40, 32, 48, 40, posterFrameChunks(t, picture(48, 40, false), true)})
	animSetMethod(data, 2, 1)
	return data
}

// TestAnimComposeErrors checks the errors of the compositor:
// composeAnimation returns the errors of the demuxer, of a frame and of a
// crop outside the canvas, and stops when yield returns false; a fragment
// that ParseInto refuses and a canvas that cannot be made fail the frame.
// TestAnimComposeCancel tests the context.
func TestAnimComposeErrors(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(animDir, "craft_vp8l_garbage_frame2.webp"))
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	err = composeAnimation(data, nil, image.Rectangle{}, &Config{}, call{}, func(i int, canvas *image.NRGBA, end int64) bool {
		got = append(got, i)
		return true
	})
	if status.CodeOf(err) != utils.Vp8StatusBitstreamError || len(got) != 1 {
		t.Errorf("garbage frame 2: %v after frames %v, want a bitstream error after frame 0", err, got)
	}

	data, err = os.ReadFile(filepath.Join(animDir, "mux_keyframe_dispose.webp"))
	if err != nil {
		t.Fatal(err)
	}
	got = got[:0]
	err = composeAnimation(data, nil, image.Rect(1, 2, 5, 6), &Config{}, call{}, func(i int, canvas *image.NRGBA, end int64) bool {
		got = append(got, i)
		return i < 2
	})
	if err != nil || len(got) != 3 {
		t.Errorf("yield false after frame 2: %v after frames %v", err, got)
	}
	got = got[:0]
	err = composeAnimation(data, nil, image.Rectangle{}, &Config{}, call{}, func(i int, canvas *image.NRGBA, end int64) bool {
		got = append(got, i)
		return true
	})
	if err != nil || len(got) != 6 {
		t.Errorf("to the end: %v after frames %v, want 6 frames", err, got)
	}
	err = composeAnimation(data, nil, image.Rect(60, 0, 70, 10), &Config{}, call{}, func(int, *image.NRGBA, int64) bool {
		t.Fatal("yield called")
		return false
	})
	if status.CodeOf(err) != utils.Vp8StatusInvalidParam {
		t.Errorf("crop outside the canvas: %v, want INVALID_PARAM", err)
	}
	if err := composeAnimation(data[:40], nil, image.Rectangle{}, &Config{}, call{}, nil); err == nil {
		t.Error("truncated file: no error")
	}

	dm, err := container.Demux(data, nil)
	if err != nil {
		t.Fatal(err)
	}

	// A frame that ParseInto refuses (the demuxer does not make one).
	a := newAnimCompositor(&container.Demuxed{CanvasWidth: 4, CanvasHeight: 4, Frames: []container.Frame{{Fragment: []byte("RIFF"), Width: 4, Height: 4}}}, image.Rectangle{}, nil)
	if _, _, err := a.next(&Config{}, call{}); err == nil {
		t.Error("broken fragment: no error")
	}

	// The errors of pipeline.NewCanvas are the first frame's.
	a = newAnimCompositor(&container.Demuxed{Frames: dm.Frames}, image.Rectangle{}, nil)
	if _, _, err := a.next(&Config{}, call{}); status.CodeOf(err) != utils.Vp8StatusInvalidParam {
		t.Errorf("canvas of 0 pixels: %v, want INVALID_PARAM", err)
	}
}

// TestAnimComposeCanvasCap checks that the whole canvas must fit libwebp's
// allocation cap whatever the crop, as WebPAnimDecoderNew allocates it,
// before the first frame, and that the compositor and the poster agree on
// it. The cap is lowered here to see on 64-bit targets what 32-bit ones
// and wasm refuse: just below a 200 x 200 canvas, composeAnimation and
// Decode fail with OUT_OF_MEMORY with and without a small crop of it;
// at the canvas size both decode.
func TestAnimComposeCanvasCap(t *testing.T) {
	const w, h = 200, 200
	data := animFile(w, h, animFrame{0, 0, 2, 2, riffChunk("VP8L", vp8lSolid(2, 2))})
	defer pipeline.SetMaxOutputBytesForTest(pipeline.SetMaxOutputBytesForTest(4*w*h - 1))
	for _, capped := range []bool{true, false} {
		if !capped {
			pipeline.SetMaxOutputBytesForTest(4 * w * h)
		}
		for _, crop := range []image.Rectangle{{}, image.Rect(0, 0, 4, 4), image.Rect(196, 196, 200, 200)} {
			frames := 0
			err := composeAnimation(data, nil, crop, &Config{}, call{}, func(int, *image.NRGBA, int64) bool {
				frames++
				return true
			})
			if capped && (status.CodeOf(err) != utils.Vp8StatusOutOfMemory || frames != 0) || !capped && (err != nil || frames != 1) {
				t.Errorf("cap %v, crop %v: %v after %d frames", capped, crop, err, frames)
			}
			var o Options
			if !crop.Empty() {
				o.Crop = image.Rectangle{Min: crop.Min, Max: image.Pt(crop.Dx(), crop.Dy())}
			}
			d, err := NewDecoderBytes(data, &o)
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.Decode()
			if capped != (status.CodeOf(err) == utils.Vp8StatusOutOfMemory) || !capped && err != nil {
				t.Errorf("cap %v, crop %v: the poster: %v", capped, crop, err)
			}
		}
	}
}

// TestAnimComposeOverlap checks that composeAnimation never writes into
// its input, whatever cl.dst, in the layouts of TestNewDecoderBytesOverlap:
// a dst whose memory covers data, starts before it or lies inside it, as
// NewDecoderBytes and DecodeInto allow. The canvas does not use the memory
// of dst, so it cannot overwrite frames not yet decoded: the canvases
// equal those of a run without dst, and data is unchanged.
func TestAnimComposeOverlap(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(animDir, "mux_blend_translucent.webp"))
	if err != nil {
		t.Fatal(err)
	}
	compose := func(data []byte, dst *image.NRGBA) (canvases [][]byte) {
		err := composeAnimation(data, nil, image.Rectangle{}, &Config{}, call{dst: dst}, func(_ int, canvas *image.NRGBA, _ int64) bool {
			canvases = append(canvases, bytes.Clone(canvas.Pix))
			return true
		})
		if err != nil {
			t.Fatal(err)
		}
		return canvases
	}
	want := compose(src, nil)
	n := len(want[0]) // the canvas
	for _, c := range []struct {
		name string
		// layout returns data and dst.Pix in one buffer.
		layout func() (data, pix []byte)
	}{
		{"dst over data", func() ([]byte, []byte) {
			buf := make([]byte, len(src)+n)
			return buf[:len(src)], buf[:0:len(buf)]
		}},
		{"dst before data", func() ([]byte, []byte) {
			buf := make([]byte, n/2+len(src))
			return buf[n/2:], buf[:0:len(buf)]
		}},
		{"dst inside data", func() ([]byte, []byte) {
			buf := make([]byte, len(src))
			return buf, buf[8:8:len(buf)]
		}},
	} {
		data, pix := c.layout()
		copy(data, src)
		dst := &image.NRGBA{Pix: pix, Stride: 4, Rect: image.Rect(0, 0, 1, cap(pix)/4)}
		got := compose(data, dst)
		if !bytes.Equal(data, src) {
			t.Errorf("%s: data changed", c.name)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %d canvases, want %d", c.name, len(got), len(want))
		}
		for k := range got {
			if !bytes.Equal(got[k], want[k]) {
				t.Errorf("%s: canvas %d differs", c.name, k)
			}
		}
	}
}

// TestAnimComposeAllocs checks that the compositor itself allocates
// nothing per frame: the frames of this animation lie outside the crop,
// so no codec runs, and only the first frame makes the canvas.
func TestAnimComposeAllocs(t *testing.T) {
	frames := []animFrame{{0, 0, 4, 4, riffChunk("VP8L", vp8lSolid(4, 4))}}
	for range 30 {
		frames = append(frames, animFrame{40, 30, 4, 4, riffChunk("VP8L", vp8lClear(4, 4))})
	}
	dm, err := container.Demux(animFile(64, 48, frames...), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := newAnimCompositor(&dm, image.Rect(0, 0, 8, 8), nil)
	cfg := &Config{}
	if _, _, err := a.next(cfg, call{}); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(20, func() {
		if _, _, err := a.next(cfg, call{}); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Errorf("%v allocations per frame, want 0", allocs)
	}
}

// countdownContext is a context whose Err is nil for its first left
// calls, and context.Canceled after that; checks counts the calls.
type countdownContext struct {
	context.Context
	left   int
	checks int
}

func (c *countdownContext) Done() <-chan struct{} { return make(chan struct{}) }
func (c *countdownContext) Err() error {
	c.checks++
	if c.left--; c.left < 0 {
		return context.Canceled
	}
	return nil
}

// animSetMethod sets the dispose and blend method byte of the ANMF chunk
// of frame k (from 0) of the animation data: bit 0 disposes it to the
// background, bit 1 turns blending off.
func animSetMethod(data []byte, k int, method byte) {
	off := 12
	for n := 0; off+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[off+4:]))
		if string(data[off:off+4]) == "ANMF" {
			if n == k {
				data[off+8+15] = method
				return
			}
			n++
		}
		off += 8 + size + size&1
	}
	panic(fmt.Sprintf("no frame %d", k))
}

// animCancelInput returns an animation of 3 frames on a 100 x 194 canvas
// for the tests of cancellation: frame 1 is a 2 x 2 square, frame 2
// covers all of the canvas but its last 2 rows and is disposed to the
// background, so frame 3, which is not a keyframe, clears 192 rows (3
// batches of animClearBatch) before it is decoded. All frames are opaque
// black.
func animCancelInput() []byte {
	const w, h = 100, 3*animClearBatch + 2
	data := animFile(w, h,
		animFrame{0, 0, 2, 2, riffChunk("VP8L", vp8lSolid(2, 2))},
		animFrame{0, 0, w, h - 2, riffChunk("VP8L", vp8lSolid(w, h-2))},
		animFrame{0, h - 2, 2, 2, riffChunk("VP8L", vp8lSolid(2, 2))})
	animSetMethod(data, 1, 1)
	return data
}

// TestAnimComposeCancel checks the cancellation of the compositor, as
// AnimationDecoder.NextContext promises it. The context is checked before
// the frame, after the canvas is made, after each batch of animClearBatch
// rows cleared (at a keyframe on a lent canvas, and at the dispose of the
// last frame) and after each batch of decoded rows. A cancellation before
// any work on the frame leaves the compositor as it was, and the next call
// composes that frame; any later one fails it for good.
func TestAnimComposeCancel(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join(animDir, "mux_keyframe_dispose.webp"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{}
	for _, in := range []struct {
		name string
		data []byte
	}{{"mux_keyframe_dispose", fixture}, {"dispose", animCancelInput()}} {
		dm, err := container.Demux(in.data, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, lend := range []bool{false, true} {
			// Cancel at every check in turn, in a run that goes on
			// without a context after the cancellation (when the
			// compositor still can).
			before, after := 0, 0
			for left := 0; ; left++ {
				ref, err := newRefAnimDecoder(in.data, cfg)
				if err != nil {
					t.Fatal(err)
				}
				var reuse *image.NRGBA
				if lend {
					reuse = &image.NRGBA{Pix: bytes.Repeat([]byte{0xFF}, 4*dm.CanvasWidth*dm.CanvasHeight)}
				}
				a := newAnimCompositor(&dm, image.Rectangle{}, reuse)
				ctx := &countdownContext{Context: context.Background(), left: left}
				cl := call{ctx: ctx}
				for k := 0; ; k++ {
					ctx.checks = 0
					index, end, prev, clean, canvas := a.index, a.end, a.prev, a.clean, a.canvas
					var pix []byte
					if canvas != nil {
						pix = bytes.Clone(canvas.Pix)
					}
					got, ts, err := a.next(cfg, cl)
					if err == io.EOF && !ref.hasMoreFrames() {
						break
					}
					if errors.Is(err, context.Canceled) && cl.ctx != nil {
						if status.CodeOf(err) != utils.Vp8StatusUserAbort || got != nil {
							t.Fatalf("%s lend=%v: cancelled at check %d of frame %d: %v, image %v", in.name, lend, ctx.checks, k, err, got != nil)
						}
						cl = call{}
						if ctx.checks == 1 {
							// Before any work on the frame: a is unchanged.
							if a.err != nil || a.index != index || a.end != end || a.prev != prev || a.clean != clean || a.canvas != canvas ||
								canvas != nil && !bytes.Equal(canvas.Pix, pix) {
								t.Fatalf("%s lend=%v: cancelled before frame %d, and the compositor changed", in.name, lend, k)
							}
							before++
							k--
							continue
						}
						// After some work on it: a is failed.
						if _, _, again := a.next(cfg, cl); again != err {
							t.Fatalf("%s lend=%v: cancelled at check %d of frame %d: %v, then %v", in.name, lend, ctx.checks, k, err, again)
						}
						after++
						break
					}
					want, wantTS, refErr := ref.getNext()
					if err != nil || refErr != nil {
						t.Fatalf("%s lend=%v: frame %d: %v, the reference's %v", in.name, lend, k, err, refErr)
					}
					if !bytes.Equal(got.Pix, want) || int32(ts) != wantTS {
						t.Fatalf("%s lend=%v left=%d: frame %d differs from the reference", in.name, lend, left, k)
					}
				}
				if ctx.left >= 0 {
					break // no check left to cancel at
				}
			}
			if before != len(dm.Frames) || after <= 2*len(dm.Frames) {
				t.Errorf("%s lend=%v: %d cancellations before a frame, %d after work on one; want %d and more than %d",
					in.name, lend, before, after, len(dm.Frames), 2*len(dm.Frames))
			}
		}
	}

	// Where the checks are, on animCancelInput: what the canvas holds
	// when the context is done at the check after n checks that pass, in
	// the call of the given frame. Frame 1 is opaque at (0,0)-(2,2),
	// frame 2 over rows [0, 192), and frame 3 at (0,192)-(2,194).
	data := animCancelInput()
	dm, err := container.Demux(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	const w, h = 100, 3*animClearBatch + 2
	alphaAt := func(img *image.NRGBA, x, y int) byte { return img.Pix[y*img.Stride+4*x+3] }
	for _, c := range []struct {
		name  string
		frame int
		lend  bool
		pass  int
		// want is the alpha of each pixel of the canvas: 0xFF where a
		// frame is, or where a lent canvas is not cleared yet.
		want func(x, y int) byte
	}{
		// Frame 1 on a new canvas: the check after making it.
		{"made", 0, false, 1, func(x, y int) byte { return 0 }},
		// Frame 1 on a lent canvas full of 0xFF: the keyframe clears all
		// but the frame, a batch of rows at a time (194 rows: 4 batches).
		{"key clear 1", 0, true, 2, func(x, y int) byte { return clearedBelow(x, y, animClearBatch) }},
		{"key clear 2", 0, true, 3, func(x, y int) byte { return clearedBelow(x, y, 2*animClearBatch) }},
		{"key clear 4", 0, true, 5, func(x, y int) byte { return clearedBelow(x, y, h) }},
		// Frame 3: the dispose of frame 2 clears rows [0, 192) in 3
		// batches; frame 3 is not decoded yet.
		{"dispose clear 1", 2, false, 1, func(x, y int) byte { return opaqueBelow(y, animClearBatch, h-2) }},
		{"dispose clear 2", 2, false, 2, func(x, y int) byte { return opaqueBelow(y, 2*animClearBatch, h-2) }},
		{"dispose clear 3", 2, false, 3, func(x, y int) byte { return 0 }},
	} {
		var reuse *image.NRGBA
		if c.lend {
			reuse = &image.NRGBA{Pix: bytes.Repeat([]byte{0xFF}, 4*w*h)}
		}
		a := newAnimCompositor(&dm, image.Rectangle{}, reuse)
		for range c.frame {
			if _, _, err := a.next(cfg, call{}); err != nil {
				t.Fatal(err)
			}
		}
		ctx := &countdownContext{Context: context.Background(), left: c.pass}
		_, _, err := a.next(cfg, call{ctx: ctx})
		if !errors.Is(err, context.Canceled) || ctx.checks != c.pass+1 {
			t.Errorf("%s: %v after %d checks, want context.Canceled after %d", c.name, err, ctx.checks, c.pass+1)
			continue
		}
		if _, _, again := a.next(cfg, call{}); again != err {
			t.Errorf("%s: next after %v: %v", c.name, err, again)
		}
	pixels:
		for y := range h {
			for x := range w {
				if got, want := alphaAt(a.canvas, x, y), c.want(x, y); got != want {
					t.Errorf("%s: alpha %#x at (%d, %d), want %#x", c.name, got, x, y, want)
					break pixels
				}
			}
		}
	}
}

// clearedBelow is the alpha of a lent canvas full of 0xFF with frame 1 of
// animCancelInput on it, when the keyframe clear has cleared the rows
// above y1: 0xFF in the frame, 0 outside it above y1, 0xFF below.
func clearedBelow(x, y, y1 int) byte {
	if x < 2 && y < 2 || y >= y1 {
		return 0xFF
	}
	return 0
}

// opaqueBelow is the alpha of the canvas of animCancelInput after frame 2
// when the dispose has cleared the rows above y1: 0 above y1 and from
// row y2 down, 0xFF in between.
func opaqueBelow(y, y1, y2 int) byte {
	if y >= y1 && y < y2 {
		return 0xFF
	}
	return 0
}

// BenchmarkAnimCompose measures the compositor on the fixtures that
// libwebp composes to the end, all of them as one run, and on a larger
// synthetic animation whose frames blend, reporting the time and the
// allocations per frame: the baseline of the SIMD kernels of blending.
func BenchmarkAnimCompose(b *testing.B) {
	var fixtures [][]byte
	for _, e := range readAnimManifest(b) {
		if e.ErrFrame != animNoError {
			continue
		}
		data, err := os.ReadFile(filepath.Join(animDir, e.Name))
		if err != nil {
			b.Fatal(err)
		}
		fixtures = append(fixtures, data)
	}
	for _, c := range []struct {
		name  string
		files [][]byte
	}{
		{"fixtures", fixtures},
		{"blend480x360", [][]byte{animBlendBench(b)}},
	} {
		for _, threads := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/threads=%v", c.name, threads), func(b *testing.B) {
				cfg := &Config{UseThreads: threads}
				frames := 0
				run := func() {
					frames = 0
					for _, data := range c.files {
						err := composeAnimation(data, nil, image.Rectangle{}, cfg, call{}, func(int, *image.NRGBA, int64) bool {
							frames++
							return true
						})
						if err != nil {
							b.Fatal(err)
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

// animBlendBench returns an animation of 8 frames on a 480 x 360 canvas
// whose frames 2 to 8, lossy with alpha and lossless, 320 x 240 and
// 400 x 300, are blended over the canvas, some of them over the
// rectangle of a frame disposed to the background.
func animBlendBench(t testing.TB) []byte {
	r := rand.New(rand.NewPCG(25, 26))
	picture := func(w, h int) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				p := img.Pix[y*img.Stride+4*x:]
				p[0], p[1], p[2] = byte(x+y), byte(x*y/64), byte(r.IntN(32)+y)
				p[3] = byte((x + 2*y) % 300)
				if x/40%2 == 0 {
					p[3] = 255
				}
			}
		}
		return img
	}
	const w, h = 480, 360
	frames := []animFrame{{0, 0, w, h, posterFrameChunks(t, picture(w, h), false)}}
	for i := range 7 {
		fw, fh, lossless := 320, 240, i%2 == 1
		if lossless {
			fw, fh = 400, 300
		}
		x, y := 2*(i*13%((w-fw)/2)), 2*(i*7%((h-fh)/2))
		frames = append(frames, animFrame{x, y, fw, fh, posterFrameChunks(t, picture(fw, fh), lossless)})
	}
	data := animFile(w, h, frames...)
	// Frames 3 and 6 are disposed to the background.
	animSetMethod(data, 2, 1)
	animSetMethod(data, 5, 1)
	return data
}
