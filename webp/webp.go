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

// Package webp encodes and decodes WebP images with a pure Go implementation
// of libwebp's codecs (no cgo). Importing it registers the "webp" format with
// the standard image package.
//
// A program that also links in golang.org/x/image/webp, imported anywhere in
// it, gets that package's decoder from image.Decode and image.DecodeConfig
// instead: both register "webp" with the same magic string, the image
// package uses the first registered format that matches, and Go initializes
// golang.org/x/image/webp first. The order of initialization follows from
// the import paths and the imports of the packages, not from the order or
// the place of the import declarations. Call Decode directly to decode with
// this package in such a program.
package webp

import (
	"context"
	"image"
	"image/color"
	"io"

	"github.com/kolesa-team/go-webp/v2/decoder"
	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/oneshot"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

func init() {
	image.RegisterFormat("webp", "RIFF????WEBPVP8", quickDecode, quickDecodeConfig)
}

func quickDecode(r io.Reader) (image.Image, error) {
	return Decode(r, &decoder.Options{})
}

func quickDecodeConfig(r io.Reader) (image.Config, error) {
	return DecodeConfig(r, &decoder.Options{})
}

// Decode reads a picture from r (see decoder.NewDecoder) and decodes it
// into a new *image.NRGBA. To decode many pictures, use DecodeInto with one
// image for all of them: the output is nearly all of a decode's memory (4
// bytes per pixel), and reusing it removes most of the garbage collector's
// work.
//
// Decode fails with an error that wraps a *decoder.LimitError, before
// allocating pixels, when the area of the input (the frame of a still
// picture, the canvas of an animation) exceeds options.Limits.MaxPixels;
// DecodeConfig still reports that size. image.Decode, when it calls Decode
// (see the package documentation), always uses the default limits.
//
// For an animated file Decode (and so image.Decode, when it calls Decode)
// returns the poster (since v2.3.0; up to v2.2.x it failed with
// VP8_STATUS_UNSUPPORTED_FEATURE): the first frame on a transparent image of
// the canvas size (see decoder.Decoder.Decode). GetFeatures().HasAnimation
// tells animated files apart; decoder.AnimationDecoder decodes every frame.
func Decode(r io.Reader, options *decoder.Options) (image.Image, error) {
	dec, err := decoder.NewDecoder(r, options)
	if err != nil {
		return nil, err
	}
	return dec.Decode()
}

// DecodeConfig returns the dimensions of a WebP picture without decoding its
// pixels. Only the headers up to the VP8/VP8L frame header are read from r;
// they are validated like decoder.NewDecoder does. options are checked
// first (a field of Limits negative other than decoder.NoLimit is
// VP8_STATUS_INVALID_PARAM), but the limits do not apply: DecodeConfig
// reports the size of an input that Decode refuses with an error that
// wraps a *decoder.LimitError.
//
// For compatibility with v1 the reported ColorModel is color.RGBAModel,
// although Decode returns an *image.NRGBA.
func DecodeConfig(r io.Reader, options *decoder.Options) (image.Config, error) {
	if _, err := options.GetConfig(); err != nil {
		return image.Config{}, err
	}
	f, err := readFeatures(r)
	if err != nil {
		return image.Config{}, err
	}
	return image.Config{
		ColorModel: color.RGBAModel,
		Width:      f.Width,
		Height:     f.Height,
	}, nil
}

// GetFeatures returns the features of a WebP picture (dimensions, alpha,
// animation, lossy/lossless) reading only its headers from r.
func GetFeatures(r io.Reader) (utils.BitstreamFeatures, error) {
	f, err := readFeatures(r)
	if err != nil {
		return utils.BitstreamFeatures{}, err
	}
	return utils.BitstreamFeatures{
		Width:        f.Width,
		Height:       f.Height,
		HasAlpha:     f.HasAlpha,
		HasAnimation: f.HasAnimation,
		Format:       f.Format,
	}, nil
}

// featuresError formats like decoder.NewDecoder's errors and unwraps to the
// underlying *status.Error. Its StatusCode is the code its text shows.
type featuresError struct{ err error }

func (e *featuresError) Error() string {
	return "cannot fetch features: " + e.StatusCode().String()
}

func (e *featuresError) Unwrap() error { return e.err }

func (e *featuresError) StatusCode() utils.VP8StatusCode { return status.CodeOf(e.err) }

// readFeatures reads a growing prefix of r until the WebP headers up to the
// VP8/VP8L frame header can be parsed (or r ends), and returns the same
// features and errors as container.GetFeatures on the whole file, which is
// what decoder.NewDecoder (and libwebp's WebPGetFeatures) report.
func readFeatures(r io.Reader) (container.Features, error) {
	buf := make([]byte, 0, 64)
	eof := false
	for {
		for !eof && len(buf) < cap(buf) {
			n, err := r.Read(buf[len(buf):cap(buf)])
			buf = buf[:len(buf)+n]
			if err == io.EOF {
				eof = true
			} else if err != nil {
				return container.Features{}, err
			}
		}
		if len(buf) == 0 {
			return container.Features{}, decoder.ErrEmptyInput
		}
		f, done, err := container.GetFeaturesPrefix(buf)
		if !done && eof {
			f, err = container.GetFeatures(buf)
			done = true
		}
		if done {
			if err != nil {
				return container.Features{}, &featuresError{err: err}
			}
			return f, nil
		}
		nb := make([]byte, len(buf), 2*cap(buf))
		copy(nb, buf)
		buf = nb
	}
}

// Encode picture and write to io.Writer
func Encode(w io.Writer, src image.Image, options *encoder.Options) error {
	enc, err := encoder.NewEncoder(oneShot(src, options), options)
	if err != nil {
		return err
	}
	// One shot: the snapshot of src, if any, goes back to the pools right
	// away.
	defer enc.Release()
	return enc.Encode(w)
}

// oneShot returns src marked as the source of a one-shot encode (see
// oneshot.Source) for a lossless encode of a picture that NewEncoder would
// otherwise copy: the encoder then converts it straight into its working
// image, without the copy (4 bytes per pixel). The mark, a struct in an
// interface, takes an allocation of 16 bytes, which a lossy encode and an
// *image.NRGBA source, that would gain nothing from it, are spared.
func oneShot(src image.Image, options *encoder.Options) image.Image {
	if _, ok := src.(*image.NRGBA); ok || options == nil || !options.Lossless {
		return src
	}
	return oneshot.Source{Image: src}
}

// EncodeContext is Encode, but gives up when ctx is done and then returns
// ctx.Err(), writing nothing to w (see encoder.Encoder.EncodeContext). A
// lossless encode of a picture other than an *image.NRGBA, which converts
// it while it encodes instead of in encoder.NewEncoder, also checks ctx
// every 16 rows of that conversion.
func EncodeContext(ctx context.Context, w io.Writer, src image.Image, options *encoder.Options) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	enc, err := encoder.NewEncoder(oneShot(src, options), options)
	if err != nil {
		return err
	}
	defer enc.Release()
	return enc.EncodeContext(ctx, w)
}
