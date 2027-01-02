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
	"errors"
	"math"
	"strconv"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// ErrLimitExceeded is matched (errors.Is) by a *LimitError and by the
// errors of the decode calls that wrap one (since v2.3.0).
var ErrLimitExceeded = errors.New("decoder: input exceeds a limit")

// Limit names a field of Limits (since v2.3.0).
type Limit string

// The values of Limit, one for each field of Limits, as LimitError.Limit
// reports them.
const (
	LimitPixels      Limit = "MaxPixels"      // reported by the decode calls, Animation and NewAnimationDecoder
	LimitFrames      Limit = "MaxFrames"      // reported by Animation and NewAnimationDecoder
	LimitTotalPixels Limit = "MaxTotalPixels" // reported by Animation and NewAnimationDecoder
)

// LimitError reports which field of Options.Limits an input exceeds (since
// v2.3.0). Value is the exact demand: once a limit is exceeded, the
// remaining frame headers are counted without being stored. Max is the
// bound in effect, as Limits.Effective reports it.
//
// The decode calls, Animation and NewAnimationDecoder return it wrapped,
// in an error whose text starts with "cannot decode picture" and that
// carries its status code, VP8_STATUS_OUT_OF_MEMORY, as for the allocation
// cap. Test errors.Is(err, ErrLimitExceeded) first, or find the
// *LimitError with errors.As: a type assertion or a type switch on the
// error they return never matches it. Do not retry the same input.
type LimitError struct {
	Limit Limit
	Value int64
	Max   int64
}

// Error returns a text such as
// "decoder: input exceeds Limits.MaxPixels (4294901760 > 268435456)".
func (e *LimitError) Error() string {
	b := make([]byte, 0, 80)
	b = append(b, "decoder: input exceeds Limits."...)
	b = append(b, e.Limit...)
	b = append(b, " ("...)
	b = strconv.AppendInt(b, e.Value, 10)
	b = append(b, " > "...)
	b = strconv.AppendInt(b, e.Max, 10)
	b = append(b, ')')
	return string(b)
}

// Is reports whether target is ErrLimitExceeded.
func (e *LimitError) Is(target error) bool { return target == ErrLimitExceeded }

// StatusCode returns VP8_STATUS_OUT_OF_MEMORY, the code of the allocation
// cap: a *LimitError is told apart by errors.Is(err, ErrLimitExceeded).
func (e *LimitError) StatusCode() utils.VP8StatusCode { return utils.Vp8StatusOutOfMemory }

// NoLimit, as the value of one field of Limits, turns that check off (since
// v2.3.0). Use it for trusted input only: with MaxPixels set to NoLimit, an
// 84-byte file asks on 64-bit platforms for about 16 GiB in one buffer.
// Where that memory is missing, the process dies (Go's fatal out-of-memory
// error or the kernel's OOM killer), and no recover can catch it.
const NoLimit = -1

// Limits bound what an input may demand (since v2.3.0). A zero field takes
// the library default; a positive field is the bound, above or below the
// default; NoLimit turns that one check off; any other negative value is
// VP8_STATUS_INVALID_PARAM from GetConfig, and so from NewDecoder,
// NewDecoderBytes, the webp decode functions, webp.DecodeConfig,
// (*Decoder).Animation and NewAnimationDecoder. The bounds are inclusive: a
// value equal to its bound passes. The defaults are the same on every
// platform.
//
// DecodeConfig, GetFeatures, NewDecoder and NewDecoderBytes never apply
// limits: they report the size, so that callers can check it first. Decode
// fails with an error that wraps a *LimitError for LimitPixels exactly when
// DecodeConfig's Width*Height exceeds Effective().MaxPixels (never with
// NoLimit), except that a truncated still picture keeps
// VP8_STATUS_NOT_ENOUGH_DATA.
type Limits struct {
	// MaxPixels bounds the area of the input: the frame of a still picture,
	// once its headers are validated, or the canvas of an animation, right
	// after VP8X. Every call that decodes pixels checks it before allocating
	// them: Decode, DecodeInto, their Context variants, DecodeYCbCr and
	// DecodeNYCbCrA (of Decoders from NewDecoder and NewDecoderBytes),
	// Animation, NewAnimationDecoder, the webp wrappers
	// (webp.DecodeIntoContext included) and image.Decode (with the
	// defaults, unless golang.org/x/image/webp is linked in and decodes
	// instead: see package webp). It counts the input only, whatever Crop
	// and Scale are: an upscale is bounded only by the allocation cap, so
	// bound Scale yourself. Default 1<<28, the area of the largest still
	// picture (16384x16384), so the default rejects no still picture.
	MaxPixels int64
	// MaxFrames bounds the number of frames of an animation. Checked by
	// AnimationDecoder only: the poster keeps no frame table.
	// Default 1<<16.
	MaxFrames int
	// MaxTotalPixels bounds FrameCount*max(canvas area, output area): the
	// pixels composited and returned over the whole animation. Checked
	// while the frames are parsed, by AnimationDecoder only: the
	// poster composites no later frame. Default 1<<30 (for example 517
	// frames of 1920x1080, about 17 s at 30 fps).
	MaxTotalPixels int64
}

// The defaults of Limits. They are not exported: Effective reports them,
// and they may change.
const (
	defaultMaxPixels      = 1 << 28
	defaultMaxFrames      = 1 << 16
	defaultMaxTotalPixels = 1 << 30
)

// Effective returns l with each zero field replaced by the current default
// and each NoLimit by the largest value of the field's type, for logging and
// for combining limits (take the stricter of two field by field). Invalid
// fields are returned unchanged. The defaults may change; do not store them.
func (l Limits) Effective() Limits {
	l.MaxPixels = effective(l.MaxPixels, defaultMaxPixels, math.MaxInt64)
	l.MaxFrames = effective(l.MaxFrames, defaultMaxFrames, math.MaxInt)
	l.MaxTotalPixels = effective(l.MaxTotalPixels, defaultMaxTotalPixels, math.MaxInt64)
	return l
}

// effective resolves one field: 0 gives def, NoLimit gives top.
func effective[T int | int64](v, def, top T) T {
	switch v {
	case 0:
		return def
	case NoLimit:
		return top
	}
	return v
}

// check returns the VP8_STATUS_INVALID_PARAM error of GetConfig for the
// first field of l that is negative other than NoLimit, or nil.
func (l Limits) check() error {
	switch {
	case l.MaxPixels < NoLimit:
		return invalidLimit(LimitPixels, l.MaxPixels)
	case l.MaxFrames < NoLimit:
		return invalidLimit(LimitFrames, int64(l.MaxFrames))
	case l.MaxTotalPixels < NoLimit:
		return invalidLimit(LimitTotalPixels, l.MaxTotalPixels)
	}
	return nil
}

func invalidLimit(name Limit, v int64) error {
	return status.InvalidParam("invalid Limits." + string(name) + " " + strconv.FormatInt(v, 10) +
		" (want 0 for the default, NoLimit, or a positive bound)")
}

// checkPixels returns a *LimitError when an input of w x h pixels (a still
// frame, or the canvas of an animation) exceeds d's MaxPixels. It allocates
// only on failure.
func (d *Decoder) checkPixels(w, h int) error {
	if n := int64(w) * int64(h); n > d.limits.MaxPixels {
		return &LimitError{Limit: LimitPixels, Value: n, Max: d.limits.MaxPixels}
	}
	return nil
}
