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

package container

// Algorithm adapted from libwebp (BSD-3-Clause): src/demux/demux.c
// (WebPDemuxer, MemBuffer, ParseVP8X, ParseVP8XChunks, ParseSingleImage,
// ParseAnimationFrame, StoreFrame, IsValidExtendedFormat).

import (
	"encoding/binary"
	"math"
	"strconv"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

const (
	// animChunkSize is the size of the ANIM payload that is read
	// (libwebp's ANIM_CHUNK_SIZE): background color and loop count.
	animChunkSize = 6
	// allValidFlags are the VP8X flags libwebp knows (ALL_VALID_FLAGS);
	// the demuxer rejects a file with any other bit set.
	allValidFlags = alphaFlag | animationFlag | iccpFlag | exifFlag | xmpFlag
	// demuxHeaderSize is the input ReadHeader needs: the RIFF header and
	// one chunk header.
	demuxHeaderSize = riffHeaderSize + chunkHeaderSize
	// interruptEvery is how many ANMF chunks the demuxer walks between two
	// calls of DemuxLimits.Interrupt.
	interruptEvery = 1024
)

// Limit names a bound that DemuxLimits sets.
type Limit int

const (
	// LimitPixels bounds the canvas area (DemuxLimits.MaxPixels).
	LimitPixels Limit = iota + 1
	// LimitFrames bounds the number of frames (DemuxLimits.MaxFrames).
	LimitFrames
	// LimitTotalPixels bounds the frames times the pixels each frame costs
	// (DemuxLimits.MaxTotalPixels).
	LimitTotalPixels
)

// String returns the name of the DemuxLimits field that sets l.
func (l Limit) String() string {
	switch l {
	case LimitPixels:
		return "MaxPixels"
	case LimitFrames:
		return "MaxFrames"
	case LimitTotalPixels:
		return "MaxTotalPixels"
	}
	return "Limit(" + strconv.Itoa(int(l)) + ")"
}

// DemuxLimits are the hooks through which the caller bounds the work and
// the memory of Demux and DemuxFirst. A maximum of zero or less sets no
// bound. Each bound is checked before anything that grows with the
// quantity it bounds is allocated: MaxPixels right after GetFeatures,
// MaxFrames and MaxTotalPixels on every frame of a walk that only counts
// them, before Demux allocates its table.
type DemuxLimits struct {
	// MaxPixels bounds the canvas area, width × height as GetFeatures
	// reports them. It is checked right after GetFeatures, before any
	// other check of the demuxer, so that the verdict depends only on the
	// features: an input whose features pass GetFeatures and exceed
	// MaxPixels fails with the limit, whatever follows its headers.
	//
	// That holds for every input GetFeatures accepts: an animation, a
	// still image with or without VP8X, a raw bitstream. So a still image
	// that ends after its VP8X chunk fails with the limit, where Parse
	// fails with NOT_ENOUGH_DATA. A caller that must report Parse's error
	// for such a file checks the area of a still image after Parse, and
	// sets MaxPixels for animations only.
	MaxPixels int64
	// MaxFrames bounds the number of frames. It is exceeded by frame
	// MaxFrames+1.
	MaxFrames int64
	// MaxTotalPixels bounds the number of frames times the pixels each one
	// costs: the larger of the canvas area and OutputPixels.
	MaxTotalPixels int64
	// OutputPixels is the area of the image each frame is rendered to,
	// when it is larger than the canvas (an upscale).
	OutputPixels int64

	// Exceeded makes the error for a bound that the input exceeds: l names
	// it, max is its value and value what the input needs, exactly. Once
	// MaxFrames or MaxTotalPixels is exceeded, the demuxer only counts the
	// frames that follow, so that value is the count of the whole input:
	// up to its end, or to the first error in its structure. If both are
	// exceeded, l names the one exceeded first (MaxFrames, if both are by
	// the same frame).
	//
	// Exceeded must return an error. If it is nil, or returns nil, the
	// demuxer returns a *status.Error with code VP8_STATUS_OUT_OF_MEMORY:
	// an exceeded bound never lets the input through.
	Exceeded func(l Limit, value, max int64) error
	// Interrupt, if not nil, is called every 1024 ANMF chunks of a walk
	// (Demux walks the input twice). An error it returns stops the
	// demuxer and is returned as it is, even past an exceeded limit.
	Interrupt func() error
}

// Frame is a frame of a demuxed file, as libwebp's WebPDemuxer iterator
// (WebPIterator) describes it.
type Frame struct {
	// Fragment is the frame's bitstream as WebPDecode takes it: its ALPH
	// chunk (if any) and VP8 chunk, or its VP8L chunk, headers and padding
	// included; for a raw bitstream (no RIFF header), the whole input. It
	// aliases the input, and its capacity is its length.
	Fragment []byte
	// X and Y are the frame's offset on the canvas.
	X, Y int32
	// Width and Height are the frame's size, from its bitstream (the size
	// in the ANMF chunk is not used, like libwebp).
	Width, Height int32
	// Duration is the frame's duration in milliseconds.
	Duration int32
	// DisposeBackground reports that the frame's rectangle is cleared to
	// the background after it is shown (WEBP_MUX_DISPOSE_BACKGROUND).
	DisposeBackground bool
	// Blend reports that the frame is alpha-blended over the canvas
	// (WEBP_MUX_BLEND), rather than replacing its rectangle.
	Blend bool
	// HasAlpha reports an ALPH chunk or a VP8L alpha hint. Like libwebp,
	// a still image with an ALPH chunk but without the VP8X alpha flag (a
	// file without VP8X has none) loses the chunk: Fragment is the image
	// chunk alone, and HasAlpha is false, even with a VP8L alpha hint.
	HasAlpha bool
}

// Demuxed is what libwebp's WebPDemux and WebPDemuxGetI report of a file.
type Demuxed struct {
	// CanvasWidth and CanvasHeight are the canvas size: the VP8X canvas,
	// or the frame size for a file without VP8X.
	CanvasWidth, CanvasHeight int
	// Flags are the VP8X flags; for a file without VP8X, the alpha flag
	// when its frame has alpha.
	Flags byte
	// LoopCount is the ANIM loop count, 1 without ANIM. With a 5-byte
	// ANIM chunk its high byte is the chunk's padding byte, like libwebp.
	LoopCount int
	// Background is the ANIM background color as libwebp reads it, the
	// little-endian value of its bytes (blue, green, red, alpha in the
	// file); 0xFFFFFFFF without ANIM.
	Background uint32
	// FrameCount is the number of frames.
	FrameCount int
	// First is frame 1.
	First Frame
	// Frames are all the frames, First included; nil from DemuxFirst.
	Frames []Frame
}

// HasAnimation reports the VP8X animation flag.
func (d *Demuxed) HasAnimation() bool { return d.Flags&animationFlag != 0 }

// Demux demuxes a complete WebP file like libwebp's WebPAnimDecoderNew
// does before it allocates its canvases: WebPGetFeatures, then WebPDemux
// (not WebPDemuxPartial). It accepts the inputs that libwebp 1.6.0
// accepts there and returns the frame table WebPDemux builds; a still
// image, with or without VP8X, and a raw VP8/VP8L bitstream are one
// frame. Unlike libwebp, it keeps no unknown chunks and no metadata.
//
// lim, if not nil, bounds the work and memory: see DemuxLimits. The frames
// are walked twice: once to check them and the limits while only counting
// them, and once, after that, to fill a table of exactly that many
// frames, the only allocation that grows with the input. If data changes
// between the walks (the caller must not let it), Demux fails rather than
// return a table, a canvas or flags that the first walk did not check.
//
// Errors are *status.Error, except those of lim's hooks: GetFeatures'
// errors as they are; NOT_ENOUGH_DATA for an input shorter than its RIFF
// header declares; BITSTREAM_ERROR for any other input libwebp rejects.
func Demux(data []byte, lim *DemuxLimits) (Demuxed, error) {
	var d demuxer
	if err := d.run(data, lim); err != nil {
		return Demuxed{}, err
	}
	again := demuxer{fill: true, table: make([]Frame, 0, d.frames)}
	if err := again.run(data, lim); err != nil {
		return Demuxed{}, err
	}
	// The limits were checked on the first walk's canvas and count, so the
	// result must have them. The walks differ only if data changed between
	// them.
	if len(again.table) != d.frames || again.canvasW != d.canvasW || again.canvasH != d.canvasH || again.flags != d.flags {
		return Demuxed{}, errInputChanged()
	}
	r := again.result()
	r.Frames = again.table
	return r, nil
}

// DemuxFirst is Demux without the frame table: it checks every frame as
// Demux does and counts them, but keeps only frame 1 (Demuxed.First) and
// allocates nothing on success, whatever the number of frames.
func DemuxFirst(data []byte, lim *DemuxLimits) (Demuxed, error) {
	var d demuxer
	if err := d.run(data, lim); err != nil {
		return Demuxed{}, err
	}
	return d.result(), nil
}

// demuxer is the state of one walk. It ports libwebp's WebPDemuxer and
// MemBuffer (src/demux/demux.c) for complete input, without the frame
// list: each frame is checked when it is added, as IsValidExtendedFormat
// would check it at the end, and then counted, and kept only if it is
// frame 1 or a table is being filled.
type demuxer struct {
	// data is the input, cut at the end of the RIFF payload: libwebp's
	// riff_end and, for complete input, its end too.
	data  []byte
	start int // the offset of the next byte to read (mem->start)

	isExt            bool // a VP8X chunk was found (is_ext_format)
	flags            byte
	canvasW, canvasH int
	loop             int
	bg               uint32

	frames int // frames added (num_frames), past the limits included
	anmf   int // ANMF chunks walked, for Interrupt

	lim         *DemuxLimits
	over        Limit // the limit exceeded first, 0 if none
	interrupted bool  // the walk ended with an error of lim.Interrupt

	first Frame
	// fill marks the second walk of Demux, which appends every frame to
	// table. It checks no limit and only calls Interrupt: the first walk
	// has checked them, and Demux fails unless this walk finds the same
	// canvas, flags and frame count.
	fill  bool
	table []Frame
}

// demuxFrame is a frame being parsed: libwebp's Frame.
type demuxFrame struct {
	x, y, w, h, dur  int
	dispose, noBlend bool
	hasAlpha         bool
	num              int // frame_num, 0 while the frame has no chunk
	// The image and alpha chunks (img_components[0] and [1]): offset and
	// size of the chunk, header and padding included; size 0 if none.
	imgOff, imgSize     int
	alphaOff, alphaSize int
}

func errDemux(msg string) error { return status.Bitstream("demux: " + msg) }

// errInputChanged is the error of Demux if its two walks of the input
// differ, which only a change of the input between them can cause.
func errInputChanged() error { return errDemux("input changed while it was read") }

// run demuxes data like WebPAnimDecoderNew followed by WebPDemuxInternal
// with allow_partial = 0.
func (d *demuxer) run(data []byte, lim *DemuxLimits) error {
	d.lim = lim
	d.loop = 1
	d.bg = 0xffffffff

	// WebPAnimDecoderNew validates the input with WebPGetFeatures first.
	feat, err := GetFeatures(data)
	if err != nil {
		return err
	}
	if lim != nil && lim.MaxPixels > 0 && !d.fill {
		if area := int64(feat.Width) * int64(feat.Height); area > lim.MaxPixels {
			return lim.exceeded(LimitPixels, area, lim.MaxPixels)
		}
	}

	// ReadHeader.
	if len(data) < demuxHeaderSize {
		return status.NotEnoughData("demux: not enough data for a WebP header")
	}
	// ReadHeader fails with PARSE_ERROR without the RIFF and WEBP tags or
	// with a RIFF size out of [8, MAX_CHUNK_PAYLOAD]. For an input that
	// GetFeatures accepts, that is an input without the RIFF tag: the
	// WEBP tag and a size in [12, MAX_CHUNK_PAYLOAD] come with it.
	if !tagIs(data, "RIFF") {
		// CreateRawImageDemuxer: WebPGetFeatures of the whole input,
		// which has just succeeded, makes it one frame.
		d.canvasW, d.canvasH = feat.Width, feat.Height
		if feat.HasAlpha {
			d.flags |= alphaFlag
		}
		d.data = data
		f := demuxFrame{
			w: feat.Width, h: feat.Height, hasAlpha: feat.HasAlpha,
			num: 1, imgSize: len(data),
		}
		return d.finish(d.addFrame(&f))
	}
	riffEnd := uint64(binary.LittleEndian.Uint32(data[4:])) + chunkHeaderSize
	if uint64(len(data)) < riffEnd {
		// WebPDemux does not take partial input.
		return status.NotEnoughData("demux: truncated RIFF")
	}
	d.data = data[:riffEnd]
	d.start = riffHeaderSize

	switch hdr := d.data[d.start:]; {
	case tagIs(hdr, "VP8 "), tagIs(hdr, "VP8L"):
		err = d.parseSingleImage()
	case tagIs(hdr, "VP8X"):
		err = d.parseVP8X()
		if err == nil && d.frames == 0 {
			err = errDemux("no frames")
		}
	default:
		err = errDemux("unknown first chunk")
	}
	return d.finish(err)
}

// finish returns the error of a walk that ended with err: the limit
// exceeded first, if any, unless err comes from Interrupt.
func (d *demuxer) finish(err error) error {
	if d.over == 0 || d.interrupted {
		return err
	}
	frames := int64(d.frames)
	if d.over == LimitFrames {
		return d.lim.exceeded(LimitFrames, frames, d.lim.MaxFrames)
	}
	return d.lim.exceeded(LimitTotalPixels, mulSat(frames, d.frameCost()), d.lim.MaxTotalPixels)
}

func (d *demuxer) result() Demuxed {
	return Demuxed{
		CanvasWidth:  d.canvasW,
		CanvasHeight: d.canvasH,
		Flags:        d.flags,
		LoopCount:    d.loop,
		Background:   d.bg,
		FrameCount:   d.frames,
		First:        d.first,
	}
}

// avail is the input left inside the RIFF payload (MemDataSize and, for
// complete input, riff_end - start).
func (d *demuxer) avail() int { return len(d.data) - d.start }

// sizeIsInvalid mirrors SizeIsInvalid: size exceeds the RIFF payload left.
func (d *demuxer) sizeIsInvalid(size uint32) bool { return uint64(size) > uint64(d.avail()) }

// readChunkHeader reads the chunk header at d.start: its tag and its size
// with the padding byte. It mirrors the checks of ParseVP8XChunks and
// StoreFrame: the size is at most MAX_CHUNK_PAYLOAD and, padded, fits in
// the RIFF payload. The caller has checked that the header fits.
func (d *demuxer) readChunkHeader() (hdr []byte, padded int, err error) {
	hdr = d.data[d.start : d.start+chunkHeaderSize]
	d.start += chunkHeaderSize
	size := binary.LittleEndian.Uint32(hdr[4:])
	if size > maxChunkPayload {
		return nil, 0, errDemux("invalid chunk size")
	}
	size += size & 1
	if d.sizeIsInvalid(size) {
		return nil, 0, errDemux("chunk exceeds the RIFF size")
	}
	return hdr, int(size), nil
}

// nextChunk mirrors the end of the loops of ParseVP8XChunks and
// StoreFrame: done at the end of the RIFF payload, which must not end
// with less than a chunk header.
func (d *demuxer) nextChunk() (done bool, err error) {
	if d.start == len(d.data) {
		return true, nil
	}
	if d.avail() < chunkHeaderSize {
		return false, errDemux("less than a chunk header at the end of the RIFF payload")
	}
	return false, nil
}

// parseVP8X mirrors ParseVP8X.
//
// GetFeatures has checked what ParseVP8X checks but the RIFF size: the
// chunk is VP8X_CHUNK_SIZE bytes and the canvas has fewer than 2^32
// pixels. The RIFF payload holds the chunk header (riff_end is 20 bytes
// at least).
func (d *demuxer) parseVP8X() error {
	d.isExt = true
	d.start += chunkHeaderSize
	if d.sizeIsInvalid(vp8xChunkSize) {
		return errDemux("VP8X chunk exceeds the RIFF size")
	}
	b := d.data[d.start:]
	d.flags = b[0]
	d.canvasW = 1 + int(le24(b[4:]))
	d.canvasH = 1 + int(le24(b[7:]))
	d.start += vp8xChunkSize
	// IsValidExtendedFormat checks the flags at the end; they are known
	// here already.
	if d.flags&^allValidFlags != 0 {
		return errDemux("reserved VP8X flags set")
	}
	if d.avail() < chunkHeaderSize {
		return errDemux("no chunk after VP8X")
	}
	return d.parseVP8XChunks()
}

// parseVP8XChunks mirrors ParseVP8XChunks. Unknown and metadata chunks
// are skipped, not kept.
func (d *demuxer) parseVP8XChunks() error {
	isAnim := d.flags&animationFlag != 0
	animChunks := 0
	for {
		chunkStart := d.start
		hdr, padded, err := d.readChunkHeader()
		if err != nil {
			return err
		}
		switch {
		case tagIs(hdr, "VP8X"):
			return errDemux("second VP8X chunk")
		case tagIs(hdr, "ALPH"), tagIs(hdr, "VP8 "), tagIs(hdr, "VP8L"):
			// All the frames of an animation are in ANMF chunks.
			if animChunks > 0 || isAnim {
				return errDemux("image chunk outside ANMF in an animation")
			}
			d.start = chunkStart
			if err := d.parseSingleImage(); err != nil {
				return err
			}
		case tagIs(hdr, "ANIM"):
			if padded < animChunkSize {
				return errDemux("ANIM chunk too small")
			}
			if animChunks == 0 {
				// The first ANIM chunk wins.
				animChunks++
				d.bg = binary.LittleEndian.Uint32(d.data[d.start:])
				d.loop = int(binary.LittleEndian.Uint16(d.data[d.start+4:]))
			}
			d.start += padded
		case tagIs(hdr, "ANMF"):
			if animChunks == 0 {
				return errDemux("ANMF chunk before ANIM")
			}
			if d.anmf++; d.anmf%interruptEvery == 0 && d.lim != nil && d.lim.Interrupt != nil {
				if err := d.lim.Interrupt(); err != nil {
					d.interrupted = true
					return err
				}
			}
			if err := d.parseAnimationFrame(padded); err != nil {
				return err
			}
		default:
			d.start += padded
		}
		if done, err := d.nextChunk(); done || err != nil {
			return err
		}
	}
}

// parseSingleImage mirrors ParseSingleImage: a still image, the first
// chunk of a file without VP8X or a top-level image chunk after VP8X.
func (d *demuxer) parseSingleImage() error {
	if d.frames > 0 {
		return errDemux("second still image")
	}
	// The caller has checked that a chunk header fits.
	var f demuxFrame
	if err := d.storeFrame(1, &f); err != nil {
		return err
	}
	if d.flags&alphaFlag == 0 && f.alphaSize > 0 {
		// Clear any alpha when the alpha flag is missing.
		f.alphaOff, f.alphaSize = 0, 0
		f.hasAlpha = false
	}
	if !d.isExt && f.w > 0 && f.h > 0 {
		// The frame makes the canvas of a file without VP8X.
		d.canvasW, d.canvasH = f.w, f.h
		if f.hasAlpha {
			d.flags |= alphaFlag
		}
	}
	return d.addFrame(&f)
}

// parseAnimationFrame mirrors ParseAnimationFrame (and NewFrame). padded
// is the padded size of the ANMF chunk, which fits in the RIFF payload.
func (d *demuxer) parseAnimationFrame(padded int) error {
	if padded < anmfHeaderSize || d.avail() < anmfHeaderSize {
		return errDemux("ANMF chunk too small")
	}
	b := d.data[d.start : d.start+anmfHeaderSize]
	f := demuxFrame{
		x:       2 * int(le24(b[0:])),
		y:       2 * int(le24(b[3:])),
		w:       1 + int(le24(b[6:])),
		h:       1 + int(le24(b[9:])),
		dur:     int(le24(b[12:])),
		dispose: b[15]&1 != 0,
		noBlend: b[15]&2 != 0,
	}
	d.start += anmfHeaderSize
	if uint64(f.w)*uint64(f.h) >= maxImageArea {
		return errDemux("ANMF frame too large")
	}
	// The ANMF size only bounds the chunks of the frame: whatever the
	// frame leaves of it is walked as top-level chunks.
	payload := padded - anmfHeaderSize
	start := d.start
	if err := d.storeFrame(d.frames+1, &f); err != nil {
		return err
	}
	if d.start-start > payload {
		return errDemux("frame exceeds its ANMF chunk")
	}
	// A frame is added only to an animation, and only if it has a chunk:
	// an ANMF chunk without ALPH, VP8 or VP8L is dropped.
	if d.flags&animationFlag != 0 && f.num > 0 {
		return d.addFrame(&f)
	}
	return nil
}

// storeFrame mirrors StoreFrame for complete input: it reads the ALPH and
// image chunks of a frame from d.start, and stops at the first other
// chunk, which it leaves to the caller. StoreFrame's min_size, the
// payload of an ANMF chunk, is always there in complete input: the
// caller has checked that the chunk fits in the RIFF payload.
func (d *demuxer) storeFrame(num int, f *demuxFrame) error {
	if d.avail() < chunkHeaderSize {
		return errDemux("truncated frame")
	}
	alphaChunks, imageChunks := 0, 0
	for {
		chunkStart := d.start
		hdr, padded, err := d.readChunkHeader()
		if err != nil {
			return err
		}
		chunkSize := chunkHeaderSize + padded
		isVP8L := tagIs(hdr, "VP8L")
		switch {
		case tagIs(hdr, "ALPH") && alphaChunks == 0:
			alphaChunks++
			f.alphaOff, f.alphaSize = chunkStart, chunkSize
			f.hasAlpha = true
			f.num = num
			d.start += padded
		case isVP8L && alphaChunks > 0:
			return errDemux("VP8L chunk after ALPH")
		case (isVP8L || tagIs(hdr, "VP8 ")) && imageChunks == 0:
			feat, err := GetFeatures(d.data[chunkStart : chunkStart+chunkSize])
			if err != nil {
				return errDemux("invalid frame bitstream: " + err.Error())
			}
			imageChunks++
			f.imgOff, f.imgSize = chunkStart, chunkSize
			f.w, f.h = feat.Width, feat.Height
			f.hasAlpha = f.hasAlpha || feat.HasAlpha
			f.num = num
			d.start += padded
		default:
			// Another chunk (a second ALPH or image chunk included) ends
			// the frame; it is read again one level up.
			d.start = chunkStart
			return nil
		}
		if done, err := d.nextChunk(); done || err != nil {
			return err
		}
	}
}

// addFrame checks f as IsValidSimpleFormat or IsValidExtendedFormat
// checks a frame, counts it and checks the limits; then it keeps f if it
// is frame 1 or a table is being filled.
//
// libwebp rejects a frame that is not complete (!complete_): in complete
// input, one without an image chunk. An ANMF frame with only an ALPH
// chunk has the size of its ANMF chunk, so the check is on the image
// chunk, not on the size; the size check, which cannot fail after
// GetFeatures, stays as a guard for frame. Two more checks of
// IsValidExtendedFormat cannot fail here, so they are not made: only
// parseSingleImage adds a frame to a still image, and only once; and
// GetFeatures has checked that the image of a still VP8X file, its first
// image chunk, has the size of the canvas (CheckFrameBounds, exact).
func (d *demuxer) addFrame(f *demuxFrame) error {
	if f.imgSize == 0 || f.w <= 0 || f.h <= 0 {
		return errDemux("frame without an image")
	}
	if d.isExt {
		if f.alphaSize > 0 && f.alphaOff > f.imgOff {
			return errDemux("ALPH chunk after the image chunk")
		}
		// CheckFrameBounds, not exact, for an animation.
		if d.flags&animationFlag != 0 && (f.x+f.w > d.canvasW || f.y+f.h > d.canvasH) {
			return errDemux("frame outside the canvas")
		}
	}
	d.frames++
	if lim := d.lim; lim != nil && d.over == 0 && !d.fill {
		// Once a limit is exceeded, the walk goes on only to count the
		// frames (finish reports the limit), and keeps none: only
		// the walk that fills a table keeps them all, and it does not
		// check the limits.
		n := int64(d.frames)
		if lim.MaxFrames > 0 && n > lim.MaxFrames {
			d.over = LimitFrames
		} else if lim.MaxTotalPixels > 0 && mulSat(n, d.frameCost()) > lim.MaxTotalPixels {
			d.over = LimitTotalPixels
		}
	}
	if d.frames == 1 {
		d.first = d.frame(f)
	}
	if d.fill {
		if len(d.table) == cap(d.table) {
			// The first walk counted fewer frames: data has changed.
			return errInputChanged()
		}
		d.table = append(d.table, d.frame(f))
	}
	return nil
}

// frame returns f as a Frame: its fragment is GetFramePayload's.
func (d *demuxer) frame(f *demuxFrame) Frame {
	s, e := f.imgOff, f.imgOff+f.imgSize
	if f.alphaSize > 0 {
		s = f.alphaOff
	}
	return Frame{
		Fragment:          d.data[s:e:e],
		X:                 int32(f.x),
		Y:                 int32(f.y),
		Width:             int32(f.w),
		Height:            int32(f.h),
		Duration:          int32(f.dur),
		DisposeBackground: f.dispose,
		Blend:             !f.noBlend,
		HasAlpha:          f.hasAlpha,
	}
}

// frameCost is what a frame costs against MaxTotalPixels.
func (d *demuxer) frameCost() int64 {
	return max(int64(d.canvasW)*int64(d.canvasH), d.lim.OutputPixels)
}

// exceeded returns the error for a limit l exceeded by value: lim.Exceeded's
// or, if it makes none, OUT_OF_MEMORY.
func (lim *DemuxLimits) exceeded(l Limit, value, max int64) error {
	if lim.Exceeded != nil {
		if err := lim.Exceeded(l, value, max); err != nil {
			return err
		}
	}
	return status.New(utils.Vp8StatusOutOfMemory, "demux: input exceeds "+l.String()+
		" ("+strconv.FormatInt(value, 10)+" > "+strconv.FormatInt(max, 10)+")")
}

// mulSat returns a×b for a, b ≥ 0, or math.MaxInt64 if that overflows.
func mulSat(a, b int64) int64 {
	if a != 0 && b > math.MaxInt64/a {
		return math.MaxInt64
	}
	return a * b
}
