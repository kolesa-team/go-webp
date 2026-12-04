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

// Alpha plane coding for lossy images (the ALPH chunk).
// Algorithm adapted from libwebp (BSD-3-Clause): src/enc/alpha_enc.c.

import (
	"errors"
	"image"
	"sync"
	"sync/atomic"

	"github.com/kolesa-team/go-webp/v2/internal/alpha"
	"github.com/kolesa-team/go-webp/v2/internal/bufpool"
	"github.com/kolesa-team/go-webp/v2/internal/vp8enc"
	"github.com/kolesa-team/go-webp/v2/internal/vp8lenc"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
)

const (
	alphaFilterFast = 1 // libwebp's WEBP_FILTER_FAST alpha_filtering value

	// GetFilterMap thresholds (libwebp).
	minColorsForFilterNone = 16
	maxColorsForFilterNone = 192

	// minParallelAlphaPixels is the smallest picture whose (compressed)
	// alpha plane is worth a helper goroutine: about a millisecond of work
	// even at method 0. It is also the smallest one whose candidate
	// filters are coded concurrently.
	minParallelAlphaPixels = 1 << 16
)

// pairFrameHelpers is the number of helpers of the VP8 frame's coding
// passes that the second goroutine of an alpha pair leaves to the frame at
// least while it is coded (see startAlpha): beyond, the passes gain little
// from one more helper (the frame of the 3000x2000 logo at method 4 takes
// 23.7 ms on 5 goroutines, 21.9 on 6 and 19.2 on 8; that of a 960x1280
// photo 19.9, 19.6 and 18.8 ms), while the pair halves the time of an
// alpha plane with two candidate filters.
const pairFrameHelpers = 4

// maxAlphaPairPixels is the largest picture (in pixels) whose candidate
// filters are coded two at a time with ThreadLevel. Each candidate in
// flight holds its own lossless working set (about 13 bytes per pixel, 17
// when the parallel match search of 256K pixels or more runs), so, like
// the candidate configurations of lossless level 9, the candidates of
// larger pictures are coded one after the other. A variable for the tests.
var maxAlphaPairPixels = 8 << 20

// errAlphaInterrupted is returned by encodeAlpha when its interrupt hook
// asked it to stop between two candidate filters.
var errAlphaInterrupted = errors.New("alpha encoding interrupted")

// The encoders, as variables so that tests can inject failures.
var (
	vp8Encode   = vp8enc.EncodeWithHeadroom
	alphaEncode = encodeAlpha
)

// alphaCandidateHook, if not nil, runs before the lossless coding of each
// candidate filter, on the goroutine that codes it and with its interrupt
// hook; an error it returns fails the candidate. Tests only.
var alphaCandidateHook func(filter int, interrupt func() bool) error

// planePool holds the alpha planes (one byte per pixel) of encodeAlpha and
// the alpha snapshots of *image.NYCbCrA sources. It is a bufpool pool
// rather than a sync.Pool: the planes of large pictures (6 MB for
// 3000x2000) then survive the garbage collections that run while the VP8
// frame is being encoded.
var planePool bufpool.Pool[byte]

// alphaSource holds the alpha samples of a w x h picture for encodeAlpha:
// the A bytes of img, or, if img is nil, plane, w bytes per row (the
// snapshot that NewEncoder takes of an *image.NYCbCrA's alpha).
type alphaSource struct {
	img   *image.NRGBA
	plane []byte
	w, h  int
}

// nrgbaAlpha returns the alpha samples of img.
func nrgbaAlpha(img *image.NRGBA) alphaSource {
	return alphaSource{img: img, w: img.Rect.Dx(), h: img.Rect.Dy()}
}

// encodeAlpha returns the ALPH chunk payload (header byte included) of the
// alpha samples src, following libwebp's EncodeAlpha. interrupt, if not
// nil, is polled between the passes; the encode stops when it returns true.
// gates hold back helper goroutines that the budget would allow (see
// startAlpha).
func encodeAlpha(src alphaSource, c *Config, interrupt func() bool, gates alphaGates) ([]byte, error) {
	method := c.AlphaCompression
	if method > alpha.CompressionLossless {
		return nil, errors.New("invalid alpha compression method")
	}
	quality := c.AlphaQuality
	effort := c.Method
	filter := c.AlphaFiltering
	if method == alpha.CompressionNone {
		filter = alpha.FilterNone
	}

	w, h := src.w, src.h
	// The plane is quantized and filtered in place: work on a copy.
	plane := planePool.Get(w * h)
	defer planePool.Put(plane)
	if img := src.img; img != nil {
		for y := 0; y < h; y++ {
			row := img.Pix[img.PixOffset(img.Rect.Min.X, img.Rect.Min.Y+y):][:4*w]
			dst := plane[y*w : y*w+w]
			for x := range dst {
				dst[x] = row[4*x+3]
			}
		}
	} else {
		copy(plane, src.plane[:w*h])
	}

	reduceLevels := quality < 100
	if reduceLevels {
		if err := alpha.QuantizeLevels(plane, w, h, w, alpha.AlphaLevels(quality)); err != nil {
			return nil, err
		}
	}

	// Candidate filters (libwebp's GetFilterMap).
	var tryMap uint
	switch filter {
	case alpha.FilterNone:
		tryMap = 1 << alpha.FilterNone
	case alphaFilterFast:
		n := numColors(plane)
		f := alpha.FilterNone
		if n > minColorsForFilterNone {
			f = alpha.EstimateBestFilter(plane, w, h, w)
		}
		tryMap = 1 << uint(f)
		if effort > 3 || n > maxColorsForFilterNone {
			tryMap |= 1 << alpha.FilterNone
		}
	default: // best: try all
		tryMap = 1<<alpha.FilterNone | 1<<alpha.FilterHorizontal | 1<<alpha.FilterVertical | 1<<alpha.FilterGradient
	}

	// Like the lossless encoder, the alpha plane ignores ThreadLevel with
	// LowMemory: no second working set for the pair, no 4 bytes per pixel
	// for the parallel match search.
	threads := c.ThreadLevel && !c.LowMemory
	a := alphaCandidates{plane: plane, w: w, h: h, method: method, effort: effort, quality: quality, threads: threads, gates: gates}
	for f := alpha.FilterNone; tryMap != 0; f, tryMap = f+1, tryMap>>1 {
		if tryMap&1 != 0 {
			a.filters[a.n] = f
			a.n++
		}
	}
	if reduceLevels {
		a.pre = alpha.PreprocessingLevels
	}
	// With ThreadLevel, two candidates at a time, except at the brute-force
	// level of the lossless encoder (method 6 with AlphaQuality 100, see
	// vp8lenc.AlphaEncoder), which then encodes two configurations at a
	// time itself: either way at most two lossless working sets are in
	// flight, as in lossless level 9.
	bruteForce := effort >= 6 && quality >= 100
	if threads && method == alpha.CompressionLossless && a.n > 1 && !bruteForce &&
		w*h >= minParallelAlphaPixels && w*h <= maxAlphaPairPixels {
		return codePair(a, interrupt)
	}
	k := 0
	best, _, err := a.code(func() (int, bool) { k++; return k - 1, k <= a.n }, interrupt)
	return best, err
}

// alphaCandidates are the candidate filterings of an alpha plane, of which
// encodeAlpha keeps the smallest coded one.
type alphaCandidates struct {
	plane   []byte // the (quantized) plane, w*h bytes; only read while coding
	w, h    int
	filters [4]int // the candidate filters (n of them), in increasing order
	n       int
	method  int  // alpha.CompressionNone or alpha.CompressionLossless
	effort  int  // Config.Method
	quality int  // Config.AlphaQuality
	pre     int  // the header's pre-processing field
	threads bool // ThreadLevel (without LowMemory), for the lossless encoder
	gates   alphaGates
}

// alphaGates hold back helper goroutines of the alpha plane that the
// budget would allow; a nil gate allows them all.
type alphaGates struct {
	// pair must allow the second goroutine of a pair: of codePair, and of
	// the configurations of the brute-force level (see
	// vp8lenc.AlphaEncoder.PairGate).
	pair func() bool
	// stage must allow each helper of the parallel stages of the lossless
	// encodes.
	stage func() bool
	// starter, if not nil, holds the function that starts the helper of
	// codePair while it may still start: the gates' owner calls it when
	// they open, so that the helper starts then rather than at the next
	// poll of the caller's candidates (tens of milliseconds later on a 6 MP
	// plane).
	starter *atomic.Pointer[func()]
}

// codePair is a.code with ThreadLevel: it returns the ALPH payload of the
// smallest candidate, header byte included (the first one in filter order
// on ties, as in libwebp), coding two candidates at a time when the
// process-wide budget has a free slot. The caller and a helper goroutine
// each claim the next candidate not taken yet (the fast filtering of
// methods 4-6 tries two, the estimated filter and none, unless the
// estimate is none) and keep their smallest stream, and the two are
// compared the same way, so the result is the sequential one. The price
// is a second lossless working set while both code (see
// maxAlphaPairPixels).
//
// The helper starts at once if the budget has a free slot and the pair
// gate allows it, else when both do at the first poll of the caller's
// interrupt hook (at least once per lossless stage) or call of the gates'
// starter, while a candidate is left for it: with startAlpha's gates, once
// the VP8 frame no longer needs the slot. Until then, or when no slot ever
// frees, the caller codes the candidates itself.
//
// interrupt, if not nil, reaches the candidates of both goroutines. The
// first failure of either one (an error, an interruption or a panic) also
// stops the other, and is the one reported; a panic of the helper is
// re-raised on the caller once both have returned.
func codePair(a alphaCandidates, interrupt func() bool) ([]byte, error) {
	var next atomic.Int64
	claim := func() (int, bool) {
		k := next.Add(1) - 1
		return int(k), k < int64(a.n)
	}
	var failure atomic.Pointer[error]
	fail := func(err error) { failure.CompareAndSwap(nil, &err) }
	stop := func() bool { return failure.Load() != nil || interrupt != nil && interrupt() }
	var (
		helperBest []byte
		helperK    int
	)
	helper := func() error {
		returned := false
		defer func() {
			if !returned {
				// A panic (re-raised by Wait) or runtime.Goexit: stop the
				// caller's candidates.
				fail(errAlphaInterrupted)
			}
		}()
		var err error
		if helperBest, helperK, err = a.code(claim, stop); err != nil {
			fail(err)
		}
		returned = true
		return nil
	}
	// The helper's task, started by start (on the caller or on one of the
	// helpers of its lossless encode, which poll its hook too) until the
	// caller closes the pair.
	var (
		mu      sync.Mutex
		task    *workers.Task
		closed  bool
		waiting atomic.Bool // no helper yet, and one may still start
	)
	start := func() {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case closed || task != nil:
		case next.Load() >= int64(a.n):
			waiting.Store(false) // every candidate is taken
		case a.gates.pair == nil || a.gates.pair():
			if task = workers.Spawn(helper); task != nil {
				waiting.Store(false)
			}
		}
	}
	waiting.Store(true)
	if a.gates.starter != nil {
		a.gates.starter.Store(&start)
		defer a.gates.starter.Store(nil)
	}
	start()
	poll := func() bool {
		if waiting.Load() {
			start()
		}
		return stop()
	}
	join := func() *workers.Task {
		mu.Lock()
		defer mu.Unlock()
		closed = true
		return task
	}
	finished := false
	defer func() {
		if !finished {
			// The caller is panicking: stop the helper and join it without
			// raising its own panic over this one.
			fail(errAlphaInterrupted)
			if t := join(); t != nil {
				t.Panicked()
			}
		}
	}()
	best, k, err := a.code(claim, poll)
	if err != nil {
		fail(err)
	}
	finished = true
	if t := join(); t != nil {
		t.Wait() // re-raises a panic of the helper
	}
	if p := failure.Load(); p != nil {
		return nil, *p
	}
	if helperBest != nil && (best == nil || len(helperBest) < len(best) || len(helperBest) == len(best) && helperK < k) {
		best = helperBest
	}
	return best, nil
}

// code codes the candidates handed out by claim (in increasing order) and
// returns the smallest ALPH payload among them, header byte included, with
// its candidate index (the lowest one on ties), or nil and -1 when claim
// handed out none.
func (a *alphaCandidates) code(claim func() (int, bool), interrupt func() bool) (best []byte, bestK int, err error) {
	// One lossless encoder for all the candidates of this goroutine: its
	// working buffers (hundreds of MB for large images) are allocated once.
	lenc := vp8lenc.AlphaEncoder{Interrupt: interrupt, ThreadLevel: a.threads, PairGate: a.gates.pair, StageGate: a.gates.stage}
	defer lenc.Release()
	var filtered []byte
	defer func() {
		if filtered != nil {
			planePool.Put(filtered)
		}
	}()
	bestK = -1
	for {
		k, ok := claim()
		if !ok {
			return best, bestK, nil
		}
		if interrupt != nil && interrupt() {
			return nil, -1, errAlphaInterrupted
		}
		f := a.filters[k]
		if alphaCandidateHook != nil && a.method != alpha.CompressionNone {
			if err = alphaCandidateHook(f, interrupt); err != nil {
				return nil, -1, err
			}
		}
		src := a.plane
		if f != alpha.FilterNone {
			if filtered == nil {
				filtered = planePool.Get(len(a.plane))
			}
			alpha.Filter(f, a.plane, a.w, a.h, a.w, filtered, a.w)
			src = filtered
		}
		m := a.method
		data := src
		var enc []byte
		if m != alpha.CompressionNone {
			if enc, err = lenc.Encode(src, a.w, a.h, a.w, a.effort, float32(a.quality)); err != nil {
				return nil, -1, err
			}
			if len(enc) > len(src) {
				// Compressed is larger than the source: store raw, as libwebp.
				m = alpha.CompressionNone
			} else {
				data = enc
			}
		}
		if best == nil || 1+len(data) < len(best) {
			best = make([]byte, 1+len(data))
			copy(best[1:], data)
			best[0] = alpha.Header{Compression: m, Filter: f, PreProcessing: a.pre}.Byte()
			bestK = k
		}
		// The stream has been copied: its buffer can hold the next one.
		lenc.Recycle(enc)
	}
}

// numColors counts the distinct values of an alpha plane.
func numColors(plane []byte) int {
	var seen [256]bool
	n := 0
	for _, v := range plane {
		if !seen[v] {
			seen[v] = true
			n++
		}
	}
	return n
}

// alphaTask codes the alpha plane on a helper goroutine (see startAlpha).
type alphaTask struct {
	task *workers.Task
	// stop asks the helper to give up (the VP8 frame failed, or the call
	// is returning).
	stop atomic.Bool
	// passHelpers counts the helpers the frame's coding pass in progress
	// holds, and frameCoded is set once the frame is coded (see
	// startAlpha); starter is the gates' starter.
	passHelpers atomic.Int32
	frameCoded  atomic.Bool
	starter     atomic.Pointer[func()]
	alph        []byte // the result, written by the helper
}

// startAlpha starts coding the alpha samples src on a helper goroutine,
// like libwebp's alpha worker. It returns nil, and the caller must call
// encodeAlpha itself, when that is not worth it (raw or small alpha planes)
// or when the helper budget is exhausted. Otherwise the caller must call
// cancel (deferred), pass &passHelpers as the frame's
// vp8enc.Config.PassHelpers, call frameDone once the frame is coded and,
// to get the result, wait.
//
// frameHelpers is the number of helpers the VP8 frame's coding passes take
// at most (vp8enc.WavefrontHelpers). The passes take their helpers once
// each, when they start, so a slot the alpha plane holds then is lost to
// the frame for the whole pass: on a small budget (2 to 4 processors) a VP8
// frame that takes longer than the alpha plane would be coded on fewer
// goroutines, or on one, and the encode would be slower than with the
// alpha plane on one goroutine (1.5 times on a 960x1280 photo with a
// 400x400 transparent patch, at GOMAXPROCS 3). So until frameDone, the
// alpha plane starts a helper of its own only when, after it, the slots
// left free cover those the frame does not hold yet: all its helpers, or,
// for the second goroutine of a pair (which halves the alpha plane's time
// when it is the longer part), pairFrameHelpers of them. Once the frame is
// coded the alpha plane takes any free slot.
func startAlpha(src alphaSource, c *Config, interrupt func() bool, frameHelpers int) *alphaTask {
	// Raw alpha is a copy and a filter: not worth a goroutine. Invalid
	// methods are reported by the sequential path, which checks them first.
	if c.AlphaCompression != alpha.CompressionLossless || src.w*src.h < minParallelAlphaPixels {
		return nil
	}
	t := &alphaTask{}
	stop := func() bool { return t.stop.Load() || interrupt != nil && interrupt() }
	gates := t.gates(frameHelpers)
	t.task = workers.Spawn(func() error {
		var err error
		t.alph, err = alphaEncode(src, c, stop, gates)
		return err
	})
	if t.task == nil {
		return nil
	}
	return t
}

// gates returns the gates of the alpha plane coded alongside a VP8 frame
// whose coding passes take frameHelpers helpers at most (see startAlpha).
func (t *alphaTask) gates(frameHelpers int) alphaGates {
	if frameHelpers <= 0 {
		return alphaGates{}
	}
	// The slots left free after one more helper must cover those of the
	// frame's n helpers that it does not hold yet.
	leaves := func(n int) bool {
		return t.frameCoded.Load() || workers.Limit()-workers.InUse() > max(0, n-int(t.passHelpers.Load()))
	}
	pairNeed := min(frameHelpers, pairFrameHelpers)
	return alphaGates{
		pair:    func() bool { return leaves(pairNeed) },
		stage:   func() bool { return leaves(frameHelpers) },
		starter: &t.starter,
	}
}

// frameDone tells the helper that the VP8 frame is coded: its slots are
// free for the alpha plane, and the second goroutine of its candidate
// pair, if it is waiting for one, starts now.
func (t *alphaTask) frameDone() {
	t.frameCoded.Store(true)
	// (codePair publishes its starter before it first tries to start the
	// helper: either it sees frameCoded, or the starter is seen here.)
	if start := t.starter.Load(); start != nil {
		(*start)()
	}
}

// wait joins the helper and returns its result, re-raising its panic on the
// calling goroutine. If abandon is set (the result is not needed), the
// helper is asked to stop first.
func (t *alphaTask) wait(abandon bool) ([]byte, error) {
	if abandon {
		t.stop.Store(true)
	}
	err := t.task.Wait()
	return t.alph, err
}

// cancel asks the helper to stop and waits until it has returned, without
// re-raising its panic: deferred by the caller so that no helper outlives
// the call, even when the caller panics.
func (t *alphaTask) cancel() {
	t.stop.Store(true)
	<-t.task.Done()
}
