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

// Algorithm adapted from libwebp (BSD-3-Clause): src/demux/anim_decode.c
// (WebPAnimDecoderGetNext and the functions it calls).

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
)

// The reference model of the compositor: a literal transliteration of
// libwebp 1.6.0's WebPAnimDecoderGetNext in MODE_RGBA, with its two
// canvases, the full copy of one into the other before each frame, and
// its own copies of the blending functions, so that it shares nothing
// with animCompositor but the demuxer and the codecs (ParseInto and
// decodeFrame, standing for WebPDemuxGetFrame and WebPDecode). Names
// follow the C code. TestAnimReferenceManifest holds it to the manifest
// of the fixtures, the canvases libwebp returns; the tests of
// animCompositor hold the compositor to it, on inputs the manifest does
// not have.

// refIter is the part of libwebp's WebPIterator that GetNext reads.
type refIter struct {
	frameNum      int // from 1
	xOffset       int
	yOffset       int
	width         int
	height        int
	duration      int32
	disposeMethod int // refDisposeNone or refDisposeBackground
	blendMethod   int // refBlend or refNoBlend
	hasAlpha      bool
	fragment      []byte
}

const (
	refDisposeNone       = 0 // WEBP_MUX_DISPOSE_NONE
	refDisposeBackground = 1 // WEBP_MUX_DISPOSE_BACKGROUND
	refBlend             = 0 // WEBP_MUX_BLEND
	refNoBlend           = 1 // WEBP_MUX_NO_BLEND
)

// refAnimDecoder is libwebp's WebPAnimDecoder.
type refAnimDecoder struct {
	canvasWidth, canvasHeight int
	frameCount                int
	frames                    []container.Frame // the demuxer's

	currFrame            []byte // the canvas GetNext returns
	prevFrameDisposed    []byte // the last one, disposed
	prevFrameTimestamp   int32
	prevIter             refIter
	prevFrameWasKeyframe bool
	nextFrame            int // from 1

	config *Config // the decoder options (use_threads)
	// decode, if set, stands for WebPDecode instead of decodeFrame with
	// config: it writes the pixels of frame frameNum (from 1), whose
	// fragment is parsed, into sink, or fails as WebPDecode would. The
	// interop tests compose the frames that dwebp decodes so.
	decode func(frameNum int, parsed *container.Image, sink *refRGBASink) error
}

// newRefAnimDecoder is WebPAnimDecoderNew: the demuxer (container.Demux
// standing for WebPDemux), then the two canvases.
func newRefAnimDecoder(data []byte, config *Config) (*refAnimDecoder, error) {
	dm, err := container.Demux(data, nil)
	if err != nil {
		return nil, err
	}
	dec := &refAnimDecoder{
		canvasWidth:  dm.CanvasWidth,
		canvasHeight: dm.CanvasHeight,
		frameCount:   dm.FrameCount,
		frames:       dm.Frames,
		config:       config,
	}
	dec.currFrame = make([]byte, dec.canvasWidth*4*dec.canvasHeight)
	dec.prevFrameDisposed = make([]byte, dec.canvasWidth*4*dec.canvasHeight)
	dec.reset()
	return dec, nil
}

// reset is WebPAnimDecoderReset.
func (dec *refAnimDecoder) reset() {
	dec.prevFrameTimestamp = 0
	dec.prevIter = refIter{}
	dec.prevFrameWasKeyframe = false
	dec.nextFrame = 1
}

// hasMoreFrames is WebPAnimDecoderHasMoreFrames.
func (dec *refAnimDecoder) hasMoreFrames() bool {
	return dec.nextFrame <= dec.frameCount
}

// getFrame is WebPDemuxGetFrame.
func (dec *refAnimDecoder) getFrame(frameNum int) refIter {
	f := &dec.frames[frameNum-1]
	iter := refIter{
		frameNum: frameNum,
		xOffset:  int(f.X),
		yOffset:  int(f.Y),
		width:    int(f.Width),
		height:   int(f.Height),
		duration: f.Duration,
		hasAlpha: f.HasAlpha,
		fragment: f.Fragment,
	}
	if f.DisposeBackground {
		iter.disposeMethod = refDisposeBackground
	}
	if !f.Blend {
		iter.blendMethod = refNoBlend
	}
	return iter
}

// isFullFrame is IsFullFrame.
func isFullFrame(width, height, canvasWidth, canvasHeight int) bool {
	return width == canvasWidth && height == canvasHeight
}

// zeroFillCanvas is ZeroFillCanvas.
func zeroFillCanvas(buf []byte, canvasWidth, canvasHeight int) {
	size := canvasWidth * 4 * canvasHeight
	clear(buf[:size])
}

// zeroFillFrameRect is ZeroFillFrameRect: it clears the given rectangle
// of buf, whose stride is bufStride bytes.
func zeroFillFrameRect(buf []byte, bufStride, xOffset, yOffset, width, height int) {
	offset := yOffset*bufStride + xOffset*4
	for j := 0; j < height; j++ {
		clear(buf[offset : offset+width*4])
		offset += bufStride
	}
}

// copyCanvas is CopyCanvas.
func copyCanvas(src, dst []byte, width, height int) {
	size := width * 4 * height
	copy(dst[:size], src[:size])
}

// refIsKeyFrame is IsKeyFrame.
func refIsKeyFrame(curr, prev *refIter, prevFrameWasKeyFrame bool, canvasWidth, canvasHeight int) bool {
	if curr.frameNum == 1 {
		return true
	} else if (!curr.hasAlpha || curr.blendMethod == refNoBlend) &&
		isFullFrame(curr.width, curr.height, canvasWidth, canvasHeight) {
		return true
	} else {
		return prev.disposeMethod == refDisposeBackground &&
			(isFullFrame(prev.width, prev.height, canvasWidth, canvasHeight) || prevFrameWasKeyFrame)
	}
}

// channelShift is CHANNEL_SHIFT, for a little-endian machine: pixels are
// read as uint32 with red in the low byte.
func channelShift(i uint) uint { return i * 8 }

// refBlendChannelNonPremult is BlendChannelNonPremult.
func refBlendChannelNonPremult(src uint32, srcA uint8, dst uint32, dstA uint8, scale uint32, shift uint) uint8 {
	srcChannel := uint8((src >> shift) & 0xff)
	dstChannel := uint8((dst >> shift) & 0xff)
	blendUnscaled := uint32(srcChannel)*uint32(srcA) + uint32(dstChannel)*uint32(dstA)
	if uint64(blendUnscaled) >= (1<<32)/uint64(scale) {
		panic("assert(blend_unscaled < (1ULL << 32) / scale)")
	}
	return uint8((blendUnscaled * scale) >> channelShift(3))
}

// refBlendPixelNonPremult is BlendPixelNonPremult.
func refBlendPixelNonPremult(src, dst uint32) uint32 {
	srcA := uint8((src >> channelShift(3)) & 0xff)

	if srcA == 0 {
		return dst
	} else {
		dstA := uint8((dst >> channelShift(3)) & 0xff)
		// This is the approximate integer arithmetic for the actual
		// formula: dst_factor_a = (dst_a * (255 - src_a)) / 255.
		dstFactorA := uint8((int(dstA) * (256 - int(srcA))) >> 8)
		blendA := srcA + dstFactorA
		scale := uint32(1<<24) / uint32(blendA)

		blendR := refBlendChannelNonPremult(src, srcA, dst, dstFactorA, scale, channelShift(0))
		blendG := refBlendChannelNonPremult(src, srcA, dst, dstFactorA, scale, channelShift(1))
		blendB := refBlendChannelNonPremult(src, srcA, dst, dstFactorA, scale, channelShift(2))
		if int(srcA)+int(dstFactorA) >= 256 {
			panic("assert(src_a + dst_factor_a < 256)")
		}

		return uint32(blendR)<<channelShift(0) |
			uint32(blendG)<<channelShift(1) |
			uint32(blendB)<<channelShift(2) |
			uint32(blendA)<<channelShift(3)
	}
}

// blendPixelRowNonPremult is BlendPixelRowNonPremult: src and dst are
// byte slices standing for uint32_t arrays.
func blendPixelRowNonPremult(src, dst []byte, numPixels int) {
	for i := 0; i < numPixels; i++ {
		s := binary.LittleEndian.Uint32(src[4*i:])
		srcAlpha := uint8((s >> channelShift(3)) & 0xff)
		if srcAlpha != 0xff {
			s = refBlendPixelNonPremult(s, binary.LittleEndian.Uint32(dst[4*i:]))
			binary.LittleEndian.PutUint32(src[4*i:], s)
		}
	}
}

// refFindBlendRangeAtRow is FindBlendRangeAtRow.
func refFindBlendRangeAtRow(src, dst *refIter, canvasY int) (left1, width1, left2, width2 int) {
	srcMaxX := src.xOffset + src.width
	dstMaxX := dst.xOffset + dst.width
	dstMaxY := dst.yOffset + dst.height
	left1, width1, left2, width2 = -1, 0, -1, 0

	if canvasY < dst.yOffset || canvasY >= dstMaxY ||
		src.xOffset >= dstMaxX || srcMaxX <= dst.xOffset {
		left1 = src.xOffset
		width1 = src.width
		return
	}

	if src.xOffset < dst.xOffset {
		left1 = src.xOffset
		width1 = dst.xOffset - src.xOffset
	}

	if srcMaxX > dstMaxX {
		left2 = dstMaxX
		width2 = srcMaxX - dstMaxX
	}
	return
}

// refRGBASink is the output buffer GetNext gives WebPDecode: the frame's
// rectangle of the canvas, rgba = curr_frame_ + offset with the stride
// of the canvas. The decoder writes its pixels there, all of them.
type refRGBASink struct {
	rgba   []byte
	stride int
	width  int
	height int
}

func (s *refRGBASink) Buffer(y, n int) []byte {
	return s.rgba[y*s.stride : (y+n-1)*s.stride+s.width*4]
}
func (s *refRGBASink) Stride() int           { return s.stride }
func (s *refRGBASink) Commit(y, n int) error { return nil }
func (s *refRGBASink) NeedRows() int         { return s.height }

// getNext is WebPAnimDecoderGetNext: it returns the canvas with the next
// frame and its timestamp.
func (dec *refAnimDecoder) getNext() (buf []byte, timestamp int32, err error) {
	if !dec.hasMoreFrames() {
		return nil, 0, errors.New("no more frames")
	}

	width := dec.canvasWidth
	height := dec.canvasHeight
	blendRow := blendPixelRowNonPremult

	// Get compressed frame.
	iter := dec.getFrame(dec.nextFrame)
	timestamp = dec.prevFrameTimestamp + iter.duration

	// Initialize.
	isKey := refIsKeyFrame(&iter, &dec.prevIter, dec.prevFrameWasKeyframe, width, height)
	if isKey {
		zeroFillCanvas(dec.currFrame, width, height)
	} else {
		copyCanvas(dec.prevFrameDisposed, dec.currFrame, width, height)
	}

	// Decode.
	{
		stride := width * 4
		offset := iter.yOffset*stride + iter.xOffset*4
		var parsed container.Image
		if err := container.ParseInto(iter.fragment, &parsed); err != nil {
			return nil, 0, err
		}
		sink := &refRGBASink{rgba: dec.currFrame[offset:], stride: stride, width: iter.width, height: iter.height}
		decode := func() error { return decodeFrame(&parsed, sink, dec.config, call{}) }
		if dec.decode != nil {
			decode = func() error { return dec.decode(iter.frameNum, &parsed, sink) }
		}
		if err := decode(); err != nil {
			return nil, 0, err
		}
	}

	// During the decoding of the current frame, we may have set some pixels
	// to be transparent (i.e. alpha < 255). However, the value of each of
	// these pixels should have been determined by blending it against the
	// value of that pixel in the previous frame if blending method is
	// WEBP_MUX_BLEND.
	if iter.frameNum > 1 && iter.blendMethod == refBlend && !isKey {
		if dec.prevIter.disposeMethod == refDisposeNone {
			for y := 0; y < iter.height; y++ {
				offset := (iter.yOffset+y)*width + iter.xOffset
				blendRow(dec.currFrame[offset*4:], dec.prevFrameDisposed[offset*4:], iter.width)
			}
		} else {
			if dec.prevIter.disposeMethod != refDisposeBackground {
				panic("assert(dispose_method == WEBP_MUX_DISPOSE_BACKGROUND)")
			}
			// We need to blend only the pixels outside prev_iter's rect,
			// as the pixels inside it were just cleared.
			for y := 0; y < iter.height; y++ {
				canvasY := iter.yOffset + y
				left1, width1, left2, width2 := refFindBlendRangeAtRow(&iter, &dec.prevIter, canvasY)
				if width1 > 0 {
					offset1 := canvasY*width + left1
					blendRow(dec.currFrame[offset1*4:], dec.prevFrameDisposed[offset1*4:], width1)
				}
				if width2 > 0 {
					offset2 := canvasY*width + left2
					blendRow(dec.currFrame[offset2*4:], dec.prevFrameDisposed[offset2*4:], width2)
				}
			}
		}
	}

	// Update info of the previous frame and dispose it for the next
	// iteration.
	dec.prevFrameTimestamp = timestamp
	dec.prevIter = iter
	dec.prevFrameWasKeyframe = isKey
	copyCanvas(dec.currFrame, dec.prevFrameDisposed, width, height)
	if dec.prevIter.disposeMethod == refDisposeBackground {
		zeroFillFrameRect(dec.prevFrameDisposed, width*4,
			dec.prevIter.xOffset, dec.prevIter.yOffset,
			dec.prevIter.width, dec.prevIter.height)
	}
	dec.nextFrame++

	return dec.currFrame, timestamp, nil
}

// refAnimEntry runs the reference model on data and returns what the
// manifest records of it: ErrFrame, the canvas size and the outputs.
func refAnimEntry(data []byte, config *Config) animManifestEntry {
	var e animManifestEntry
	dec, err := newRefAnimDecoder(data, config)
	if err != nil {
		e.ErrFrame = -1
		return e
	}
	e.ErrFrame = animNoError
	e.CanvasW, e.CanvasH = dec.canvasWidth, dec.canvasHeight
	for dec.hasMoreFrames() {
		buf, ts, err := dec.getNext()
		if err != nil {
			e.ErrFrame = len(e.Outputs)
			break
		}
		e.Outputs = append(e.Outputs, animOutput{Timestamp: int(ts), SHA256: animSHA256(buf)})
	}
	return e
}

// TestAnimReferenceManifest is the gate of the reference model: on every
// fixture, with and without threads, it rejects the files libwebp
// rejects, returns the canvases and timestamps of the manifest, and fails
// on the frame where libwebp fails.
func TestAnimReferenceManifest(t *testing.T) {
	entries := readAnimManifest(t)
	if len(entries) < 30 {
		t.Fatalf("%d fixtures in the manifest, want at least 30", len(entries))
	}
	var blended, failed, rejected, chained int
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(animDir, e.Name))
		if err != nil {
			t.Fatal(err)
		}
		for _, threads := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/threads=%v", e.Name, threads), func(t *testing.T) {
				got := refAnimEntry(data, &Config{UseThreads: threads})
				if got.ErrFrame != e.ErrFrame {
					t.Fatalf("fails at frame %d, libwebp at %d (-1: rejected, -2: never)", got.ErrFrame, e.ErrFrame)
				}
				if e.ErrFrame == -1 {
					return
				}
				if got.CanvasW != e.CanvasW || got.CanvasH != e.CanvasH {
					t.Fatalf("canvas %dx%d, libwebp's %dx%d", got.CanvasW, got.CanvasH, e.CanvasW, e.CanvasH)
				}
				if len(got.Outputs) != len(e.Outputs) {
					t.Fatalf("%d canvases, libwebp %d", len(got.Outputs), len(e.Outputs))
				}
				for k, o := range got.Outputs {
					if o != e.Outputs[k] {
						t.Errorf("canvas %d: ts %d sha256 %s, libwebp's ts %d sha256 %s", k, o.Timestamp, o.SHA256, e.Outputs[k].Timestamp, e.Outputs[k].SHA256)
					}
				}
			})
		}
		switch {
		case e.ErrFrame == -1:
			rejected++
		case e.ErrFrame >= 0:
			failed++
		}
		for k, f := range e.Frames {
			if k > 0 && f.Blend && !animKeyFrames(e)[k] {
				blended++
				break
			}
		}
		if animKeyChain(e) {
			chained++
		}
	}
	// The manifest must keep testing what this gate is for.
	if blended < 10 || failed < 2 || rejected < 5 || chained < 1 {
		t.Errorf("%d fixtures blend a frame, %d fail on a frame, %d are rejected, %d hold a chain of keyframes; want at least 10, 2, 5 and 1",
			blended, failed, rejected, chained)
	}
}

// animKeyChain reports whether the manifest entry e holds a frame with
// alpha and WEBP_MUX_BLEND, outside the rectangle of the frame before it,
// that libwebp does not blend only because the frame before it is a
// keyframe for following a full frame that is not one: the branch
// "IsFullFrame(prev)" of IsKeyFrame, which otherwise shows in no canvas.
func animKeyChain(e animManifestEntry) bool {
	key := animKeyFrames(e)
	full := func(f animFrameInfo) bool { return f.W == e.CanvasW && f.H == e.CanvasH }
	rect := func(f animFrameInfo) image.Rectangle { return image.Rect(f.X, f.Y, f.X+f.W, f.Y+f.H) }
	for k := 2; k < len(e.Frames); k++ {
		f, prev, full2 := e.Frames[k], e.Frames[k-1], e.Frames[k-2]
		if key[k] && f.Blend && f.HasAlpha && !full(f) && !rect(f).In(rect(prev)) &&
			key[k-1] && prev.Dispose && !full(prev) &&
			!key[k-2] && full2.Dispose && full(full2) {
			return true
		}
	}
	return false
}
