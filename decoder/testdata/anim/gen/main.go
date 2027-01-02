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

// Command gen writes the source pictures of the animated WebP fixtures (PNG
// frames and two GIFs) to the directory given as its argument; gen.sh
// encodes them with the libwebp 1.6.0 tools. Everything is computed with
// integers (and one correctly rounded square root of an integer), so the
// pictures are the same on every machine.
package main

import (
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
)

func main() {
	if len(os.Args) != 2 {
		os.Stderr.WriteString("usage: gen outdir\n")
		os.Exit(2)
	}
	dir := os.Args[1]
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(err)
	}
	for k := 0; k < 6; k++ {
		save(dir, "seq"+strconv.Itoa(k)+".png", seqFrame(k, 64, 48))
	}
	spriteSeq(dir, "spr_bg", false, 5)
	spriteSeq(dir, "spr_clear", true, 5)
	save(dir, "bg64x48.png", sprite(64, 48, 17, true))
	save(dir, "full_alpha64x48.png", sprite(64, 48, 99, false))
	save(dir, "a20x16.png", sprite(20, 16, 40, false))
	save(dir, "b24x20.png", sprite(24, 20, 140, false))
	save(dir, "c16x16.png", sprite(16, 16, 200, false))
	save(dir, "o30x10.png", sprite(30, 10, 77, true))
	save(dir, "wide_a136x64.png", wideFrame(136, 64, 0, true))
	save(dir, "wide_b130x80.png", wideFrame(130, 80, 1, false))
	save(dir, "wide_c133x57.png", wideFrame(133, 57, 2, true))
	save(dir, "wide_full160x96.png", wideFrame(160, 96, 3, true))
	save(dir, "clear_box0.png", clearBox(20, 12, color.NRGBA{200, 40, 40, 255}))
	save(dir, "clear_box1.png", clearBox(24, 16, color.NRGBA{40, 200, 40, 255}))
	saveGIF(dir, "anim.gif")
	saveTicker(dir, "ticker.gif")
}

func fail(err error) {
	os.Stderr.WriteString("gen: " + err.Error() + "\n")
	os.Exit(1)
}

func save(dir, name string, img image.Image) {
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		fail(err)
	}
	if err := png.Encode(f, img); err != nil {
		fail(err)
	}
	if err := f.Close(); err != nil {
		fail(err)
	}
}

// seqFrame returns frame k of a 64x48 sequence: a gradient background
// (its right half transparent in odd frames, with the RGB kept), a moving
// opaque box, and a soft disk whose alpha sweeps 0..255 (many alphas that
// are not powers of two). The alpha-0 pixels carry non-zero RGB, which only
// survives encoding with -exact.
func seqFrame(k, w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBA{uint8(x * 4), uint8(y * 5), uint8(128 + 10*k), 255}
			if k%2 == 1 && x > w/2 {
				c.A = 0
			}
			img.SetNRGBA(x, y, c)
		}
	}
	bx := 4 + 6*k
	for y := 6; y < 18; y++ {
		for x := bx; x < bx+10 && x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{250, 20, uint8(30 * k), 255})
		}
	}
	// The distance is the square root of an exact integer (correctly
	// rounded everywhere); math.Hypot may differ from it in the last bit
	// from one architecture to another, though not in any alpha below.
	cx, cy, r := 20+5*k, 30, 13.0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := x-cx, y-cy
			d := math.Sqrt(float64(dx*dx + dy*dy))
			if d < r {
				a := uint8(255 * (1 - d/r))
				img.SetNRGBA(x, y, color.NRGBA{30, 200, uint8(255 - 20*k), a})
			}
		}
	}
	return img
}

// sprite returns a w x h picture with an alpha ramp in x and a colour ramp
// in y.
func sprite(w, h int, seed uint8, opaque bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8((x*255 + y*37) / (w - 1) % 256)
			if opaque {
				a = 255
			}
			img.SetNRGBA(x, y, color.NRGBA{seed + uint8(9*x), 255 - uint8(11*y), seed ^ 0x5a, a})
		}
	}
	return img
}

// spriteSeq writes n 64x48 frames: a static background (opaque, or fully
// transparent when clear) with a small translucent sprite that moves, so
// that img2webp picks sub-rectangles and, when clear, dispose to
// background.
func spriteSeq(dir, prefix string, clear bool, n int) {
	for k := 0; k < n; k++ {
		img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
		for y := 0; y < 48; y++ {
			for x := 0; x < 64; x++ {
				if !clear {
					img.SetNRGBA(x, y, color.NRGBA{uint8(x * 3), uint8(100 + y), 60, 255})
				}
			}
		}
		ox, oy := 3+7*k, 2+5*k
		for y := 0; y < 14; y++ {
			for x := 0; x < 18; x++ {
				a := uint8(17 + (x*13+y*7)%239) // many non-power-of-2 alphas
				if x == 0 || y == 0 {
					a = 255
				}
				img.SetNRGBA(ox+x, oy+y, color.NRGBA{uint8(200 - 9*x), uint8(40 + 12*y), uint8(30 * k), a})
			}
		}
		save(dir, prefix+strconv.Itoa(k)+".png", img)
	}
}

// clearBox returns a 64x48 picture, transparent black but for an opaque
// 24x18 box of colour c at (x, y). No pixel is translucent, so img2webp
// codes no alpha in any frame and writes no alpha flag in VP8X, while it
// crops frame 1 to the box: the canvas around frame 1 stays transparent
// (contract K9 of the poster).
func clearBox(x, y int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for py := y; py < y+18; py++ {
		for px := x; px < x+24; px++ {
			img.SetNRGBA(px, py, c)
		}
	}
	return img
}

// wideFrame returns a w x h source of the wide lossy frames: 130 pixels
// and more, that is 65 chroma samples and more per row, where the AVX-512
// VBMI fancy upsampler runs (from 33 samples, 32 at a time). Luma and both
// chroma planes change along every row, the chroma with periods of 6 and 10
// pixels, so that the upsampled pixels depend on each chroma sample. With
// alpha, the alpha ramps through values that are not powers of two, and
// every 23rd column is transparent with its RGB kept (cwebp -exact).
func wideFrame(w, h, seed int, alpha bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBA{
				R: uint8(40 + 30*seed + x + y),
				G: uint8(220 - x/2 + tri(x+3*y+seed, 10)*6),
				B: uint8(90 + 40*seed + tri(x+y, 6)*25 - y),
				A: 255,
			}
			if alpha {
				c.A = uint8(5 + (x*240/(w-1)+3*y)%251)
				if (x+seed)%23 == 0 {
					c.A = 0
				}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

// tri is a triangle wave of period p: 0, 1, ..., p/2, ..., 1.
func tri(v, p int) int {
	v %= p
	return min(v, p-v)
}

// saveGIF writes a 50x40 GIF with transparency, loop count 3 and all three
// disposal methods.
func saveGIF(dir, name string) {
	var g gif.GIF
	pal := append(color.Palette{color.RGBA{0, 0, 0, 0}}, palette.Plan9[1:]...)
	disp := []byte{gif.DisposalNone, gif.DisposalBackground, gif.DisposalPrevious, gif.DisposalNone, gif.DisposalBackground}
	for k := 0; k < 5; k++ {
		r := image.Rect(4*k, 3*k, 4*k+30, 3*k+24)
		p := image.NewPaletted(r, pal)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				idx := uint8(1 + (x*7+y*3+k*40)%254)
				if (x+y+k)%5 == 0 {
					idx = 0
				}
				p.SetColorIndex(x, y, idx)
			}
		}
		g.Image = append(g.Image, p)
		g.Delay = append(g.Delay, []int{10, 0, 3, 7, 25}[k])
		g.Disposal = append(g.Disposal, disp[k])
	}
	g.LoopCount = 3
	g.Config = image.Config{ColorModel: pal, Width: 50, Height: 40}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		fail(err)
	}
	if err := gif.EncodeAll(f, &g); err != nil {
		fail(err)
	}
	if err := f.Close(); err != nil {
		fail(err)
	}
}

// saveTicker writes a 480x40 GIF of 60 frames, a text ticker: 40 random
// 5x7 glyphs, scaled 4 times, scroll left by 2 pixels a frame over a
// plain background, in the Plan 9 palette (a global colour table). gif2webp
// makes the pixels that did not change transparent, so the frames blend
// over rows the width of the canvas with alphas of only 0 and 255, in runs
// of about 4 pixels.
func saveTicker(dir, name string) {
	const w, h, n = 480, 40, 60
	r := rand.New(rand.NewPCG(3, 4))
	glyphs := make([][7]uint8, 26)
	for i := range glyphs {
		for j := range 7 {
			glyphs[i][j] = uint8(r.IntN(32))
		}
	}
	text := make([]int, 40)
	for i := range text {
		text[i] = r.IntN(26)
	}
	pal := palette.Plan9
	var g gif.GIF
	for f := range n {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(img, img.Rect, image.NewUniform(color.RGBA{255, 255, 240, 255}), image.Point{}, draw.Src)
		for i, gi := range text {
			gx := i*24 - 2*f
			for gy := range 7 {
				for b := range 5 {
					if glyphs[gi][gy]>>uint(4-b)&1 == 0 {
						continue
					}
					for yy := range 4 {
						for xx := range 4 {
							x, y := gx+4*b+xx, 6+4*gy+yy
							if x >= 0 && x < w {
								img.SetRGBA(x, y, color.RGBA{10, 10, 80, 255})
							}
						}
					}
				}
			}
		}
		p := image.NewPaletted(img.Rect, pal)
		draw.Draw(p, img.Rect, img, image.Point{}, draw.Src)
		g.Image = append(g.Image, p)
		g.Delay = append(g.Delay, 4)
	}
	g.Config = image.Config{ColorModel: color.Palette(pal), Width: w, Height: h}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		fail(err)
	}
	if err := gif.EncodeAll(f, &g); err != nil {
		fail(err)
	}
	if err := f.Close(); err != nil {
		fail(err)
	}
}
