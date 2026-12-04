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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"math/rand"
	"os"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/oneshot"
)

// The tests below check the lossless one-shot encode (webp.Encode and
// webp.EncodeContext, see Encoder.src), which converts the source a row at
// a time straight into the lossless encoder's working image, against the
// Encoder that takes a snapshot first: the bytes must be the same for
// every source type and option, and a malformed source must panic the
// same way.

// oneShotSources returns pictures with bounds r of every kind rowConverter
// tells apart: each source type NewEncoder handles differently, the types
// with a dedicated loop (with opaque, transparent and translucent pixels),
// *image.RGBA pictures with runs of each alpha, every Y'CbCr subsampling
// ratio, paletted pictures with translucent, nil and missing entries,
// images of other packages, and sub-images (Stride above the width).
func oneShotSources(r image.Rectangle, seed int64) []image.Image {
	rnd := rand.New(rand.NewSource(seed))
	srcs := sourceImages(r.Dx(), r.Dy(), seed)
	srcs = append(srcs, typedSources(r, rnd)...)
	srcs = append(srcs, subImages(r, rnd)...)
	for _, c := range rgbaSources(r, seed) {
		if c.valid {
			srcs = append(srcs, c.img)
		}
	}
	for _, ratio := range ycbcrRatios {
		ycc := image.NewYCbCr(r, ratio)
		nycca := image.NewNYCbCrA(r, ratio)
		for _, p := range [][]byte{ycc.Y, ycc.Cb, ycc.Cr, nycca.Y, nycca.Cb, nycca.Cr, nycca.A} {
			rnd.Read(p)
		}
		srcs = append(srcs, ycc, nycca)
	}
	for _, np := range testPalettes(rnd)[:9] {
		pal := image.NewPaletted(r, np.p)
		rnd.Read(pal.Pix)
		srcs = append(srcs, pal)
	}
	typed := typedSources(r, rnd)
	srcs = append(srcs,
		nrgbaAtImage{typed[1].(*image.NRGBA64)},
		embeddedRGBA64{typed[0].(*image.RGBA64)},
		boundedUniform{image.NewUniform(color.NRGBA{10, 200, 30, 0}), r},
		r, // image.Rectangle: opaque white
	)
	return srcs
}

// boundedUniform is an *image.Uniform (whose bounds are infinite) with
// bounds.
type boundedUniform struct {
	*image.Uniform
	r image.Rectangle
}

func (u boundedUniform) Bounds() image.Rectangle { return u.r }

// oneShotOptions returns lossless options that take different paths in
// the encoder: every effort (levels 0, 2, 5, 6, 8 and 9: the low-effort,
// cache, trial-without-cache and brute-force paths), with and without
// Exact (transparent pixels zeroed or kept), near-lossless, LowMemory,
// ThreadLevel and the graph hint.
func oneShotOptions(t testing.TB) []*Options {
	t.Helper()
	var opts []*Options
	add := func(level int, set func(o *Options)) {
		o, err := NewLosslessEncoderOptions(PresetDefault, level)
		if err != nil {
			t.Fatalf("NewLosslessEncoderOptions: %v", err)
		}
		if set != nil {
			set(o)
		}
		opts = append(opts, o)
	}
	for _, level := range []int{0, 2, 5, 6, 8, 9} {
		add(level, nil)
		add(level, func(o *Options) { o.Exact = 1 })
	}
	add(6, func(o *Options) { o.NearLossless = 60 })
	add(8, func(o *Options) { o.LowMemory = true })
	add(6, func(o *Options) { o.ThreadLevel = true })
	add(5, func(o *Options) { o.ImageHint = HintGraph })
	return opts
}

// encodeOneShot encodes src as webp.Encode does and checks that the
// Encoder holds no snapshot.
func encodeOneShot(t *testing.T, src image.Image, o *Options) []byte {
	t.Helper()
	e, err := NewEncoder(oneshot.Source{Image: src}, o)
	if err != nil {
		t.Fatalf("%T: NewEncoder of the one-shot source: %v", src, err)
	}
	defer e.Release()
	if _, ok := src.(*image.NRGBA); ok {
		if e.img != src || e.src != nil {
			t.Fatalf("%T: the one-shot Encoder does not use the source in place", src)
		}
	} else if e.snap != nil || e.img != nil || e.src != src {
		t.Fatalf("%T: the one-shot lossless Encoder holds a snapshot", src)
	}
	var buf bytes.Buffer
	if err := e.Encode(&buf); err != nil {
		t.Fatalf("%T: one-shot Encode: %v", src, err)
	}
	return buf.Bytes()
}

// TestOneShotLossless checks that the lossless one-shot encode of every
// kind of source writes the bytes of an Encoder with a snapshot, with
// every option that changes the encoder's path, at a non-zero origin,
// at odd widths (the remainders of the row loops) and for one-pixel-wide
// and one-pixel-high pictures.
func TestOneShotLossless(t *testing.T) {
	opts := oneShotOptions(t)
	if testing.Short() {
		opts = opts[6:9] // level 6 with and without Exact, level 8
	}
	for i, r := range []image.Rectangle{
		image.Rect(3, -2, 3+23, -2+17),
		image.Rect(-7, 5, -7+41, 5+9),
		image.Rect(0, 0, 1, 13),
		image.Rect(0, 0, 37, 1),
	} {
		for _, src := range oneShotSources(r, int64(i)) {
			for _, o := range opts {
				want, err := encodeOnce(src, o)
				if err != nil {
					t.Fatalf("%T %v: Encode: %v", src, r, err)
				}
				if got := encodeOneShot(t, src, o); !bytes.Equal(got, want) {
					t.Fatalf("%T %v, method %d quality %v exact %d: the one-shot encode (%d bytes) differs from the snapshot's (%d bytes)",
						src, r, o.Method, o.Quality, o.Exact, len(got), len(want))
				}
			}
		}
	}
}

// oneShotIdentity holds, for each picture of oneShotSources(
// image.Rect(-7, 5, 34, 14), 1) in turn, the first 8 bytes of the SHA-256 of
// its lossless encodes at level 0, at level 2 with Exact and at level 6,
// one after the other, as v2.0.3 wrote them through its snapshot, before
// rowConverter. TestOneShotLossless compares the one-shot path with the
// snapshot, but both run rowConverter: a change of rowConverter would show
// in both alike, and only these hashes, which predate it, catch it.
// ENCODER_PRINT_ONESHOT_HASHES=1 prints new ones.
var oneShotIdentity = []string{
	"b4c4cb9ca489ac85", // 0 *image.NRGBA
	"4189eff5f95b98ca", // 1 *image.RGBA
	"556229995c89c987", // 2 *image.Gray
	"fa2f8054918a09fb", // 3 *image.YCbCr
	"4c0dca9585fbb91c", // 4 *image.NYCbCrA
	"42b902734e7c1cac", // 5 *image.Paletted
	"f3775bbb411c5928", // 6 *image.RGBA64
	"6f18b6986535d1b5", // 7 *image.NRGBA64
	"ae0fa235ca06a4d2", // 8 *image.Gray16
	"fde22e484e1d45e4", // 9 *image.Alpha16
	"fe59a07b8087f14c", // 10 *image.Gray
	"d32c322a6469e819", // 11 *image.Alpha
	"a7dba071abd2aed1", // 12 *image.CMYK
	"4fc84c7bc0a41aad", // 13 *image.RGBA64
	"204f09a64dc353a1", // 14 *image.NRGBA64
	"cb4bdf2e3fa1a0ae", // 15 *image.Gray16
	"11953ce33f7cfa20", // 16 *image.Alpha16
	"d0788ab21b5b20c4", // 17 *image.Gray
	"a0b182c5c1ca1620", // 18 *image.Alpha
	"0f0f4f0b972b9344", // 19 *image.CMYK
	"fab9f64f581d1481", // 20 *image.RGBA
	"08e1084e702b789f", // 21 *image.RGBA
	"86c61b11c25c26f1", // 22 *image.RGBA
	"d327abc84387aff0", // 23 *image.RGBA
	"82d869155031f783", // 24 *image.RGBA
	"6b89d5b4a4f0c7b1", // 25 *image.RGBA
	"16c9f47e71bf2f60", // 26 *image.RGBA
	"7119266e6a456ac3", // 27 *image.YCbCr
	"e837a079ec79098b", // 28 *image.NYCbCrA
	"2f13600b8f369384", // 29 *image.YCbCr
	"428bf3a2045bad26", // 30 *image.NYCbCrA
	"57ed786527fd8350", // 31 *image.YCbCr
	"2f19e598e291c3bb", // 32 *image.NYCbCrA
	"5e31dcebd41c944c", // 33 *image.YCbCr
	"fc2e3a6af9a2e398", // 34 *image.NYCbCrA
	"fbf17fa7a65595bf", // 35 *image.YCbCr
	"bda03067c427aec3", // 36 *image.NYCbCrA
	"c30e82d1d036f7d2", // 37 *image.YCbCr
	"28e4dad297ea4ecb", // 38 *image.NYCbCrA
	"043b7668573816a2", // 39 *image.YCbCr
	"8420ac5c63fcc62f", // 40 *image.NYCbCrA
	"0eefdedb9a6c62a3", // 41 *image.Paletted
	"e9b9f6379a6ec554", // 42 *image.Paletted
	"7f30bed783b50661", // 43 *image.Paletted
	"56481fa79a1dd01e", // 44 *image.Paletted
	"3fac41cfa89a8d4f", // 45 *image.Paletted
	"3fc0094e9afeb134", // 46 *image.Paletted
	"d50bf4cbf0ed99ed", // 47 *image.Paletted
	"b85f42e5b6e637f2", // 48 *image.Paletted
	"e93b79e9902e2455", // 49 *image.Paletted
	"6754dab47e2e5106", // 50 encoder.nrgbaAtImage
	"f32969485aaaa9a9", // 51 encoder.embeddedRGBA64
	"1bbc573572f6494a", // 52 encoder.boundedUniform
	"f2f7539c9dbebe63", // 53 image.Rectangle
}

// TestOneShotIdentity checks that the one-shot encode and the snapshot
// both write the bytes of v2.0.3 (oneShotIdentity) for every kind of
// source.
func TestOneShotIdentity(t *testing.T) {
	var opts []*Options
	for _, c := range []struct{ level, exact int }{{0, 0}, {2, 1}, {6, 0}} {
		o, err := NewLosslessEncoderOptions(PresetDefault, c.level)
		if err != nil {
			t.Fatalf("NewLosslessEncoderOptions: %v", err)
		}
		o.Exact = c.exact
		opts = append(opts, o)
	}
	srcs := oneShotSources(image.Rect(-7, 5, 34, 14), 1)
	got := make([]string, len(srcs))
	for i, src := range srcs {
		oneShot, snapshot := sha256.New(), sha256.New()
		for _, o := range opts {
			oneShot.Write(encodeOneShot(t, src, o))
			b, err := encodeOnce(src, o)
			if err != nil {
				t.Fatalf("%d %T: Encode: %v", i, src, err)
			}
			snapshot.Write(b)
		}
		got[i] = hex.EncodeToString(oneShot.Sum(nil)[:8])
		if h := hex.EncodeToString(snapshot.Sum(nil)[:8]); h != got[i] {
			t.Errorf("%d %T: the one-shot encodes hash to %s, the snapshot's to %s", i, src, got[i], h)
		}
	}
	if os.Getenv("ENCODER_PRINT_ONESHOT_HASHES") != "" {
		for i, h := range got {
			fmt.Printf("\t%q, // %d %T\n", h, i, srcs[i])
		}
	}
	if len(got) != len(oneShotIdentity) {
		t.Fatalf("%d pictures, %d reference hashes", len(got), len(oneShotIdentity))
	}
	for i, h := range got {
		if h != oneShotIdentity[i] {
			t.Errorf("%d %T: the encodes hash to %s, want %s", i, srcs[i], h, oneShotIdentity[i])
		}
	}
}

// TestOneShotLossy checks that a lossy one-shot encode still takes its
// snapshot (the direct conversion is the lossless encoder's), and that
// the one-shot marker does not change what it encodes.
func TestOneShotLossy(t *testing.T) {
	o := lossyLossless(t)[0]
	for _, src := range sourceImages(29, 21, 3) {
		want, err := encodeOnce(src, o)
		if err != nil {
			t.Fatalf("%T: %v", src, err)
		}
		e, err := NewEncoder(oneshot.Source{Image: src}, o)
		if err != nil {
			t.Fatalf("%T: %v", src, err)
		}
		if _, nrgba := src.(*image.NRGBA); e.src != nil || (e.snap == nil) != nrgba {
			t.Fatalf("%T: the lossy one-shot Encoder holds no snapshot", src)
		}
		var got bytes.Buffer
		if err := e.Encode(&got); err != nil {
			t.Fatalf("%T: %v", src, err)
		}
		e.Release()
		if !bytes.Equal(got.Bytes(), want) {
			t.Fatalf("%T: the lossy one-shot encode differs", src)
		}
	}
}

// TestOneShotAllocs checks that the lossless one-shot encode, the mark
// included (webp.Encode makes one per call), allocates no more often than
// an Encoder with a snapshot: its row buffer comes from the snapshot pool,
// like the snapshot's storage, and the mark takes the allocation of the
// snapshot's *image.NRGBA.
func TestOneShotAllocs(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random under the race detector")
	}
	o := oneShotOptions(t)[0]
	for _, src := range sourceImages(64, 48, 8)[1:] {
		allocs := func(src func() image.Image) float64 {
			return testing.AllocsPerRun(10, func() {
				e, err := NewEncoder(src(), o)
				if err != nil {
					t.Fatal(err)
				}
				if err := e.Encode(&bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
				e.Release()
			})
		}
		want := allocs(func() image.Image { return src })
		if got := allocs(func() image.Image { return oneshot.Source{Image: src} }); got > want {
			t.Errorf("%T: the one-shot encode allocates %.1f times, with a snapshot %.1f", src, got, want)
		}
	}
}

// TestOneShotErrors checks that the one-shot source reports what NewEncoder
// and Encode report for the source itself: a nil picture, empty and
// oversized bounds.
func TestOneShotErrors(t *testing.T) {
	o := oneShotOptions(t)[0]
	if _, err := NewEncoder(oneshot.Source{}, o); err == nil || err.Error() != "cannot encode webppicture: nil image" {
		t.Fatalf("nil picture: got %v", err)
	}
	for _, r := range []image.Rectangle{image.Rect(0, 0, 0, 5), image.Rect(0, 0, 16384, 1)} {
		src := image.NewGray(r)
		_, wantErr := encodeOnce(src, o)
		e, err := NewEncoder(oneshot.Source{Image: src}, o)
		if err != nil {
			t.Fatalf("%v: NewEncoder: %v", r, err)
		}
		gotErr := e.Encode(&bytes.Buffer{})
		e.Release()
		if wantErr == nil || gotErr == nil || gotErr.Error() != wantErr.Error() {
			t.Fatalf("%v: one-shot Encode: %v, want %v", r, gotErr, wantErr)
		}
	}
}

// TestOneShotMalformed checks that a picture with Pix shorter than its
// bounds need (see TestConvertTypesMalformed) panics in the one-shot
// encode exactly when, and with the same message as, its snapshot does;
// a picture that does not panic encodes to the same bytes.
func TestOneShotMalformed(t *testing.T) {
	o := oneShotOptions(t)[0]
	rnd := rand.New(rand.NewSource(7))
	r := image.Rect(-2, 1, 9, 4)
	ycc := image.NewYCbCr(r, image.YCbCrSubsampleRatio420)
	nycca := image.NewNYCbCrA(r, image.YCbCrSubsampleRatio444)
	pal := image.NewPaletted(r, testPalettes(rnd)[2].p)
	rgba := image.NewRGBA(r)
	panicked, encoded := 0, 0
	for _, short := range []int{1, 2, 9} {
		for _, keepCap := range []bool{true, false} {
			cut := func(p *[]byte) {
				if keepCap {
					*p = (*p)[:len(*p)-short]
				} else {
					*p = (*p)[: len(*p)-short : len(*p)-short]
				}
			}
			var srcs []image.Image
			for _, src := range typedSources(r, rnd) {
				switch m := src.(type) {
				case *image.RGBA64:
					cut(&m.Pix)
				case *image.NRGBA64:
					cut(&m.Pix)
				case *image.Gray16:
					cut(&m.Pix)
				case *image.Alpha16:
					cut(&m.Pix)
				case *image.Gray:
					cut(&m.Pix)
				case *image.Alpha:
					cut(&m.Pix)
				case *image.CMYK:
					cut(&m.Pix)
				}
				srcs = append(srcs, src)
			}
			y, a, p, q := *ycc, *nycca, *pal, *rgba
			cut(&y.Y)
			cut(&a.A)
			cut(&p.Pix)
			cut(&q.Pix)
			srcs = append(srcs, &y, &a, &p, &q)
			for _, src := range srcs {
				label := fmt.Sprintf("%T, %d bytes short, capacity kept %v", src, short, keepCap)
				var want, got []byte
				wantPanic := recovered(func() {
					var err error
					if want, err = encodeOnce(src, o); err != nil {
						t.Fatalf("%s: %v", label, err)
					}
				})
				gotPanic := recovered(func() { got = encodeOneShot(t, src, o) })
				switch {
				case fmt.Sprint(gotPanic) != fmt.Sprint(wantPanic):
					t.Errorf("%s: the one-shot encode panics with %v, the snapshot with %v", label, gotPanic, wantPanic)
				case gotPanic == nil && !bytes.Equal(got, want):
					t.Errorf("%s: the one-shot encode differs", label)
				case gotPanic == nil:
					encoded++
				default:
					panicked++
				}
			}
		}
	}
	if panicked == 0 || encoded == 0 {
		t.Fatalf("%d pictures panicked, %d encoded: want some of each", panicked, encoded)
	}
	t.Logf("%d pictures panicked, %d encoded", panicked, encoded)
}

// recovered calls f and returns what it panicked with (nil if it did not).
func recovered(f func()) (p any) {
	defer func() { p = recover() }()
	f()
	return nil
}

// FuzzOneShotLossless encodes a picture of each kind of oneShotSources
// whose samples are the fuzzer's bytes, lossless at levels 0-3 with and
// without Exact, through the one-shot path and through a snapshot, and
// compares the bytes. A picture that panics (a Y'CbCr picture whose bounds
// end in (-4, 0] gets a chroma sample too few from image.NewYCbCr) must
// panic the same way in both.
func FuzzOneShotLossless(f *testing.F) {
	f.Add(uint8(3), int8(-3), int8(2), uint8(9), uint8(3), uint8(0x11), []byte{0xff, 0xff, 0, 0, 0x12, 0x34, 0xff, 0xff, 1, 2, 3, 4, 0, 1})
	f.Add(uint8(8), int8(5), int8(-7), uint8(17), uint8(2), uint8(0x20), []byte{0x80, 0x01, 0x7f, 0xff, 0, 0, 0, 1, 0xff, 0xfe})
	f.Add(uint8(21), int8(0), int8(0), uint8(31), uint8(1), uint8(0x03), []byte{0, 0, 0, 0xff, 0x01, 0x00})
	f.Add(uint8(35), int8(-9), int8(-9), uint8(6), uint8(7), uint8(0x01), []byte{7}) // a 4:1:1 picture ending at (-2, -1): panics
	f.Fuzz(func(t *testing.T, kind uint8, x, y int8, w, h, flags uint8, data []byte) {
		if len(data) == 0 {
			data = []byte{0}
		}
		r := image.Rect(int(x), int(y), int(x)+1+int(w%40), int(y)+1+int(h%12))
		srcs := oneShotSources(r, 0)
		src := srcs[int(kind)%len(srcs)]
		var pix [][]byte
		switch m := src.(type) {
		case *image.RGBA:
			for i := 0; i+3 < len(m.Pix); i += 4 { // valid premultiplied colors
				a := data[(i+3)%len(data)]
				for c := 0; c < 3; c++ {
					m.Pix[i+c] = min(data[(i+c)%len(data)], a)
				}
				m.Pix[i+3] = a
			}
		case *image.RGBA64:
			pix = [][]byte{m.Pix}
		case *image.NRGBA64:
			pix = [][]byte{m.Pix}
		case *image.Gray16:
			pix = [][]byte{m.Pix}
		case *image.Alpha16:
			pix = [][]byte{m.Pix}
		case *image.Gray:
			pix = [][]byte{m.Pix}
		case *image.Alpha:
			pix = [][]byte{m.Pix}
		case *image.CMYK:
			pix = [][]byte{m.Pix}
		case *image.NRGBA:
			pix = [][]byte{m.Pix}
		case *image.Paletted:
			pix = [][]byte{m.Pix}
		case *image.YCbCr:
			pix = [][]byte{m.Y, m.Cb, m.Cr}
		case *image.NYCbCrA:
			pix = [][]byte{m.Y, m.Cb, m.Cr, m.A}
		}
		k := 0
		for _, p := range pix {
			for i := range p {
				p[i] = data[k%len(data)]
				k++
			}
		}
		o, err := NewLosslessEncoderOptions(PresetDefault, int(flags%4))
		if err != nil {
			t.Fatal(err)
		}
		o.Exact = int(flags>>4) & 1
		var want, got []byte
		wantPanic := recovered(func() {
			if want, err = encodeOnce(src, o); err != nil {
				t.Fatalf("%T %v: %v", src, r, err)
			}
		})
		gotPanic := recovered(func() { got = encodeOneShot(t, src, o) })
		switch {
		case fmt.Sprint(gotPanic) != fmt.Sprint(wantPanic):
			t.Fatalf("%T %v: the one-shot encode panics with %v, the snapshot with %v", src, r, gotPanic, wantPanic)
		case !bytes.Equal(got, want):
			t.Fatalf("%T %v: the one-shot encode (%d bytes) differs from the snapshot's (%d bytes)", src, r, len(got), len(want))
		}
	})
}
