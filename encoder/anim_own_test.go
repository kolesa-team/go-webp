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

// The tests of what an AnimationEncoder reads, writes and keeps of the
// caller's memory and of its own (§9 item 9 of the design): the frames
// are not written, nor read once AddFrame or AddFrameContext has
// returned, also when the alpha plane is coded on a helper; a transcode
// may pass the decoder's canvas as it is; the buffers of the pools are
// written before they are read; the alpha helpers are joined on every
// exit.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io"
	"math"
	"os"
	"runtime"
	"runtime/debug"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/internal/bufpool"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// rawMemory returns the slices of img's memory, to their capacity, for
// the image types of TestAnimationEncoderInputUnchanged.
func rawMemory(img image.Image) [][]byte {
	full := func(p []byte) []byte { return p[:cap(p)] }
	switch m := img.(type) {
	case *image.NRGBA:
		return [][]byte{full(m.Pix)}
	case *image.RGBA:
		return [][]byte{full(m.Pix)}
	case *image.NRGBA64:
		return [][]byte{full(m.Pix)}
	case *image.Gray:
		return [][]byte{full(m.Pix)}
	case *image.YCbCr:
		return [][]byte{full(m.Y), full(m.Cb), full(m.Cr)}
	case *image.NYCbCrA:
		return [][]byte{full(m.Y), full(m.Cb), full(m.Cr), full(m.A)}
	}
	panic(fmt.Sprintf("rawMemory: %T", img))
}

func memorySum(img image.Image) [32]byte {
	h := sha256.New()
	for _, p := range rawMemory(img) {
		h.Write(p)
	}
	var s [32]byte
	h.Sum(s[:0])
	return s
}

// inputKinds returns f as each image type AddFrame takes: f itself, a
// sub-image, *image.RGBA, *image.NRGBA64, *image.NYCbCrA and, for an
// opaque f, *image.YCbCr and *image.Gray.
func inputKinds(f *image.NRGBA, opaque bool) map[string]image.Image {
	w, h := f.Rect.Dx(), f.Rect.Dy()
	big := image.NewNRGBA(image.Rect(0, 0, w+3, h+2))
	draw.Draw(big, image.Rect(2, 1, w+2, h+1), f, image.Point{}, draw.Src)
	kinds := map[string]image.Image{
		"nrgba":   f,
		"sub":     big.SubImage(image.Rect(2, 1, w+2, h+1)),
		"rgba":    image.NewRGBA(f.Rect),
		"nrgba64": image.NewNRGBA64(f.Rect),
		"nycbcra": image.NewNYCbCrA(f.Rect, image.YCbCrSubsampleRatio420),
	}
	if opaque {
		kinds["ycbcr"] = image.NewYCbCr(f.Rect, image.YCbCrSubsampleRatio422)
		kinds["gray"] = image.NewGray(f.Rect)
	}
	for _, k := range []string{"rgba", "nrgba64", "gray"} {
		if m, ok := kinds[k].(draw.Image); ok {
			draw.Draw(m, f.Rect, f, image.Point{}, draw.Src)
		}
	}
	for _, k := range []string{"nycbcra", "ycbcr"} {
		var y *image.YCbCr
		var a []byte
		switch m := kinds[k].(type) {
		case *image.NYCbCrA:
			y, a = &m.YCbCr, m.A
		case *image.YCbCr:
			y = m
		default:
			continue
		}
		for py := range h {
			for px := range w {
				c := f.NRGBAAt(px, py)
				yy, cb, cr := color.RGBToYCbCr(c.R, c.G, c.B)
				y.Y[y.YOffset(px, py)], y.Cb[y.COffset(px, py)], y.Cr[y.COffset(px, py)] = yy, cb, cr
				if a != nil {
					a[py*w+px] = c.A
				}
			}
		}
	}
	return kinds
}

// TestAnimationEncoderInputUnchanged checks that AddFrame and Encode do
// not write the caller's frames (§9 item 9a): the memory of every frame,
// to its capacity, has the same checksum after AddFrame and after
// Encode, lossy and lossless, opaque and with alpha, with Exact and
// without, with ThreadLevel and without, for every image type AddFrame
// takes; and for a lossy frame with alpha large enough for the alpha
// plane to be coded on a helper.
func TestAnimationEncoderInputUnchanged(t *testing.T) {
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	type opts struct {
		name string
		o    *Options
	}
	var list []opts
	for _, lossless := range []bool{false, true} {
		for _, exact := range []int{0, 1} {
			for _, threads := range []bool{false, true} {
				o, _ := NewLossyEncoderOptions(PresetDefault, 75)
				if lossless {
					o, _ = NewLosslessEncoderOptions(PresetDefault, 1)
				}
				o.Exact, o.ThreadLevel = exact, threads
				list = append(list, opts{fmt.Sprintf("lossless=%v exact=%d threads=%v", lossless, exact, threads), o})
			}
		}
	}
	check := func(name string, w, h int, o *Options, frames []image.Image) {
		t.Helper()
		sums := make([][32]byte, len(frames))
		for i, f := range frames {
			sums[i] = memorySum(f)
		}
		e, err := NewAnimationEncoder(w, h, o, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Release()
		for i, f := range frames {
			if err := e.AddFrame(f, 30*time.Millisecond); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if memorySum(f) != sums[i] {
				t.Errorf("%s: frame %d (%T) written by AddFrame", name, i, f)
			}
		}
		if err := e.Encode(io.Discard); err != nil {
			t.Fatal(err)
		}
		for i, f := range frames {
			if memorySum(f) != sums[i] {
				t.Errorf("%s: frame %d (%T) written by Encode", name, i, f)
			}
		}
	}
	const w, h = 40, 30
	for _, alpha := range []bool{false, true} {
		seq := spriteSeqFrames(w, h, 3, 9, 2, 3, 4, 3)
		if alpha {
			seq = alphaSeqFrames(w, h, 3)
		}
		kinds := make([]map[string]image.Image, len(seq))
		for i, f := range seq {
			kinds[i] = inputKinds(f, !alpha)
		}
		for kind := range kinds[0] {
			frames := make([]image.Image, len(seq))
			for i := range seq {
				frames[i] = kinds[i][kind]
			}
			for _, o := range list {
				check(fmt.Sprintf("alpha=%v %s %s", alpha, kind, o.name), w, h, o.o, frames)
			}
		}
	}
	o, _ := NewLossyEncoderOptions(PresetDefault, 75)
	o.ThreadLevel = true
	started := workers.Started()
	big := determinismFrames(t, 288, 240, 2)
	check("helper", 288, 240, o, []image.Image{big[0], big[1]})
	if workers.Started() == started {
		t.Error("no helper started for a lossy frame with alpha of 69120 pixels")
	}
}

// animFixtures are animated fixtures of package decoder that the
// transcoding tests decode: lossy and lossless frames, blending,
// disposal and transparency.
var animFixtures = []string{
	"gif_lossy.webp", "mux_blend_translucent.webp", "mux_keyframe_dispose.webp",
	"seq_lossless_exact.webp", "spr_clear_lossy.webp", "mux_odd_offsets.webp",
}

// TestAnimationEncoderTranscodeBorrowed runs the loop of a transcode,
// AnimationDecoder's canvas passed to AddFrame as it is (§9 item 9b),
// with Scale and Flip and without: each canvas the decoder returns, and
// the same canvas after AddFrame, are byte for byte the frames of a
// decode alone (so that neither the encoder nor the scaler writes the
// rows of the canvas in place), and the file is that of the frames passed
// as copies.
func TestAnimationEncoderTranscodeBorrowed(t *testing.T) {
	type frame struct {
		img *image.NRGBA
		d   time.Duration
	}
	decodeAll := func(data []byte, opts *decoder.Options) ([]frame, decoder.AnimationInfo) {
		t.Helper()
		d, err := decoder.NewAnimationDecoder(bytes.NewReader(data), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Release()
		var fs []frame
		for {
			img, fi, err := d.Next()
			if err == io.EOF {
				return fs, d.Info()
			}
			if err != nil {
				t.Fatal(err)
			}
			fs = append(fs, frame{cloneNRGBA(img), fi.Duration})
		}
	}
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 75)
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 1)
	lossless.Exact = 1
	for _, name := range animFixtures {
		data, err := os.ReadFile("../decoder/testdata/anim/" + name)
		if err != nil {
			t.Fatal(err)
		}
		_, info := decodeAll(data, nil)
		w, h := info.Width, info.Height
		for _, opts := range []*decoder.Options{
			nil,
			{Flip: true},
			{Scale: image.Rect(0, 0, w*3/4+1, h*2/3+1)},
			{Scale: image.Rect(0, 0, w+w/2, h+3), Flip: true, UseThreads: true},
		} {
			want, info := decodeAll(data, opts)
			for _, o := range []*Options{lossy, lossless} {
				label := fmt.Sprintf("%s %+v lossless=%v", name, opts, o.Lossless)
				copies := &animFrames{}
				for _, f := range want {
					copies.add(f.img, f.d)
				}
				file, _, _ := encodeAnim(t, info.Width, info.Height, o, nil, copies)

				d, err := decoder.NewAnimationDecoder(bytes.NewReader(data), opts)
				if err != nil {
					t.Fatal(err)
				}
				e, err := NewAnimationEncoder(info.Width, info.Height, o, nil)
				if err != nil {
					t.Fatal(err)
				}
				for i := 0; ; i++ {
					img, fi, err := d.Next()
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Fatal(err)
					}
					if !bytesEqualNRGBA(img, want[i].img) {
						t.Fatalf("%s: frame %d decoded while transcoding differs", label, i)
					}
					if err := e.AddFrameContext(context.Background(), img, fi.Duration); err != nil {
						t.Fatal(err)
					}
					if !bytesEqualNRGBA(img, want[i].img) {
						t.Fatalf("%s: frame %d written by AddFrame", label, i)
					}
				}
				d.Release()
				if got := cloneFile(t, e); !bytes.Equal(got, file) {
					t.Errorf("%s: the borrowed canvases give other bytes than copies", label)
				}
				e.Release()
			}
		}
	}
}

// TestAnimationEncoderFrameReuseAlpha is TestAnimationEncoderFrameReuse
// (§9 item 9c) for lossy frames with alpha of 69120 pixels and
// ThreadLevel, whose alpha plane is coded on a helper that reads the
// frame: the frames pass in one image overwritten after each AddFrame,
// and the file is that of frames of their own. Then AddFrameContext is
// cancelled at each of its polls, and the frame overwritten as soon as it
// returns: no helper is left running (the race detector would see one
// reading the frame), and the encoder holds what it held before the
// cancelled frame.
func TestAnimationEncoderFrameReuseAlpha(t *testing.T) {
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	const w, h = 288, 240
	frames := determinismFrames(t, w, h, 3)
	o, _ := NewLossyEncoderOptions(PresetDefault, 75)
	o.ThreadLevel = true
	in := &animFrames{}
	for _, f := range frames {
		in.add(f, 40*time.Millisecond)
	}
	want, _, _ := encodeAnim(t, w, h, o, nil, in)
	garbage := func(m *image.NRGBA) {
		for i := range m.Pix {
			m.Pix[i] = byte(i*7) | 1
		}
	}
	buf := image.NewNRGBA(image.Rect(0, 0, w, h))
	e, _ := NewAnimationEncoder(w, h, o, nil)
	started := workers.Started()
	for _, f := range frames {
		copy(buf.Pix, f.Pix)
		if err := e.AddFrame(buf, 40*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		garbage(buf)
	}
	if workers.Started() == started {
		t.Fatal("no alpha helper started")
	}
	if got := cloneFile(t, e); !bytes.Equal(got, want) {
		t.Error("a reused frame gives other bytes")
	}
	e.Release()

	// The cancellations: at the first poll (before any work: e unchanged)
	// and then at every later one, until the frame completes (about 190
	// polls; with -short, the first ones and every 16th).
	helped := 0
	for k := 0; ; k++ {
		if testing.Short() && k > 4 && k%16 != 0 {
			continue
		}
		e, _ := NewAnimationEncoder(w, h, o, nil)
		if err := e.AddFrame(frames[0], 40*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		size := e.Size()
		copy(buf.Pix, frames[1].Pix)
		before := workers.Started()
		err := e.AddFrameContext(newCountdown(k), buf, 40*time.Millisecond)
		garbage(buf)
		if n := workers.InUse(); n != 0 {
			t.Fatalf("poll %d: workers.InUse() = %d after AddFrameContext", k, n)
		}
		if err == nil {
			e.Release()
			if k < 3 {
				t.Fatalf("frame done with a cancellation at poll %d", k)
			}
			break
		}
		if err != context.Canceled || e.Size() != size {
			t.Fatalf("poll %d: %v, Size %d, was %d", k, err, e.Size(), size)
		}
		if workers.Started() > before {
			helped++
		}
		sticky := e.AddFrame(frames[1], 0)
		if k == 0 && sticky != nil || k > 0 && sticky != context.Canceled {
			t.Fatalf("poll %d: AddFrame after the cancellation: %v", k, sticky)
		}
		e.Release()
	}
	t.Logf("%d cancellations while the alpha helper ran", helped)
	if helped == 0 {
		t.Error("no cancellation while the alpha helper ran")
	}
}

// TestAnimationEncoderPoisonedPools encodes animations with the pools'
// buffers filled with 0xAA by Get (bufpool.SetPoisonForTest, §9 item 9d,
// the mirror of the decoder's tests with a canvas of 0xAA): the bytes are
// those of an encode without the poison, so the encoders write every
// element of a pooled buffer before reading it. The animations are lossy
// with alpha (with ThreadLevel, the alpha plane on a helper) and opaque,
// lossless with Exact, frames of other types (converted into the pooled
// canvas), metadata, and a frame on part of the canvas (the still picture
// coded from the reference, a pooled canvas cleared to transparent
// black).
func TestAnimationEncoderPoisonedPools(t *testing.T) {
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 75)
	threads := *lossy
	threads.ThreadLevel = true
	m6, _ := NewLossyEncoderOptions(PresetPhoto, 90)
	m6.Method, m6.UseSharpYuv = 6, true
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 5)
	lossless.Exact = 1
	meta := *lossless
	meta.Metadata = &utils.Metadata{ICCProfile: []byte("icc"), XMP: []byte("<x/>")}
	alpha := determinismFrames(t, 288, 240, 3)
	sprite := spriteSeqFrames(96, 64, 4, 12, 3, 5, 9, 4)
	part := image.NewNRGBA(image.Rect(0, 0, 96, 64))
	draw.Draw(part, image.Rect(10, 6, 50, 40), sprite[0], image.Pt(10, 6), draw.Src)
	ycc := inputKinds(sprite[1], true)["ycbcr"]
	type run struct {
		name   string
		o      *Options
		frames []image.Image
	}
	runs := []run{
		{"lossy alpha threads", &threads, []image.Image{alpha[0], alpha[1], alpha[2]}},
		{"lossy alpha", lossy, []image.Image{alpha[0], alpha[1]}},
		{"lossy m6 sharp", m6, []image.Image{sprite[0], ycc, sprite[2], sprite[3]}},
		{"lossless", lossless, []image.Image{sprite[0], sprite[1], inputKinds(sprite[2], true)["rgba"], sprite[3]}},
		{"lossless meta", &meta, []image.Image{alpha[0], alpha[1]}},
		{"still lossy", lossy, []image.Image{part}},
		{"still lossless", lossless, []image.Image{inputKinds(part, false)["nrgba64"]}},
	}
	encode := func(r run) []byte {
		t.Helper()
		b := r.frames[0].Bounds()
		in := &animFrames{}
		for _, f := range r.frames {
			in.add(f, 30*time.Millisecond)
		}
		data, _, _ := encodeAnim(t, b.Dx(), b.Dy(), r.o, nil, in)
		return data
	}
	for _, r := range runs {
		want := encode(r)
		prev := bufpool.SetPoisonForTest(true)
		got := encode(r)
		got2 := encode(r) // from buffers the poisoned encode put back
		bufpool.SetPoisonForTest(prev)
		if !bytes.Equal(got, want) || !bytes.Equal(got2, want) {
			t.Errorf("%s: other bytes from pools poisoned with 0xAA", r.name)
		}
	}
}

// TestAnimationEncoderAlphaHelpers checks the alpha helpers of a lossy
// AnimationEncoder with ThreadLevel: every AddFrame and Encode returns
// with them joined (workers.InUse is 0 and no goroutine is left), also
// when cancelled during the frame, and what the encoder holds between
// AddFrame calls does not grow with ThreadLevel: the live heap after each
// frame is the same, within a canvas, as without ThreadLevel.
func TestAnimationEncoderAlphaHelpers(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector's allocations")
	}
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	const w, h = 288, 240
	n := 6
	if testing.Short() {
		n = 3
	}
	frames := determinismFrames(t, w, h, n)
	goroutines := runtime.NumGoroutine()
	held := func(threads bool, cancelAt int) []int64 {
		o, _ := NewLossyEncoderOptions(PresetDefault, 75)
		o.ThreadLevel = threads
		e, err := NewAnimationEncoder(w, h, o, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Release()
		var lives []int64
		for i, f := range frames {
			var err error
			if i == cancelAt {
				err = e.AddFrameContext(newCountdown(4), f, 30*time.Millisecond)
			} else {
				err = e.AddFrame(f, 30*time.Millisecond)
			}
			if k := workers.InUse(); k != 0 {
				t.Fatalf("threads=%v: frame %d: workers.InUse() = %d", threads, i, k)
			}
			if err != nil {
				if i != cancelAt || err != context.Canceled {
					t.Fatal(err)
				}
				break
			}
			bufpool.Trim()
			runtime.GC()
			runtime.GC()
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			lives = append(lives, int64(ms.HeapAlloc))
		}
		if cancelAt < 0 {
			if err := e.Encode(io.Discard); err != nil {
				t.Fatal(err)
			}
		}
		if k := workers.InUse(); k != 0 {
			t.Fatalf("threads=%v: after Encode: workers.InUse() = %d", threads, k)
		}
		return lives
	}
	without, with := held(false, -1), held(true, -1)
	t.Logf("live heap after each frame: %d without ThreadLevel, %d with", without, with)
	for i := range with {
		if d := with[i] - without[i]; d > w*h/2 { // half an alpha plane
			t.Errorf("frame %d: %d KiB more live with ThreadLevel (%d KiB) than without", i, d>>10, with[i]>>10)
		}
	}
	started := workers.Started()
	for at := range n {
		held(true, at)
	}
	if workers.Started() == started {
		t.Error("no helper started")
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > goroutines && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if g := runtime.NumGoroutine(); g > goroutines {
		t.Errorf("%d goroutines, %d before the encoders", g, goroutines)
	}
}

// TestAnimationEncoderAlphaHelperMemory checks what the alpha plane of a
// lossy frame takes while AddFrame runs against its term in the peak of
// the design (§4.6, §7.6): k x ~18 bytes per pixel of the rectangle, with
// k = 2 with ThreadLevel (two candidate filters coded at once, each with
// its own lossless working set, and from 256K pixels the 4 bytes per pixel
// of the parallel match search in each) and k = 1 with LowMemory.
//
// A call is measured by what it allocates, with the pools empty before it
// (SetBufferLimit(0), bufpool.Trim, and two collections, the second of
// which empties the victim caches of the sync.Pools) and the collector
// off during it, so that no memory is collected and reused within the
// call: the measure is at least the peak of its heap. The alpha plane's
// part is what a frame with alpha takes more than the same frame made
// opaque, over the frames of two encoders: the most with ThreadLevel, an
// upper bound, and the least on one goroutine (and on the one helper of
// LowMemory), the working set itself. A goroutine sometimes takes more
// than its working set: when it moves to another P between the Put and
// the Get of a sync.Pool, it misses the object it put and allocates it
// again. That object is the lossless encoder's hash table of 1 MiB
// (seen in Docker, and on GitHub's runners in most calls at 600x480).
// So the two measures on one goroutine run with GOMAXPROCS 1, where there
// is one P and no such miss. The two with helpers cannot: on one P a
// helper could finish before the next one starts, and reuse what a second
// working set should have allocated. Their bounds allow one miss instead.
// The test checks that
//   - with ThreadLevel, it is at most 2 x (that on one goroutine plus the
//     search) x 1.2, plus one miss;
//   - with ThreadLevel and LowMemory, at most that on one goroutine with
//     LowMemory x 1.2, plus one miss;
//   - without -short, that on one goroutine grows by at most 18 x 1.25
//     bytes per pixel from 288x240 to 600x480. It also has a part that
//     does not grow with the area (about 2 MB at these sizes), which the
//     formula leaves out.
//
// Skipped under race, whose allocations upset the measure.
func TestAnimationEncoderAlphaHelperMemory(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector's allocations")
	}
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	defer SetBufferLimit(SetBufferLimit(0))
	// 69120 pixels, from minParallelAlphaPixels; 288000, from the
	// parallel match search of the lossless encoder (1<<18 pixels,
	// vp8lenc's minParallelPixels).
	sizes := [][2]int{{288, 240}}
	if !testing.Short() {
		sizes = append(sizes, [2]int{600, 480})
	}
	// allocs returns the least and the most bytes that one AddFrame of
	// frames allocates, over two encoders.
	allocs := func(w, h int, o *Options, frames []*image.NRGBA) (least, most uint64) {
		least = math.MaxUint64
		for range 2 {
			e, err := NewAnimationEncoder(w, h, o, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range frames {
				bufpool.Trim()
				runtime.GC()
				runtime.GC()
				var before, after runtime.MemStats
				gc := debug.SetGCPercent(-1)
				runtime.ReadMemStats(&before)
				err := e.AddFrame(f, 30*time.Millisecond)
				runtime.ReadMemStats(&after)
				debug.SetGCPercent(gc)
				if err != nil {
					t.Fatal(err)
				}
				n := after.TotalAlloc - before.TotalAlloc
				least, most = min(least, n), max(most, n)
			}
			e.Release()
		}
		return least, most
	}
	oneGoroutine := make([]float64, len(sizes)) // bytes per pixel
	for i, sz := range sizes {
		w, h := sz[0], sz[1]
		// Every frame changes every pixel: each one is coded whole.
		withAlpha := determinismFrames(t, w, h, 3)
		opaque := make([]*image.NRGBA, len(withAlpha))
		for k, f := range withAlpha {
			opaque[k] = cloneNRGBA(f)
			for p := 3; p < len(opaque[k].Pix); p += 4 {
				opaque[k].Pix[p] = 0xff
			}
		}
		// alphaPart returns the least and the most bytes per pixel that
		// the alpha plane adds, against the least of the opaque frames.
		alphaPart := func(threads, lowMemory bool) (least, most float64) {
			o, _ := NewLossyEncoderOptions(PresetDefault, 75)
			o.ThreadLevel, o.LowMemory = threads, lowMemory
			if i == 0 {
				// What the first encode of the process sets up.
				allocs(w, h, o, withAlpha[:1])
			}
			a0, a1 := allocs(w, h, o, withAlpha)
			b, _ := allocs(w, h, o, opaque)
			return (float64(a0) - float64(b)) / float64(w*h), (float64(a1) - float64(b)) / float64(w*h)
		}
		started := workers.Started()
		procs := runtime.GOMAXPROCS(1)
		seq, _ := alphaPart(false, false)
		lowSeq, _ := alphaPart(false, true)
		runtime.GOMAXPROCS(procs)
		_, pair := alphaPart(true, false)
		lowThreads, _ := alphaPart(true, true)
		if workers.Started() == started {
			t.Fatalf("%dx%d: no helper started", w, h)
		}
		search := 0.0
		if w*h >= 1<<18 {
			search = 4
		}
		// One miss of the hash table (vp8lenc's hashTablePool: 1<<18
		// int32s), in bytes per pixel.
		miss := float64(1<<20) / float64(w*h)
		t.Logf("%dx%d: the alpha plane takes %.1f bytes per pixel on one goroutine, %.1f with ThreadLevel; with LowMemory %.1f and %.1f",
			w, h, seq, pair, lowSeq, lowThreads)
		if limit := 2*(seq+search)*1.2 + miss; pair > limit {
			t.Errorf("%dx%d: with ThreadLevel the alpha plane takes %.1f bytes per pixel, past 2 x (%.1f + %.0f) x 1.2 + %.1f = %.1f",
				w, h, pair, seq, search, miss, limit)
		}
		if limit := lowSeq*1.2 + miss; lowThreads > limit {
			t.Errorf("%dx%d: with ThreadLevel and LowMemory the alpha plane takes %.1f bytes per pixel, past %.1f x 1.2 + %.1f = %.1f",
				w, h, lowThreads, lowSeq, miss, limit)
		}
		oneGoroutine[i] = seq
	}
	if len(sizes) == 2 {
		a0, a1 := float64(sizes[0][0]*sizes[0][1]), float64(sizes[1][0]*sizes[1][1])
		perPixel := (oneGoroutine[1]*a1 - oneGoroutine[0]*a0) / (a1 - a0)
		t.Logf("on one goroutine, %.1f bytes per pixel more, and %.2f MB that do not grow with the area", perPixel, (oneGoroutine[0]-perPixel)*a0/1e6)
		if perPixel > 18*1.25 {
			t.Errorf("on one goroutine the alpha plane takes %.1f bytes per pixel more from %dx%d to %dx%d, past 18 x 1.25",
				perPixel, sizes[0][0], sizes[0][1], sizes[1][0], sizes[1][1])
		}
	}
}
