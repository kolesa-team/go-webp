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

// Command ximageprobe is a program that links in golang.org/x/image/webp
// next to go-webp. It prints what image.Decode and image.DecodeConfig
// return for the files named by its arguments and for an 84-byte file
// that declares a 65536x65535 canvas, and what webp.Decode and
// webp.DecodeConfig return for the same inputs. TestInteropXImage
// (webp/ximage_interop_test.go) builds it in a module of its own, whose
// go.mod requires x/image and replaces go-webp with the checkout under
// test, runs it and compares its output with what the README says of such
// a program.
package main

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"

	"github.com/kolesa-team/go-webp/v2/webp"
)

// A declaration of its own keeps x/image after go-webp in the source; the
// order of initialization does not depend on it.
import _ "golang.org/x/image/webp"

func main() {
	type input struct {
		name string
		data []byte
	}
	var inputs []input
	for _, path := range os.Args[1:] {
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		inputs = append(inputs, input{filepath.Base(path), data})
	}
	// An animation of one 1x1 frame on a 65536x65535 canvas, as in
	// extprobe.
	bomb, err := hex.DecodeString("524946464c00000057454250565038580a00000012000000ffff00feff00414e494d06" +
		"000000000000000000414e4d4620000000000000000000000000000000640000005650" +
		"384c080000002f00000000888808")
	if err != nil {
		panic(err)
	}
	inputs = append(inputs, input{"bomb", bomb})

	for _, in := range inputs {
		m, format, err := image.Decode(bytes.NewReader(in.data))
		fmt.Printf("%s: image.Decode: %s\n", in.name, result(m, format, err))
		c, format, err := image.DecodeConfig(bytes.NewReader(in.data))
		fmt.Printf("%s: image.DecodeConfig: %s\n", in.name, config(c, format, err))
		m, err = webp.Decode(bytes.NewReader(in.data), nil)
		fmt.Printf("%s: webp.Decode: %s\n", in.name, result(m, "", err))
		c, err = webp.DecodeConfig(bytes.NewReader(in.data), nil)
		fmt.Printf("%s: webp.DecodeConfig: %s\n", in.name, config(c, "", err))
	}
}

// result describes the outcome of a decode: the format (of image.Decode),
// the type and the size of the image, or the error and whether it is
// go-webp's *decoder.LimitError.
func result(m image.Image, format string, err error) string {
	if err != nil {
		return failure(err)
	}
	return fmt.Sprintf("%s%T %dx%d", prefix(format), m, m.Bounds().Dx(), m.Bounds().Dy())
}

// config describes the outcome of a DecodeConfig: the format (of
// image.DecodeConfig), the color model and the size, or the error.
func config(c image.Config, format string, err error) string {
	if err != nil {
		return failure(err)
	}
	model := fmt.Sprintf("%T", c.ColorModel)
	for _, m := range []struct {
		name  string
		model color.Model
	}{
		{"color.RGBAModel", color.RGBAModel},
		{"color.NRGBAModel", color.NRGBAModel},
		{"color.YCbCrModel", color.YCbCrModel},
		{"color.NYCbCrAModel", color.NYCbCrAModel},
	} {
		if c.ColorModel == m.model {
			model = m.name
		}
	}
	return fmt.Sprintf("%s%s %dx%d", prefix(format), model, c.Width, c.Height)
}

func prefix(format string) string {
	if format == "" {
		return ""
	}
	return format + " "
}

func failure(err error) string {
	if errors.Is(err, webp.ErrLimitExceeded) {
		return "error, limit exceeded: " + err.Error()
	}
	return "error: " + err.Error()
}
