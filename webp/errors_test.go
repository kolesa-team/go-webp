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

package webp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// The rows of the classification table (README, "Telling errors apart"),
// as classify names them.
const (
	rowLimit        = "limit exceeded"                     // errors.Is(err, ErrLimitExceeded)
	rowCanceled     = "canceled"                           // errors.Is(err, context.Canceled)
	rowDeadline     = "deadline"                           // errors.Is(err, context.DeadlineExceeded)
	rowBodyTooLarge = "body too large"                     // errors.As(err, new(*http.MaxBytesError))
	rowReadDeadline = "read deadline"                      // errors.Is(err, os.ErrDeadlineExceeded)
	rowEmpty        = "empty"                              // errors.Is(err, ErrEmptyInput)
	rowReleased     = "released"                           // errors.Is(err, encoder.ErrReleased), errors.Is(err, decoder.ErrReleased)
	rowEncode       = "encode failed"                      // an encode: the code of the cause, or none
	rowOutOfMemory  = "out of memory (cap or broken ALPH)" // VP8_STATUS_OUT_OF_MEMORY
	rowUnsupported  = "unsupported"                        // VP8_STATUS_UNSUPPORTED_FEATURE
	rowTruncated    = "truncated"                          // VP8_STATUS_NOT_ENOUGH_DATA
	rowCorrupt      = "corrupt"                            // VP8_STATUS_BITSTREAM_ERROR
	rowInvalid      = "invalid options"                    // VP8_STATUS_INVALID_PARAM
	rowOther        = "other"                              // no code: the reader's own errors
)

// encodeFailedText is the text of every failed encode (encoder's
// encodeError), v1's, which shows no code.
const encodeFailedText = "cannot encode webppicture"

// classify is what a service writes: the rows of the table, in order; the
// first that matches decides. The rows recognized by errors.Is and
// errors.As come before those of StatusCode, so that the limits of
// Options.Limits (VP8_STATUS_OUT_OF_MEMORY, like the allocation cap), the
// cancelled decodes (VP8_STATUS_USER_ABORT) and the empty input
// (VP8_STATUS_NOT_ENOUGH_DATA) are told apart.
func classify(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrLimitExceeded):
		return rowLimit
	case errors.Is(err, context.Canceled):
		return rowCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return rowDeadline
	case errors.As(err, new(*http.MaxBytesError)):
		return rowBodyTooLarge
	case errors.Is(err, os.ErrDeadlineExceeded):
		return rowReadDeadline
	case errors.Is(err, ErrEmptyInput):
		return rowEmpty
	case errors.Is(err, encoder.ErrReleased), errors.Is(err, decoder.ErrReleased):
		return rowReleased
	// A service tells a failed encode by the call it made; classify, which
	// takes the errors of every entry point, tells it by v1's text. Its
	// code, if any, is that of the cause: VP8_STATUS_OUT_OF_MEMORY there is
	// not the decoder's allocation cap.
	case err.Error() == encodeFailedText:
		return rowEncode
	}
	code, ok := StatusCode(err)
	if !ok {
		return rowOther
	}
	switch code {
	case utils.Vp8StatusOutOfMemory:
		return rowOutOfMemory
	case utils.Vp8StatusUnsupportedFeature:
		return rowUnsupported
	case utils.Vp8StatusNotEnoughData:
		return rowTruncated
	case utils.Vp8StatusBitstreamError:
		return rowCorrupt
	case utils.Vp8StatusInvalidParam:
		return rowInvalid
	}
	return "unexpected " + code.String()
}

// classCase is an error of the table: the row that classifies it and the
// code StatusCode reports (ok false: none).
type classCase struct {
	name string
	err  func(t *testing.T) error
	row  string
	code utils.VP8StatusCode
	ok   bool
	// text, when not empty, is the exact text of the error.
	text string
	// is and isNot list errors that errors.Is must and must not find.
	is, isNot []error
	// same, when not nil, is the error itself (not wrapped).
	same error
}

// hookReader calls hook before each Read of r.
type hookReader struct {
	r    io.Reader
	hook func()
}

func (h *hookReader) Read(p []byte) (int, error) {
	h.hook()
	return h.r.Read(p)
}

// lastReadReader returns data, calling last before the Read that returns
// its end, which then also returns err (io.EOF or a failure of the reader).
type lastReadReader struct {
	data []byte
	last func()
	err  error
}

func (l *lastReadReader) Read(p []byte) (int, error) {
	n := copy(p, l.data)
	l.data = l.data[n:]
	if len(l.data) == 0 {
		l.last()
		return n, l.err
	}
	return n, nil
}

// errAfter returns the bytes of data, then err.
func errAfter(data []byte, err error) io.Reader {
	return io.MultiReader(bytes.NewReader(data), &failReader{err})
}

type failReader struct{ err error }

func (f *failReader) Read([]byte) (int, error) { return 0, f.err }

// errReaderFailed is the failure of a network reader.
var errReaderFailed = errors.New("connection reset by peer")

// errCause is the cause given to context.WithCancelCause.
var errCause = errors.New("client went away")

// lossyAlpha returns a small lossy WebP file with an alpha channel: a
// VP8X file with a compressed ALPH chunk.
func lossyAlpha(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for y := range 48 {
		for x := range 64 {
			img.SetNRGBA(x, y, color.NRGBA{uint8(4 * x), uint8(5 * y), uint8(x ^ y), uint8(4 * x)})
		}
	}
	o, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := Encode(&b, img, o); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// modifyALPH returns a copy of file with f applied to the payload of its
// ALPH chunk; the sizes of the chunk and of the RIFF file follow.
func modifyALPH(t *testing.T, file []byte, f func([]byte) []byte) []byte {
	t.Helper()
	i := bytes.Index(file, []byte("ALPH"))
	if i < 12 {
		t.Fatal("no ALPH chunk")
	}
	n := int(binary.LittleEndian.Uint32(file[i+4:]))
	p := f(bytes.Clone(file[i+8 : i+8+n]))
	out := binary.LittleEndian.AppendUint32(bytes.Clone(file[:i+4]), uint32(len(p)))
	out = append(out, p...)
	if len(p)&1 == 1 {
		out = append(out, 0)
	}
	out = append(out, file[i+8+n+n&1:]...)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out
}

// classCases returns the errors of the classification table: every row
// that v2.3.0 has so far, through the entry points that return it, with
// the cases of v2.1.0 (webp.DecodeIntoContext with a done ctx,
// cancellation while reading, NewDecoderBytes(nil), Scale above the cap, a
// JPEG through http.MaxBytesReader) and of AnimationDecoder (the limits
// of animations, a cancelled frame, a broken frame, Release).
func classCases(t *testing.T) []classCase {
	lossy := readTestFile(t, "m4_q75.webp")
	small := readTestFile(t, "100x150_lossy.webp")
	lossless := readTestFile(t, "100x150_lossless.webp")
	jpg := readTestFile(t, "logo.jpg")
	alpha := lossyAlpha(t)
	if !bytes.Equal(modifyALPH(t, alpha, func(p []byte) []byte { return p }), alpha) {
		t.Fatal("modifyALPH does not keep the file it is given")
	}
	anim, err := os.ReadFile("../internal/container/testdata/anim.webp")
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	t.Cleanup(cancel)
	src := image.NewNRGBA(image.Rect(0, 0, 32, 32))

	decode := func(r io.Reader, o *decoder.Options) error {
		_, err := Decode(r, o)
		return err
	}
	decodeBytes := func(data []byte, o *decoder.Options, f func(*decoder.Decoder) error) error {
		d, err := decoder.NewDecoderBytes(data, o)
		if err != nil {
			return err
		}
		return f(d)
	}
	ycbcr := func(d *decoder.Decoder) error { _, err := d.DecodeYCbCr(); return err }
	nycbcra := func(d *decoder.Decoder) error { _, err := d.DecodeNYCbCrA(); return err }
	const (
		userAbort = utils.Vp8StatusUserAbort
		abortText = "cannot decode picture: VP8_STATUS_USER_ABORT: "
		limitText = "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxPixels "
		badLimits = "VP8_STATUS_INVALID_PARAM: invalid Limits.MaxPixels -2 (want 0 for the default, NoLimit, or a positive bound)"
	)
	bomb := animBomb(t)
	garbage, err := os.ReadFile("../decoder/testdata/anim/craft_vp8l_garbage_frame2.webp")
	if err != nil {
		t.Fatal(err)
	}
	animation := func(data []byte, o *decoder.Options, f func(*decoder.AnimationDecoder) error) error {
		a, err := decoder.NewAnimationDecoder(bytes.NewReader(data), o)
		if err != nil {
			return err
		}
		return f(a)
	}
	nextContext := func(ctx context.Context) func(*decoder.AnimationDecoder) error {
		return func(a *decoder.AnimationDecoder) error { _, _, err := a.NextContext(ctx); return err }
	}
	next := func(a *decoder.AnimationDecoder) error {
		for {
			if _, _, err := a.Next(); err != nil {
				return err
			}
		}
	}
	tight := &decoder.Options{Limits: decoder.Limits{MaxPixels: 100*150 - 1}}
	invalid := &decoder.Options{Limits: decoder.Limits{MaxPixels: -2}}
	broken := bytes.Clone(lossy[:200])
	broken[bytes.Index(broken, []byte{0x9d, 0x01, 0x2a})] = 0 // the VP8 start code
	limitIs := []error{ErrLimitExceeded, decoder.ErrLimitExceeded}

	return []classCase{
		// A limit of Options.Limits: VP8_STATUS_OUT_OF_MEMORY, like the
		// allocation cap, told apart by ErrLimitExceeded (first row). The
		// text names the limit, the area of the input and the bound.
		{name: "Decode, MaxPixels", row: rowLimit, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: limitText + "(15000 > 14999)", is: limitIs,
			err: func(*testing.T) error { return decode(bytes.NewReader(small), tight) }},
		{name: "DecodeIntoContext, MaxPixels", row: rowLimit, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: limitText + "(15000 > 14999)", is: limitIs,
			err: func(*testing.T) error {
				_, err := DecodeIntoContext(context.Background(), bytes.NewReader(lossless), nil, tight)
				return err
			}},
		{name: "DecodeNYCbCrA, MaxPixels", row: rowLimit, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: limitText + "(15000 > 14999)", is: limitIs,
			err: func(*testing.T) error { return decodeBytes(small, tight, nycbcra) }},
		{name: "image.Decode, animation canvas above the default MaxPixels", row: rowLimit, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: limitText + "(4294901760 > 268435456)", is: limitIs,
			err: func(*testing.T) error { _, _, err := image.Decode(bytes.NewReader(bomb)); return err }},
		{name: "NewAnimationDecoder, MaxFrames", row: rowLimit, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxFrames (2 > 1)", is: limitIs,
			err: func(*testing.T) error {
				_, err := decoder.NewAnimationDecoder(bytes.NewReader(anim), &decoder.Options{Limits: decoder.Limits{MaxFrames: 1}})
				return err
			}},
		{name: "Decoder.Animation, MaxTotalPixels", row: rowLimit, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxTotalPixels (42 > 41)", is: limitIs,
			err: func(*testing.T) error {
				return decodeBytes(anim, nil, func(d *decoder.Decoder) error {
					_, err := d.Animation(&decoder.Options{Limits: decoder.Limits{MaxTotalPixels: 41}})
					return err
				})
			}},
		{name: "NewAnimationDecoder, animation canvas above the default MaxPixels", row: rowLimit, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: limitText + "(4294901760 > 268435456)", is: limitIs,
			err: func(*testing.T) error { _, err := decoder.NewAnimationDecoder(bytes.NewReader(bomb), nil); return err }},
		{name: "DecodeContext, animation canvas above the default MaxPixels, stream", row: rowLimit, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: limitText + "(4294901760 > 268435456)", is: limitIs, isNot: []error{context.Canceled},
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				_, err := DecodeContext(ctx, errAfter(bomb, io.EOF), nil)
				return err
			}},

		// Cancellation, first form: ctx done before the call gives
		// ctx.Err() itself, without a code.
		{name: "DecodeContext, canceled before", row: rowCanceled, same: context.Canceled,
			err: func(*testing.T) error { _, err := DecodeContext(canceled, bytes.NewReader(lossy), nil); return err }},
		{name: "DecodeIntoContext, canceled before", row: rowCanceled, same: context.Canceled,
			err: func(*testing.T) error {
				_, err := DecodeIntoContext(canceled, bytes.NewReader(lossy), nil, nil)
				return err
			}},
		{name: "EncodeContext, canceled before", row: rowCanceled, same: context.Canceled,
			err: func(*testing.T) error { return EncodeContext(canceled, io.Discard, src, nil) }},
		// Second form: ctx done while reading or decoding gives
		// VP8_STATUS_USER_ABORT, which matches ctx.Err().
		{name: "DecodeContext, canceled while reading", row: rowCanceled, code: userAbort, ok: true,
			text: abortText + "context canceled", is: []error{context.Canceled},
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				_, err := DecodeContext(ctx, &hookReader{r: bytes.NewReader(lossy), hook: cancel}, nil)
				return err
			}},
		{name: "DecodeContext, canceled in the Read that ends the input", row: rowCanceled, code: userAbort, ok: true,
			text: abortText + "context canceled", is: []error{context.Canceled},
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				_, err := DecodeContext(ctx, &lastReadReader{data: lossy, last: cancel, err: io.EOF}, nil)
				return err
			}},
		{name: "DecodeIntoContext, canceled in a Read that fails", row: rowCanceled, code: userAbort, ok: true,
			text: abortText + "context canceled", is: []error{context.Canceled}, isNot: []error{errReaderFailed},
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				r := &lastReadReader{data: lossy[:100], last: cancel, err: errReaderFailed}
				_, err := DecodeIntoContext(ctx, r, nil, nil)
				return err
			}},
		// The cause of context.WithCancelCause is not part of the error:
		// ctx.Err() is context.Canceled.
		{name: "DecodeContext, canceled with a cause while reading", row: rowCanceled, code: userAbort, ok: true,
			text: abortText + "context canceled", is: []error{context.Canceled}, isNot: []error{errCause},
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancelCause(context.Background())
				defer cancel(nil)
				r := &hookReader{r: bytes.NewReader(lossy), hook: func() { cancel(errCause) }}
				_, err := DecodeContext(ctx, r, nil)
				return err
			}},
		{name: "DecodeContext, canceled before, invalid Limits", row: rowCanceled, same: context.Canceled,
			err: func(*testing.T) error { _, err := DecodeContext(canceled, bytes.NewReader(lossy), invalid); return err }},
		{name: "DecodeContext, canceled before, MaxPixels", row: rowCanceled, same: context.Canceled,
			err: func(*testing.T) error { _, err := DecodeContext(canceled, bytes.NewReader(bomb), nil); return err }},
		{name: "Decoder.DecodeContext, canceled, MaxPixels", row: rowCanceled, code: userAbort, ok: true,
			text: abortText + "context canceled", is: []error{context.Canceled}, isNot: limitIs,
			err: func(*testing.T) error {
				return decodeBytes(bomb, nil, func(d *decoder.Decoder) error {
					_, err := d.DecodeContext(canceled)
					return err
				})
			}},
		{name: "DecodeContext, canceled with a cause before", row: rowCanceled, same: context.Canceled,
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancelCause(context.Background())
				cancel(errCause)
				_, err := DecodeContext(ctx, bytes.NewReader(lossy), nil)
				return err
			}},
		{name: "Decoder.DecodeContext, canceled", row: rowCanceled, code: userAbort, ok: true,
			text: abortText + "context canceled", is: []error{context.Canceled},
			err: func(*testing.T) error {
				return decodeBytes(lossy, nil, func(d *decoder.Decoder) error {
					_, err := d.DecodeContext(canceled)
					return err
				})
			}},
		{name: "AnimationDecoder.NextContext, canceled", row: rowCanceled, code: userAbort, ok: true,
			text: "decoder: frame 0: VP8_STATUS_USER_ABORT: context canceled", is: []error{context.Canceled},
			err: func(*testing.T) error { return animation(anim, nil, nextContext(canceled)) }},
		{name: "AnimationDecoder.NextContext, still picture, deadline", row: rowDeadline, code: userAbort, ok: true,
			text: "decoder: frame 0: VP8_STATUS_USER_ABORT: context deadline exceeded", is: []error{context.DeadlineExceeded},
			err: func(*testing.T) error { return animation(lossy, nil, nextContext(expired)) }},
		{name: "Decoder.DecodeIntoContext, canceled", row: rowCanceled, code: userAbort, ok: true,
			text: abortText + "context canceled", is: []error{context.Canceled},
			err: func(*testing.T) error {
				return decodeBytes(lossless, nil, func(d *decoder.Decoder) error {
					_, err := d.DecodeIntoContext(canceled, nil)
					return err
				})
			}},

		// Deadline of ctx: the same two forms.
		{name: "DecodeContext, deadline before", row: rowDeadline, same: context.DeadlineExceeded,
			err: func(*testing.T) error { _, err := DecodeContext(expired, bytes.NewReader(lossy), nil); return err }},
		{name: "EncodeContext, deadline before", row: rowDeadline, same: context.DeadlineExceeded,
			err: func(*testing.T) error { return EncodeContext(expired, io.Discard, src, nil) }},
		{name: "Encoder.EncodeContext, deadline before", row: rowDeadline, same: context.DeadlineExceeded,
			err: func(t *testing.T) error {
				e, err := encoder.NewEncoder(src, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer e.Release()
				return e.EncodeContext(expired, io.Discard)
			}},
		{name: "DecodeContext, deadline while reading", row: rowDeadline, code: userAbort, ok: true,
			text: abortText + "context deadline exceeded", is: []error{context.DeadlineExceeded},
			err: func(*testing.T) error {
				// ctx.Err() itself, the first form, means that the
				// deadline passed before DecodeContext looked at ctx (a
				// stall of the runner for 1 ms): not the case under test,
				// so try again.
				for range 5 {
					ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
					r := &hookReader{r: bytes.NewReader(lossy), hook: func() { <-ctx.Done() }}
					_, err := DecodeContext(ctx, r, nil)
					cancel()
					if err != context.DeadlineExceeded {
						return err
					}
				}
				return context.DeadlineExceeded
			}},
		{name: "Decoder.DecodeContext, deadline", row: rowDeadline, code: userAbort, ok: true,
			text: abortText + "context deadline exceeded", is: []error{context.DeadlineExceeded},
			err: func(*testing.T) error {
				return decodeBytes(lossy, nil, func(d *decoder.Decoder) error {
					_, err := d.DecodeContext(expired)
					return err
				})
			}},

		// A body larger than http.MaxBytesReader allows: the error of the
		// reader, for a body that starts as a valid WebP file.
		{name: "Decode, body above MaxBytesReader", row: rowBodyTooLarge,
			err: func(*testing.T) error {
				return decode(http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(lossy)), int64(len(lossy)/2)), nil)
			}},
		{name: "DecodeIntoContext, body above MaxBytesReader", row: rowBodyTooLarge,
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				body := http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(lossy)), int64(len(lossy)/2))
				_, err := DecodeIntoContext(ctx, body, nil, nil)
				return err
			}},
		// A body that is not WebP is refused after 12 bytes, before the
		// limit.
		{name: "Decode, JPEG body above MaxBytesReader", row: rowCorrupt, code: utils.Vp8StatusBitstreamError, ok: true,
			text: "cannot fetch features: VP8_STATUS_BITSTREAM_ERROR",
			err: func(*testing.T) error {
				return decode(http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(jpg)), int64(len(jpg)/2)), nil)
			}},

		// A read deadline (http.ResponseController.SetReadDeadline) that
		// ends a Read of the body.
		{name: "Decode, read deadline", row: rowReadDeadline,
			err: func(t *testing.T) error {
				c, peer := net.Pipe()
				defer c.Close()
				defer peer.Close()
				if err := c.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
					t.Fatal(err)
				}
				return decode(io.MultiReader(bytes.NewReader(lossy[:64]), c), nil)
			}},

		// An output above the allocation cap: deterministic, also on 32-bit
		// targets and wasm, whose cap is lower.
		{name: "Decode, Scale above the cap (lossy)", row: rowOutOfMemory, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY",
			err: func(*testing.T) error {
				return decode(bytes.NewReader(small), &decoder.Options{Scale: image.Rect(0, 0, 1<<20, 1<<20)})
			}},
		{name: "DecodeInto, Scale above the cap (lossless)", row: rowOutOfMemory, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY",
			err: func(*testing.T) error {
				_, err := DecodeInto(bytes.NewReader(lossless), nil, &decoder.Options{Scale: image.Rect(0, 0, 1<<29, 1)})
				return err
			}},
		// A small, broken file whose alpha chunk (ALPH) is too short or
		// has a header that cannot be read: libwebp's ALPHInit fails and
		// it reports VP8_STATUS_OUT_OF_MEMORY (dwebp: "Status:
		// 1(OUT_OF_MEMORY)"), with the same text as the cap.
		{name: "Decode, broken ALPH header", row: rowOutOfMemory, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY",
			err: func(t *testing.T) error {
				data := modifyALPH(t, alpha, func(p []byte) []byte { p[0] = 0xff; return p })
				return decode(bytes.NewReader(data), nil)
			}},
		{name: "DecodeInto, ALPH chunk of 1 byte", row: rowOutOfMemory, code: utils.Vp8StatusOutOfMemory, ok: true,
			text: "cannot decode picture: VP8_STATUS_OUT_OF_MEMORY",
			err: func(t *testing.T) error {
				data := modifyALPH(t, alpha, func(p []byte) []byte { return p[:1] })
				_, err := DecodeInto(bytes.NewReader(data), nil, &decoder.Options{UseThreads: true})
				return err
			}},

		// Animations have no Y'CbCr form.
		{name: "DecodeYCbCr, animation", row: rowUnsupported, code: utils.Vp8StatusUnsupportedFeature, ok: true,
			text: "cannot decode picture: VP8_STATUS_UNSUPPORTED_FEATURE",
			err:  func(*testing.T) error { return decodeBytes(anim, nil, ycbcr) }},
		{name: "DecodeNYCbCrA, animation", row: rowUnsupported, code: utils.Vp8StatusUnsupportedFeature, ok: true,
			text: "cannot decode picture: VP8_STATUS_UNSUPPORTED_FEATURE",
			err:  func(*testing.T) error { return decodeBytes(anim, nil, nycbcra) }},

		// Truncated files.
		{name: "Decode, truncated frame", row: rowTruncated, code: utils.Vp8StatusNotEnoughData, ok: true,
			text: "cannot decode picture: VP8_STATUS_NOT_ENOUGH_DATA",
			err:  func(*testing.T) error { return decode(bytes.NewReader(lossy[:len(lossy)-100]), nil) }},
		{name: "NewDecoder, truncated headers", row: rowTruncated, code: utils.Vp8StatusNotEnoughData, ok: true,
			text: "cannot fetch features: VP8_STATUS_NOT_ENOUGH_DATA",
			err: func(*testing.T) error {
				_, err := decoder.NewDecoder(bytes.NewReader(lossy[:20]), nil)
				return err
			}},
		{name: "DecodeConfig, RIFF header only", row: rowTruncated, code: utils.Vp8StatusNotEnoughData, ok: true,
			text: "cannot fetch features: VP8_STATUS_NOT_ENOUGH_DATA",
			err: func(*testing.T) error {
				_, err := DecodeConfig(bytes.NewReader([]byte("RIFF\x10\x00\x00\x00WEBP")), nil)
				return err
			}},

		// Corrupt files, and inputs that are not WebP.
		{name: "Decode, JPEG", row: rowCorrupt, code: utils.Vp8StatusBitstreamError, ok: true,
			text: "cannot fetch features: VP8_STATUS_BITSTREAM_ERROR",
			err:  func(*testing.T) error { return decode(bytes.NewReader(jpg), nil) }},
		{name: "GetFeatures, zeroed VP8 frame", row: rowCorrupt, code: utils.Vp8StatusBitstreamError, ok: true,
			text: "cannot fetch features: VP8_STATUS_BITSTREAM_ERROR",
			err: func(*testing.T) error {
				_, err := GetFeatures(bytes.NewReader([]byte("RIFF\x16\x00\x00\x00WEBPVP8 \x0a\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")))
				return err
			}},
		{name: "Decode, corrupt lossless data", row: rowCorrupt, code: utils.Vp8StatusBitstreamError, ok: true,
			text: "cannot decode picture: VP8_STATUS_BITSTREAM_ERROR",
			err: func(*testing.T) error {
				data := bytes.Clone(lossless)
				for i := 30; i < len(data); i++ {
					data[i] = 0x55
				}
				return decode(bytes.NewReader(data), nil)
			}},
		// A frame of an animation: its number, then the code.
		{name: "AnimationDecoder.Next, corrupt lossless frame", row: rowCorrupt, code: utils.Vp8StatusBitstreamError, ok: true,
			text: "decoder: frame 1: VP8_STATUS_BITSTREAM_ERROR",
			err:  func(*testing.T) error { return animation(garbage, nil, next) }},

		// Invalid options.
		{name: "Decoder.Animation, incomplete Scale", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true,
			text: "VP8_STATUS_INVALID_PARAM: incomplete Scale 50x0 (set both sizes or neither)",
			err: func(*testing.T) error {
				return decodeBytes(anim, nil, func(d *decoder.Decoder) error {
					_, err := d.Animation(&decoder.Options{Scale: image.Rect(0, 0, 50, 0)})
					return err
				})
			}},
		{name: "NewAnimationDecoder, Crop outside the canvas", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true,
			text: "VP8_STATUS_INVALID_PARAM: crop rectangle outside of the canvas",
			err: func(*testing.T) error {
				_, err := decoder.NewAnimationDecoder(bytes.NewReader(anim), &decoder.Options{Crop: image.Rect(1<<20, 0, 1, 1)})
				return err
			}},
		// A still picture gets Decode's check of Crop, and its error.
		{name: "NewAnimationDecoder, Crop outside a still picture", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true,
			text: "cannot decode picture: VP8_STATUS_INVALID_PARAM",
			err: func(*testing.T) error {
				_, err := decoder.NewAnimationDecoder(bytes.NewReader(small), &decoder.Options{Crop: image.Rect(90, 0, 20, 20)})
				return err
			}},
		{name: "NewAnimationDecoder, invalid Limits", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true, text: badLimits,
			err: func(*testing.T) error {
				_, err := decoder.NewAnimationDecoder(bytes.NewReader(anim), invalid)
				return err
			}},
		{name: "Decode, Crop outside the frame", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true,
			text: "cannot decode picture: VP8_STATUS_INVALID_PARAM",
			err: func(*testing.T) error {
				return decode(bytes.NewReader(small), &decoder.Options{Crop: image.Rect(90, 0, 20, 20)})
			}},
		{name: "DecodeYCbCr, Scale", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true,
			text: "cannot decode picture: VP8_STATUS_INVALID_PARAM",
			err: func(*testing.T) error {
				return decodeBytes(lossy, &decoder.Options{Scale: image.Rect(0, 0, 50, 75)}, ycbcr)
			}},
		// A field of Limits negative other than NoLimit, refused by
		// GetConfig, so before the headers are parsed (contract K7): also
		// for a broken header, and from DecodeConfig.
		{name: "NewDecoder, invalid Limits", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true, text: badLimits,
			err: func(*testing.T) error { _, err := decoder.NewDecoder(bytes.NewReader(lossy), invalid); return err }},
		{name: "Decode, invalid Limits", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true, text: badLimits,
			err: func(*testing.T) error { return decode(bytes.NewReader(bomb), invalid) }},
		{name: "DecodeConfig, invalid Limits", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true, text: badLimits,
			err: func(*testing.T) error { _, err := DecodeConfig(bytes.NewReader(lossy), invalid); return err }},
		{name: "NewDecoder, invalid Limits, broken header", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true, text: badLimits,
			err: func(*testing.T) error { _, err := decoder.NewDecoder(bytes.NewReader(broken), invalid); return err }},
		{name: "NewDecoderBytes, invalid Limits, broken header", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true, text: badLimits,
			err: func(*testing.T) error { _, err := decoder.NewDecoderBytes(broken, invalid); return err }},
		{name: "DecodeConfig, invalid Limits, empty", row: rowInvalid, code: utils.Vp8StatusInvalidParam, ok: true, text: badLimits,
			err: func(*testing.T) error { _, err := DecodeConfig(bytes.NewReader(nil), invalid); return err }},

		// Empty input: the v1 text, VP8_STATUS_NOT_ENOUGH_DATA.
		{name: "NewDecoder, empty", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := decoder.NewDecoder(bytes.NewReader(nil), nil); return err }},
		{name: "NewDecoder, empty stream", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := decoder.NewDecoder(errAfter(nil, io.EOF), nil); return err }},
		{name: "NewDecoderBytes(nil)", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := decoder.NewDecoderBytes(nil, nil); return err }},
		{name: "NewDecoderBytes, empty", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := decoder.NewDecoderBytes(make([]byte, 0, 64), nil); return err }},
		{name: "Decode, empty", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { return decode(bytes.NewReader(nil), nil) }},
		{name: "DecodeInto, empty", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := DecodeInto(bytes.NewReader(nil), nil, nil); return err }},
		{name: "DecodeContext, empty", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				_, err := DecodeContext(ctx, bytes.NewReader(nil), nil)
				return err
			}},
		{name: "DecodeIntoContext, empty", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error {
				_, err := DecodeIntoContext(context.Background(), bytes.NewReader(nil), nil, nil)
				return err
			}},
		{name: "DecodeConfig, empty", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := DecodeConfig(bytes.NewReader(nil), nil); return err }},
		// The empty input comes before invalid Limits (but in DecodeConfig).
		{name: "NewDecoderBytes(nil), invalid Limits", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := decoder.NewDecoderBytes(nil, invalid); return err }},
		{name: "NewDecoder, empty, invalid Limits", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := decoder.NewDecoder(errAfter(nil, io.EOF), invalid); return err }},
		{name: "Decode, empty, invalid Limits", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { return decode(bytes.NewReader(nil), invalid) }},
		{name: "DecodeContext, empty, invalid Limits", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				_, err := DecodeContext(ctx, bytes.NewReader(nil), invalid)
				return err
			}},
		{name: "NewAnimationDecoder, empty", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := decoder.NewAnimationDecoder(bytes.NewReader(nil), nil); return err }},
		{name: "GetFeatures, empty", row: rowEmpty, code: utils.Vp8StatusNotEnoughData, ok: true, same: ErrEmptyInput,
			err: func(*testing.T) error { _, err := GetFeatures(bytes.NewReader(nil)); return err }},

		// A call after Release.
		{name: "AnimationDecoder.Next after Release", row: rowReleased, same: decoder.ErrReleased,
			err: func(*testing.T) error {
				return animation(anim, nil, func(a *decoder.AnimationDecoder) error {
					a.Release()
					_, _, err := a.Next()
					return err
				})
			}},
		{name: "AnimationDecoder.NextContext after Release, canceled", row: rowReleased, same: decoder.ErrReleased,
			err: func(*testing.T) error {
				return animation(lossy, nil, func(a *decoder.AnimationDecoder) error {
					a.Release()
					return nextContext(canceled)(a)
				})
			}},
		{name: "Encoder.Encode after Release", row: rowReleased, same: encoder.ErrReleased,
			err: func(t *testing.T) error {
				e, err := encoder.NewEncoder(src, nil)
				if err != nil {
					t.Fatal(err)
				}
				e.Release()
				return e.Encode(io.Discard)
			}},

		// Other errors of the reader: returned as they are, without a code.
		{name: "Decode, reader error", row: rowOther, same: errReaderFailed,
			err: func(*testing.T) error { return decode(errAfter(lossy[:64], errReaderFailed), nil) }},
		{name: "Decode, reader error, invalid Limits", row: rowOther, same: errReaderFailed,
			err: func(*testing.T) error { return decode(errAfter(lossy[:64], errReaderFailed), invalid) }},
		{name: "Decode, reader error after the headers, MaxPixels", row: rowOther, same: errReaderFailed,
			err: func(*testing.T) error { return decode(errAfter(bomb, errReaderFailed), nil) }},
		{name: "NewDecoder, reader error in the header", row: rowOther, same: errReaderFailed,
			err: func(*testing.T) error {
				_, err := decoder.NewDecoder(errAfter(lossy[:5], errReaderFailed), nil)
				return err
			}},
		{name: "DecodeContext, reader error", row: rowOther, same: errReaderFailed,
			err: func(*testing.T) error {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				_, err := DecodeContext(ctx, errAfter(lossy[:64], errReaderFailed), nil)
				return err
			}},
		{name: "GetFeatures, reader error", row: rowOther, same: errReaderFailed,
			err: func(*testing.T) error { _, err := GetFeatures(errAfter(lossy[:20], errReaderFailed)); return err }},
		{name: "DecodeConfig, reader error", row: rowOther, same: errReaderFailed,
			err: func(*testing.T) error {
				_, err := DecodeConfig(errAfter(lossy[:20], errReaderFailed), nil)
				return err
			}},

		// The static encoder keeps v1's texts, without a code.
		{name: "NewEncoder, invalid options", row: rowOther, text: "cannot validate config",
			err: func(*testing.T) error {
				_, err := encoder.NewEncoder(src, &encoder.Options{Quality: 200})
				return err
			}},
		// A failed encode keeps v1's text; it unwraps to a cause, here
		// without a code. (A cause with a code, vp8enc.ErrTooManyTokens,
		// takes a picture close to the maximum size: see
		// internal/vp8enc's TestEncodeTooManyTokensStatusCode.)
		{name: "Encode, bad dimension", row: rowEncode, text: encodeFailedText,
			err: func(*testing.T) error {
				return Encode(io.Discard, image.NewNRGBA(image.Rect(0, 0, 16384, 1)), nil)
			}},
		{name: "EncodeContext, invalid AlphaCompression", row: rowEncode, text: encodeFailedText,
			err: func(t *testing.T) error {
				o, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
				if err != nil {
					t.Fatal(err)
				}
				o.AlphaCompression = 2
				return EncodeContext(context.Background(), io.Discard, src, o)
			}},
	}
}

// statusName matches the name of a libwebp status code in an error text.
var statusName = regexp.MustCompile(`VP8_STATUS_[A-Z_]+`)

// TestErrorClassification checks the classification table of the errors
// (README, "Telling errors apart"): each error is classified by the row
// that its case names, through the sentinels and types of its row and
// StatusCode, and its text agrees with StatusCode: a code shown in the text
// is the code StatusCode reports, and an error without a code shows none.
// Two errors keep v1's texts, which show no code although StatusCode may
// report one: ErrEmptyInput ("data is empty") and a failed encode
// ("cannot encode webppicture", the code of its cause).
func TestErrorClassification(t *testing.T) {
	for _, c := range classCases(t) {
		t.Run(c.name, func(t *testing.T) {
			err := c.err(t)
			if err == nil {
				t.Fatal("no error")
			}
			if got := classify(err); got != c.row {
				t.Errorf("row %q, want %q (error %v)", got, c.row, err)
			}
			code, ok := StatusCode(err)
			if code != c.code || ok != c.ok {
				t.Errorf("StatusCode = %v, %v; want %v, %v (error %v)", code, ok, c.code, c.ok, err)
			}
			if dcode, dok := decoder.StatusCode(err); dcode != code || dok != ok {
				t.Errorf("decoder.StatusCode = %v, %v; webp.StatusCode %v, %v", dcode, dok, code, ok)
			}
			text := err.Error()
			if c.text != "" && text != c.text {
				t.Errorf("text %q, want %q", text, c.text)
			}
			names := statusName.FindAllString(text, -1)
			for _, n := range names {
				if !ok || n != code.String() {
					t.Errorf("text %q shows %s; StatusCode = %v, %v", text, n, code, ok)
				}
			}
			// The exceptions keep v1's texts; the README says that their
			// code does not show.
			if ok && len(names) == 0 && err != ErrEmptyInput && text != encodeFailedText {
				t.Errorf("text %q shows no code; StatusCode = %v", text, code)
			}
			if c.same != nil && err != c.same {
				t.Errorf("error %#v, want %#v itself", err, c.same)
			}
			for _, target := range c.is {
				if !errors.Is(err, target) {
					t.Errorf("errors.Is(%v, %v) = false", err, target)
				}
			}
			for _, target := range c.isNot {
				if errors.Is(err, target) {
					t.Errorf("errors.Is(%v, %v) = true", err, target)
				}
			}
		})
	}
}

// TestErrLimitExceeded checks that webp re-exports decoder's sentinel, its
// text, and that only a *LimitError matches it: neither the allocation cap
// nor another error of code VP8_STATUS_OUT_OF_MEMORY does.
func TestErrLimitExceeded(t *testing.T) {
	if ErrLimitExceeded != decoder.ErrLimitExceeded {
		t.Fatal("webp.ErrLimitExceeded is not decoder.ErrLimitExceeded")
	}
	if got, want := ErrLimitExceeded.Error(), "decoder: input exceeds a limit"; got != want {
		t.Errorf("text %q, want %q", got, want)
	}
	if code, ok := StatusCode(ErrLimitExceeded); ok {
		t.Errorf("StatusCode(ErrLimitExceeded) = %v, want none (the *LimitError carries the code)", code)
	}
	for _, c := range classCases(t) {
		if err := c.err(t); errors.Is(err, ErrLimitExceeded) != (c.row == rowLimit) {
			t.Errorf("%s: errors.Is(%v, ErrLimitExceeded) = %v", c.name, err, !(c.row == rowLimit))
		}
	}
}

// TestErrEmptyInput checks that webp re-exports decoder's sentinel and
// that it keeps v1's text.
func TestErrEmptyInput(t *testing.T) {
	if ErrEmptyInput != decoder.ErrEmptyInput {
		t.Fatal("webp.ErrEmptyInput is not decoder.ErrEmptyInput")
	}
	if got, want := ErrEmptyInput.Error(), "data is empty"; got != want {
		t.Errorf("text %q, want %q", got, want)
	}
	if code, ok := StatusCode(nil); code != utils.Vp8StatusOk || ok {
		t.Errorf("StatusCode(nil) = %v, %v; want VP8_STATUS_OK, false", code, ok)
	}
	_, err := GetFeatures(bytes.NewReader(nil))
	if code, ok := StatusCode(err); err != ErrEmptyInput || code != utils.Vp8StatusNotEnoughData || !ok {
		t.Errorf("GetFeatures(empty): %v, StatusCode %v, %v; want ErrEmptyInput, VP8_STATUS_NOT_ENOUGH_DATA", err, code, ok)
	}
	_, err = GetFeatures(bytes.NewReader([]byte("RIFF\x10\x00\x00\x00WEBP")))
	if code, ok := StatusCode(err); code != utils.Vp8StatusNotEnoughData || !ok || errors.Is(err, ErrEmptyInput) {
		t.Errorf("GetFeatures(RIFF header): %v, StatusCode %v, %v; want VP8_STATUS_NOT_ENOUGH_DATA", err, code, ok)
	}
}
