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

// Algorithm adapted from libwebp (BSD-3-Clause): src/mux/anim_encode.c
// (IncreasePreviousDuration, lossy_1x1_bytes, lossless_1x1_bytes).

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"io"
	"math/bits"
	"runtime"
	"strconv"
	"time"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// maxFrameDuration is the longest duration of an ANMF frame: its field
// has 24 bits of milliseconds.
const maxFrameDuration = 1<<24 - 1 // ms

// animRIFFLimit bounds the RIFF payload of an AnimationEncoder's
// animation, which AddFrame checks before it keeps each frame: the 32-bit
// size of the RIFF chunk (container.MaxRIFFPayload, about 4 GiB) and,
// where the address space is at most 4 GiB (32-bit targets, and wasm,
// whose heap is a 32-bit linear memory although its int has 64 bits),
// libwebp's allocation cap there, 2 GiB - 64 KiB (WEBP_MAX_ALLOCABLE_MEMORY,
// the cap of package decoder too): the encoded frames are all held until
// Release. It is a variable so that the tests can lower it.
var animRIFFLimit = func() uint64 {
	if bits.UintSize == 32 || runtime.GOARCH == "wasm" {
		return min(container.MaxRIFFPayload, 1<<31-1<<16)
	}
	return container.MaxRIFFPayload
}()

// errAnimTooLarge returns the error of a frame that would take the
// animation past animRIFFLimit, where n is e.added: the number of earlier
// AddFrame and AddFrameContext calls that succeeded (a frame merged into
// the previous one included; calls that returned an error do not count).
func errAnimTooLarge(n int) error {
	return fmt.Errorf("encoder: frame %d: %w", n, status.New(utils.Vp8StatusOutOfMemory,
		"animation too large (its file would exceed "+strconv.FormatUint(animRIFFLimit+8, 10)+" bytes)"))
}

// AnimationOptions configures an AnimationEncoder (since v2.3.0). A nil
// *AnimationOptions is the zero value: plays forever, transparent
// background.
type AnimationOptions struct {
	// LoopCount is the number of plays, at most 65535; 0 means forever.
	LoopCount int
	// Background is written to the ANIM chunk. It is a hint: decoders,
	// libwebp's included, composite on transparent black. The zero value
	// is transparent black (libwebp's encoder writes opaque white).
	Background color.NRGBA
}

// AnimationEncoder encodes an animated WebP from full-canvas frames (since
// v2.3.0). Each frame is coded as the part of the canvas that changed, as
// libwebp's WebPAnimEncoder does; frames are compared and coded as
// non-premultiplied RGBA (see AddFrame). It is not safe for concurrent
// use.
//
// Between its calls an AnimationEncoder holds a copy of what the
// animation shows so far, 4 bytes per pixel of the canvas, the encoded
// frames (about the size of the file Encode writes, so at most about 4
// GiB, or 2 GiB on 32-bit platforms and wasm: see AddFrame) and its copy
// of Options.Metadata; and, once a frame other than an *image.NRGBA has
// been added, a second canvas of 4 bytes per pixel into which such frames
// are converted. Each kept frame also costs a record of 72 bytes (48 on
// 32-bit platforms), the spare capacity of the slice of records, and the
// rounding of its payloads to the allocator's size classes, less
// the 32 or so bytes of headers that Size counts for it: about 60 bytes
// per frame in all, so that the frames of a few changed pixels each take
// up to about twice the size of the file. After Encode it holds the same
// until Release, and, when the frames reduced to one that does not cover
// the canvas, the still picture that Encode coded. The two canvases come from the pools of
// SetBufferLimit and go back to them with Release (they are not counted by
// RetainedBuffers while the encoder holds them); the working memory of
// each frame's encode comes from those pools too and goes back when the
// frame is encoded, as for Encoder. Nothing else is kept from one frame to
// the next: in particular, not the frames passed to AddFrame.
type AnimationEncoder struct {
	_ [0]func() // not comparable, so that fields of any kind may be added

	width, height int
	config        *Config
	meta          *utils.Metadata // NewAnimationEncoder's copy; nil without a chunk
	loopCount     int
	background    color.NRGBA

	// ref is the painted reference: the canvas the frames kept so far
	// show, in which each kept frame has copied its rectangle of the
	// source, and the first one the whole source. Frames are compared with
	// it. Outside the first frame's rectangle it therefore holds the colors
	// of the first source under alpha 0 where the decoder's canvas has
	// transparent black (lossy only: lossless, the source is transparent
	// black there), which changes no rectangle (see addFrame). refPix is
	// its storage, from pixPool.
	ref    *image.NRGBA
	refPix []byte
	// conv, from pixPool too (convPix), receives the frames that are not
	// *image.NRGBA; nil until there is one.
	conv    *image.NRGBA
	convPix []byte

	frames []container.AnimFrame
	// riff is the RIFF payload of the animation of frames:
	// container.AnimationHeaderSize of meta, and the AnimFrameChunkSize of
	// each frame, at most animRIFFLimit.
	riff     uint64
	hasAlpha bool // an input pixel had an alpha below 0xff
	added    int  // AddFrame calls that added a frame (or merged it): the N of "encoder: frame N"
	// The running total of the durations added, in whole milliseconds and
	// the nanoseconds over them; the frames kept so far end at its value
	// rounded to the millisecond (endMs).
	totalMs   int64
	totalFrac time.Duration
	// still is the payload of the still picture that Encode writes when the
	// frames reduce to one that does not cover the canvas, coded by the
	// first such Encode; stillSet tells it is.
	still    payload
	stillSet bool

	err      error // sticky: returned by every later call
	encoded  bool  // Encode was called: no more frames
	released bool
}

// errAddAfterEncode is returned by AddFrame after Encode.
var errAddAfterEncode = status.InvalidParam("AddFrame called after Encode")

// NewAnimationEncoder returns an encoder of width x height animations (each
// in [1, 16383]; scale a larger decoded canvas first) whose frames are
// encoded with options: nil means lossy, quality 75, as for NewEncoder
// (since v2.3.0). options.TargetSize and options.TargetPsnr must be 0. A
// nil anim is the zero AnimationOptions. The errors of invalid arguments
// carry the code VP8_STATUS_INVALID_PARAM (see the StatusCode method of
// the errors of package decoder).
//
// options.ThreadLevel and options.LowMemory apply to each frame's encode as
// for Encoder (see Config.ThreadLevel): with ThreadLevel and without
// LowMemory, a lossy frame with transparency may hold two lossless working
// sets for its alpha plane.
//
// The encoder has no configurable limits: AddFrame refuses only a frame
// that would take the file past what WebP or the address space allows
// (see AddFrame), and counts the encoded frames only, as Size does, not
// the memory each frame costs on top of them (see AnimationEncoder). On
// 32-bit platforms and wasm, the canvases, those costs and the working
// memory of a frame's encode next to nearly 2 GiB of encoded frames may
// still exhaust the address space, which Go reports as a fatal error that
// recover does not catch.
//
// NewAnimationEncoder copies the bytes of options.Metadata, as NewEncoder
// does; the chunks are written with the animation, or with the still
// picture that Encode writes when the frames reduce to one.
func NewAnimationEncoder(width, height int, options *Options, anim *AnimationOptions) (*AnimationEncoder, error) {
	// Not validDimensions(image.Rect(0, 0, width, height)): image.Rect
	// swaps a negative width into a positive one.
	if width < 1 || width > maxDimension || height < 1 || height > maxDimension {
		return nil, status.InvalidParam("animation canvas " + strconv.Itoa(width) + "x" + strconv.Itoa(height) +
			" (each side must be in [1, 16383])")
	}
	if options == nil {
		options, _ = NewLossyEncoderOptions(PresetDefault, 75)
	}
	if options.TargetSize != 0 || options.TargetPsnr != 0 {
		return nil, status.InvalidParam("TargetSize and TargetPsnr must be 0 for an animation")
	}
	config, err := options.GetConfig()
	if err != nil {
		return nil, status.Wrap(utils.Vp8StatusInvalidParam, "invalid Options", err)
	}
	var a AnimationOptions
	if anim != nil {
		a = *anim
	}
	if a.LoopCount < 0 || a.LoopCount > 65535 {
		return nil, status.InvalidParam("LoopCount " + strconv.Itoa(a.LoopCount) + " (must be in [0, 65535])")
	}
	e := &AnimationEncoder{
		width:      width,
		height:     height,
		config:     config,
		loopCount:  a.LoopCount,
		background: a.Background,
	}
	if meta := options.Metadata; hasChunk(meta) {
		if err := container.CheckMetadata(meta); err != nil {
			return nil, err // VP8_STATUS_INVALID_PARAM: no file can hold them
		}
		e.meta = copyMetadata(meta)
	}
	e.riff = container.AnimationHeaderSize(e.meta)
	e.ref, e.refPix = pooledNRGBA(width, height)
	// A pooled buffer is not cleared: the reference starts transparent
	// black, as libwebp's prev_canvas.
	clear(e.refPix)
	return e, nil
}

// AddFrame adds a frame shown for d after the previous one (since v2.3.0).
// img must be width x height (the origin of its bounds does not matter).
// It is read during the call only and may be changed or reused as soon as
// AddFrame returns; the borrowed image of decoder.AnimationDecoder.Next
// may be passed directly.
//
// Every frame is compared and coded as non-premultiplied RGBA, as
// libwebp's WebPAnimEncoderAdd converts YUV(A) input to ARGB: an
// *image.NRGBA is read in place, any other image is converted first. An
// *image.YCbCr or *image.NYCbCrA frame therefore goes through RGB
// (color.YCbCrToRGB, alpha as is), so UseSharpYuv and the Preprocessing
// values 2 and 4 apply to it, unlike in Encoder, which codes such a
// picture lossy from its planes. The bytes of Encoder are promised for
// *image.NRGBA frames only: an animation that reduces to one *image.NRGBA
// frame (the first, into which every other one merged) is written as
// Encoder's encode of that frame with the same options, byte for byte;
// one that reduces to an *image.YCbCr or *image.NYCbCrA frame is not.
//
// A frame that does not change what is shown (lossless: identical pixels;
// lossy: pixels within the tolerance of the quality) is merged into the
// previous one, which then lasts longer, so the file may have fewer frames
// than AddFrame calls. A frame that changes what is shown is kept even if d
// is 0. Frame boundaries are rounded to whole milliseconds on the running
// total, so 30 frames of time.Second/30 last one second. d must be in
// [0, 16777215ms]; longer merged frames are split as libwebp does.
//
// The file must fit in the 32-bit size of its RIFF header, about 4 GiB,
// and on 32-bit platforms and wasm in 2 GiB - 64 KiB, since the encoded
// frames are all held until Release: a frame that would take the file
// past that (counted as an animation, with its headers and metadata) fails
// with an error that carries the code VP8_STATUS_OUT_OF_MEMORY.
//
// Some of a frame's encoding may be done by a later AddFrame or by Encode;
// that work reads only the encoder's own memory, and its errors are
// returned by that later call. A nil img, a wrong size or an invalid d is
// reported without changing e, as is a call after Encode, and a ctx of
// AddFrameContext already done before any work. Any other error, a later
// cancellation of AddFrameContext included, is sticky: every later
// AddFrame, AddFrameContext, Encode and EncodeContext call returns it.
// After Release, AddFrame returns ErrReleased.
func (e *AnimationEncoder) AddFrame(img image.Image, d time.Duration) error {
	return e.addFrame(context.Background(), img, d)
}

// AddFrameContext is AddFrame, but gives up when ctx is done and returns
// ctx.Err() (not wrapped), as Encoder.EncodeContext does (since v2.3.0).
// ctx is checked before any work, every 16 rows while the frame is
// converted, between the scans that compare it with the previous one, and
// by the encoders as in Encoder.EncodeContext. If ctx is done before any
// work, e is unchanged; otherwise e is failed. Its errors are sticky as
// those of AddFrame, cancellation included: after a cancellation, every
// later AddFrame, AddFrameContext, Encode and EncodeContext call returns
// ctx.Err() as it was then. The frame is no longer read once
// AddFrameContext has returned, also when it was cancelled.
func (e *AnimationEncoder) AddFrameContext(ctx context.Context, img image.Image, d time.Duration) error {
	return e.addFrame(ctx, img, d)
}

// Encode finishes the animation and writes the WebP file to w (since
// v2.3.0). It writes only once every part of the file is coded, in
// several Write calls: the headers, and the payloads the encoder holds,
// which are not copied (the file is not put together in memory); nothing
// is written if encoding fails. At least one frame must have been added.
// When the frames reduce to one, a still picture is written, without the
// durations and the loop count (an option to keep the animated container
// may be added). Encode may be called again and writes the same bytes,
// also after a failed Write; after the first Encode, AddFrame and
// AddFrameContext return an error, which does not fail e. After Release,
// Encode returns ErrReleased.
func (e *AnimationEncoder) Encode(w io.Writer) error {
	return e.encode(context.Background(), w)
}

// EncodeContext is Encode with cancellation (since v2.3.0); nothing is
// written unless ctx is still not done once the file is complete. ctx is
// checked before any work, by the encoders of the still picture that
// Encode codes when the frames reduce to one that does not cover the
// canvas (as in Encoder.EncodeContext), and before the first Write. A
// cancellation returns ctx.Err() (not wrapped) and does not fail e, as a
// failed Write does not: Encode and EncodeContext may be called again and
// write the same bytes. Cancelled before any work, EncodeContext also
// leaves the frames open to AddFrame; past that check they are final.
func (e *AnimationEncoder) EncodeContext(ctx context.Context, w io.Writer) error {
	return e.encode(ctx, w)
}

// Size returns the number of bytes Encode would write now as an animation
// (since v2.3.0): the container headers and the frames encoded so far
// (with the metadata, and before the first frame the headers alone). For
// two frames or more it is the file Encode writes. When the frames reduce
// to one, Encode writes a still picture of a different size, which Size
// does not count: if that frame does not cover the canvas, Encode codes
// the whole canvas, with the time and working memory of Encoder's encode
// of a picture of that size, and the still can be several times larger
// than Size (lossy, every macroblock of the canvas is coded). A service
// can use Size to stop at its own budget, for example once the output
// reaches the size of the original, and checks the length of what Encode
// wrote before it serves it. Size counts only frames already encoded: a
// frame whose encoding AddFrame has deferred is counted by the call that
// encodes it. The encoder has no configurable limits;
// Size is at most the bound of AddFrame, about 4 GiB (2 GiB on 32-bit
// platforms and wasm). An error that fails e changes nothing that Size
// counts, so Size then reports the frames kept before it. After Release,
// Size returns 0.
func (e *AnimationEncoder) Size() int64 {
	if e.released {
		return 0
	}
	return int64(e.riff) + 8
}

// Release hands the canvases back to internal pools and drops the encoded
// data (since v2.3.0); AddFrame, AddFrameContext, Encode and EncodeContext
// then return ErrReleased, and Size returns 0. The
// pools keep the canvases within the budget set by SetBufferLimit only,
// and ReleaseBuffers drops them. It is idempotent and safe on a nil
// *AnimationEncoder, but must not run concurrently with another method.
// Calling it is optional: no finalizer is registered, and the garbage
// collector reclaims the memory of an unreachable AnimationEncoder like
// any other.
func (e *AnimationEncoder) Release() {
	if e == nil || e.released {
		return
	}
	e.released = true
	putPix(e.refPix)
	putPix(e.convPix)
	e.ref, e.refPix, e.conv, e.convPix = nil, nil, nil, nil
	e.frames = nil
	e.still, e.stillSet = payload{}, false
	e.meta = nil
	e.err = nil
}

// interruptOf returns the interrupt hook of the encoders for ctx: nil if
// ctx cannot be canceled.
func interruptOf(ctx context.Context) func() bool {
	if ctx.Done() == nil {
		return nil
	}
	return func() bool { return ctx.Err() != nil }
}

// fail makes err the error of every later AddFrame and Encode call, and
// returns it.
func (e *AnimationEncoder) fail(err error) error {
	e.err = err
	return err
}

// addFrame is AddFrame with cancellation by ctx (see the godoc of
// AddFrame): ctx is checked before any work, then polled every 16 rows
// while img is converted, between the two searches of the changed
// rectangle, and by the frame's encoders. Cancellation before the first
// check leaves e unchanged; after it, it fails e.
func (e *AnimationEncoder) addFrame(ctx context.Context, img image.Image, d time.Duration) error {
	switch {
	case e.released:
		return ErrReleased
	case e.err != nil:
		return e.err
	case e.encoded:
		return errAddAfterEncode
	case img == nil:
		return status.InvalidParam("nil frame")
	}
	if b := img.Bounds(); b.Dx() != e.width || b.Dy() != e.height {
		return status.InvalidParam(fmt.Sprintf("frame of %dx%d on a %dx%d canvas", b.Dx(), b.Dy(), e.width, e.height))
	}
	if d < 0 || d > maxFrameDuration*time.Millisecond {
		return status.InvalidParam("frame duration " + d.String() + " (must be in [0, 16777215ms])")
	}
	if err := ctx.Err(); err != nil {
		return err // nothing done: e is unchanged
	}
	interrupt := interruptOf(ctx)
	src, ok := e.frameNRGBA(img, interrupt)
	if !ok {
		return e.fail(ctx.Err())
	}
	first := len(e.frames) == 0
	rect, ok := changedRect(viewOf(e.ref), viewOf(src), e.width, e.height, e.config.Lossless, e.config.Quality, first, interrupt)
	if !ok {
		return e.fail(ctx.Err())
	}
	ms, frac, dur := e.advance(d)
	hasAlpha := e.hasAlpha
	if rect.empty() {
		// Nothing changes: the previous frame lasts longer, and the
		// reference stays. So do the alphas (see below).
		if err := e.merge(dur); err != nil {
			return e.fail(err)
		}
	} else {
		var cands [1]candidate
		sub := src.SubImage(rect.bounds().Add(src.Rect.Min)).(*image.NRGBA)
		p, err := animEncodeFrame(sub, e.config, interrupt)
		if err != nil {
			if cerr := ctx.Err(); cerr != nil && interrupted(err) {
				return e.fail(cerr)
			}
			return e.fail(fmt.Errorf("encoder: frame %d: %w", e.added, err))
		}
		cands[0] = candidate{rect: rect, lossless: e.config.Lossless, p: p}
		best := &cands[pickBest(cands[:])]
		f := container.AnimFrame{
			X:        int32(best.rect.x),
			Y:        int32(best.rect.y),
			Width:    int32(best.rect.w),
			Height:   int32(best.rect.h),
			Duration: int32(dur),
			Lossless: best.lossless,
			Image:    best.p.image(),
			ALPH:     best.p.alph,
		}
		riff, ok := e.sizeWith(&f)
		if !ok {
			return e.fail(errAnimTooLarge(e.added))
		}
		e.frames, e.riff = append(e.frames, f), riff
		// Outside the rectangle the pixels are equal or similar to the
		// reference, so their alphas are its own (similar pixels have
		// equal alphas): those of earlier frames, already counted, or on
		// the first frame those of transparent black. Only the rectangle
		// is scanned. (A candidate that disposes the previous frame to
		// the background, not ported, has its rectangle searched against
		// another canvas: the scan would then cover the lossless
		// rectangle searched against the reference.)
		hasAlpha = hasAlpha || first && rect != animRect{w: e.width, h: e.height} || hasTransparency(sub)
		if first {
			// The whole source. Outside the rectangle it has alpha 0
			// (lossless: transparent black; lossy: any colors, similar to
			// transparent black), so the still picture that Encode codes
			// from the reference is Encoder's file of this frame, colors
			// under alpha 0 included (Exact). The rectangles of later
			// frames are those that transparent black there gives: a lossy
			// frame's is the bounding box of its pixels that are not
			// similar to the reference, and similarity to a pixel of alpha
			// 0 does not depend on its colors.
			e.paint(src, animRect{w: e.width, h: e.height})
		} else {
			e.paint(sub, best.rect)
		}
	}
	e.totalMs, e.totalFrac, e.hasAlpha = ms, frac, hasAlpha
	e.added++
	return nil
}

// animEncodeFrame codes the frames of an AnimationEncoder, and the still
// picture of Encode: encodeFrame, or a failure in the tests.
var animEncodeFrame = encodeFrame

// frameNRGBA returns img as an *image.NRGBA: img itself, or e.conv, into
// which it is converted. It returns false if interrupt, polled every 16
// rows, asks to stop.
func (e *AnimationEncoder) frameNRGBA(img image.Image, interrupt func() bool) (*image.NRGBA, bool) {
	if v, ok := img.(*image.NRGBA); ok {
		return v, true
	}
	if e.conv == nil {
		e.conv, e.convPix = pooledNRGBA(e.width, e.height)
	}
	var rc rowConverter
	rc.init(img, img.Bounds())
	w4 := 4 * e.width
	for y := 0; y < e.height; y++ {
		if y&15 == 0 && interrupt != nil && interrupt() {
			return nil, false
		}
		rc.convertRow(e.conv.Pix[y*e.conv.Stride:][:w4], y)
	}
	return e.conv, true
}

// paint copies sub, the rectangle r of a frame, into the reference.
func (e *AnimationEncoder) paint(sub *image.NRGBA, r animRect) {
	ref := viewOf(e.ref)
	for y := 0; y < r.h; y++ {
		copy(ref.row(r.y+y, r.x, r.x+r.w), sub.Pix[y*sub.Stride:][:4*r.w])
	}
}

// endMs rounds a total of ms milliseconds and frac nanoseconds to the
// millisecond, a half up.
func endMs(ms int64, frac time.Duration) int64 {
	if frac >= time.Millisecond/2 {
		return ms + 1
	}
	return ms
}

// advance returns the total of the durations once d is added, and the
// duration of the frame that d ends: from the previous rounded end to the
// new one, in [0, 16777215] for d in [0, 16777215ms].
func (e *AnimationEncoder) advance(d time.Duration) (ms int64, frac time.Duration, dur int64) {
	ms = e.totalMs + int64(d/time.Millisecond)
	frac = e.totalFrac + d%time.Millisecond
	if frac >= time.Millisecond {
		ms, frac = ms+1, frac-time.Millisecond
	}
	return ms, frac, endMs(ms, frac) - endMs(e.totalMs, e.totalFrac)
}

// The payloads of the 1x1 transparent frame that IncreasePreviousDuration
// adds, with blending, when a merged duration would not fit in a frame:
// the VP8L chunk of lossless_1x1_bytes, and the ALPH and VP8 chunks of
// lossy_1x1_bytes (anim_encode.c:966-981 of libwebp 1.6.0, whose bytes are
// whole files, which the muxer takes apart: a VP8X chunk inside an ANMF
// frame is invalid).
var (
	fillerVP8L = []byte{0x2f, 0x00, 0x00, 0x00, 0x10, 0x88, 0x88, 0x08}
	fillerALPH = []byte{0x00, 0x00}
	fillerVP8  = []byte{
		0x30, 0x01, 0x00, 0x9d, 0x01, 0x2a, 0x01, 0x00, 0x01, 0x00, 0x02, 0x00,
		0x34, 0x25, 0xa4, 0x00, 0x03, 0x70, 0x00, 0xfe, 0xfb, 0xfd, 0x50, 0x00,
	}
)

// merge adds dur milliseconds to the last frame, as libwebp's
// IncreasePreviousDuration: when the sum would not fit in a frame, the
// last frame keeps its duration and a 1x1 transparent frame blended at
// (0, 0) lasts dur instead. It is lossless for a lossless configuration,
// lossy (with an ALPH chunk) otherwise, as libwebp chooses without
// allow_mixed. merge changes nothing and returns an error if that frame
// would take the animation past animRIFFLimit.
func (e *AnimationEncoder) merge(dur int64) error {
	last := &e.frames[len(e.frames)-1]
	if int64(last.Duration)+dur <= maxFrameDuration {
		last.Duration += int32(dur)
		return nil
	}
	f := container.AnimFrame{Width: 1, Height: 1, Duration: int32(dur), Blend: true, Image: fillerVP8, ALPH: fillerALPH}
	if e.config.Lossless {
		f.Lossless, f.Image, f.ALPH = true, fillerVP8L, nil
	}
	riff, ok := e.sizeWith(&f)
	if !ok {
		return errAnimTooLarge(e.added)
	}
	e.frames, e.riff = append(e.frames, f), riff
	return nil
}

// sizeWith returns the RIFF payload of the animation once f is added to
// its frames, and whether it is within animRIFFLimit.
func (e *AnimationEncoder) sizeWith(f *container.AnimFrame) (uint64, bool) {
	n := container.AnimFrameChunkSize(f) // up to math.MaxUint64
	return e.riff + n, e.riff <= animRIFFLimit && n <= animRIFFLimit-e.riff
}

// encode is Encode with cancellation by ctx: checked before any work, by
// the encoders of a still picture that Encode codes, and before the
// first Write. Past the first check, the frames are final (AddFrame
// returns errAddAfterEncode) whatever the outcome. A cancellation or a
// failure to write leaves e as it was otherwise, so that Encode may be
// called again; an encoder's error fails e.
func (e *AnimationEncoder) encode(ctx context.Context, w io.Writer) error {
	switch {
	case e.released:
		return ErrReleased
	case e.err != nil:
		return e.err
	case len(e.frames) == 0:
		return status.InvalidParam("Encode called before AddFrame")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.encoded = true
	if len(e.frames) > 1 {
		a := container.Animation{
			Width:      e.width,
			Height:     e.height,
			LoopCount:  e.loopCount,
			Background: e.background,
			HasAlpha:   e.hasAlpha,
			Frames:     e.frames,
		}
		return container.WriteAnimation(ctx, w, &a, e.meta)
	}
	f := &e.frames[0]
	s := container.Still{Width: e.width, Height: e.height, Lossless: f.Lossless, Image: f.Image, ALPH: f.ALPH}
	if int(f.Width) != e.width || int(f.Height) != e.height {
		// The frame does not cover the canvas: code the reference, once.
		// It is the first source (see AnimationEncoder.ref), so the still
		// is Encoder's file of that frame.
		if !e.stillSet {
			p, err := animEncodeFrame(e.ref, e.config, interruptOf(ctx))
			if err == nil {
				// Kept even if ctx is done by now: a later Encode writes
				// it without coding it again.
				e.still, e.stillSet = p, true
			}
			if cerr := ctx.Err(); cerr != nil && (err == nil || interrupted(err)) {
				return cerr
			}
			if err != nil {
				return e.fail(fmt.Errorf("encoder: still picture: %w", err))
			}
		}
		s.Image, s.ALPH = e.still.image(), e.still.alph
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return container.WriteExtended(w, &s, e.meta)
}
