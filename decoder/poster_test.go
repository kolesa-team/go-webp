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
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

// animColor converts a manifest bgcolor (0xAARRGGBB) to the colour
// GetFeatures reports.
func animColor(bg uint32) color.NRGBA {
	return color.NRGBA{R: uint8(bg >> 16), G: uint8(bg >> 8), B: uint8(bg), A: uint8(bg >> 24)}
}

// TestGetFeaturesBackground checks that GetFeatures reports the background
// colour of the manifest (WebPDemuxGetI's WEBP_FF_BACKGROUND_COLOR) for
// every animation libwebp accepts, through both constructors, and zero for
// still pictures.
func TestGetFeaturesBackground(t *testing.T) {
	nonZero := 0
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame == -1 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(animDir, e.Name))
		if err != nil {
			t.Fatal(err)
		}
		want := animColor(e.Background)
		if want != (color.NRGBA{}) {
			nonZero++
		}
		for _, ctor := range limitCtors {
			d, err := ctor.new(data, nil)
			if err != nil {
				t.Fatalf("%s %s: %v", e.Name, ctor.name, err)
			}
			if f := d.GetFeatures(); f.Background != want || !f.HasAnimation {
				t.Errorf("%s %s: background %v (animation %v), want %v", e.Name, ctor.name, f.Background, f.HasAnimation, want)
			}
		}
	}
	if nonZero < 3 {
		t.Errorf("only %d fixtures with a background other than zero", nonZero)
	}
	files, _ := filepath.Glob("../test_data/images/*.webp")
	more, _ := filepath.Glob("testdata/*.webp")
	for _, name := range append(files, more...) {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		d, err := NewDecoderBytes(data, nil)
		if err != nil {
			continue
		}
		if f := d.GetFeatures(); f.Background != (color.NRGBA{}) && !f.HasAnimation {
			t.Errorf("%s: background %v, want zero for a still picture", name, f.Background)
		}
	}
	// A still picture with an ANIM chunk (the animation flag off): no
	// background, as the flag says.
	still := readFile(t, "100x150_lossless.webp")
	if d, err := NewDecoderBytes(withANIM(t, still), nil); err != nil || d.GetFeatures().Background != (color.NRGBA{}) {
		t.Errorf("still picture with ANIM: %v", err)
	}
}

// withANIM returns a lossless still picture in a VP8X file, the animation
// flag off, with an ANIM chunk of background 0x80402010 before the image.
func withANIM(t *testing.T, vp8l []byte) []byte {
	t.Helper()
	if string(vp8l[12:16]) != "VP8L" {
		t.Fatal("not a simple lossless file")
	}
	bits := binary.LittleEndian.Uint32(vp8l[21:])
	w, h := 1+int(bits&0x3fff), 1+int(bits>>14&0x3fff)
	img := vp8l[20 : 20+binary.LittleEndian.Uint32(vp8l[16:])]
	return riffFile(vp8xChunk(0, w, h), riffChunk("ANIM", []byte{0x10, 0x20, 0x40, 0x80, 0, 0}), riffChunk("VP8L", img))
}

// TestNewDecoderCopiesOptions checks that a Decoder keeps a copy of its
// options: changing them afterwards changes nothing.
func TestNewDecoderCopiesOptions(t *testing.T) {
	data := readFile(t, "100x150_lossless.webp")
	o := &Options{Crop: image.Rect(3, 4, 20, 30), Flip: true, UseThreads: true}
	want := *o
	for _, ctor := range limitCtors {
		d, err := ctor.new(data, o)
		if err != nil {
			t.Fatal(err)
		}
		img1, err := d.Decode()
		if err != nil {
			t.Fatal(err)
		}
		o.Crop, o.Flip, o.Scale = image.Rectangle{}, false, image.Rect(0, 0, 5, 5)
		if d.options != want {
			t.Errorf("%s: options %+v, want %+v", ctor.name, d.options, want)
		}
		img2, err := d.Decode()
		if err != nil || !bytes.Equal(img1.(*image.NRGBA).Pix, img2.(*image.NRGBA).Pix) || img1.Bounds() != img2.Bounds() {
			t.Errorf("%s: the decode changed with the caller's options: %v", ctor.name, err)
		}
		*o = want
	}
	d, err := NewDecoderBytes(data, nil)
	if err != nil || d.options != (Options{}) {
		t.Errorf("nil options: %+v, %v", d.options, err)
	}
}
