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

// Command extprobe classifies the errors of go-webp from another module,
// with nothing but the public API: errors.Is, errors.As and StatusCode.
// TestExternalModuleClassifiesErrors (webp/extprobe_test.go) builds it in a
// module of its own, whose go.mod replaces go-webp with the checkout under
// test, runs it and compares its output with the classification table.
package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/utils"
	"github.com/kolesa-team/go-webp/v2/webp"
)

// coder is declared here, not imported: any error with this method
// carries a libwebp status code.
type coder interface {
	StatusCode() utils.VP8StatusCode
}

// classify is what a service writes: the rows of the README's table, in
// order; the first that matches decides.
func classify(err error) string {
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, webp.ErrLimitExceeded):
		// Before the codes: its code is VP8_STATUS_OUT_OF_MEMORY.
		return "limit exceeded"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.As(err, &tooLarge):
		return "body too large"
	case errors.Is(err, os.ErrDeadlineExceeded):
		return "read deadline"
	case errors.Is(err, webp.ErrEmptyInput):
		return "empty"
	case errors.Is(err, encoder.ErrReleased):
		return "released"
	case err.Error() == "cannot encode webppicture":
		// A service knows an encode by the call it made; the code, if
		// any, is that of the cause.
		return "encode failed"
	}
	code, ok := webp.StatusCode(err)
	if !ok {
		return "other"
	}
	switch code {
	case utils.Vp8StatusOutOfMemory:
		return "out of memory (cap or broken ALPH)"
	case utils.Vp8StatusUnsupportedFeature:
		return "unsupported"
	case utils.Vp8StatusNotEnoughData:
		return "truncated"
	case utils.Vp8StatusBitstreamError:
		return "corrupt"
	case utils.Vp8StatusInvalidParam:
		return "invalid options"
	case utils.Vp8StatusUserAbort:
		return "aborted"
	}
	return "code " + code.String()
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

// failingReader returns the bytes of data, then err.
func failingReader(data []byte, err error) io.Reader {
	return io.MultiReader(bytes.NewReader(data), &errReader{err})
}

type errReader struct{ err error }

func (r *errReader) Read([]byte) (int, error) { return 0, r.err }

// myError is an error of the caller's own that carries a status code.
type myError struct{}

func (myError) Error() string                   { return "my error" }
func (myError) StatusCode() utils.VP8StatusCode { return utils.Vp8StatusSuspended }

func picture() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(4 * x), uint8(5 * y), uint8(x ^ y), 255})
		}
	}
	return img
}

func encode(img image.Image, lossless bool) []byte {
	var opts *encoder.Options
	var err error
	if lossless {
		opts, err = encoder.NewLosslessEncoderOptions(encoder.PresetDefault, 6)
	} else {
		opts, err = encoder.NewLossyEncoderOptions(encoder.PresetDefault, 75)
	}
	if err != nil {
		panic(err)
	}
	var b bytes.Buffer
	if err := webp.Encode(&b, img, opts); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func main() {
	img := picture()
	lossy := encode(img, false)
	lossless := encode(img, true)
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, img, nil); err != nil {
		panic(err)
	}
	jpg := jb.Bytes()
	// An animation of one 1x1 frame on a 65536x65535 canvas: 84 bytes.
	bomb, err := hex.DecodeString("524946464c00000057454250565038580a00000012000000ffff00feff00414e494d06" +
		"000000000000000000414e4d4620000000000000000000000000000000640000005650" +
		"384c080000002f00000000888808")
	if err != nil {
		panic(err)
	}
	tight := &decoder.Options{Limits: decoder.Limits{MaxPixels: 64*48 - 1}}
	invalid := &decoder.Options{Limits: decoder.Limits{MaxFrames: -2}}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	type probe struct {
		name string
		run  func() error
	}
	probes := []probe{
		{"empty input", func() error {
			_, err := webp.Decode(bytes.NewReader(nil), nil)
			return err
		}},
		{"empty bytes", func() error {
			_, err := decoder.NewDecoderBytes(nil, nil)
			return err
		}},
		{"empty features", func() error {
			_, err := webp.GetFeatures(bytes.NewReader(nil))
			return err
		}},
		{"truncated", func() error {
			_, err := webp.Decode(bytes.NewReader(lossy[:len(lossy)-8]), nil)
			return err
		}},
		{"truncated headers", func() error {
			_, err := webp.DecodeConfig(bytes.NewReader(lossy[:20]), nil)
			return err
		}},
		{"not webp", func() error {
			_, err := webp.Decode(bytes.NewReader(jpg), nil)
			return err
		}},
		{"crop outside", func() error {
			_, err := webp.Decode(bytes.NewReader(lossy), &decoder.Options{Crop: image.Rect(60, 0, 16, 16)})
			return err
		}},
		{"ycbcr of lossless", func() error {
			d, err := decoder.NewDecoderBytes(lossless, nil)
			if err != nil {
				return err
			}
			_, err = d.DecodeYCbCr()
			return err
		}},
		{"scale above cap", func() error {
			_, err := webp.Decode(bytes.NewReader(lossy), &decoder.Options{Scale: image.Rect(0, 0, 1<<20, 1<<20)})
			return err
		}},
		{"limit exceeded", func() error {
			_, err := webp.Decode(bytes.NewReader(lossy), tight)
			return err
		}},
		{"limit exceeded ycbcr", func() error {
			d, err := decoder.NewDecoderBytes(lossy, tight)
			if err != nil {
				return err
			}
			_, err = d.DecodeYCbCr()
			return err
		}},
		{"limit exceeded image.Decode", func() error {
			_, _, err := image.Decode(bytes.NewReader(bomb))
			return err
		}},
		{"limit not applied to DecodeConfig", func() error {
			c, err := webp.DecodeConfig(bytes.NewReader(bomb), tight)
			if err == nil && (c.Width != 65536 || c.Height != 65535) {
				return fmt.Errorf("DecodeConfig %dx%d", c.Width, c.Height)
			}
			return err
		}},
		{"invalid limits", func() error {
			_, err := webp.Decode(bytes.NewReader(lossy), invalid)
			return err
		}},
		{"invalid limits empty", func() error {
			_, err := webp.Decode(bytes.NewReader(nil), invalid)
			return err
		}},
		{"canceled before", func() error {
			_, err := webp.DecodeContext(canceled, bytes.NewReader(lossy), nil)
			return err
		}},
		{"canceled before into", func() error {
			_, err := webp.DecodeIntoContext(canceled, bytes.NewReader(lossy), nil, nil)
			return err
		}},
		{"canceled while reading", func() error {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := webp.DecodeContext(ctx, &hookReader{r: bytes.NewReader(lossy), hook: cancel}, nil)
			return err
		}},
		{"canceled with cause", func() error {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			r := &hookReader{r: bytes.NewReader(lossy), hook: func() { cancel(myError{}) }}
			_, err := webp.DecodeContext(ctx, r, nil)
			return err
		}},
		{"canceled decoding", func() error {
			d, err := decoder.NewDecoderBytes(lossy, nil)
			if err != nil {
				return err
			}
			_, err = d.DecodeContext(canceled)
			return err
		}},
		{"deadline before", func() error {
			_, err := webp.DecodeContext(expired, bytes.NewReader(lossy), nil)
			return err
		}},
		{"deadline while reading", func() error {
			// ctx.Err() itself means that the deadline passed before
			// DecodeContext looked at ctx: try again.
			for range 5 {
				ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
				r := &hookReader{r: bytes.NewReader(lossy), hook: func() { <-ctx.Done() }}
				_, err := webp.DecodeContext(ctx, r, nil)
				cancel()
				if err != context.DeadlineExceeded {
					return err
				}
			}
			return context.DeadlineExceeded
		}},
		{"encode canceled", func() error {
			return webp.EncodeContext(canceled, io.Discard, img, nil)
		}},
		{"body too large", func() error {
			body := http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(lossy)), int64(len(lossy)/2))
			_, err := webp.Decode(body, nil)
			return err
		}},
		{"jpeg body too large", func() error {
			body := http.MaxBytesReader(nil, io.NopCloser(bytes.NewReader(jpg)), int64(len(jpg)/2))
			_, err := webp.Decode(body, nil)
			return err
		}},
		{"read deadline", func() error {
			c, peer := net.Pipe()
			defer c.Close()
			defer peer.Close()
			c.SetReadDeadline(time.Now().Add(-time.Second))
			_, err := webp.Decode(io.MultiReader(bytes.NewReader(lossy[:40]), c), nil)
			return err
		}},
		{"reader error", func() error {
			_, err := webp.Decode(failingReader(lossy[:40], errors.New("connection reset")), nil)
			return err
		}},
		{"encode after release", func() error {
			e, err := encoder.NewEncoder(img, nil)
			if err != nil {
				return err
			}
			e.Release()
			return e.Encode(io.Discard)
		}},
		{"encode bad dimension", func() error {
			return webp.Encode(io.Discard, image.NewNRGBA(image.Rect(0, 0, 16384, 1)), nil)
		}},
		{"invalid encoder options", func() error {
			_, err := encoder.NewEncoder(img, &encoder.Options{Quality: 200})
			return err
		}},
		{"own coded error", func() error {
			return fmt.Errorf("resize: %w", myError{})
		}},
	}
	for _, p := range probes {
		err := p.run()
		code, ok := webp.StatusCode(err)
		dcode, dok := decoder.StatusCode(err)
		var c coder
		as := errors.As(err, &c)
		if dcode != code || dok != ok || as != ok || (as && c.StatusCode() != code) {
			fmt.Printf("%s: webp.StatusCode %v %v, decoder.StatusCode %v %v, errors.As %v\n", p.name, code, ok, dcode, dok, as)
		}
		cs := "-"
		if ok {
			cs = code.String()
		}
		fmt.Printf("%s: %s %s: %v\n", p.name, classify(err), cs, err)
		var le *decoder.LimitError
		if errors.As(err, &le) {
			fmt.Printf("%s: %s %d > %d\n", p.name, le.Limit, le.Value, le.Max)
		}
	}
}
