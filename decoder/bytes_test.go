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
	"context"
	"fmt"
	"image"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestNewDecoderBytes checks that NewDecoderBytes accepts and rejects every
// input of the stream corpus (valid, truncated, mutated, raw bitstreams,
// not WebP) like NewDecoder, with the same error text, status code and
// detail or the same features, and that the Decoder it returns uses the
// input itself, not a copy.
func TestNewDecoderBytes(t *testing.T) {
	for name, data := range streamCorpus(t) {
		for _, o := range []*Options{nil, {UseThreads: true, Crop: image.Rect(1, 1, 8, 8)}} {
			want, wantErr := NewDecoder(bytes.NewReader(data), o)
			d, err := NewDecoderBytes(data, o)
			if diff := sameResult(d, err, want, wantErr); diff != "" {
				t.Fatalf("%s %+v: %s", name, o, diff)
			}
			if err == nil && (&d.data[0] != &data[0] || len(d.data) != len(data)) {
				t.Fatalf("%s: the Decoder holds a copy of the input", name)
			}
		}
	}
	for _, data := range [][]byte{nil, {}} {
		d, err := NewDecoderBytes(data, nil)
		if want := "data is empty"; d != nil || err != ErrEmptyInput || err.Error() != want {
			t.Errorf("NewDecoderBytes(%#v) = %v, %v; want ErrEmptyInput (%q)", data, d, err, want)
		}
	}
}

// outcomes is what the decode methods and Metadata of a Decoder return, for
// comparing two Decoders.
type outcomes struct {
	rgba, into *image.NRGBA
	ycc        *image.NYCbCrA
	err        [3]string // of Decode, DecodeInto and DecodeNYCbCrA
	meta       utils.Metadata
}

// decodeEach decodes with Decode, DecodeInto (into a dirty buffer large
// enough for the output, if any) and DecodeNYCbCrA, and calls Metadata.
func decodeEach(d *Decoder) outcomes {
	var o outcomes
	o.meta = d.Metadata()
	errText := func(err error) string {
		if err == nil {
			return ""
		}
		return fmt.Sprintf("%v (%v)", err, status.CodeOf(err))
	}
	img, err := d.Decode()
	o.err[0] = errText(err)
	n := 64
	if err == nil {
		o.rgba = img.(*image.NRGBA)
		n = len(o.rgba.Pix)
	}
	o.into, err = d.DecodeInto(dirty(n))
	o.err[1] = errText(err)
	o.ycc, err = d.DecodeNYCbCrA()
	o.err[2] = errText(err)
	return o
}

// diff reports how o differs from want, or "".
func (o outcomes) diff(want outcomes) string {
	if o.err != want.err {
		return fmt.Sprintf("errors %q, want %q", o.err, want.err)
	}
	for i, p := range [][2]*image.NRGBA{{o.rgba, want.rgba}, {o.into, want.into}} {
		if (p[0] == nil) != (p[1] == nil) || p[0] != nil && (p[0].Rect != p[1].Rect || p[0].Stride != p[1].Stride || !bytes.Equal(p[0].Pix, p[1].Pix)) {
			return fmt.Sprintf("%s: pixels differ", [...]string{"Decode", "DecodeInto"}[i])
		}
	}
	if (o.ycc == nil) != (want.ycc == nil) || o.ycc != nil && !sameNYCbCrA(o.ycc, want.ycc) {
		return "DecodeNYCbCrA: planes differ"
	}
	if !sameMetadata(o.meta, want.meta) {
		return "Metadata differs"
	}
	return ""
}

func sameNYCbCrA(a, b *image.NYCbCrA) bool {
	return a.Rect == b.Rect && a.YStride == b.YStride && a.CStride == b.CStride && a.AStride == b.AStride &&
		bytes.Equal(a.Y, b.Y) && bytes.Equal(a.Cb, b.Cb) && bytes.Equal(a.Cr, b.Cr) && bytes.Equal(a.A, b.A)
}

// withSpare returns a copy of data followed by spare capacity filled with
// a pattern, to check that the Decoder writes neither to data nor beyond.
func withSpare(data []byte) []byte {
	b := make([]byte, len(data), len(data)+64)
	copy(b, data)
	for i := len(data); i < cap(b); i++ {
		b[:cap(b)][i] = byte(0xa5 ^ i)
	}
	return b
}

// TestNewDecoderBytesDecode decodes the inputs of the stream corpus that
// NewDecoder accepts through both constructors: Decode, DecodeInto and
// DecodeNYCbCrA must return the same pixels or the same errors, and the
// input of NewDecoderBytes must be unchanged afterwards, up to its
// capacity. Frames of more than 4 MP are decoded through a 16x16 crop;
// with -short the truncated and mutated copies of large pictures are left
// out.
func TestNewDecoderBytesDecode(t *testing.T) {
	decoded := 0
	for name, data := range streamCorpus(t) {
		ref, err := NewDecoder(bytes.NewReader(data), nil)
		if err != nil {
			continue // TestNewDecoderBytes compares the errors
		}
		opts := []*Options{nil, {UseThreads: true}}
		f := ref.GetFeatures()
		switch derived := strings.ContainsAny(name, "[^"); {
		case f.Width*f.Height > 1<<22:
			opts = []*Options{{Crop: image.Rect(0, 0, 16, 16)}}
		case testing.Short() && derived && f.Width*f.Height > 1<<18:
			continue // truncated or mutated copies of the 3000x2000 logos
		case testing.Short() && derived:
			opts = opts[:1]
		}
		in := withSpare(data)
		orig := bytes.Clone(in[:cap(in)])
		for _, o := range opts {
			want := decodeEach(newDec(t, data, o))
			d, err := NewDecoderBytes(in, o)
			if err != nil {
				t.Fatalf("%s %+v: NewDecoderBytes: %v", name, o, err)
			}
			if diff := decodeEach(d).diff(want); diff != "" {
				t.Fatalf("%s %+v: %s", name, o, diff)
			}
			if !bytes.Equal(in[:cap(in)], orig) {
				t.Fatalf("%s %+v: the decode changed its input", name, o)
			}
			decoded++
		}
	}
	t.Logf("%d decodes compared", decoded)
}

// TestNewDecoderBytesAliasing checks the contract of NewDecoderBytes with
// every decode method and the option sets of the output-reuse tests, on
// pictures with every kind of alpha (an unfiltered raw ALPH chunk is the
// alpha plane itself), with ICCP, EXIF and XMP chunks, and on animations
// (their posters, with frame 1 on the whole canvas or not): the Decoder
// reads the caller's slice and never writes to it or to its spare
// capacity, the decoded images and the slices of Metadata do not share
// memory with it (they survive every byte of it being changed; a change
// to the slices of Metadata, or an append to them, leaves it alone and
// does not show in the next call), and once the decodes have returned it
// can hold the next picture.
func TestNewDecoderBytesAliasing(t *testing.T) {
	files := map[string][]byte{}
	for _, name := range []string{"m4_q75.webp", "100x150_lossless.webp", "100x150_lossy.webp"} {
		files[name] = readFile(t, name)
	}
	for name, data := range alphaFiles(t, 67, 45) {
		files[name] = data
	}
	for _, name := range []string{
		"../internal/container/testdata/meta_exif.webp", "../internal/container/testdata/meta_xmp.webp",
		"testdata/webpmux_lossy.webp", "testdata/webpmux_alpha.webp", "testdata/webpmux_lossless.webp",
	} {
		files[filepath.Base(name)] = readPath(t, name)
	}
	for _, name := range []string{"mux_wide_lossy_full.webp", "seq_lossless_exact.webp", "mux_wide_lossy.webp", "mux_keyframe_full.webp"} {
		files["anim "+name] = readPath(t, filepath.Join(animDir, name))
	}
	size := 0
	for _, data := range files {
		size = max(size, len(data))
	}
	buf := make([]byte, 0, size+64) // one input buffer for all of them
	for name, data := range files {
		f := newDec(t, data, nil).GetFeatures()
		opts := []*Options{nil, {UseThreads: true}, {AlphaDitheringStrength: 100}, {Flip: true, NoFancyUpsampling: true},
			{Crop: image.Rect(3, 5, f.Width/2, f.Height/2)}, {Scale: image.Rect(0, 0, 40, 30)}}
		for _, o := range opts {
			want := decodeEach(newDec(t, data, o))
			if m := want.meta; (strings.HasPrefix(name, "meta_") || strings.HasPrefix(name, "webpmux_")) &&
				m.ICCProfile == nil && m.EXIF == nil && m.XMP == nil {
				t.Fatalf("%s: no metadata", name)
			}
			in := withSpare(data)
			buf = append(buf[:0], in[:cap(in)]...)[:len(data)]
			orig := bytes.Clone(buf[:cap(buf)])

			d, err := NewDecoderBytes(buf, o)
			if err != nil {
				t.Fatalf("%s %+v: NewDecoderBytes: %v", name, o, err)
			}
			got := decodeEach(d)
			ctxImg, ctxErr := d.DecodeIntoContext(context.Background(), nil)
			if diff := got.diff(want); diff != "" {
				t.Fatalf("%s %+v: %s", name, o, diff)
			}
			if ctxErr != nil || !bytes.Equal(ctxImg.Pix, want.rgba.Pix) {
				t.Fatalf("%s %+v: DecodeIntoContext: %v, or pixels differ", name, o, ctxErr)
			}
			if !bytes.Equal(buf[:cap(buf)], orig) {
				t.Fatalf("%s %+v: the decode changed its input", name, o)
			}

			// The slices of Metadata belong to the caller: changing them,
			// and appending to them, leaves the input alone, and the next
			// call returns the chunks as they are in the input.
			m := d.Metadata()
			for _, s := range [][]byte{m.ICCProfile, m.EXIF, m.XMP} {
				for i := range s {
					s[i] ^= 0xff
				}
				_ = append(s, make([]byte, 64)...)
			}
			if !bytes.Equal(buf[:cap(buf)], orig) {
				t.Fatalf("%s %+v: a change to the slices of Metadata changed the input", name, o)
			}
			if !sameMetadata(d.Metadata(), want.meta) {
				t.Fatalf("%s %+v: a change to the slices of Metadata shows in the next call", name, o)
			}

			// The Decoder is done: change every byte of the input. The
			// decoded images and the slices of Metadata must not change.
			keep := []string{string(got.rgba.Pix), string(got.into.Pix), string(ctxImg.Pix)}
			if got.ycc != nil {
				keep = append(keep, string(got.ycc.Y), string(got.ycc.Cb), string(got.ycc.Cr), string(got.ycc.A))
			}
			keep = append(keep, string(got.meta.ICCProfile), string(got.meta.EXIF), string(got.meta.XMP))
			for i := range buf[:cap(buf)] {
				buf[:cap(buf)][i] ^= 0xff
			}
			now := []string{string(got.rgba.Pix), string(got.into.Pix), string(ctxImg.Pix)}
			if got.ycc != nil {
				now = append(now, string(got.ycc.Y), string(got.ycc.Cb), string(got.ycc.Cr), string(got.ycc.A))
			}
			now = append(now, string(got.meta.ICCProfile), string(got.meta.EXIF), string(got.meta.XMP))
			for i := range keep {
				if keep[i] != now[i] {
					t.Fatalf("%s %+v: decoded image or metadata %d shares memory with the input", name, o, i)
				}
			}
		}
	}

	// The same buffer holds the next picture once the previous decode has
	// returned.
	names := []string{"m4_q75.webp", "webpmux_lossy.webp", "100x150_lossless.webp", "100x150_lossy.webp", "67x45 comp0 filter0", "meta_exif.webp"}
	var dst *image.NRGBA
	for i := range 2 * len(names) {
		data := files[names[i%len(names)]]
		buf = append(buf[:0], data...)
		d, err := NewDecoderBytes(buf, nil)
		if err != nil {
			t.Fatalf("%s: NewDecoderBytes: %v", names[i%len(names)], err)
		}
		if dst, err = d.DecodeInto(dst); err != nil {
			t.Fatalf("%s: DecodeInto: %v", names[i%len(names)], err)
		}
		if want := decode(t, data, nil); !bytes.Equal(dst.Pix, want.Pix) || dst.Rect != want.Rect {
			t.Fatalf("%s decoded from a reused buffer: pixels differ", names[i%len(names)])
		}
		if want := newDec(t, data, nil).Metadata(); !sameMetadata(d.Metadata(), want) {
			t.Fatalf("%s from a reused buffer: Metadata differs", names[i%len(names)])
		}
	}
}

// TestNewDecoderBytesOverlap checks DecodeInto and DecodeIntoContext into
// a dst whose memory overlaps the data of NewDecoderBytes, as when one
// buffer holds both: data is left as it was, so that the next decode of it
// works too, and the bytes of dst before data are used when they are
// enough (keeping the capacity of dst), a new buffer otherwise. The
// posters of animations go by the same rule, whether frame 1 covers the
// canvas or not, through a canvas (Crop) or row by row (Scale, Flip).
func TestNewDecoderBytesOverlap(t *testing.T) {
	type input struct {
		name string
		data []byte
		o    *Options
	}
	var inputs []input
	for _, name := range []string{"m4_q75.webp", "100x150_lossless.webp", "100x150_lossy.webp", "webp-logo-lossy.webp", "webp-logo-lossless.webp"} {
		inputs = append(inputs, input{name, readFile(t, name), nil})
	}
	for _, name := range []string{"mux_wide_lossy_full.webp", "seq_lossless_exact.webp", "mux_wide_lossy.webp", "mux_keyframe_full.webp"} {
		data := readPath(t, filepath.Join(animDir, name))
		for _, o := range []*Options{nil, {Crop: cropOpt(5, 3, 51, 41)}, {Scale: image.Rect(0, 0, 90, 70)}, {Flip: true}} {
			inputs = append(inputs, input{name, data, o})
		}
	}
	for _, c := range inputs {
		name, data := c.name, c.data
		want := decode(t, data, c.o)
		n := len(want.Pix)
		for _, layout := range []struct {
			in, dst int // offsets in the buffer
			reuse   bool
		}{
			{0, 0, false}, {0, len(data) / 2, false}, {0, len(data) - 1, false}, // dst starts inside data
			{n / 2, 0, false},    // data starts inside the 4*w*h bytes of dst
			{n, 0, true},         // data in the capacity of dst, past its 4*w*h bytes
			{0, len(data), true}, // dst right after data
		} {
			buf := make([]byte, layout.in+len(data)+n)
			in := buf[layout.in : layout.in+len(data)]
			copy(in, data)
			d, err := NewDecoderBytes(in, c.o)
			if err != nil {
				t.Fatal(err)
			}
			for i, decodeInto := range []func(*image.NRGBA) (*image.NRGBA, error){
				d.DecodeInto,
				func(dst *image.NRGBA) (*image.NRGBA, error) { return d.DecodeIntoContext(context.Background(), dst) },
			} {
				dst := &image.NRGBA{Pix: buf[layout.dst:layout.dst]}
				got, err := decodeInto(dst)
				msg := fmt.Sprintf("%s %+v, data at %d, dst at %d, call %d", name, c.o, layout.in, layout.dst, i)
				if err != nil {
					t.Fatalf("%s: %v", msg, err)
				}
				if got != dst || !bytes.Equal(dst.Pix, want.Pix) || dst.Rect != want.Rect || dst.Stride != want.Stride {
					t.Fatalf("%s: wrong picture", msg)
				}
				if !bytes.Equal(in, data) {
					t.Fatalf("%s: the input was overwritten", msg)
				}
				reused := &dst.Pix[0] == &buf[layout.dst] && cap(dst.Pix) == len(buf)-layout.dst
				if reused != layout.reuse {
					t.Fatalf("%s: dst reused in place %v, want %v", msg, reused, layout.reuse)
				}
			}
		}
	}
}

// TestNewDecoderBytesShared decodes the same input, and reads its metadata,
// with several Decoders on several goroutines at once, as a server
// decoding pictures, or the posters of animations, from a cache would:
// they only read it (go test -race -tags purego also sees the accesses
// that assembly makes otherwise).
func TestNewDecoderBytesShared(t *testing.T) {
	alpha := alphaFiles(t, 67, 45)
	for name, data := range map[string][]byte{
		"m4_q75.webp":           readFile(t, "m4_q75.webp"),
		"100x150_lossless.webp": readFile(t, "100x150_lossless.webp"),
		"raw alpha":             alpha["67x45 comp0 filter0"],
		"lossless alpha":        alpha["67x45 comp1 filter2"],
		"webpmux_alpha.webp":    readPath(t, "testdata/webpmux_alpha.webp"),
		"anim lossy":            readPath(t, filepath.Join(animDir, "mux_wide_lossy.webp")),
		"anim lossless":         readPath(t, filepath.Join(animDir, "seq_lossless_exact.webp")),
	} {
		want := decodeEach(newDec(t, data, nil))
		var wg sync.WaitGroup
		got := make([]outcomes, 4)
		for i := range got {
			wg.Go(func() {
				d, err := NewDecoderBytes(data, &Options{UseThreads: i%2 == 1})
				if err != nil {
					t.Error(err)
					return
				}
				got[i] = decodeEach(d)
			})
		}
		wg.Wait()
		for i := range got {
			if diff := got[i].diff(want); diff != "" {
				t.Errorf("%s, goroutine %d: %s", name, i, diff)
			}
		}
	}
}

// TestNewDecoderBytesAllocs checks that NewDecoderBytes does not copy its
// input: it allocates the same few small objects whatever the size of the
// picture (and whatever metadata it holds: Metadata copies the chunks only
// when called), where NewDecoder allocates a copy of it, and a DecodeInto
// into a large enough image then allocates nothing in proportion to the
// input.
func TestNewDecoderBytesAllocs(t *testing.T) {
	for _, file := range []string{
		"../test_data/images/m4_q75.webp", "../test_data/images/webp-logo-lossy.webp",
		"../test_data/images/webp-logo-lossless.webp", "testdata/webpmux_lossy.webp",
	} {
		data := readPath(t, file)
		o := &Options{}
		newBytes := func() {
			if _, err := NewDecoderBytes(data, o); err != nil {
				t.Fatal(err)
			}
		}
		newReader := func() {
			if _, err := NewDecoder(bytes.NewReader(data), o); err != nil {
				t.Fatal(err)
			}
		}
		// The Decoder and its Config.
		if a := testing.AllocsPerRun(100, newBytes); a > 2 {
			t.Errorf("%s: NewDecoderBytes allocates %v times per call, want <= 2", file, a)
		}
		if a, b := testing.AllocsPerRun(100, newReader), testing.AllocsPerRun(100, newBytes); a < b+2 {
			t.Errorf("%s: NewDecoder allocates %v times per call, NewDecoderBytes %v; want 2 more (the reader and its copy)", file, a, b)
		}
		if b := bytesPerCall(20, newBytes); b > 512 {
			t.Errorf("%s: NewDecoderBytes allocates %d bytes per call, want <= 512 (the input is %d bytes)", file, b, len(data))
		}
		if b := bytesPerCall(20, newReader); b <= uint64(len(data)) {
			t.Errorf("%s: NewDecoder allocates %d bytes per call, want more than the %d of its copy", file, b, len(data))
		}

		if raceEnabled {
			continue // sync.Pool drops the decoders' state at random
		}
		if len(data) < 16<<10 {
			continue // the few hundred bytes of the whole call are more than len(data)/8
		}
		// The whole call, after the output and the internal pools have
		// been warmed up: the least of a few attempts (see
		// TestDecodeIntoReuse).
		var dst image.NRGBA
		var least uint64 = math.MaxUint64
		limit := uint64(len(data) / 8)
		for attempt := 0; attempt < 5 && least > limit; attempt++ {
			least = min(least, bytesPerCall(4, func() {
				d, err := NewDecoderBytes(data, nil)
				if err == nil {
					_, err = d.DecodeInto(&dst)
				}
				if err != nil {
					t.Fatal(err)
				}
			}))
		}
		if least > limit {
			t.Errorf("%s: NewDecoderBytes and DecodeInto allocate %d bytes per call, want <= %d", file, least, limit)
		}
	}

	// The poster of an animation: the walk to its ANIM chunk in
	// NewDecoderBytes allocates nothing, and the demuxer O(1), so a
	// DecodeInto into a warm image costs what that of a still picture
	// does, on the fast path (frame 1 on the whole canvas) and through a
	// canvas, with Scale its rescaler (about 2 KiB), and with Flip one
	// row (Scale and Flip feed the canvas row by row, without one): an
	// absolute bound, the files being small.
	for _, name := range []string{"mux_wide_lossy_full.webp", "seq_lossless_exact.webp", "mux_wide_lossy.webp", "gif_lossy.webp"} {
		data := readPath(t, filepath.Join(animDir, name))
		for _, o := range []*Options{nil, {Scale: image.Rect(0, 0, 80, 48)}, {Crop: cropOpt(3, 3, 40, 30)}, {Flip: true}} {
			newBytes := func() {
				if _, err := NewDecoderBytes(data, o); err != nil {
					t.Fatal(err)
				}
			}
			if a, b := testing.AllocsPerRun(100, newBytes), bytesPerCall(20, newBytes); a > 2 || b > 512 {
				t.Errorf("%s %+v: NewDecoderBytes allocates %v times, %d bytes per call, want <= 2 and <= 512", name, o, a, b)
			}
			if raceEnabled {
				continue
			}
			var dst image.NRGBA
			var least uint64 = math.MaxUint64
			const limit = 4 << 10
			for attempt := 0; attempt < 5 && least > limit; attempt++ {
				least = min(least, bytesPerCall(4, func() {
					d, err := NewDecoderBytes(data, o)
					if err == nil {
						_, err = d.DecodeInto(&dst)
					}
					if err != nil {
						t.Fatal(err)
					}
				}))
			}
			if least > limit {
				t.Errorf("%s %+v: NewDecoderBytes and DecodeInto allocate %d bytes per call, want <= %d", name, o, least, limit)
			}
		}
	}
}

// bytesPerCall returns the bytes allocated by a call of f, on average over
// n calls after a first one.
func bytesPerCall(n int, f func()) uint64 {
	f()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	for range n {
		f()
	}
	runtime.ReadMemStats(&m1)
	return (m1.TotalAlloc - m0.TotalAlloc) / uint64(n)
}
