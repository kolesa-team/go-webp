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

import (
	"encoding/binary"
	"fmt"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// The reference model of the demuxer: a line-by-line transliteration of
// libwebp 1.6.0's src/demux/demux.c (WebPDemuxInternal and the functions it
// calls, the frame iterator's GetFramePayload) and of the part of
// WebPAnimDecoderNewInternal (src/demux/anim_decode.c) before its canvas
// allocations: WebPGetFeatures, then WebPDemux. It keeps libwebp's shape:
// the three-state ParseStatus, MemBuffer with partial input, the linked
// list of frames, AddFrame and the validation of the whole list at the
// end, and size_t arithmetic. Only the chunk list is left out (StoreChunk
// fails only when calloc does). Demux and DemuxFirst are checked against
// it (TestDemuxMatchesReference, FuzzDemux).

type refParseStatus int

const (
	refParseOK refParseStatus = iota
	refParseNeedMoreData
	refParseError
)

type refDemuxState int

const (
	refDemuxParseError    refDemuxState = -1
	refDemuxParsingHeader refDemuxState = 0
	refDemuxParsedHeader  refDemuxState = 1
	refDemuxDone          refDemuxState = 2
)

type refMemBuffer struct {
	start   uint64 // start of the data not yet parsed
	end     uint64 // end of the data
	riffEnd uint64 // riff chunk end
	bufSize uint64 // size of the buffer
	buf     []byte
}

type refChunkData struct {
	offset uint64
	size   uint64
}

type refFrame struct {
	xOffset, yOffset int
	width, height    int
	hasAlpha         int
	duration         int
	disposeMethod    int // 1: WEBP_MUX_DISPOSE_BACKGROUND
	blendMethod      int // 1: WEBP_MUX_NO_BLEND
	frameNum         int
	complete         int
	imgComponents    [2]refChunkData // 0=VP8{,L} 1=ALPH
	next             *refFrame
}

type refDemuxer struct {
	mem                       refMemBuffer
	state                     refDemuxState
	isExtFormat               int
	featureFlags              uint32
	canvasWidth, canvasHeight int
	loopCount                 int
	bgcolor                   uint32
	numFrames                 int
	frames                    *refFrame
	framesTail                **refFrame
}

const (
	refAnimChunkSize   = 6
	refAnmfChunkSize   = 16
	refVP8XChunkSize   = 10
	refChunkHeaderSize = 8
	refRIFFHeaderSize  = 12
	refTagSize         = 4
	refChunkSizeBytes  = 4
	refAllValidFlags   = 0x3e
	refAnimationFlag   = 0x02
	refAlphaFlag       = 0x10
	refMaxChunkPayload = ^uint32(0) - refChunkHeaderSize - 1
	refMaxImageArea    = uint64(1) << 32
)

func (mem *refMemBuffer) memDataSize() uint64 { return mem.end - mem.start }

func (mem *refMemBuffer) sizeIsInvalid(size uint64) bool { return size > mem.riffEnd-mem.start }

func (mem *refMemBuffer) skip(size uint64) { mem.start += size }

func (mem *refMemBuffer) rewind(size uint64) { mem.start -= size }

func (mem *refMemBuffer) getBuffer() []byte { return mem.buf[mem.start:] }

func (mem *refMemBuffer) readByte() uint8 {
	b := mem.buf[mem.start]
	mem.skip(1)
	return b
}

func (mem *refMemBuffer) readLE16s() int {
	v := binary.LittleEndian.Uint16(mem.buf[mem.start:])
	mem.skip(2)
	return int(v)
}

func (mem *refMemBuffer) readLE24s() int {
	v := le24(mem.buf[mem.start:])
	mem.skip(3)
	return int(v)
}

func (mem *refMemBuffer) readLE32() uint32 {
	v := binary.LittleEndian.Uint32(mem.buf[mem.start:])
	mem.skip(4)
	return v
}

func refFourCC(s string) uint32 { return binary.LittleEndian.Uint32([]byte(s)) }

func codeIsNotEnoughData(err error) bool {
	return err != nil && status.CodeOf(err) == utils.Vp8StatusNotEnoughData
}

// refWebPGetFeatures stands for WebPGetFeatures: GetFeatures is its port.
func refWebPGetFeatures(data []byte) (Features, bool, error) {
	f, err := GetFeatures(data)
	return f, err == nil, err
}

func refInitMemBuffer(mem *refMemBuffer, data []byte) {
	*mem = refMemBuffer{buf: data, end: uint64(len(data)), bufSize: uint64(len(data))}
}

func (d *refDemuxer) addFrame(frame *refFrame) bool {
	lastFrame := *d.framesTail
	if lastFrame != nil && lastFrame.complete == 0 {
		return false
	}
	*d.framesTail = frame
	frame.next = nil
	d.framesTail = &frame.next
	return true
}

func refSetFrameInfo(startOffset, size uint64, frameNum, complete int, features *Features, frame *refFrame) {
	frame.imgComponents[0].offset = startOffset
	frame.imgComponents[0].size = size
	frame.width = features.Width
	frame.height = features.Height
	if features.HasAlpha {
		frame.hasAlpha |= 1
	}
	frame.frameNum = frameNum
	frame.complete = complete
}

func refStoreFrame(frameNum int, minSize uint32, mem *refMemBuffer, frame *refFrame) refParseStatus {
	alphaChunks := 0
	imageChunks := 0
	done := mem.memDataSize() < refChunkHeaderSize || mem.memDataSize() < uint64(minSize)
	status := refParseOK

	if done {
		return refParseNeedMoreData
	}

	for {
		chunkStartOffset := mem.start
		fourcc := mem.readLE32()
		payloadSize := mem.readLE32()
		if payloadSize > refMaxChunkPayload {
			return refParseError
		}
		payloadSizePadded := payloadSize + payloadSize&1
		payloadAvailable := uint64(payloadSizePadded)
		if payloadAvailable > mem.memDataSize() {
			payloadAvailable = mem.memDataSize()
		}
		chunkSize := refChunkHeaderSize + payloadAvailable
		if mem.sizeIsInvalid(uint64(payloadSizePadded)) {
			return refParseError
		}
		if uint64(payloadSizePadded) > mem.memDataSize() {
			status = refParseNeedMoreData
		}

		gotoDone := false
		switch fourcc {
		case refFourCC("ALPH"):
			if alphaChunks == 0 {
				alphaChunks++
				frame.imgComponents[1].offset = chunkStartOffset
				frame.imgComponents[1].size = chunkSize
				frame.hasAlpha = 1
				frame.frameNum = frameNum
				mem.skip(payloadAvailable)
			} else {
				gotoDone = true
			}
		case refFourCC("VP8L"), refFourCC("VP8 "):
			if fourcc == refFourCC("VP8L") && alphaChunks > 0 {
				return refParseError // VP8L has its own alpha
			}
			if imageChunks == 0 {
				features, ok, err := refWebPGetFeatures(mem.buf[chunkStartOffset : chunkStartOffset+chunkSize])
				if status == refParseNeedMoreData && codeIsNotEnoughData(err) {
					return refParseNeedMoreData
				} else if !ok {
					return refParseError
				}
				imageChunks++
				complete := 0
				if status == refParseOK {
					complete = 1
				}
				refSetFrameInfo(chunkStartOffset, chunkSize, frameNum, complete, &features, frame)
				mem.skip(payloadAvailable)
			} else {
				gotoDone = true
			}
		default:
			gotoDone = true
		}
		if gotoDone {
			// Restore fourcc/size when moving up one level in parsing.
			mem.rewind(refChunkHeaderSize)
			done = true
		}

		if mem.start == mem.riffEnd {
			done = true
		} else if mem.memDataSize() < refChunkHeaderSize {
			status = refParseNeedMoreData
		}
		if done || status != refParseOK {
			break
		}
	}
	return status
}

func refNewFrame(mem *refMemBuffer, minSize, actualSize uint32) (*refFrame, refParseStatus) {
	if mem.sizeIsInvalid(uint64(minSize)) {
		return nil, refParseError
	}
	if actualSize < minSize {
		return nil, refParseError
	}
	if mem.memDataSize() < uint64(minSize) {
		return nil, refParseNeedMoreData
	}
	return new(refFrame), refParseOK
}

func (d *refDemuxer) parseAnimationFrame(frameChunkSize uint32) refParseStatus {
	isAnimation := d.featureFlags&refAnimationFlag != 0
	anmfPayloadSize := frameChunkSize - refAnmfChunkSize // wraps like the C code
	addedFrame := false
	mem := &d.mem
	frame, status := refNewFrame(mem, refAnmfChunkSize, frameChunkSize)
	if status != refParseOK {
		return status
	}

	frame.xOffset = 2 * mem.readLE24s()
	frame.yOffset = 2 * mem.readLE24s()
	frame.width = 1 + mem.readLE24s()
	frame.height = 1 + mem.readLE24s()
	frame.duration = mem.readLE24s()
	bits := mem.readByte()
	frame.disposeMethod = int(bits & 1)
	frame.blendMethod = int(bits>>1) & 1
	if uint64(frame.width)*uint64(frame.height) >= refMaxImageArea {
		return refParseError
	}

	// Store a frame only if the animation flag is set there is some data for
	// this frame is available.
	startOffset := mem.start
	status = refStoreFrame(d.numFrames+1, anmfPayloadSize, mem, frame)
	if status != refParseError && mem.start-startOffset > uint64(anmfPayloadSize) {
		status = refParseError
	}
	if status != refParseError && isAnimation && frame.frameNum > 0 {
		addedFrame = d.addFrame(frame)
		if addedFrame {
			d.numFrames++
		} else {
			status = refParseError
		}
	}
	return status
}

func (mem *refMemBuffer) readHeader() refParseStatus {
	const minSize = refRIFFHeaderSize + refChunkHeaderSize

	// Basic file level validation.
	if mem.memDataSize() < minSize {
		return refParseNeedMoreData
	}
	if string(mem.getBuffer()[:refChunkSizeBytes]) != "RIFF" ||
		string(mem.getBuffer()[refChunkHeaderSize:refChunkHeaderSize+refChunkSizeBytes]) != "WEBP" {
		return refParseError
	}

	riffSize := binary.LittleEndian.Uint32(mem.getBuffer()[refTagSize:])
	if riffSize < refChunkHeaderSize {
		return refParseError
	}
	if riffSize > refMaxChunkPayload {
		return refParseError
	}

	// There's no point in reading past the end of the RIFF chunk
	mem.riffEnd = uint64(riffSize) + refChunkHeaderSize
	if mem.bufSize > mem.riffEnd {
		mem.bufSize = mem.riffEnd
		mem.end = mem.riffEnd
	}

	mem.skip(refRIFFHeaderSize)
	return refParseOK
}

func (d *refDemuxer) parseSingleImage() refParseStatus {
	const minSize = refChunkHeaderSize
	mem := &d.mem
	imageAdded := false

	if d.frames != nil {
		return refParseError
	}
	if mem.sizeIsInvalid(minSize) {
		return refParseError
	}
	if mem.memDataSize() < minSize {
		return refParseNeedMoreData
	}

	frame := new(refFrame)

	// For the single image case we allow parsing of a partial frame, so no
	// minimum size is imposed here.
	status := refStoreFrame(1, 0, &d.mem, frame)
	if status != refParseError {
		hasAlpha := d.featureFlags&refAlphaFlag != 0
		// Clear any alpha when the alpha flag is missing.
		if !hasAlpha && frame.imgComponents[1].size > 0 {
			frame.imgComponents[1].offset = 0
			frame.imgComponents[1].size = 0
			frame.hasAlpha = 0
		}

		// Use the frame width/height as the canvas values for non-vp8x files.
		// Also, set ALPHA_FLAG if this is a lossless image with alpha.
		if d.isExtFormat == 0 && frame.width > 0 && frame.height > 0 {
			d.state = refDemuxParsedHeader
			d.canvasWidth = frame.width
			d.canvasHeight = frame.height
			if frame.hasAlpha != 0 {
				d.featureFlags |= refAlphaFlag
			}
		}
		if !d.addFrame(frame) {
			status = refParseError // last frame was left incomplete
		} else {
			imageAdded = true
			d.numFrames = 1
		}
	}
	_ = imageAdded
	return status
}

func (d *refDemuxer) parseVP8XChunks() refParseStatus {
	isAnimation := d.featureFlags&refAnimationFlag != 0
	mem := &d.mem
	animChunks := 0
	status := refParseOK

	for {
		storeChunk := true
		_ = storeChunk
		fourcc := mem.readLE32()
		chunkSize := mem.readLE32()

		if chunkSize > refMaxChunkPayload {
			return refParseError
		}

		chunkSizePadded := chunkSize + chunkSize&1
		if mem.sizeIsInvalid(uint64(chunkSizePadded)) {
			return refParseError
		}

		skip := false
		switch fourcc {
		case refFourCC("VP8X"):
			return refParseError
		case refFourCC("ALPH"), refFourCC("VP8 "), refFourCC("VP8L"):
			// check that this isn't an animation (all frames should be in an ANMF).
			if animChunks > 0 || isAnimation {
				return refParseError
			}
			mem.rewind(refChunkHeaderSize)
			status = d.parseSingleImage()
		case refFourCC("ANIM"):
			if chunkSizePadded < refAnimChunkSize {
				return refParseError
			}
			if mem.memDataSize() < uint64(chunkSizePadded) {
				status = refParseNeedMoreData
			} else if animChunks == 0 {
				animChunks++
				d.bgcolor = mem.readLE32()
				d.loopCount = mem.readLE16s()
				mem.skip(uint64(chunkSizePadded) - refAnimChunkSize)
			} else {
				storeChunk = false
				skip = true
			}
		case refFourCC("ANMF"):
			if animChunks == 0 {
				return refParseError // 'ANIM' precedes frames.
			}
			status = d.parseAnimationFrame(chunkSizePadded)
		default:
			// ICCP, EXIF, XMP (stored only with their flag) and the
			// unknown chunks: not stored here.
			skip = true
		}
		if skip {
			if uint64(chunkSizePadded) <= mem.memDataSize() {
				mem.skip(uint64(chunkSizePadded))
			} else {
				status = refParseNeedMoreData
			}
		}

		if mem.start == mem.riffEnd {
			break
		} else if mem.memDataSize() < refChunkHeaderSize {
			status = refParseNeedMoreData
		}
		if status != refParseOK {
			break
		}
	}
	return status
}

func (d *refDemuxer) parseVP8X() refParseStatus {
	mem := &d.mem

	if mem.memDataSize() < refChunkHeaderSize {
		return refParseNeedMoreData
	}

	d.isExtFormat = 1
	mem.skip(refTagSize) // VP8X
	vp8xSize := mem.readLE32()
	if vp8xSize > refMaxChunkPayload {
		return refParseError
	}
	if vp8xSize < refVP8XChunkSize {
		return refParseError
	}
	vp8xSize += vp8xSize & 1
	if mem.sizeIsInvalid(uint64(vp8xSize)) {
		return refParseError
	}
	if mem.memDataSize() < uint64(vp8xSize) {
		return refParseNeedMoreData
	}

	d.featureFlags = uint32(mem.readByte())
	mem.skip(3) // Reserved.
	d.canvasWidth = 1 + mem.readLE24s()
	d.canvasHeight = 1 + mem.readLE24s()
	if uint64(d.canvasWidth)*uint64(d.canvasHeight) >= refMaxImageArea {
		return refParseError // image final dimension is too large
	}
	mem.skip(uint64(vp8xSize) - refVP8XChunkSize) // skip any trailing data.
	d.state = refDemuxParsedHeader

	if mem.sizeIsInvalid(refChunkHeaderSize) {
		return refParseError
	}
	if mem.memDataSize() < refChunkHeaderSize {
		return refParseNeedMoreData
	}

	return d.parseVP8XChunks()
}

func (d *refDemuxer) isValidSimpleFormat() bool {
	frame := d.frames
	if d.state == refDemuxParsingHeader {
		return true
	}

	if d.canvasWidth <= 0 || d.canvasHeight <= 0 {
		return false
	}
	if d.state == refDemuxDone && frame == nil {
		return false
	}

	if frame.width <= 0 || frame.height <= 0 {
		return false
	}
	return true
}

func refCheckFrameBounds(frame *refFrame, exact bool, canvasWidth, canvasHeight int) bool {
	if exact {
		if frame.xOffset != 0 || frame.yOffset != 0 {
			return false
		}
		if frame.width != canvasWidth || frame.height != canvasHeight {
			return false
		}
	} else {
		if frame.xOffset < 0 || frame.yOffset < 0 {
			return false
		}
		if frame.width+frame.xOffset > canvasWidth {
			return false
		}
		if frame.height+frame.yOffset > canvasHeight {
			return false
		}
	}
	return true
}

func (d *refDemuxer) isValidExtendedFormat() bool {
	isAnimation := d.featureFlags&refAnimationFlag != 0
	f := d.frames

	if d.state == refDemuxParsingHeader {
		return true
	}

	if d.canvasWidth <= 0 || d.canvasHeight <= 0 {
		return false
	}
	if d.loopCount < 0 {
		return false
	}
	if d.state == refDemuxDone && d.frames == nil {
		return false
	}
	if d.featureFlags&^refAllValidFlags != 0 {
		return false // invalid bitstream
	}

	for f != nil {
		curFrameSet := f.frameNum

		// Check frame properties.
		for ; f != nil && f.frameNum == curFrameSet; f = f.next {
			image := &f.imgComponents[0]
			alpha := &f.imgComponents[1]

			if !isAnimation && f.frameNum > 1 {
				return false
			}

			if f.complete != 0 {
				if alpha.size == 0 && image.size == 0 {
					return false
				}
				// Ensure alpha precedes image bitstream.
				if alpha.size > 0 && alpha.offset > image.offset {
					return false
				}

				if f.width <= 0 || f.height <= 0 {
					return false
				}
			} else {
				// There shouldn't be a partial frame in a complete file.
				if d.state == refDemuxDone {
					return false
				}

				// Ensure alpha precedes image bitstream.
				if alpha.size > 0 && image.size > 0 && alpha.offset > image.offset {
					return false
				}
				// There shouldn't be any frames after an incomplete one.
				if f.next != nil {
					return false
				}
			}

			if f.width > 0 && f.height > 0 &&
				!refCheckFrameBounds(f, !isAnimation, d.canvasWidth, d.canvasHeight) {
				return false
			}
		}
	}
	return true
}

func refInitDemux(d *refDemuxer, mem *refMemBuffer) {
	d.state = refDemuxParsingHeader
	d.loopCount = 1
	d.bgcolor = 0xFFFFFFFF // White background by default.
	d.canvasWidth = -1
	d.canvasHeight = -1
	d.framesTail = &d.frames
	d.mem = *mem
}

func refCreateRawImageDemuxer(mem *refMemBuffer) (*refDemuxer, refParseStatus) {
	features, ok, err := refWebPGetFeatures(mem.buf[:mem.bufSize])
	if !ok {
		if codeIsNotEnoughData(err) {
			return nil, refParseNeedMoreData
		}
		return nil, refParseError
	}

	d := new(refDemuxer)
	frame := new(refFrame)
	refInitDemux(d, mem)
	refSetFrameInfo(0, mem.bufSize, 1 /*frame_num*/, 1 /*complete*/, &features, frame)
	if !d.addFrame(frame) {
		return nil, refParseError
	}
	d.state = refDemuxDone
	d.canvasWidth = frame.width
	d.canvasHeight = frame.height
	if frame.hasAlpha != 0 {
		d.featureFlags |= refAlphaFlag
	}
	d.numFrames = 1
	if !d.isValidSimpleFormat() {
		panic("refCreateRawImageDemuxer: invalid simple format")
	}
	return d, refParseOK
}

// refWebPDemux is WebPDemuxInternal with allow_partial = 0.
func refWebPDemux(data []byte) *refDemuxer {
	const allowPartial = false
	if len(data) == 0 {
		return nil
	}

	var mem refMemBuffer
	refInitMemBuffer(&mem, data)
	status := mem.readHeader()
	if status != refParseOK {
		// If parsing of the webp file header fails attempt to handle a raw
		// VP8/VP8L frame. Note 'allow_partial' is ignored in this case.
		if status == refParseError {
			d, status := refCreateRawImageDemuxer(&mem)
			if status == refParseOK {
				return d
			}
		}
		return nil
	}

	partial := mem.bufSize < mem.riffEnd
	if !allowPartial && partial {
		return nil
	}

	d := new(refDemuxer)
	refInitDemux(d, &mem)

	status = refParseError
	parsers := []struct {
		id    string
		parse func() refParseStatus
		valid func() bool
	}{
		{"VP8 ", d.parseSingleImage, d.isValidSimpleFormat},
		{"VP8L", d.parseSingleImage, d.isValidSimpleFormat},
		{"VP8X", d.parseVP8X, d.isValidExtendedFormat},
	}
	for _, parser := range parsers {
		if string(d.mem.getBuffer()[:refTagSize]) == parser.id {
			status = parser.parse()
			if status == refParseOK {
				d.state = refDemuxDone
			}
			if status == refParseNeedMoreData && !partial {
				status = refParseError
			}
			if status != refParseError && !parser.valid() {
				status = refParseError
			}
			if status == refParseError {
				d.state = refDemuxParseError
			}
			break
		}
	}

	if status == refParseError {
		return nil
	}
	return d
}

// refGetFramePayload is GetFramePayload, in size_t arithmetic.
func refGetFramePayload(frame *refFrame) (start, size uint64) {
	image := &frame.imgComponents[0]
	alpha := &frame.imgComponents[1]
	startOffset := image.offset
	dataSize := image.size

	// if alpha exists it precedes image, update the size allowing for
	// intervening chunks.
	if alpha.size > 0 {
		var interSize uint64
		if image.offset > 0 {
			interSize = image.offset - (alpha.offset + alpha.size)
		}
		startOffset = alpha.offset
		dataSize += alpha.size + interSize
	}
	return startOffset, dataSize
}

// refDemuxResult is what the reference reports of an input: nil if
// WebPAnimDecoderNew fails before its canvas allocations, else what
// WebPDemuxGetI and the frame iterator report, with each fragment as an
// offset into the input and a size.
type refDemuxResult struct {
	canvasWidth, canvasHeight int
	flags                     uint32
	loopCount                 int
	bgcolor                   uint32
	frames                    []refIter
}

type refIter struct {
	x, y, w, h, duration int
	dispose, blend       int // dispose 1: to background; blend 0: WEBP_MUX_BLEND
	hasAlpha             int
	complete             int
	offset, size         uint64
}

// refAnimDecoderNew is WebPAnimDecoderNew up to its canvas allocations.
func refAnimDecoderNew(data []byte) *refDemuxResult {
	if _, ok, _ := refWebPGetFeatures(data); !ok {
		return nil
	}
	d := refWebPDemux(data)
	if d == nil {
		return nil
	}
	r := &refDemuxResult{
		canvasWidth:  d.canvasWidth,
		canvasHeight: d.canvasHeight,
		flags:        d.featureFlags,
		loopCount:    d.loopCount,
		bgcolor:      d.bgcolor,
	}
	// WebPDemuxGetFrame(1) and WebPDemuxNextFrame: GetFrame looks each
	// frame number up in the list.
	for n := 1; n <= d.numFrames; n++ {
		var f *refFrame
		for f = d.frames; f != nil; f = f.next {
			if f.frameNum == n {
				break
			}
		}
		if f == nil {
			break
		}
		off, size := refGetFramePayload(f)
		if off > uint64(len(data)) || size > uint64(len(data))-off {
			panic(fmt.Sprintf("reference fragment [%d, +%d) outside the input of %d bytes", off, size, len(data)))
		}
		r.frames = append(r.frames, refIter{
			x: f.xOffset, y: f.yOffset, w: f.width, h: f.height, duration: f.duration,
			dispose: f.disposeMethod, blend: f.blendMethod, hasAlpha: f.hasAlpha,
			complete: f.complete, offset: off, size: size,
		})
	}
	return r
}
