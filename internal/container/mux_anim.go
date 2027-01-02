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
	"context"
	"encoding/binary"
	"image/color"
	"io"
	"math"
	"strconv"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

const (
	// maxCanvasSize bounds the width and the height of a VP8X canvas
	// (libwebp's MAX_CANVAS_SIZE): its 24-bit fields hold the size - 1.
	maxCanvasSize = 1 << 24
	// maxDuration bounds the duration of an ANMF frame (libwebp's
	// MAX_DURATION): its field has 24 bits.
	maxDuration = 1 << 24
	// maxLoopCount bounds the loop count of the ANIM chunk (libwebp's
	// MAX_LOOP_COUNT): its field has 16 bits.
	maxLoopCount = 1 << 16

	// The bits of the last byte of an ANMF frame header.
	anmfDisposeBackground = 0x01
	anmfNoBlend           = 0x02

	// animHeaderRun is the most header bytes WriteAnimation writes
	// between two payloads: at the start of a file without ICC profile,
	// the RIFF header, the VP8X and ANIM chunks, the headers of the first
	// ANMF chunk and frame, and the header of the frame's first chunk.
	animHeaderRun = riffHeaderSize + chunkHeaderSize + vp8xChunkSize + chunkHeaderSize + animChunkSize +
		chunkHeaderSize + anmfHeaderSize + chunkHeaderSize
)

// AnimFrame is a frame of an Animation: where it goes on the canvas, how
// it is shown, and its coded picture, whose chunks WriteAnimation puts in
// the frame's ANMF chunk: ALPH and "VP8 ", or VP8L.
type AnimFrame struct {
	// X and Y are the frame's offset on the canvas, both even: the ANMF
	// chunk holds half of each.
	X, Y int32
	// Width and Height are the frame's size, which must be that of its
	// bitstream, as libwebp's muxer takes it.
	Width, Height int32
	// Duration is the frame's duration in milliseconds, in [0, 2^24).
	Duration int32
	// Blend alpha-blends the frame over the canvas (WEBP_MUX_BLEND); a
	// frame without it replaces its rectangle (WEBP_MUX_NO_BLEND).
	Blend bool
	// DisposeBackground clears the frame's rectangle to the background
	// once it has been shown (WEBP_MUX_DISPOSE_BACKGROUND).
	DisposeBackground bool
	// Lossless tells whether Image is a VP8L payload rather than a VP8
	// one.
	Lossless bool
	// Image is the payload of the frame's "VP8 " or VP8L chunk: a
	// bitstream, not a WebP file.
	Image []byte
	// ALPH is the payload of the ALPH chunk of a lossy frame, its 1-byte
	// header included; nil if there is none.
	ALPH []byte
}

// Animation is an animated picture, as WriteAnimation writes it.
type Animation struct {
	// Width and Height are the size of the canvas, each in [1, 2^24],
	// with fewer than 2^32 pixels in all (libwebp's MAX_CANVAS_SIZE and
	// MAX_IMAGE_AREA).
	Width, Height int
	// LoopCount is the number of plays, in [0, 65535]; 0 means forever.
	LoopCount int
	// Background is the background color of the ANIM chunk, written as
	// the bytes blue, green, red and alpha.
	Background color.NRGBA
	// HasAlpha sets the alpha flag of the VP8X chunk. The flag is set
	// anyway when a frame has an ALPH chunk, or a VP8L payload whose
	// header has the alpha bit, as libwebp's muxer sets it; HasAlpha sets
	// it for frames without either too, for a picture that had
	// transparency which its frames lost (an encoder may cut the frames
	// to their changed rectangles). libwebp takes such a file (its
	// MuxValidate notes that the flag can be set with no alpha data
	// present); webpinfo warns about it.
	HasAlpha bool
	// Frames are the frames, at least one.
	Frames []AnimFrame
}

// animLayout is what WriteAnimation writes for an Animation and its
// metadata.
type animLayout struct {
	flags byte   // VP8X flags
	riff  uint64 // RIFF payload size
}

// layoutAnimation checks a and meta as WriteAnimation documents it and
// returns the layout of the file.
func layoutAnimation(a *Animation, meta *utils.Metadata) (animLayout, error) {
	if a.Width < 1 || a.Height < 1 || a.Width > maxCanvasSize || a.Height > maxCanvasSize {
		return animLayout{}, status.InvalidParam("invalid canvas dimensions")
	}
	if uint64(a.Width)*uint64(a.Height) >= maxImageArea {
		return animLayout{}, status.InvalidParam("canvas too large")
	}
	if a.LoopCount < 0 || a.LoopCount >= maxLoopCount {
		return animLayout{}, status.InvalidParam("loop count out of range")
	}
	if len(a.Frames) == 0 {
		return animLayout{}, status.InvalidParam("animation without frames")
	}
	l := animLayout{flags: animationFlag, riff: AnimationHeaderSize(meta)}
	if a.HasAlpha {
		l.flags |= alphaFlag
	}
	if meta != nil {
		for _, c := range [...]struct {
			p    []byte
			flag byte
		}{{meta.ICCProfile, iccpFlag}, {meta.EXIF, exifFlag}, {meta.XMP, xmpFlag}} {
			if len(c.p) > 0 {
				l.flags |= c.flag
			}
		}
	}
	for i := range a.Frames {
		f := &a.Frames[i]
		alpha, err := checkAnimFrame(a, f, i+1)
		if err != nil {
			return animLayout{}, err
		}
		if alpha {
			l.flags |= alphaFlag
		}
		l.riff = satAdd(l.riff, AnimFrameChunkSize(f))
	}
	if l.riff > maxRIFFPayload {
		return animLayout{}, status.InvalidParam("payload too large")
	}
	return l, nil
}

// checkAnimFrame checks f, frame n (from 1) of a, and reports whether its
// coded picture has alpha: an ALPH chunk or the alpha bit of a VP8L
// header.
func checkAnimFrame(a *Animation, f *AnimFrame, n int) (alpha bool, err error) {
	var w, h int
	var ok bool
	if f.Lossless {
		switch {
		case len(f.Image) == 0:
			return false, frameError(n, "empty VP8L payload")
		case f.ALPH != nil:
			return false, frameError(n, "ALPH chunk with a VP8L payload")
		}
		if w, h, alpha, ok = vp8lInfo(f.Image); !ok {
			return false, frameError(n, "invalid VP8L header")
		}
	} else {
		switch {
		case len(f.Image) == 0:
			return false, frameError(n, "empty VP8 payload")
		case f.ALPH != nil && len(f.ALPH) == 0:
			return false, frameError(n, "empty ALPH payload")
		}
		// The chunk size bounds the first partition, as for the
		// demuxer, which reads the header of the chunk alone.
		if w, h, ok = vp8Info(f.Image, uint64(len(f.Image))); !ok {
			return false, frameError(n, "invalid VP8 frame header")
		}
		alpha = f.ALPH != nil
	}
	// The ANMF chunk holds the size of the bitstream, as libwebp's
	// muxer writes it: decoders read the size from the bitstream, and
	// webpinfo rejects a frame whose sizes differ.
	if int(f.Width) != w || int(f.Height) != h {
		return false, frameError(n, "frame size differs from the bitstream's")
	}
	if f.X&1 != 0 || f.Y&1 != 0 {
		return false, frameError(n, "odd frame offset")
	}
	if f.X < 0 || f.Y < 0 || int64(f.X)+int64(f.Width) > int64(a.Width) || int64(f.Y)+int64(f.Height) > int64(a.Height) {
		return false, frameError(n, "frame outside the canvas")
	}
	if f.Duration < 0 || f.Duration >= maxDuration {
		return false, frameError(n, "frame duration out of range")
	}
	return alpha, nil
}

func frameError(n int, msg string) error {
	return status.InvalidParam("frame " + strconv.Itoa(n) + ": " + msg)
}

// MaxRIFFPayload is the largest RIFF payload of a file, the size that the
// 32-bit size field of its RIFF chunk holds (libwebp's MAX_CHUNK_PAYLOAD):
// a file has 8 bytes more.
const MaxRIFFPayload = maxRIFFPayload

// AnimationHeaderSize returns the bytes of the RIFF payload of the files
// that WriteAnimation writes with the metadata chunks of meta (nil means
// none) but for their frames: the form type, the VP8X and ANIM chunks and
// the metadata chunks. With AnimFrameChunkSize, it lets a writer of frames
// keep the size of its file as it goes: the RIFF payload of a valid
// animation is AnimationHeaderSize plus the AnimFrameChunkSize of each
// frame, and AnimationSize is 8 bytes more.
//
// The sizes are added up to math.MaxUint64 at most (each term is 2^63 + 8
// bytes at most), far past MaxRIFFPayload: lengths that add up past 2^64
// cannot wrap the sum around to a size that fits.
func AnimationHeaderSize(meta *utils.Metadata) uint64 {
	n := uint64(tagSize + chunkHeaderSize + vp8xChunkSize + chunkHeaderSize + animChunkSize)
	if meta != nil {
		n = satAdd(n, chunkSize(meta.ICCProfile))
		n = satAdd(n, chunkSize(meta.EXIF))
		n = satAdd(n, chunkSize(meta.XMP))
	}
	return n
}

// AnimFrameChunkSize returns the bytes of the ANMF chunk that
// WriteAnimation writes for f: its chunk header, the frame header and the
// ALPH (if not empty) and image chunks, padded (see AnimationHeaderSize).
func AnimFrameChunkSize(f *AnimFrame) uint64 {
	return satAdd(satAdd(chunkHeaderSize+anmfHeaderSize, chunkSize(f.ALPH)), chunkSize(f.Image))
}

// chunkSize returns the bytes of a chunk of payload p in a file: none if p
// is empty, which writes no chunk.
func chunkSize(p []byte) uint64 {
	if len(p) == 0 {
		return 0
	}
	return chunkDiskSize(len(p))
}

// satAdd returns a + b, or math.MaxUint64 if that overflows.
func satAdd(a, b uint64) uint64 {
	if s := a + b; s >= a {
		return s
	}
	return math.MaxUint64
}

// AnimationSize returns the size of the file WriteAnimation writes for a
// and meta, or the error it returns for them (but that of ctx).
func AnimationSize(a *Animation, meta *utils.Metadata) (int64, error) {
	l, err := layoutAnimation(a, meta)
	if err != nil {
		return 0, err
	}
	return int64(l.riff + chunkHeaderSize), nil
}

// WriteAnimation writes the animation a with the metadata chunks of meta
// (nil means none), laid out as libwebp's WebPMuxAssemble lays out an
// animation:
//
//	RIFF, VP8X, ICCP, ANIM, ANMF (frame header, ALPH, VP8 or VP8L)..., EXIF, XMP
//
// It writes an animation even of one frame: unlike WebPMuxAssemble, it
// never turns a frame that covers the canvas into a still picture.
//
// A metadata chunk is written only if its payload is not empty, and so is
// its VP8X flag. The VP8X chunk is exactly 10 bytes: the canvas size, the
// animation flag, the flags of the metadata chunks (ICC profile 0x20,
// EXIF 0x08, XMP 0x04) and the alpha flag (0x10, see
// Animation.HasAlpha); the reserved bits are zero. The ANIM chunk holds
// the background color as the bytes blue, green, red and alpha, and the
// loop count. Each ANMF chunk holds its frame's header (offset / 2, size -
// 1, duration, and the dispose and no-blend bits) and the frame's ALPH
// chunk, if any, and image chunk, which is all it holds: a VP8X chunk, or
// a WebP file, never goes in a frame. Odd-sized chunks are padded with a
// zero byte, and nothing follows the RIFF chunk.
//
// Everything is checked before anything is written; on error, nothing is.
// The checks, made in this order, each return an INVALID_PARAM
// *status.Error of its own: the canvas (its sides, then its area), the
// loop count, the number of frames, each frame in turn (its payloads; the
// header of its bitstream, which must be that of a key frame for VP8 and
// give the frame's size; even offsets; the frame inside the canvas; the
// duration), and last the size of the file, whose RIFF payload must fit in
// the 32-bit RIFF size field (libwebp's MAX_CHUNK_PAYLOAD). Only then is
// ctx checked: if it is done, WriteAnimation returns ctx.Err(), not
// wrapped, and writes nothing.
//
// The file is then written in several Write calls: the payloads, and the
// headers between them, each run of headers in one call. The payloads are
// not copied. WriteAnimation stops at the first Write that fails, or
// writes less than it was given (io.ErrShortWrite), and returns its
// error.
func WriteAnimation(ctx context.Context, w io.Writer, a *Animation, meta *utils.Metadata) error {
	l, err := layoutAnimation(a, meta)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var m utils.Metadata
	if meta != nil {
		m = *meta
	}
	aw := animWriter{w: w}
	b := aw.header(riffHeaderSize + chunkHeaderSize + vp8xChunkSize)
	putRIFF(b, uint32(l.riff))
	putVP8X(b[riffHeaderSize:], l.flags, a.Width, a.Height)
	aw.chunk("ICCP", m.ICCProfile)
	b = aw.header(chunkHeaderSize + animChunkSize)
	putChunkHeader(b, "ANIM", animChunkSize)
	bg := a.Background
	b[8], b[9], b[10], b[11] = bg.B, bg.G, bg.R, bg.A
	binary.LittleEndian.PutUint16(b[12:], uint16(a.LoopCount))
	for i := range a.Frames {
		f := &a.Frames[i]
		b = aw.header(chunkHeaderSize + anmfHeaderSize)
		size := AnimFrameChunkSize(f) - chunkHeaderSize
		copy(b, "ANMF")
		// The layout has checked the size against the RIFF limit.
		binary.LittleEndian.PutUint32(b[4:], uint32(size))
		putLE24(b[8:], uint32(f.X/2))
		putLE24(b[11:], uint32(f.Y/2))
		putLE24(b[14:], uint32(f.Width-1))
		putLE24(b[17:], uint32(f.Height-1))
		putLE24(b[20:], uint32(f.Duration))
		var bits byte
		if f.DisposeBackground {
			bits |= anmfDisposeBackground
		}
		if !f.Blend {
			bits |= anmfNoBlend
		}
		b[23] = bits
		tag := "VP8 "
		if f.Lossless {
			tag = "VP8L"
		}
		aw.chunk("ALPH", f.ALPH)
		aw.chunk(tag, f.Image)
	}
	aw.chunk("EXIF", m.EXIF)
	aw.chunk("XMP ", m.XMP)
	return aw.flush()
}

// animWriter writes a file chunk by chunk: the headers, and the padding
// byte of the payload before them, are put together in buf, and written in
// one call before the next payload. Once a Write fails, nothing more is
// written, and flush returns the error.
type animWriter struct {
	w   io.Writer
	buf [animHeaderRun]byte
	n   int // the bytes of buf in use
	err error
}

// header returns the next n bytes of the header run.
func (aw *animWriter) header(n int) []byte {
	b := aw.buf[aw.n : aw.n+n]
	aw.n += n
	return b
}

// chunk writes a chunk with payload p, unless p is empty: its header
// joins the run, which is written, then p.
func (aw *animWriter) chunk(tag string, p []byte) {
	if len(p) == 0 {
		return
	}
	putChunkHeader(aw.header(chunkHeaderSize), tag, len(p))
	aw.flush()
	aw.write(p)
	if len(p)&1 != 0 {
		aw.header(1)[0] = 0
	}
}

// flush writes the header run, if any, and returns the first error.
func (aw *animWriter) flush() error {
	if aw.n > 0 {
		aw.write(aw.buf[:aw.n])
		aw.n = 0
	}
	return aw.err
}

func (aw *animWriter) write(p []byte) {
	if aw.err == nil {
		aw.err = write(aw.w, p)
	}
}
