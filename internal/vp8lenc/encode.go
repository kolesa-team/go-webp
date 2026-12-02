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

package vp8lenc

// Algorithm adapted from libwebp (BSD-3-Clause): src/enc/vp8l_enc.c (entropy analysis, crunch
// configurations, stream layout).

import (
	"errors"
	"image"
	"math"
	"slices"
)

// Config controls the lossless encoder. Field semantics follow libwebp's
// WebPConfig for lossless encoding.
type Config struct {
	// Quality in 0..100 is the effort within a method: higher is slower and
	// produces smaller output.
	Quality float32
	// Method in 0..6 selects the speed/size trade-off (0 fastest, 6 best).
	Method int
	// Exact preserves the RGB values under fully transparent pixels. When
	// false, such pixels are replaced by transparent black for better
	// compression.
	Exact bool
	// NearLossless in 0..100 enables near-lossless preprocessing (100 = off).
	// It is ignored for images that can be palettized.
	NearLossless int
	// UseDeltaPalette is accepted for compatibility with libwebp and ignored
	// (it is an experimental libwebp option).
	UseDeltaPalette bool
	// LowMemory lowers the peak memory where the encoder would hold more
	// than one candidate at a time, at some cost in speed or size: no
	// trial parse without color cache (tryNoCache: two more reference
	// buffers), no box parse (a second match table) and no ThreadLevel. It
	// also caps the LZ77 window at 65536 pixels, which saves no memory and
	// can make the output larger.
	LowMemory bool
	// ThreadLevel allows helper goroutines from the process-wide budget of
	// internal/workers (see parallel.go): candidate encodings are evaluated
	// two at a time (up to 8 MP), and the match search, the predictor mode
	// search and the histogram remap of large images are split among
	// helpers, started at the beginning of each of these phases and ended
	// with it. The output does not depend on it. Ignored with LowMemory.
	ThreadLevel bool
	// ImageHint is libwebp's WebPImageHint (0 default, 1 picture, 2 photo,
	// 3 graph). With 3 (graph), palette images additionally try the
	// palette+spatial combination.
	ImageHint int
	// Interrupt, if not nil, is polled every 16 rows while the picture is
	// read in and between the major passes of the encode; when it returns
	// true, the encode stops and returns ErrInterrupted. It must be safe
	// for concurrent use and, once it has returned true, keep doing so.
	Interrupt func() bool

	// pairGate and stageGate are AlphaEncoder.PairGate and StageGate.
	pairGate, stageGate func() bool
}

// ErrInterrupted is returned when Config.Interrupt (or
// AlphaEncoder.Interrupt) asked the encoder to stop.
var ErrInterrupted = errors.New("vp8lenc: interrupted")

var (
	errNilImage   = errors.New("vp8lenc: nil image")
	errDimensions = errors.New("vp8lenc: image dimensions must be in 1..16383")
	errPlane      = errors.New("vp8lenc: alpha plane too small for the given dimensions")
	errPixels     = errors.New("vp8lenc: image pixel buffer too small for its bounds")
)

// entropy modes (libwebp EntropyIx).
const (
	modeDirect = iota
	modeSpatial
	modeSubGreen
	modeSpatialSubGreen
	modePalette
	modePaletteAndSpatial
	numEntropyModes
)

const (
	sortDefault = iota // ascending
	sortMinimizeDelta
)

type crunchConfig struct {
	entropy     int
	paletteSort int
}

// params are the derived encoding parameters shared by all crunch configs.
type params struct {
	quality      int
	method       int
	lowEffort    bool
	histoBits    int
	transBits    int
	useCache     bool
	tryNoCache   bool
	tryBox       bool // also try the box LZ77 parse (at most 16 colors)
	rbZero       bool // red and blue always zero (skip cross color)
	windowCap    int
	nearLossless int
	// cleanTransparent enables libwebp's exact=0 predictor behaviour: the
	// RGB residual of a fully transparent pixel is zeroed and the pixel
	// replaced by its prediction (only set when such pixels exist).
	cleanTransparent bool
	// opaque: every pixel has alpha 0xff (see predictorImage).
	opaque       bool
	parallel     bool
	pairGate     func() bool // Config.pairGate (when parallel)
	stageGate    func() bool // Config.stageGate (when parallel)
	paletteSorts [2][]uint32
	interrupt    func() bool // Config.Interrupt
}

// interrupted polls Config.Interrupt. After it returned true the output of
// the current encode is garbage: the caller reports ErrInterrupted instead.
func (p *params) interrupted() bool { return p.interrupt != nil && p.interrupt() }

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func normalize(cfg *Config) (quality, method int) {
	q := float32(75)
	m := 4
	if cfg != nil {
		q = cfg.Quality
		m = cfg.Method
	}
	if q != q { // NaN
		q = 75
	}
	quality = clampInt(int(q), 0, 100)
	method = clampInt(m, 0, 6)
	return
}

// Encode encodes img as a VP8L chunk payload: the 0x2f signature, the 14-bit
// width-1 and height-1, the alpha_is_used bit, a 3-bit version (0) and the
// lossless bitstream. The image bounds may have a non-zero origin.
func Encode(img *image.NRGBA, cfg *Config) ([]byte, error) {
	return EncodeWithHeadroom(img, cfg, 0)
}

// EncodeWithHeadroom is Encode, but the returned buffer starts with
// headroom unspecified bytes followed by the VP8L chunk payload, and has at
// least one byte of spare capacity, so that a container header (and a
// padding byte) can be added without copying the payload.
func EncodeWithHeadroom(img *image.NRGBA, cfg *Config, headroom int) ([]byte, error) {
	if img == nil {
		return nil, errNilImage
	}
	b := img.Rect
	w, h := b.Dx(), b.Dy()
	if w < 1 || h < 1 || w > maxDim || h > maxDim {
		return nil, errDimensions
	}
	if img.Stride < 4*w || len(img.Pix) < (h-1)*img.Stride+4*w {
		return nil, errPixels
	}
	return encodeRows(w, h, func(y int) []byte {
		return img.Pix[y*img.Stride : y*img.Stride+4*w]
	}, cfg, headroom)
}

// EncodeRowsWithHeadroom is EncodeWithHeadroom for a w x h picture that the
// caller converts a row at a time instead of passing an *image.NRGBA:
// rowAt(y) returns row y of the picture as non-premultiplied RGBA (at
// least 4*w bytes, laid out as in an *image.NRGBA), for every y from 0 to
// h-1 in order, unless Config.Interrupt stops the encode first; the row
// is not used after the next call. Each row goes from there straight into
// the encoder's working image, so that a picture of another type is
// encoded without a full-size NRGBA copy (4 bytes per pixel).
func EncodeRowsWithHeadroom(w, h int, rowAt func(y int) []byte, cfg *Config, headroom int) ([]byte, error) {
	if w < 1 || h < 1 || w > maxDim || h > maxDim {
		return nil, errDimensions
	}
	return encodeRows(w, h, rowAt, cfg, headroom)
}

// encodeRows is EncodeRowsWithHeadroom with valid dimensions.
func encodeRows(w, h int, rowAt func(y int) []byte, cfg *Config, headroom int) ([]byte, error) {
	if headroom < 0 {
		headroom = 0
	}
	if cfg == nil {
		cfg = &Config{Quality: 75, Method: 4, NearLossless: 100}
	}
	n := w * h
	argb := getU32(n)
	defer putU32(argb)
	// The conversion also finds what encodeARGB would otherwise scan the
	// image for: fully transparent pixels and the palette.
	hasAlpha, transparent := false, false
	var colors colorSet
	for y := 0; y < h; y++ {
		// rowAt may convert a picture of another type (the one-shot encode
		// of package encoder), which takes a few hundred milliseconds for a
		// 12 MP *image.YCbCr on a loaded machine: Interrupt is polled every
		// 16 rows, as the lossy encoder polls once per macroblock row, and
		// once more after the last row, so that a canceled encode does not
		// first finish the conversion.
		if y%16 == 0 && cfg.Interrupt != nil && cfg.Interrupt() {
			return nil, ErrInterrupted
		}
		src := rowAt(y)
		dst := argb[y*w : (y+1)*w]
		a, t := nrgbaRow(dst, src, cfg.Exact)
		hasAlpha = hasAlpha || a
		transparent = transparent || t
		colors.add(dst) // (a no-op past 256 colors)
	}
	if cfg.Interrupt != nil && cfg.Interrupt() {
		return nil, ErrInterrupted
	}
	var palBuf [maxPaletteSize]uint32
	info := imageInfo{known: true, transparent: transparent, opaque: !hasAlpha, palette: colors.palette(palBuf[:0])}
	out, _ := encodeARGB(argb, w, h, cfg, true, headroom+5, nil, nil, &info)
	if cfg.Interrupt != nil && cfg.Interrupt() {
		return nil, ErrInterrupted
	}
	hdr := out[headroom : headroom+5]
	hdr[0] = vp8lSignature
	v := uint32(w-1) | uint32(h-1)<<14
	if hasAlpha {
		v |= 1 << 28
	}
	hdr[1] = byte(v)
	hdr[2] = byte(v >> 8)
	hdr[3] = byte(v >> 16)
	hdr[4] = byte(v >> 24)
	return out, nil
}

// nrgbaRowGo converts the NRGBA pixels of src (4 bytes each, at least
// 4*len(dst) bytes) to ARGB into dst, with the fully transparent pixels
// zeroed unless exact, and reports whether a pixel is not opaque and
// whether one is fully transparent. It is the Go reference of nrgbaRow
// (dsp_write_amd64.go, dsp_arm64.go, dsp_generic.go).
func nrgbaRowGo(dst []uint32, src []byte, exact bool) (hasAlpha, transparent bool) {
	src = src[:4*len(dst)]
	for x := range dst {
		s := src[4*x : 4*x+4 : 4*x+4]
		a := uint32(s[3])
		if a != 0xff {
			hasAlpha = true
			if a == 0 {
				transparent = true
				if !exact {
					dst[x] = 0
					continue
				}
			}
		}
		dst[x] = a<<24 | uint32(s[0])<<16 | uint32(s[1])<<8 | uint32(s[2])
	}
	return hasAlpha, transparent
}

// EncodeAlpha encodes an alpha plane as an ALPH compression-method-1 stream:
// a headerless VP8L image stream whose green channel carries the alpha values.
// method (0..6) and quality (0..100) map like libwebp's alpha encoder: the
// lossless quality is 8*method, or 100 when method is 6 and quality is 100.
// As in libwebp 1.6 (whose VP8LEncodeStream no longer has a use_cache
// argument), the color cache may be used.
func EncodeAlpha(plane []byte, width, height, stride int, method int, quality float32) ([]byte, error) {
	var a AlphaEncoder
	defer a.Release()
	return a.Encode(plane, width, height, stride, method, quality)
}

// AlphaEncoder encodes several alpha planes (typically the candidate
// filterings of one image) with one set of working buffers, so that only
// the first plane pays for allocating them. The zero value is ready to use;
// Release must be called when done. An AlphaEncoder is not safe for
// concurrent use: concurrent encodes need one AlphaEncoder each (and hold
// one working set each).
type AlphaEncoder struct {
	sc    *scratch
	argb  []uint32
	spare []byte // output buffer for the next encodeStream
	// Interrupt is Config.Interrupt for Encode.
	Interrupt func() bool
	// ThreadLevel is Config.ThreadLevel for Encode: the match search, the
	// predictor search and the histogram remap of large planes are split
	// among helpers, and at the brute-force level (method 6, quality 100)
	// two candidate configurations are encoded at a time. The output does
	// not depend on it.
	ThreadLevel bool
	// PairGate and StageGate, if not nil, are called (with ThreadLevel)
	// before a helper goroutine would be started, on top of the budget
	// check: PairGate for the second candidate configuration in flight,
	// StageGate for the helpers of the parallel stages. When the gate
	// returns false the helper is not started: the configurations try
	// again each time the encode starts one, and a stage held back runs
	// its sequential version. They let the alpha plane of a lossy encode
	// leave the budget to the VP8 frame coded alongside. They must be safe
	// for concurrent use.
	PairGate, StageGate func() bool
}

// Encode is EncodeAlpha using the encoder's buffers.
func (a *AlphaEncoder) Encode(plane []byte, width, height, stride int, method int, quality float32) ([]byte, error) {
	if width < 1 || height < 1 || width > maxDim || height > maxDim {
		return nil, errDimensions
	}
	if stride < width || len(plane) < (height-1)*stride+width {
		return nil, errPlane
	}
	method = clampInt(method, 0, 6)
	q := float32(8 * method)
	if method == 6 && quality >= 100 {
		q = 100
	}
	n := width * height
	if cap(a.argb) < n {
		putU32(a.argb)
		a.argb = getU32(n)
	}
	argb := a.argb[:n]
	// Like libwebp's WebPDispatchAlphaToGreen, the alpha, red and blue
	// channels are left to 0 (the alpha channel is not transmitted). The
	// plane has at most 256 values: its palette is collected on the way.
	var seen [256]bool
	for y := 0; y < height; y++ {
		row := plane[y*stride : y*stride+width]
		dst := argb[y*width : (y+1)*width]
		for x, a := range row {
			dst[x] = uint32(a) << 8
			seen[a] = true
		}
	}
	var palBuf [maxPaletteSize]uint32
	info := imageInfo{known: true, palette: palBuf[:0]}
	for v, ok := range seen {
		if ok {
			info.palette = append(info.palette, uint32(v)<<8)
		}
	}
	if a.sc == nil {
		a.sc = getScratch(n)
	}
	cfg := &Config{Quality: q, Method: method, Exact: true, NearLossless: 100, ThreadLevel: a.ThreadLevel, Interrupt: a.Interrupt, pairGate: a.PairGate, stageGate: a.StageGate}
	out, spare := encodeARGB(argb, width, height, cfg, true, 0, a.sc, a.spare, &info)
	a.spare = spare
	if cfg.Interrupt != nil && cfg.Interrupt() {
		a.Recycle(out)
		return nil, ErrInterrupted
	}
	return out, nil
}

// Recycle hands a stream returned by Encode back to the encoder once the
// caller is done with it (e.g. after copying it, or when another filter
// candidate won), so that the next Encode writes into it instead of
// allocating a new output buffer.
func (a *AlphaEncoder) Recycle(b []byte) {
	if cap(b) > cap(a.spare) {
		a.spare = b[:0]
	}
}

// Release returns the encoder's buffers to the pools (large ones are left
// to the garbage collector). The encoder may be reused afterwards.
func (a *AlphaEncoder) Release() {
	if a.sc != nil {
		putScratch(a.sc)
		a.sc = nil
	}
	if a.argb != nil {
		putU32(a.argb)
		a.argb = nil
	}
	a.spare = nil
}

// clampBits clamps histogram and transform bits (libwebp ClampBits): bits
// is raised until the sub-image has at most imageSizeMax pixels, then
// lowered to the smallest value still giving a 1-pixel sub-image.
func clampBits(width, height, bits, minBits, maxBits, imageSizeMax int) int {
	bits = clampInt(bits, minBits, maxBits)
	size := subSampleSize(width, bits) * subSampleSize(height, bits)
	for bits < maxBits && size > imageSizeMax {
		bits++
		size = subSampleSize(width, bits) * subSampleSize(height, bits)
	}
	for bits > minBits && size == 1 {
		size = subSampleSize(width, bits-1) * subSampleSize(height, bits-1)
		if size != 1 {
			break
		}
		bits--
	}
	return bits
}

func getHistoBits(method int, usePalette bool, width, height int) int {
	hb := 7 - method
	if usePalette {
		hb = 9 - method
	}
	return clampBits(width, height, hb, minHuffmanBits, maxHuffmanBits, maxHuffImageSize)
}

func getTransformBits(method, histoBits int) int {
	m := 5
	if method < 4 {
		m = 6
	} else if method > 4 {
		m = 4
	}
	if histoBits > m {
		return m
	}
	return histoBits
}

// imageInfo is what the caller of encodeARGB found out about the image
// while converting it, saving encodeARGB a scan of its own.
type imageInfo struct {
	known       bool     // the fields below are set
	transparent bool     // some pixel is fully transparent (alpha 0)
	opaque      bool     // every pixel has alpha 0xff
	palette     []uint32 // the sorted distinct colors, nil if more than 256
}

// encodeARGB encodes argb (which may be modified: the caller must not use
// it afterwards) and
// returns a freshly allocated slice holding prefix zero bytes followed by the
// image stream. sc, if not nil, is the scratch to use (owned by the caller);
// otherwise one is taken from the pool.
//
// spare, if not nil, is an output buffer that may be reused (see
// encodeStream). Besides the smallest stream, encodeARGB returns a buffer of
// a losing candidate (or spare itself if unused), which the caller may pass
// as spare to a later call.
func encodeARGB(argb []uint32, w, h int, cfg *Config, useCache bool, prefix int, sc *scratch, spare []byte, info *imageInfo) (best, spareOut []byte) {
	quality, method := normalize(cfg)
	p := params{
		quality:   quality,
		method:    method,
		lowEffort: method == 0,
		useCache:  useCache,
		parallel:  cfg.ThreadLevel && !cfg.LowMemory,
		interrupt: cfg.Interrupt,
	}
	if p.parallel {
		p.pairGate, p.stageGate = cfg.pairGate, cfg.stageGate
	}
	n := w * h
	var palette []uint32
	if info != nil && info.known {
		p.cleanTransparent = !cfg.Exact && info.transparent
		p.opaque = info.opaque
		palette = info.palette
	} else {
		p.opaque = true
		for _, c := range argb[:n] {
			if c < 0xff000000 {
				p.opaque = false
				if c < 0x01000000 && !cfg.Exact {
					p.cleanTransparent = true
					break
				}
			}
		}
		var palBuf [maxPaletteSize]uint32
		palette = collectPalette(argb[:n], palBuf[:0])
	}
	if cfg.LowMemory {
		p.windowCap = 1 << 16
	}
	usePalette := palette != nil
	p.nearLossless = clampInt(cfg.NearLossless, 0, 100)
	p.histoBits = getHistoBits(method, usePalette, w, h)
	p.transBits = getTransformBits(method, p.histoBits)

	var configs []crunchConfig
	if p.lowEffort {
		if usePalette {
			configs = append(configs, crunchConfig{modePalette, sortDefault})
		} else {
			configs = append(configs, crunchConfig{modeSpatialSubGreen, sortDefault})
		}
		p.rbZero = true
	} else {
		best, rbZero := analyzeEntropy(argb[:n], w, h, usePalette, len(palette), p.transBits)
		p.rbZero = rbZero
		if method == 6 && quality == 100 {
			p.tryNoCache = true
			for m := 0; m < numEntropyModes; m++ {
				if m == modePalette || m == modePaletteAndSpatial {
					if usePalette {
						configs = append(configs, crunchConfig{m, sortDefault}, crunchConfig{m, sortMinimizeDelta})
					}
					continue
				}
				configs = append(configs, crunchConfig{m, sortDefault})
			}
			// As in libwebp 1.6, rbZero (from the analysis of the guessed
			// best mode) also applies to the brute-force configurations.
		} else {
			configs = append(configs, crunchConfig{best, sortMinimizeDelta})
			if quality >= 75 && method == 5 {
				p.tryNoCache = true
				if best == modePalette {
					configs = append(configs, crunchConfig{modePaletteAndSpatial, sortMinimizeDelta})
				}
			} else if cfg.ImageHint == 3 && best == modePalette && method >= 4 {
				configs = append(configs, crunchConfig{modePaletteAndSpatial, sortMinimizeDelta})
			}
		}
	}
	if cfg.LowMemory {
		p.tryNoCache = false
	}
	// Like libwebp, images with few colors also try the box LZ77 parse
	// (which needs a second match table: skipped with LowMemory).
	p.tryBox = !p.lowEffort && !cfg.LowMemory && usePalette && len(palette) <= 16
	if usePalette {
		p.paletteSorts[sortDefault] = palette
		p.paletteSorts[sortMinimizeDelta] = paletteSortMinimizeDeltas(palette, make([]uint32, 0, len(palette)))
	}

	if sc == nil {
		sc = getScratch(n)
		defer putScratch(sc)
	}
	// The helpers of the parallel stages end with the encode (before the
	// scratch goes back to its pool).
	defer sc.crew.stop()
	if len(configs) == 1 {
		// argb is private to the caller and not needed afterwards: let the
		// transforms work in place (libwebp also transforms the picture's
		// argb in place).
		return encodeStream(argb[:n], true, w, h, &p, configs[0], prefix, sc, spare), nil
	}
	return encodeConfigs(argb[:n], w, h, &p, configs, prefix, sc, spare, p.configHelpersFor(n))
}

// hashPix approximates palette entropy with a multiplicative hash.
func hashPix(pix uint32) uint32 {
	return uint32(((uint64(pix) + uint64(pix>>19)) * 0x39c5fba7) & 0xffffffff >> 24)
}

const (
	hAlpha = iota
	hRed
	hGreen
	hBlue
	hAlphaPred
	hRedPred
	hGreenPred
	hBluePred
	hRedSubGreen
	hBlueSubGreen
	hRedPredSubGreen
	hBluePredSubGreen
	hPalette
	hTotal
)

// analyzeEntropy guesses the best entropy mode (libwebp AnalyzeEntropy).
func analyzeEntropy(argb []uint32, w, h int, usePalette bool, paletteSize, transBits int) (int, bool) {
	if usePalette && paletteSize <= 16 {
		return modePalette, true
	}
	histo := getU32(hTotal * 256)
	defer putU32(histo)
	for i := range histo {
		histo[i] = 0
	}
	var hh [hTotal][]uint32
	for i := range hh {
		hh[i] = histo[i*256 : (i+1)*256 : (i+1)*256]
	}
	pixPrev := argb[0]
	for y := 0; y < h; y++ {
		cur := argb[y*w : (y+1)*w]
		var prevRow []uint32
		if y > 0 {
			prevRow = argb[(y-1)*w : y*w]
		}
		for x, pix := range cur {
			diff := subPixels(pix, pixPrev)
			pixPrev = pix
			if diff == 0 || (prevRow != nil && pix == prevRow[x]) {
				continue
			}
			hh[hAlpha][pix>>24]++
			hh[hRed][(pix>>16)&0xff]++
			hh[hGreen][(pix>>8)&0xff]++
			hh[hBlue][pix&0xff]++
			hh[hAlphaPred][diff>>24]++
			hh[hRedPred][(diff>>16)&0xff]++
			hh[hGreenPred][(diff>>8)&0xff]++
			hh[hBluePred][diff&0xff]++
			g := pix >> 8
			hh[hRedSubGreen][((pix>>16)-g)&0xff]++
			hh[hBlueSubGreen][(pix-g)&0xff]++
			dg := diff >> 8
			hh[hRedPredSubGreen][((diff>>16)-dg)&0xff]++
			hh[hBluePredSubGreen][(diff-dg)&0xff]++
			hh[hPalette][hashPix(pix)]++
		}
	}
	hh[hRedPredSubGreen][0]++
	hh[hBluePredSubGreen][0]++
	hh[hRedPred][0]++
	hh[hGreenPred][0]++
	hh[hBluePred][0]++
	hh[hAlphaPred][0]++
	var ec [hTotal]float64
	for i := range ec {
		ec[i] = bitsEntropy(hh[i])
	}
	var e [modePalette + 1]float64
	e[modeDirect] = ec[hAlpha] + ec[hRed] + ec[hGreen] + ec[hBlue]
	e[modeSpatial] = ec[hAlphaPred] + ec[hRedPred] + ec[hGreenPred] + ec[hBluePred]
	e[modeSubGreen] = ec[hAlpha] + ec[hRedSubGreen] + ec[hGreen] + ec[hBlueSubGreen]
	e[modeSpatialSubGreen] = ec[hAlphaPred] + ec[hRedPredSubGreen] + ec[hGreenPred] + ec[hBluePredSubGreen]
	e[modePalette] = ec[hPalette]
	tiles := float64(subSampleSize(w, transBits) * subSampleSize(h, transBits))
	e[modeSpatial] += tiles * math.Log2(14)
	e[modeSpatialSubGreen] += tiles * math.Log2(24)
	e[modePalette] += float64(paletteSize * 8)
	last := modeSpatialSubGreen
	if usePalette {
		last = modePalette
	}
	best := modeDirect
	for k := modeDirect + 1; k <= last; k++ {
		if e[best] > e[k] {
			best = k
		}
	}
	pairs := [5][2]int{{hRed, hBlue}, {hRedPred, hBluePred}, {hRedSubGreen, hBlueSubGreen},
		{hRedPredSubGreen, hBluePredSubGreen}, {hRed, hBlue}}
	rb := true
	r, bl := hh[pairs[best][0]], hh[pairs[best][1]]
	for i := 1; i < 256; i++ {
		if r[i]|bl[i] != 0 {
			rb = false
			break
		}
	}
	return best, rb
}

// streamHeadroom is the initial output capacity of a stream (beyond the
// prefix): room for the transforms and their sub-images.
const streamHeadroom = 16 << 10

// encodeStream encodes src with one crunch configuration and returns a
// byte slice with prefix zero bytes followed by the image stream (with one
// spare byte of capacity for a RIFF padding byte). The stream is written
// into buf if its capacity is at least prefix+streamHeadroom (growing it
// when needed), else into a new buffer. src is modified only if mutable is
// set.
func encodeStream(src []uint32, mutable bool, w, h int, p *params, cc crunchConfig, prefix int, sc *scratch, buf []byte) []byte {
	sc.noteSize(w * h)
	sc.interrupt = p.interrupt
	sc.crew.gate = p.stageGate
	// The output is written straight into the returned buffer (no final
	// copy). It is first sized for the transforms (small sub-images), then
	// grown once to the size estimate of the main image before writing it
	// (encodeImageInternal).
	if need := prefix + streamHeadroom; cap(buf) >= need {
		buf = buf[:prefix]
		clear(buf)
	} else {
		buf = make([]byte, prefix, need)
	}
	if p.interrupted() {
		return buf
	}
	bw := &bitWriter{buf: buf}
	usePalette := cc.entropy == modePalette || cc.entropy == modePaletteAndSpatial
	useSubGreen := cc.entropy == modeSubGreen || cc.entropy == modeSpatialSubGreen
	usePredict := cc.entropy == modeSpatial || cc.entropy == modeSpatialSubGreen || cc.entropy == modePaletteAndSpatial
	useCrossColor := !p.lowEffort && !usePalette && usePredict && !p.rbZero
	quality := p.quality
	width := w
	var cur []uint32
	refsCap := -1 // initRefsCap of the main image, when known
	cacheBitsMax := 0
	if p.useCache {
		cacheBitsMax = maxColorCacheBits
	}
	if usePalette {
		pal := p.paletteSorts[cc.paletteSort]
		xbits := paletteXBits(len(pal))
		width = subSampleSize(w, xbits)
		if mutable {
			// In place: row y is read entirely before the (at most as wide)
			// bundled row y is written at y*width <= y*w, so no row is
			// overwritten before it has been read.
			cur = src[:width*h]
		} else {
			cur = sc.curBuf(width * h)
		}
		refsCap = applyPalette(src, w, h, pal, cur, sc.idx(w))
		// Write the palette transform.
		bw.putBits(1, 1)
		bw.putBits(colorIndexingTransform, 2)
		bw.putBits(uint32(len(pal)-1), 8)
		delta := make([]uint32, len(pal))
		delta[0] = pal[0]
		for i := 1; i < len(pal); i++ {
			delta[i] = subPixels(pal[i], pal[i-1])
		}
		encodeImageNoHuffman(bw, delta, len(pal), 1, 20, p.lowEffort, sc.child())
		if p.useCache && len(pal) < 1<<maxColorCacheBits {
			cacheBitsMax = log2Floor(uint32(len(pal))) + 1
		}
	} else if mutable {
		cur = src
	} else {
		cur = sc.curBuf(len(src))
		copy(cur, src)
	}

	if !usePalette && !usePredict && p.nearLossless < 100 {
		applyNearLossless(width, h, p.nearLossless, cur)
	}
	if useSubGreen {
		subtractGreen(cur)
		bw.putBits(1, 1)
		bw.putBits(subtractGreenTransform, 2)
	}
	if usePredict {
		// As in libwebp 1.6 (ApplyPredictFilter), methods 5 and 6 also
		// search smaller predictor tiles.
		maxBits := clampBits(width, h, p.transBits, minTransformBits, maxTransformBits, maxPredictorImageSize)
		minBits := clampBits(width, h, maxBits-2*max(p.method-4, 0), minTransformBits, maxTransformBits, maxPredictorImageSize)
		modes := make([]uint32, subSampleSize(width, minBits)*subSampleSize(h, minBits))
		maxQuant := 1
		if !usePalette && p.nearLossless < 100 {
			maxQuant = 1 << uint(nearLosslessBits(p.nearLossless))
		}
		// (Palette indices are opaque.)
		opaque := p.opaque || usePalette
		bits := predictorImage(width, h, minBits, maxBits, p.lowEffort, maxQuant, useSubGreen, p.cleanTransparent, opaque, cur, modes, sc,
			p.stageHelpers(width*h))
		tw, th := subSampleSize(width, bits), subSampleSize(h, bits)
		bw.putBits(1, 1)
		bw.putBits(predictorTransform, 2)
		bw.putBits(uint32(bits-minTransformBits), 3)
		encodeImageNoHuffman(bw, modes[:tw*th], tw, th, quality, p.lowEffort, sc.child())
		if p.interrupted() {
			return bw.buf
		}
	}
	if useCrossColor {
		bits := p.transBits
		img := make([]uint32, subSampleSize(width, bits)*subSampleSize(h, bits))
		bits = colorSpaceTransform(width, h, bits, quality, cur, img, sc)
		tw, th := subSampleSize(width, bits), subSampleSize(h, bits)
		bw.putBits(1, 1)
		bw.putBits(crossColorTransform, 2)
		bw.putBits(uint32(bits-minTransformBits), 3)
		encodeImageNoHuffman(bw, img[:tw*th], tw, th, quality, p.lowEffort, sc.child())
		if p.interrupted() {
			return bw.buf
		}
	}
	bw.putBits(0, 1) // no more transforms
	if usePredict {
		refsCap = -1 // cur is now the residual image
	}
	encodeImageInternal(bw, cur, width, h, p, cacheBitsMax, refsCap, sc)
	out := bw.finish()
	if len(out) == cap(out) {
		out = append(out, 0)[:len(out)] // room for a RIFF padding byte
	}
	return out
}

// refsCandidate is one backward reference parse with its cache size.
type refsCandidate struct {
	refs      []pixOrCopy
	cacheBits int
	// bits estimates the coded size of the parse with a single histogram
	// (see histoCost); the clustered meta-Huffman coding is usually
	// smaller.
	bits float64
}

// histoCost estimates the size of a parse. With raw set, distances are
// counted as linear distances like libwebp does when it compares candidate
// parses (see addRefsRawDist); this decides, as in libwebp, whether the
// cost-based parse is tried. Otherwise they are counted as the plane codes
// actually written, a better estimate used when no cost-based parse
// follows.
func histoCost(refs []pixOrCopy, xsize, cacheBits int, raw bool, sc *scratch) float64 {
	h := sc.tmpHisto(cacheBits)
	if raw {
		sc.tmpSet.addRefsRawDist(h, refs)
	} else {
		sc.tmpSet.addRefs(h, refs, xsize)
	}
	return sc.tmpSet.estimate(h)
}

// Parse types (libwebp VP8LLZ77Type).
const (
	lz77Standard = 1
	lz77RLE      = 2
	lz77Box      = 4
)

// getBackwardRefs computes the best references for argb, like libwebp 1.6's
// VP8LGetBackwardReferences (except for lowEffort, see below), from the
// matches of sc.hc (which the caller fills). With box, only the "box" LZ77
// parse (matches restricted to short 2D distances) is tried, otherwise the
// standard LZ77 and RLE ones. It returns the best parse with its color
// cache size and, when tryNoCache is set and that cache size is not 0, the
// best parse without color cache (searched separately).
func getBackwardRefs(argb []uint32, w, h int, quality int, lowEffort, box bool, cacheBitsMax int,
	tryNoCache bool, refsCap int, sc *scratch, cands []refsCandidate) []refsCandidate {
	n := w * h
	if refsCap < 0 {
		refsCap = initRefsCap(argb, w, h)
	}
	types := []int{lz77Standard, lz77RLE}
	if box {
		types = []int{lz77Box}
		sc.hcBox.fillBox(argb, w, n, &sc.hc, sc)
	}
	// Unlike libwebp, the low effort mode also tries the RLE parse and a
	// color cache (but not the cost-based parse): the low-effort hash chain
	// does not find runs, and this keeps method 0 output much smaller than
	// libwebp's for a small cost.
	cacheBuf := sc.cacheBuf(1 << maxColorCacheBits)
	trace := quality >= 25 && !lowEffort
	if !tryNoCache {
		return append(cands[:0], bestRefs(argb, w, n, quality, types, trace, cacheBitsMax, refsCap, cacheBuf, sc))
	}
	// sc.refs slots: best[0] with cache, best[1] without (tryNoCache), tmp.
	best := [2]int{0, 1}
	tmp := 2
	bestCost := [2]float64{math.Inf(1), math.Inf(1)}
	bestType := [2]int{0, 0}
	bestCB := 0
	for _, typ := range types {
		var r []pixOrCopy
		switch typ {
		case lz77Standard:
			r = backwardRefsLz77(n, argb, &sc.hc, sc.refsBuf(tmp, refsCap))
		case lz77RLE:
			r = backwardRefsRle(w, n, argb, sc.refsBuf(tmp, refsCap))
		default:
			r = backwardRefsLz77(n, argb, &sc.hcBox, sc.refsBuf(tmp, refsCap))
		}
		sc.refs[tmp] = r
		var noCacheCost float64
		if tryNoCache {
			noCacheCost = histoCost(r, w, 0, trace, sc)
			if noCacheCost < bestCost[1] {
				sc.refs[best[1]] = append(sc.refsBuf(best[1], len(r)), r...)
				bestCost[1] = noCacheCost
				bestType[1] = typ
			}
		}
		cb := bestCacheBits(argb, quality, r, cacheBitsMax, sc)
		var cost float64
		if tryNoCache && cb == 0 {
			cost = noCacheCost
		} else {
			applyColorCache(argb, cb, r, cacheBuf)
			cost = histoCost(r, w, cb, trace, sc)
		}
		if cost < bestCost[0] {
			best[0], tmp = tmp, best[0]
			bestCost[0] = cost
			bestType[0] = typ
			bestCB = cb
		}
	}
	// Improve on the simple LZ77 with the cost-based parse (only for high
	// quality, as it is costly).
	for i := 1; i >= 0; i-- {
		if i == 1 && !tryNoCache {
			continue
		}
		cb := 0
		if i == 0 {
			cb = bestCB
		}
		if (bestType[i] == lz77Standard || bestType[i] == lz77Box) && trace {
			hc := &sc.hc
			if bestType[i] == lz77Box {
				hc = &sc.hcBox
			}
			r := traceBackwards(w, n, argb, cb, hc, sc.refs[best[i]], sc.refsBuf(tmp, 0), sc)
			applyColorCache(argb, cb, r, cacheBuf)
			sc.refs[tmp] = r
			if c := histoCost(r, w, cb, true, sc); c < bestCost[i] {
				best[i], tmp = tmp, best[i]
			}
		}
		if i == 1 && bestType[0] == bestType[1] && bestCB == 0 {
			// Same parse type without cache: use the no-cache result.
			sc.refs[best[0]] = append(sc.refsBuf(best[0], len(sc.refs[best[1]])), sc.refs[best[1]]...)
			break
		}
	}
	// (A cost-based parse only replaces a candidate when cheaper, so
	// bestCost bounds the estimate of the returned parses.)
	cands = append(cands[:0], refsCandidate{sc.refs[best[0]], bestCB, bestCost[0]})
	if tryNoCache && bestCB > 0 {
		cands = append(cands, refsCandidate{sc.refs[best[1]], 0, bestCost[1]})
	}
	return cands
}

// parseRefs computes the parse of type typ of argb into refs.
func parseRefs(typ, w, n int, argb []uint32, sc *scratch, refs []pixOrCopy) []pixOrCopy {
	switch typ {
	case lz77Standard:
		return backwardRefsLz77(n, argb, &sc.hc, refs)
	case lz77RLE:
		return backwardRefsRle(w, n, argb, refs)
	}
	return backwardRefsLz77(n, argb, &sc.hcBox, refs)
}

// sparseRefs: a parse estimated at no more than one entry per sparseRefs
// pixels is sparse (see bestRefs).
const sparseRefs = 8

// bestRefs is getBackwardRefs without tryNoCache. A dense parse (a photo:
// up to one entry, 8 bytes, per pixel) is kept in a single buffer
// (sc.refs[0]): every parse type is evaluated in the same buffer, and the
// best one is computed again (the parses are deterministic) when a later
// candidate has overwritten it. Usually it has not: the last candidate
// (the RLE parse, which the residuals of a photo favor), or the cost-based
// parse, wins. A sparse parse (graphics: at most one entry per sparseRefs
// pixels, estimated) costs little memory but as much to recompute (a pass
// over all the pixels): the best one so far keeps its buffer (sc.refs[0] or
// sc.refs[1]) and the next candidate goes to the other one.
func bestRefs(argb []uint32, w, n, quality int, types []int, trace bool, cacheBitsMax, refsCap int, cacheBuf []uint32, sc *scratch) refsCandidate {
	if refsCap < n && slices.Contains(types, lz77RLE) {
		// The buffer holds the RLE parse in turn, often the longest one:
		// size it for that parse too, rather than growing it during the
		// parse (a copy, with both buffers alive).
		e := rleRefsEstimate(argb, w, n/w)
		refsCap = max(refsCap, min(n, e+e/8+4096))
	}
	sparse := refsCap <= n/sparseRefs
	var bufs [2][]pixOrCopy
	var inBuf [2]int // parse type in bufs[k] (0: none)
	cur, best := 0, 0
	buf := func(k int) []pixOrCopy {
		if bufs[k] == nil {
			bufs[k] = sc.refsBuf(k, refsCap)
		}
		return bufs[k]
	}
	bestCost := math.Inf(1)
	bestType, bestCB := 0, 0
	for _, typ := range types {
		r := parseRefs(typ, w, n, argb, sc, buf(cur))
		bufs[cur], inBuf[cur] = r, typ
		cb := bestCacheBits(argb, quality, r, cacheBitsMax, sc)
		applyColorCache(argb, cb, r, cacheBuf)
		cost := histoCost(r, w, cb, trace, sc)
		if cost < bestCost || bestType == 0 {
			bestCost, bestType, bestCB = cost, typ, cb
			best = cur
		}
		if sparse {
			cur = 1 - best
		}
	}
	redo := func(r []pixOrCopy) []pixOrCopy {
		r = parseRefs(bestType, w, n, argb, sc, r)
		applyColorCache(argb, bestCB, r, cacheBuf)
		return r
	}
	r := bufs[best]
	if inBuf[best] != bestType {
		r = redo(r)
	}
	// Improve on the simple LZ77 with the cost-based parse (only for high
	// quality, as it is costly).
	if (bestType == lz77Standard || bestType == lz77Box) && trace {
		hc := &sc.hc
		if bestType == lz77Box {
			hc = &sc.hcBox
		}
		// traceBackwards reads its input parse only before it writes its
		// output: both can share the buffer of a dense parse.
		out := r[:0]
		if sparse {
			out = buf(1 - best)[:0]
		}
		t := traceBackwards(w, n, argb, bestCB, hc, r, out, sc)
		applyColorCache(argb, bestCB, t, cacheBuf)
		switch {
		case histoCost(t, w, bestCB, true, sc) < bestCost:
			if sparse {
				bufs[1-best] = t
				best = 1 - best
			}
			r = t
		case sparse:
			bufs[1-best] = t // (keeps its capacity)
		default:
			r = redo(t)
		}
		bufs[best] = r
	}
	for k := range bufs {
		if bufs[k] != nil {
			sc.refs[k] = bufs[k]
		}
	}
	// (A cost-based parse only replaces a candidate when cheaper, so
	// bestCost bounds the estimate of the returned parse.)
	return refsCandidate{r, bestCB, bestCost}
}

// encodeImageNoHuffman encodes a sub-image (transform data, entropy image or
// palette) without color cache and meta Huffman codes. As in libwebp,
// lowEffort only affects the match search (hash chain).
func encodeImageNoHuffman(bw *bitWriter, argb []uint32, w, h int, quality int, lowEffort bool, sc *scratch) {
	n := w * h
	sc.hc.fill(argb, w, h, quality, lowEffort, 0)
	refsCap := initRefsCap(argb, w, h)
	r0 := backwardRefsLz77(n, argb, &sc.hc, sc.refsBuf(0, refsCap))
	sc.refs[0] = r0
	r1 := backwardRefsRle(w, n, argb, sc.refsBuf(1, refsCap))
	sc.refs[1] = r1
	best := r0
	trace := quality >= 25
	bestCost := histoCost(r0, w, 0, trace, sc)
	if c := histoCost(r1, w, 0, trace, sc); c < bestCost {
		best, bestCost = r1, c
	} else if trace {
		r2 := traceBackwards(w, n, argb, 0, &sc.hc, r0, sc.refsBuf(2, 0), sc)
		sc.refs[2] = r2
		if c := histoCost(r2, w, 0, true, sc); c < bestCost {
			best = r2
		}
	}
	sc.out.init(1, 0)
	sc.out.addRefs(&sc.out.h[0], best, w)
	bw.putBits(0, 1) // no color cache
	codes := buildCodes(&sc.out, sc)
	for i := range codes {
		sc.huff.storeHuffmanCode(bw, &codes[i])
		clearIfOneSymbol(&codes[i])
	}
	writeImageData(bw, w, best, 0, nil, codes)
}

// buildCodes creates the 5 Huffman codes of every histogram in s.
func buildCodes(s *histoSet, sc *scratch) []huffCode {
	ng := len(s.h)
	per := s.litLen + 3*256 + numDistanceCodes
	total := ng * per
	if cap(sc.lens) < total {
		sc.lens = make([]uint8, total)
		sc.codes = make([]uint16, total)
	}
	lens := sc.lens[:total]
	codes := sc.codes[:total]
	if cap(sc.hcodes) < 5*ng {
		sc.hcodes = make([]huffCode, 5*ng)
	}
	hc := sc.hcodes[:5*ng]
	sizes := [5]int{s.litLen, 256, 256, 256, numDistanceCodes}
	for g := 0; g < ng; g++ {
		d := s.h[g].d
		off := g * per
		hoff := 0
		for k := 0; k < 5; k++ {
			sz := sizes[k]
			c := &hc[5*g+k]
			c.lengths = lens[off : off+sz]
			c.codes = codes[off : off+sz]
			sc.huff.createHuffmanTree(d[hoff:hoff+sz], 15, c)
			off += sz
			hoff += sz
		}
	}
	return hc
}

// encodeImageInternal encodes the main (transformed) image with color cache
// and meta Huffman codes, choosing the smallest of the candidate parses.
// Like libwebp, images with at most 16 colors also try the "box" LZ77
// parse.
func encodeImageInternal(bw *bitWriter, argb []uint32, w, h int, p *params, cacheBitsMax, refsCap int, sc *scratch) {
	if refsCap < 0 {
		refsCap = initRefsCap(argb, w, h)
	}
	sc.hc.fillPar(argb, w, h, p.quality, p.lowEffort, p.windowCap, p.stageHelpers(w*h), sc)
	if p.interrupted() {
		return
	}
	var candBuf [2]refsCandidate
	cands := getBackwardRefs(argb, w, h, p.quality, p.lowEffort, false, cacheBitsMax, p.tryNoCache, refsCap, sc, candBuf[:0])
	if p.interrupted() {
		return
	}
	if len(cands) == 1 && !p.tryBox {
		bw.reserve(mainImageReserve(cands[0].bits))
		writeMainImage(bw, w, h, p, cands[0], sc)
		return
	}
	// Write each candidate into the spare writer, keeping the smallest.
	bestIdx := -1
	try := func(c refsCandidate) {
		i := 0
		if bestIdx == 0 {
			i = 1
		}
		t := &sc.bwTmp[i]
		t.reset()
		writeMainImage(t, w, h, p, c, sc)
		if bestIdx < 0 || t.numBits() < sc.bwTmp[bestIdx].numBits() {
			bestIdx = i
		}
	}
	for _, c := range cands {
		try(c)
	}
	if p.tryBox && !p.interrupted() {
		cands = getBackwardRefs(argb, w, h, p.quality, p.lowEffort, true, cacheBitsMax, p.tryNoCache, refsCap, sc, candBuf[:0])
		for _, c := range cands {
			try(c)
		}
	}
	// Exact size (plus a RIFF padding byte).
	bw.reserve(len(sc.bwTmp[bestIdx].buf) + 9)
	bw.appendWriter(&sc.bwTmp[bestIdx])
}

// mainImageReserve returns the number of bytes to reserve in the output for
// the main image of a parse whose single-histogram size estimate is bits:
// the estimate plus a 1/8 margin. The clustered stream is usually 0-30%
// smaller than the estimate, up to 8% larger for low-effort encodes of
// images with transparency; when it does not fit, the writer grows by
// append.
func mainImageReserve(bits float64) int {
	b := bits / 8
	if !(b < 1<<30) { // also NaN
		b = 1 << 30
	}
	return int(b+b/8) + 4096
}

func writeMainImage(bw *bitWriter, w, h int, p *params, c refsCandidate, sc *scratch) {
	if c.cacheBits > 0 {
		bw.putBits(1, 1)
		bw.putBits(uint32(c.cacheBits), 4)
	} else {
		bw.putBits(0, 1)
	}
	hb := p.histoBits
	sc.clus.interrupt, sc.clus.crew = p.interrupt, &sc.crew
	ng := sc.clus.buildHistoImage(w, h, c.refs, p.quality, p.lowEffort, hb, c.cacheBits, &sc.out, p.remapHelpers())
	sc.clus.interrupt, sc.clus.crew = nil, nil
	if p.interrupted() {
		return
	}
	var symbols []uint16
	if ng > 1 {
		// Reduce the sampling of the entropy image if it is made of uniform
		// squares (libwebp 1.6 VP8LOptimizeSampling).
		syms := sc.clus.symbols
		hb = optimizeSampling(syms, w, h, hb, maxHuffmanBits)
		syms = syms[:subSampleSize(w, hb)*subSampleSize(h, hb)]
		bw.putBits(1, 1)
		bw.putBits(uint32(hb-2), 3)
		img := make([]uint32, len(syms))
		for i, s := range syms {
			img[i] = uint32(s) << 8
		}
		encodeImageNoHuffman(bw, img, subSampleSize(w, hb), subSampleSize(h, hb), p.quality, p.lowEffort, sc.child())
		symbols = syms
	} else {
		bw.putBits(0, 1)
	}
	codes := buildCodes(&sc.out, sc)
	for i := range codes {
		sc.huff.storeHuffmanCode(bw, &codes[i])
		clearIfOneSymbol(&codes[i])
	}
	if ng > 1 {
		writeImageData(bw, w, c.refs, hb, symbols, codes)
	} else {
		writeImageData(bw, w, c.refs, 0, nil, codes)
	}
}

// imgWriter is the state of the writeImageData kernels (dsp_write_amd64.go,
// dsp_arm64.go): the bit writer, the position in the image and the current
// tile and its codes (g, the 5 codes of the tile's histogram group), with
// the image constants.
type imgWriter struct {
	buf          *byte // the bit writer's buffer, from its start
	pos, limit   int   // its length; no reference is written past limit
	acc, nbits   uint64
	x, y         int
	tileX, tileY int
	g            *huffCode
	w, hb        int
	tileMask     int
	hx           int
	symbols      *uint16
	nsym         int
	codes        *huffCode
	ngroups      int
	len0, len4   int // the entries every group has in its codes 0 and 4
	err          int
}

// writeImageDataGo writes the entropy-coded pixels. It is the Go reference
// of writeImageData (dsp_write_amd64.go, dsp_arm64.go, dsp_generic.go).
func writeImageDataGo(bw *bitWriter, w int, refs []pixOrCopy, histoBits int, symbols []uint16, codes []huffCode) {
	x, y := 0, 0
	tileMask := 0
	hx := 0
	if symbols != nil {
		tileMask = ^((1 << uint(histoBits)) - 1)
		hx = subSampleSize(w, histoBits)
	}
	tileX, tileY := -1, -1
	g := codes[0:5]
	if symbols == nil {
		tileX, tileY = 0, 0
	}
	for _, r := range refs {
		if symbols != nil && (x&tileMask != tileX || y&tileMask != tileY) {
			tileX = x & tileMask
			tileY = y & tileMask
			ix := int(symbols[(y>>uint(histoBits))*hx+(x>>uint(histoBits))])
			g = codes[5*ix : 5*ix+5]
		}
		l := 1
		switch r.mode() {
		case modeLiteral:
			a := r.val
			gr := (a >> 8) & 0xff
			rd := (a >> 16) & 0xff
			bl := a & 0xff
			al := a >> 24
			c0, c1, c2, c3 := &g[0], &g[1], &g[2], &g[3]
			n0, n1 := uint(c0.lengths[gr]), uint(c1.lengths[rd])
			bw.putBits(uint32(c0.codes[gr])|uint32(c1.codes[rd])<<n0, n0+n1)
			n2, n3 := uint(c2.lengths[bl]), uint(c3.lengths[al])
			bw.putBits(uint32(c2.codes[bl])|uint32(c3.codes[al])<<n2, n2+n3)
		case modeCache:
			s := numLiteralCodes + numLengthCodes + r.val
			bw.putBits(uint32(g[0].codes[s]), uint(g[0].lengths[s]))
		default:
			l = r.length()
			code, nb, extra := prefixEncode(l)
			s := numLiteralCodes + code
			bw.putBits(uint32(g[0].codes[s]), uint(g[0].lengths[s]))
			bw.putBits(uint32(extra), uint(nb))
			dcode, dnb, dextra := prefixEncode(distanceToPlaneCode(w, int(r.val)))
			bw.putBits(uint32(g[4].codes[dcode]), uint(g[4].lengths[dcode]))
			bw.putBits(uint32(dextra), uint(dnb))
		}
		x += l
		for x >= w {
			x -= w
			y++
		}
	}
}
