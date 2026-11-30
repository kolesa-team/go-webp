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

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math/rand"
	"slices"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/resample"
)

// unpremultiplyRowDiv is unpremultiplyRow up to v2.0.2, with NRGBAModel's
// divisions: the results must not change.
func unpremultiplyRowDiv(d, s []byte) {
	_ = d[len(s)-1]
	for i := 0; i+3 < len(s); i += 4 {
		a := s[i+3]
		switch a {
		case 0xff:
			d[i], d[i+1], d[i+2], d[i+3] = s[i], s[i+1], s[i+2], 0xff
		case 0:
			d[i], d[i+1], d[i+2], d[i+3] = 0, 0, 0, 0
		default:
			a32 := uint32(a)
			d[i] = uint8((uint32(s[i]) * 0xffff / a32) >> 8)
			d[i+1] = uint8((uint32(s[i+1]) * 0xffff / a32) >> 8)
			d[i+2] = uint8((uint32(s[i+2]) * 0xffff / a32) >> 8)
			d[i+3] = a
		}
	}
}

// nrgbaModelRow converts a row of premultiplied RGBA pixels with
// color.NRGBAModel, a pixel at a time.
func nrgbaModelRow(s []byte) []byte {
	d := make([]byte, 0, len(s))
	for i := 0; i+4 <= len(s); i += 4 {
		n := color.NRGBAModel.Convert(color.RGBA{s[i], s[i+1], s[i+2], s[i+3]}).(color.NRGBA)
		d = append(d, n.R, n.G, n.B, n.A)
	}
	return d
}

// rowFuncs are unpremultiplyRow and unpremultiplyPixels, its form for
// 32-bit targets, which the tests run on every target.
var rowFuncs = []struct {
	name string
	f    func(d, s []byte)
}{
	{"unpremultiplyRow", unpremultiplyRow},
	{"unpremultiplyPixels", unpremultiplyPixels},
}

// checkUnpremultiplyRow runs each of rowFuncs on s into a destination
// filled with garbage (pooled snapshot storage is not cleared) and longer
// than s, and compares the result with color.NRGBAModel's and with
// unpremultiplyRowDiv's; the bytes after len(s) must stay untouched.
func checkUnpremultiplyRow(t *testing.T, name string, s, want []byte) {
	t.Helper()
	const guard = 8
	for _, rf := range rowFuncs {
		d := bytes.Repeat([]byte{0xa5}, len(s)+guard)
		rf.f(d, s)
		for i := 0; i < len(s); i += 4 {
			if !bytes.Equal(d[i:i+4], want[i:i+4]) {
				t.Fatalf("%s, %s: pixel %d (premultiplied %v) = %v, want %v (color.NRGBAModel)", rf.name, name, i/4, s[i:i+4], d[i:i+4], want[i:i+4])
			}
		}
		if !bytes.Equal(d[len(s):], bytes.Repeat([]byte{0xa5}, guard)) {
			t.Fatalf("%s, %s: bytes after the row changed: %v", rf.name, name, d[len(s):])
		}
		if len(s) > 0 {
			old := make([]byte, len(s))
			unpremultiplyRowDiv(old, s)
			if !bytes.Equal(d[:len(s)], old) {
				t.Fatalf("%s, %s: result differs from the division (v2.0.2)", rf.name, name)
			}
		}
	}
}

// TestUnpremulRecip checks the multiplier table on every (color, alpha)
// pair, invalid premultiplied colors (color > alpha) included, against
// color.NRGBAModel, and the bound c*m < 2^32 that unpremultiplyPixel's
// 32-bit lanes rely on.
func TestUnpremulRecip(t *testing.T) {
	for a := 0; a < 256; a++ {
		m := unpremulRecip[a]
		if uint64(m)*255 >= 1<<32 {
			t.Fatalf("a=%d: 255*%d overflows 32 bits", a, m)
		}
		for c := 0; c < 256; c++ {
			want := color.NRGBAModel.Convert(color.RGBA{uint8(c), 0, 0, uint8(a)}).(color.NRGBA)
			if got := uint8(uint32(c) * m >> 16); got != want.R || want.A != uint8(a) {
				t.Fatalf("c=%d a=%d: %d, want %d (color.NRGBAModel)", c, a, got, want.R)
			}
		}
	}
}

// TestUnpremultiplyLanes runs unpremultiplyPixel on every (R, B, alpha)
// triple, G = R^B, against color.NRGBAModel: the R and B products share
// one uint64.
func TestUnpremultiplyLanes(t *testing.T) {
	if testing.Short() {
		t.Skip("2^24 pixels")
	}
	var want [256][256]byte // [a][c]
	for a := range 256 {
		for c := range 256 {
			want[a][c] = color.NRGBAModel.Convert(color.RGBA{uint8(c), 0, 0, uint8(a)}).(color.NRGBA).R
		}
	}
	for a := range 256 {
		for rb := range 65536 {
			r, b := byte(rb), byte(rb>>8)
			s := [4]byte{r, r ^ b, b, byte(a)}
			w := [4]byte{want[a][r], want[a][r^b], want[a][b], byte(a)}
			var d [4]byte
			unpremultiplyPixel(&d, &s)
			if d != w {
				t.Fatalf("%v: %v, want %v (color.NRGBAModel)", s, d, w)
			}
		}
	}
}

// TestResampleUnpremultiplyDiffers checks the claim of unpremulRecip's
// comment that internal/resample's libwebp unpremultiplication gives other
// results than color.NRGBAModel on valid premultiplied colors.
func TestResampleUnpremultiplyDiffers(t *testing.T) {
	var row []byte
	for a := 1; a < 256; a++ {
		for c := 0; c <= a; c++ {
			row = append(row, byte(c), byte(c), byte(c), byte(a))
		}
	}
	want := make([]byte, len(row))
	unpremultiplyRow(want, row)
	resample.UnpremultiplyRGBA(row)
	n := 0
	for i := 0; i < len(row); i += 4 {
		if d := int(row[i]) - int(want[i]); d != 0 {
			if d != 1 && d != -1 {
				t.Fatalf("pixel %d: libwebp %d, NRGBAModel %d", i/4, row[i], want[i])
			}
			n++
		}
	}
	if n != 7757 || len(row)/4 != 32895 {
		t.Errorf("libwebp differs for %d of %d pairs, want 7757 of 32895 (fix unpremulRecip's comment)", n, len(row)/4)
	}
}

// TestUnpremultiplyRowExhaustive runs unpremultiplyRow on every (color,
// alpha) pair in every channel position, ordered by alpha (so that whole
// 8-pixel groups are opaque or transparent, the latter with invalid
// nonzero colors) and shuffled (mixed groups), starting at each of the 8
// pixel offsets of a group and ending at each tail length.
func TestUnpremultiplyRowExhaustive(t *testing.T) {
	sorted := make([]byte, 0, 4*65536)
	for a := 0; a < 256; a++ {
		for x := 0; x < 256; x++ {
			sorted = append(sorted, byte(x), byte(255-x), byte(x^0x5a), byte(a))
		}
	}
	shuffled := bytes.Clone(sorted)
	rnd := rand.New(rand.NewSource(1))
	rnd.Shuffle(len(shuffled)/4, func(i, j int) {
		p, q := shuffled[4*i:4*i+4], shuffled[4*j:4*j+4]
		var tmp [4]byte
		copy(tmp[:], p)
		copy(p, q)
		copy(q, tmp[:])
	})
	for _, c := range []struct {
		name string
		row  []byte
	}{{"sorted", sorted}, {"shuffled", shuffled}} {
		want := nrgbaModelRow(c.row)
		for off := 0; off < 8; off++ {
			for tail := 0; tail < 8; tail++ {
				end := len(c.row) - 4*tail
				name := fmt.Sprintf("%s[%d:%d]", c.name, off, end/4)
				checkUnpremultiplyRow(t, name, c.row[4*off:end], want[4*off:end])
			}
		}
	}
}

// TestUnpremultiplyRowGroups builds rows of random lengths from 8-pixel
// groups that are opaque, transparent (with random colors), opaque or
// transparent but for one pixel (alpha 254, 1, 0 or 255 there), valid
// premultiplied colors with random alpha, or random bytes, so that every
// branch of unpremultiplyRow meets every neighbor and the tail.
func TestUnpremultiplyRowGroups(t *testing.T) {
	rnd := rand.New(rand.NewSource(2))
	valid := func(p []byte, a byte) {
		for c := 0; c < 3; c++ {
			p[c] = byte(rnd.Intn(int(a) + 1))
		}
		p[3] = a
	}
	n := 2000
	if testing.Short() {
		n = 200
	}
	for trial := 0; trial < n; trial++ {
		px := rnd.Intn(41)
		s := make([]byte, 4*px)
		rnd.Read(s)
		for g := 0; g < len(s); g += 32 {
			grp := s[g:min(g+32, len(s))]
			kind := rnd.Intn(7)
			for i := 0; i < len(grp); i += 4 {
				p := grp[i : i+4]
				switch kind {
				case 0, 1: // opaque, transparent
					p[3] = [2]byte{0xff, 0}[kind]
				case 2, 3: // opaque, transparent, but for one pixel
					p[3] = [2]byte{0xff, 0}[kind-2]
				case 4: // valid, random alpha
					valid(p, byte(rnd.Intn(256)))
				case 5: // valid, alpha 0, 1, 254 or 255
					valid(p, [4]byte{0, 1, 254, 255}[rnd.Intn(4)])
				}
				// kind 6: random bytes, colors above alpha included
			}
			if kind == 2 || kind == 3 {
				i := 4 * rnd.Intn(len(grp)/4)
				grp[i+3] = [4]byte{254, 1, 0, 255}[rnd.Intn(4)]
			}
		}
		checkUnpremultiplyRow(t, fmt.Sprintf("trial %d (%d pixels)", trial, px), s, nrgbaModelRow(s))
	}
}

// TestUnpremultiplyRowRagged runs unpremultiplyRow on rows of 0 to 200
// bytes, lengths that are not a multiple of 4 included, into destinations
// of spare capacity: the 1 to 3 bytes after the last whole pixel, and
// everything after len(s), must stay untouched. Each length is run with
// random bytes, and with every pixel opaque or every pixel transparent
// (also with a translucent last whole pixel): the guards of the run paths
// compare i with len(s), not with the end of the last whole pixel.
func TestUnpremultiplyRowRagged(t *testing.T) {
	kinds := []struct {
		name  string
		alpha int  // of every pixel; -1 for random bytes
		end   bool // a translucent last whole pixel
	}{
		{"random", -1, false},
		{"opaque", 0xff, false},
		{"transparent", 0, false},
		{"opaque, translucent end", 0xff, true},
		{"transparent, translucent end", 0, true},
	}
	rnd := rand.New(rand.NewSource(3))
	for n := 0; n <= 200; n++ {
		whole := n &^ 3
		for _, k := range kinds {
			s := make([]byte, n)
			rnd.Read(s)
			for i := 3; k.alpha >= 0 && i < whole; i += 4 {
				s[i] = byte(k.alpha)
			}
			if k.end && whole > 0 {
				s[whole-1] = 0x80
			}
			for _, rf := range rowFuncs {
				buf := bytes.Repeat([]byte{0xa5}, n+40)
				rf.f(buf[:n], s)
				if want := nrgbaModelRow(s[:whole]); !bytes.Equal(buf[:whole], want) {
					t.Fatalf("%s, n=%d, %s: %v, want %v (color.NRGBAModel)", rf.name, n, k.name, buf[:whole], want)
				}
				if !bytes.Equal(buf[whole:], bytes.Repeat([]byte{0xa5}, len(buf)-whole)) {
					t.Fatalf("%s, n=%d, %s: bytes after the last whole pixel changed: %v", rf.name, n, k.name, buf[whole:])
				}
			}
		}
	}
}

// TestUnpremultiplyRowRunBreaks runs unpremultiplyRow on rows of 1 to 72
// pixels, all opaque or all transparent (with random colors), whose pixel
// at each position in turn has an alpha that ends the run (255 with one
// bit cleared, or 0, in an opaque row; 0 with one bit set, or 255, in a
// transparent one: a run test that missed a bit of the mask would let it
// through), and on the rows without one: every pixel of the first group,
// of the group after it, of the 64-byte blocks that the run loops copy or
// zero, and of the tail is the one that stops a run.
func TestUnpremultiplyRowRunBreaks(t *testing.T) {
	rnd := rand.New(rand.NewSource(4))
	opaqueBreaks, transparentBreaks := []byte{0}, []byte{0xff}
	for k := 0; k < 8; k++ {
		opaqueBreaks = append(opaqueBreaks, 0xff^(1<<k))
		transparentBreaks = append(transparentBreaks, 1<<k)
	}
	for _, c := range []struct {
		name   string
		alpha  byte
		breaks []byte
	}{
		{"opaque", 0xff, opaqueBreaks},
		{"transparent", 0, transparentBreaks},
	} {
		for px := 1; px <= 72; px++ {
			s := make([]byte, 4*px)
			for p := -1; p < px; p++ { // -1: no break
				for _, a := range c.breaks {
					rnd.Read(s)
					for i := 3; i < len(s); i += 4 {
						s[i] = c.alpha
					}
					if p >= 0 {
						s[4*p+3] = a
					}
					name := fmt.Sprintf("%s, %d pixels, alpha %d at %d", c.name, px, a, p)
					checkUnpremultiplyRow(t, name, s, nrgbaModelRow(s))
					if p < 0 {
						break
					}
				}
			}
		}
	}
}

// TestUnpremultiplyRowRuns builds rows of up to 600 pixels from runs of 1
// to 100 pixels that are opaque, transparent (with random colors), valid
// premultiplied colors with random alpha, or random bytes, so that opaque
// and transparent runs start and end at every offset of a group and of a
// 64-byte block, next to every other kind of pixel.
func TestUnpremultiplyRowRuns(t *testing.T) {
	rnd := rand.New(rand.NewSource(5))
	n := 3000
	if testing.Short() {
		n = 300
	}
	for trial := 0; trial < n; trial++ {
		px := rnd.Intn(601)
		s := make([]byte, 4*px)
		rnd.Read(s)
		for p := 0; p < px; {
			kind := rnd.Intn(4)
			for run := 1 + rnd.Intn(100); run > 0 && p < px; run, p = run-1, p+1 {
				q := s[4*p : 4*p+4]
				switch kind {
				case 0, 1: // opaque, transparent
					q[3] = [2]byte{0xff, 0}[kind]
				case 2: // valid, random alpha
					a := rnd.Intn(256)
					for c := 0; c < 3; c++ {
						q[c] = byte(rnd.Intn(a + 1))
					}
					q[3] = byte(a)
				}
				// kind 3: random bytes, colors above alpha included
			}
		}
		checkUnpremultiplyRow(t, fmt.Sprintf("trial %d (%d pixels)", trial, px), s, nrgbaModelRow(s))
	}
}

// TestUnpremultiplyRowRunEnds runs unpremultiplyRow on rows that hold an
// opaque or transparent run of 1 to 72 pixels, starting at each pixel of
// a group after translucent ones, and then 0 to 12 pixels of another kind
// (translucent, the other run kind, or random bytes) up to the end of the
// row: the run loops end at every offset of a block and near every offset
// from the end of the row (the opaque one leaves a block that ends the
// row to the loop over groups), and the loop over groups and the tail
// take over from them at each of those offsets.
func TestUnpremultiplyRowRunEnds(t *testing.T) {
	rnd := rand.New(rand.NewSource(6))
	starts := []int{0, 1, 2, 3, 4, 5, 6, 7}
	if testing.Short() {
		starts = []int{0, 5}
	}
	for _, alpha := range []byte{0xff, 0} {
		for _, start := range starts {
			for run := 1; run <= 72; run++ {
				for after := 0; after <= 12; after++ {
					for kind := 0; kind < 3; kind++ {
						px := start + run + after
						s := make([]byte, 4*px)
						rnd.Read(s)
						for p := 0; p < px; p++ {
							q := s[4*p : 4*p+4]
							switch {
							case p >= start && p < start+run:
								q[3] = alpha
							case p < start || kind == 0: // translucent
								a := 1 + rnd.Intn(254)
								for c := 0; c < 3; c++ {
									q[c] = byte(rnd.Intn(a + 1))
								}
								q[3] = byte(a)
							case kind == 1: // the other run kind
								q[3] = ^alpha
							}
							// kind 2 after the run: random bytes
						}
						name := fmt.Sprintf("alpha %d: run of %d at %d, then %d of kind %d", alpha, run, start, after, kind)
						checkUnpremultiplyRow(t, name, s, nrgbaModelRow(s))
					}
				}
			}
		}
	}
}

// FuzzUnpremultiplyRow compares unpremultiplyRow with color.NRGBAModel and
// with the division (v2.0.2) on arbitrary rows.
func FuzzUnpremultiplyRow(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{1, 2, 3, 0, 9, 8, 7, 255, 200, 100, 50, 128})
	f.Add(bytes.Repeat([]byte{10, 20, 30, 255}, 9))
	f.Add(bytes.Repeat([]byte{10, 20, 30, 0}, 17))
	// Runs long enough for the run loops, each ended by one pixel.
	f.Add(slices.Concat(bytes.Repeat([]byte{10, 20, 30, 255}, 40), []byte{40, 50, 60, 254}, bytes.Repeat([]byte{1, 2, 3, 255}, 21)))
	f.Add(slices.Concat(bytes.Repeat([]byte{10, 20, 30, 0}, 40), []byte{40, 50, 60, 1}, bytes.Repeat([]byte{1, 2, 3, 0}, 21)))
	f.Fuzz(func(t *testing.T, s []byte) {
		s = s[:len(s)&^3]
		checkUnpremultiplyRow(t, "fuzz", s, nrgbaModelRow(s))
	})
}

// rgbaSources returns *image.RGBA pictures with bounds r: valid
// premultiplied colors with random alpha, random bytes (colors above alpha
// included), opaque, opaque with translucent first and last columns, a
// transparent picture with an antialiased opaque disk, and runs of random
// length of opaque, transparent and translucent pixels. valid is false for
// the random bytes.
func rgbaSources(r image.Rectangle, seed int64) []struct {
	name  string
	img   *image.RGBA
	valid bool
} {
	rnd := rand.New(rand.NewSource(seed))
	w, h := r.Dx(), r.Dy()
	set := func(m *image.RGBA, x, y int, a byte) {
		p := m.Pix[m.PixOffset(x, y):][:4]
		for c := 0; c < 3; c++ {
			p[c] = byte(rnd.Intn(int(a) + 1))
		}
		p[3] = a
	}
	translucent, random, opaque, border, disk, runs := image.NewRGBA(r), image.NewRGBA(r), image.NewRGBA(r), image.NewRGBA(r), image.NewRGBA(r), image.NewRGBA(r)
	rnd.Read(random.Pix)
	run, runAlpha := 0, -1
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			set(translucent, x, y, byte(rnd.Intn(256)))
			set(opaque, x, y, 0xff)
			a := byte(0xff)
			if x == r.Min.X || x == r.Max.X-1 {
				a = 0x80
			}
			set(border, x, y, a)
			dx, dy := 2*(x-r.Min.X)+1-w, 2*(y-r.Min.Y)+1-h
			d2, r2 := dx*dx+dy*dy, w*w/4
			switch {
			case d2 < r2-4*w:
				a = 0xff
			case d2 < r2:
				a = byte(1 + rnd.Intn(254))
			default:
				a = 0
			}
			set(disk, x, y, a)
			if run == 0 {
				run, runAlpha = 1+rnd.Intn(20), [3]int{0, 0xff, -1}[rnd.Intn(3)]
			}
			run--
			if runAlpha >= 0 {
				set(runs, x, y, byte(runAlpha))
			} else {
				set(runs, x, y, byte(rnd.Intn(256)))
			}
		}
	}
	// Binary alpha (sprites, pixel art, masks drawn without
	// antialiasing): runs of 1 to 32 opaque or transparent pixels, and
	// stripes of 8, aligned with the groups, where every run is one group.
	binary, stripes := image.NewRGBA(r), image.NewRGBA(r)
	run = 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if run == 0 {
				run, runAlpha = 1+rnd.Intn(32), [2]int{0, 0xff}[rnd.Intn(2)]
			}
			run--
			set(binary, x, y, byte(runAlpha))
			set(stripes, x, y, [2]byte{0xff, 0}[(x-r.Min.X)/8%2])
		}
	}
	return []struct {
		name  string
		img   *image.RGBA
		valid bool
	}{
		{"translucent", translucent, true},
		{"random", random, false},
		{"opaque", opaque, true},
		{"border", border, true},
		{"disk", disk, true},
		{"runs", runs, true},
		{"binary", binary, true},
		{"stripes", stripes, true},
	}
}

// TestConvertNRGBAFromRGBA converts *image.RGBA pictures with origins away
// from 0,0, odd widths and sub-images (Stride above 4*width) into a
// destination filled with garbage, and compares the result with
// color.NRGBAModel, with the division (v2.0.2) and, for valid premultiplied
// colors, with draw.Draw. (draw.Draw differs from NRGBAModel on invalid
// colors of alpha 0: its NRGBA.SetRGBA64 keeps them; NewEncoder has always
// made them 0 like NRGBAModel.)
func TestConvertNRGBAFromRGBA(t *testing.T) {
	var cases []struct {
		name  string
		img   *image.RGBA
		valid bool
	}
	seed := int64(0)
	for _, w := range []int{1, 2, 7, 8, 9, 15, 16, 17, 31, 33, 64, 69} {
		for _, r := range []image.Rectangle{
			image.Rect(0, 0, w, 5),
			image.Rect(3, -5, 3+w, 2),
		} {
			seed++
			for _, c := range rgbaSources(r, seed) {
				c.name = fmt.Sprintf("%s %v", c.name, r)
				cases = append(cases, c)
			}
			// The same pictures as sub-images of larger ones, so that
			// rows start past the beginning of Pix and Stride > 4*w.
			for _, c := range rgbaSources(image.Rect(r.Min.X-5, r.Min.Y-3, r.Max.X+11, r.Max.Y+2), seed) {
				c.img = c.img.SubImage(r).(*image.RGBA)
				c.name = fmt.Sprintf("%s sub-image %v (stride %d)", c.name, r, c.img.Stride)
				cases = append(cases, c)
			}
		}
	}
	for _, c := range cases {
		r := c.img.Bounds()
		got := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
		for i := range got.Pix {
			got.Pix[i] = 0xa5
		}
		convertNRGBA(got, c.img)

		old := image.NewNRGBA(got.Rect)
		for y := 0; y < r.Dy(); y++ {
			s := c.img.Pix[c.img.PixOffset(r.Min.X, r.Min.Y+y):][:4*r.Dx()]
			unpremultiplyRowDiv(old.Pix[y*old.Stride:][:4*r.Dx()], s)
		}
		if !bytes.Equal(got.Pix, old.Pix) {
			t.Errorf("%s: differs from the division (v2.0.2)", c.name)
		}

		var ref *image.NRGBA
		if c.valid {
			ref = image.NewNRGBA(r)
			draw.Draw(ref, r, c.img, r.Min, draw.Src)
		}
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				have := got.NRGBAAt(x-r.Min.X, y-r.Min.Y)
				if want := color.NRGBAModel.Convert(c.img.At(x, y)); have != want {
					t.Fatalf("%s at %d,%d: %v, want %v (color.NRGBAModel)", c.name, x, y, have, want)
				}
				if ref != nil && have != ref.NRGBAAt(x, y) {
					t.Fatalf("%s at %d,%d: %v, want %v (draw.Draw)", c.name, x, y, have, ref.NRGBAAt(x, y))
				}
			}
		}
	}
}

// BenchmarkUnpremultiplyRow converts 1920x1080 *image.RGBA pictures (see
// rgbaSources): translucent (no 8-pixel group opaque or transparent, like
// the RGBA-translucent source of BenchmarkLifecycle), opaque, opaque with a
// translucent first and last column, a disk on a transparent background,
// runs of opaque, transparent and translucent pixels, and binary alpha
// (short runs, and stripes of one group).
func BenchmarkUnpremultiplyRow(b *testing.B) {
	r := image.Rect(0, 0, 1920, 1080)
	dst := image.NewNRGBA(r)
	for _, c := range rgbaSources(r, 1) {
		if !c.valid {
			continue
		}
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(c.img.Pix)))
			for b.Loop() {
				convertNRGBA(dst, c.img)
			}
		})
		b.Run(c.name+"/v2.0.2", func(b *testing.B) {
			b.SetBytes(int64(len(c.img.Pix)))
			for b.Loop() {
				opaque := c.img.Opaque()
				for y := 0; y < r.Dy(); y++ {
					s := c.img.Pix[y*c.img.Stride:][:4*r.Dx()]
					d := dst.Pix[y*dst.Stride:][:4*r.Dx()]
					if opaque {
						copy(d, s)
					} else {
						unpremultiplyRowDiv(d, s)
					}
				}
			}
		})
	}
}
