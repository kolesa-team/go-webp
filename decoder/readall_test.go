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
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/png"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/iotest"

	"github.com/kolesa-team/go-webp/v2/internal/container"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// TestReadAllPresized checks that readers of unknown size are read correctly
// into a buffer sized from the RIFF header (one allocation for files up to
// initialReadSize), including the bufio.Reader that image.Decode wraps
// around its input.
func TestReadAllPresized(t *testing.T) {
	data, err := os.ReadFile("../test_data/images/m4_q75.webp")
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]io.Reader{
		"plain":   struct{ io.Reader }{bytes.NewReader(data)},
		"bufio":   bufio.NewReader(bytes.NewReader(data)),
		"onebyte": iotest.OneByteReader(bytes.NewReader(data)),
	} {
		b, invalid, err := readAll(nil, r)
		if err != nil || invalid != nil {
			t.Fatalf("%s: %v, %v", name, invalid, err)
		}
		if !bytes.Equal(b, data) {
			t.Fatalf("%s: data differs", name)
		}
		if cap(b) > 2*len(data)+1 {
			t.Errorf("%s: cap %d, want <= %d", name, cap(b), 2*len(data)+1)
		}
	}
	// Short inputs are read as is; a non-WebP one, or one whose RIFF size is
	// out of range, up to its 12-byte header.
	for _, in := range [][]byte{nil, []byte("RIFF"), []byte("RIFF\x0c\x00\x00\x00WEBP")} {
		b, invalid, err := readAll(nil, struct{ io.Reader }{bytes.NewReader(in)})
		if err != nil || invalid != nil || !bytes.Equal(b, in) {
			t.Errorf("readAll(%q) = %q, %v, %v", in, b, invalid, err)
		}
	}
	for _, in := range [][]byte{[]byte("not a webp file at all"), []byte("RIFF\x04\x00\x00\x00WEBP"), []byte("RIFF\x04\x00\x00\x00WEBPVP8 ")} {
		b, invalid, err := readAll(nil, struct{ io.Reader }{bytes.NewReader(in)})
		if err != nil || status.CodeOf(invalid) != utils.Vp8StatusBitstreamError || !bytes.Equal(b, in[:12]) {
			t.Errorf("readAll(%q) = %q, %v, %v; want the first 12 bytes and a bitstream error", in, b, invalid, err)
		}
	}
}

// TestReadAllLyingHeader checks that a tiny input whose RIFF header claims a
// huge size does not trigger a large allocation (it used to cost 64 MB).
// The size is in range (a size out of range is rejected at once), so the
// input is read whole.
func TestReadAllLyingHeader(t *testing.T) {
	in := []byte("RIFF\xf0\xff\xff\xffWEBPVP8 ")
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < 10; i++ {
		b, invalid, err := readAll(nil, bufio.NewReader(bytes.NewReader(in)))
		if err != nil || invalid != nil || !bytes.Equal(b, in) {
			t.Fatalf("readAll = %q, %v, %v", b, invalid, err)
		}
		if cap(b) > 1<<20 {
			t.Fatalf("cap %d for a %d-byte input", cap(b), len(in))
		}
	}
	runtime.ReadMemStats(&after)
	if d := after.TotalAlloc - before.TotalAlloc; d > 10<<20 {
		t.Fatalf("10 reads of a 16-byte input allocated %d bytes", d)
	}
	// NewDecoder through bufio (the image.Decode path) must stay small too.
	runtime.ReadMemStats(&before)
	_, _ = NewDecoder(bufio.NewReader(bytes.NewReader(in)), &Options{})
	runtime.ReadMemStats(&after)
	if d := after.TotalAlloc - before.TotalAlloc; d > 1<<20 {
		t.Fatalf("NewDecoder allocated %d bytes for a 16-byte input", d)
	}
}

// TestReadAllLargeStream checks that a truthful header still reads a large
// stream correctly with a bounded number of buffer growths.
func TestReadAllLargeStream(t *testing.T) {
	data := make([]byte, 5<<20)
	copy(data, "RIFF")
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	// A valid 1x1 VP8L header, so that the payload is read to the end.
	copy(data[8:], "WEBPVP8L\x05\x00\x00\x00\x2f\x00\x00\x00\x00")
	for i := 25; i < len(data); i++ {
		data[i] = byte(i * 7)
	}
	b, invalid, err := readAll(nil, bufio.NewReader(bytes.NewReader(data)))
	if err != nil || invalid != nil || !bytes.Equal(b, data) {
		t.Fatalf("readAll mismatch: %v, %v", invalid, err)
	}
	if cap(b) != len(data)+1 {
		t.Errorf("cap %d, want %d", cap(b), len(data)+1)
	}
	// Header understating the size: still reads everything.
	binary.LittleEndian.PutUint32(data[4:], 100)
	b, invalid, err = readAll(nil, bufio.NewReader(bytes.NewReader(data)))
	if err != nil || invalid != nil || !bytes.Equal(b, data) {
		t.Fatalf("readAll (short header) mismatch: %v, %v", invalid, err)
	}
}

// refNewDecoder is NewDecoder of v2.0.3, before it stopped reading early: it
// reads all of r and only then checks the input. Its errors are the ones
// NewDecoder must return. Since v2.2.0 it also copies the options, takes the
// effective limits and, for an animation, the background colour.
func refNewDecoder(r io.Reader, options *Options) (*Decoder, error) {
	data, err := refReadAll(r)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		// v2.0.3 returned errors.New("data is empty"): the same text.
		return nil, ErrEmptyInput
	}
	d := &Decoder{data: data}
	if options != nil {
		d.options = *options
	}
	if d.config, err = d.options.GetConfig(); err != nil {
		return nil, err
	}
	d.limits = d.options.Limits.Effective()
	if d.features, err = container.GetFeatures(data); err != nil {
		return nil, &statusError{prefix: "cannot fetch features", err: err}
	}
	if d.features.HasAnimation {
		// The first ANIM, on the whole input (§5.1 of the design): the
		// prefix NewDecoder may stop at ends at VP8X.
		d.background = animBackground(data)
	}
	return d, nil
}

// refReadAll is readAll of v2.0.3, verbatim but for the names. Unlike
// io.ReadAll it ends the input at an io.ErrUnexpectedEOF in the 12-byte
// header, which io.ReadFull returned for a short header.
func refReadAll(r io.Reader) ([]byte, error) {
	const maxHint = 1 << 30
	n := 0
	switch v := r.(type) {
	case interface{ Len() int }:
		n = v.Len()
	case *os.File:
		if fi, err := v.Stat(); err == nil && fi.Mode().IsRegular() && fi.Size() < maxHint {
			n = int(fi.Size())
		}
	}
	if n > 0 && n < maxHint {
		return refReadFull(r, make([]byte, 0, n+1), n)
	}
	// Unknown size: read the RIFF header first.
	var hdr [12]byte
	m, err := io.ReadFull(r, hdr[:])
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return hdr[:m:m], nil
	}
	if err != nil {
		return nil, err
	}
	hint := 0
	if string(hdr[0:4]) == "RIFF" && string(hdr[8:12]) == "WEBP" {
		hint = int(min(int64(binary.LittleEndian.Uint32(hdr[4:]))+8, maxHint))
	}
	b := make([]byte, 0, min(max(hint, 12), initialReadSize)+1)
	b = append(b, hdr[:]...)
	return refReadFull(r, b, hint)
}

// refReadFull is readFull of v2.0.3.
func refReadFull(r io.Reader, b []byte, hint int) ([]byte, error) {
	for {
		if len(b) == cap(b) {
			want := 2 * cap(b)
			if hint >= len(b) {
				want = min(hint+1, readGrowth*len(b))
			}
			nb := make([]byte, len(b), max(want, len(b)+512))
			copy(nb, b)
			b = nb
		}
		m, err := r.Read(b[len(b):cap(b)])
		b = b[:len(b)+m]
		if err == io.EOF {
			return b, nil
		}
		if err != nil {
			return b, err
		}
	}
}

// countReader counts the bytes read from r; it has no Len method, so
// readAll sees a reader of unknown size.
type countReader struct {
	r io.Reader
	n int
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// countLenReader is countReader for a *bytes.Reader, keeping its Len, so
// that readAll knows the size in advance.
type countLenReader struct {
	*countReader
	br *bytes.Reader
}

func (c countLenReader) Len() int { return c.br.Len() }

// chunkReader returns pieces of pseudo-random sizes (1 to max bytes).
type chunkReader struct {
	r   io.Reader
	rnd *rand.Rand
	max int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if n := 1 + c.rnd.IntN(c.max); len(p) > n {
		p = p[:n]
	}
	return c.r.Read(p)
}

// failReader returns the bytes of r, then err in place of io.EOF, like a
// gzip.Reader of a cut stream or an HTTP/1 body whose client went away
// (io.ErrUnexpectedEOF). failed records that it has returned err.
type failReader struct {
	r      io.Reader
	err    error
	failed bool
}

func (f *failReader) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err == io.EOF {
		err, f.failed = f.err, true
	}
	return n, err
}

// streamReader is a reader of data for NewDecoder, which counts the bytes
// read from it in count.n. fail is the reader under it that ends with an
// error instead of io.EOF, or nil.
type streamReader struct {
	kind  string
	r     io.Reader
	count *countReader
	fail  *failReader
}

// streamReaders returns the readers NewDecoder is checked with: in-memory
// (size known), and of unknown size: in one piece, through the bufio.Reader
// of image.Decode, one byte at a time, half of what is asked, the data
// with io.EOF, pieces of random sizes, and pieces or single bytes followed
// by io.ErrUnexpectedEOF.
func streamReaders(data []byte, seed uint64) []streamReader {
	br := bytes.NewReader(data)
	known := &countReader{r: br}
	rs := []streamReader{{kind: "known", r: countLenReader{known, br}, count: known}}
	for _, k := range []struct {
		kind string
		r    io.Reader
	}{
		{"plain", bytes.NewReader(data)},
		{"bufio", bufio.NewReader(bytes.NewReader(data))},
		{"onebyte", iotest.OneByteReader(bytes.NewReader(data))},
		{"half", iotest.HalfReader(bytes.NewReader(data))},
		{"dataerr", iotest.DataErrReader(bytes.NewReader(data))},
		{"chunks", &chunkReader{r: bytes.NewReader(data), rnd: rand.New(rand.NewPCG(seed, 1)), max: 700}},
	} {
		c := &countReader{r: k.r}
		rs = append(rs, streamReader{kind: k.kind, r: c, count: c})
	}
	for _, k := range []struct {
		kind string
		r    io.Reader
	}{
		{"chunks+unexpectedEOF", &chunkReader{r: bytes.NewReader(data), rnd: rand.New(rand.NewPCG(seed, 3)), max: 700}},
		{"onebyte+unexpectedEOF", iotest.OneByteReader(bytes.NewReader(data))},
	} {
		f := &failReader{r: k.r, err: io.ErrUnexpectedEOF}
		c := &countReader{r: f}
		rs = append(rs, streamReader{kind: k.kind, r: c, count: c, fail: f})
	}
	return rs
}

// streamWant returns what NewDecoder must return for data read through
// readers like those of streamReaders: refNewDecoder of data, or of data
// followed by io.ErrUnexpectedEOF for a reader that has returned it.
// NewDecoder does not see that error if it rejects the input before.
type streamWant struct {
	d, failD     *Decoder
	err, failErr error
}

func newStreamWant(data []byte) streamWant {
	var w streamWant
	w.d, w.err = refNewDecoder(bytes.NewReader(data), nil)
	w.failD, w.failErr = refNewDecoder(&failReader{r: bytes.NewReader(data), err: io.ErrUnexpectedEOF}, nil)
	return w
}

// diff reports how the result of NewDecoder (d, err) through sr differs
// from the one it must return, or "".
func (w streamWant) diff(sr streamReader, d *Decoder, err error) string {
	if sr.fail != nil && sr.fail.failed {
		return sameResult(d, err, w.failD, w.failErr)
	}
	return sameResult(d, err, w.d, w.err)
}

// sameResult reports how the results of NewDecoder (d, err) and of
// refNewDecoder on all of data (want, wantErr) differ, or "".
func sameResult(d *Decoder, err error, want *Decoder, wantErr error) string {
	if (err == nil) != (wantErr == nil) {
		return fmt.Sprintf("error %v, want %v", err, wantErr)
	}
	if err != nil {
		if err.Error() != wantErr.Error() {
			return fmt.Sprintf("error %q, want %q", err, wantErr)
		}
		if c, wc := status.CodeOf(err), status.CodeOf(wantErr); c != wc {
			return fmt.Sprintf("status %v, want %v", c, wc)
		}
		var se, wse *status.Error
		if errors.As(err, &se) != errors.As(wantErr, &wse) || (se != nil && *se != *wse) {
			return fmt.Sprintf("detailed error %v, want %v", se, wse)
		}
		return ""
	}
	if d.features != want.features {
		return fmt.Sprintf("features %+v, want %+v", d.features, want.features)
	}
	if d.limits != want.limits {
		return fmt.Sprintf("limits %+v, want %+v", d.limits, want.limits)
	}
	if d.options != want.options {
		return fmt.Sprintf("options %+v, want %+v", d.options, want.options)
	}
	if d.background != want.background {
		return fmt.Sprintf("background %v, want %v", d.background, want.background)
	}
	if !bytes.Equal(d.data, want.data) {
		return fmt.Sprintf("data of %d bytes differs from the %d-byte input", len(d.data), len(want.data))
	}
	return ""
}

// streamCorpus returns valid, truncated, mutated, animated, raw and
// non-WebP inputs, by name. The animations are the fixtures of animDir
// and internal/container/testdata/anim.webp.
func streamCorpus(t *testing.T) map[string][]byte {
	t.Helper()
	files, _ := filepath.Glob("../test_data/images/*.webp")
	more, _ := filepath.Glob("../internal/container/testdata/*.webp")
	files = append(files, more...)
	more, _ = filepath.Glob("testdata/*.webp")
	files = append(files, more...)
	more, _ = filepath.Glob(filepath.Join(animDir, "*.webp"))
	if len(more) == 0 {
		t.Fatalf("no animated fixtures in %s", animDir)
	}
	files = append(files, more...)
	in := map[string][]byte{}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		base := filepath.Base(name)
		if len(data) == 0 {
			in[base] = data
			continue
		}
		in[base] = data
		// Truncations: every length up to 64 bytes, then about 8 per
		// doubling of the length.
		for n := 1; n < len(data); n += max(1, n/8) {
			if n > 64 && testing.Short() && n%7 != 0 {
				continue
			}
			in[fmt.Sprintf("%s[:%d]", base, n)] = data[:n]
		}
		// One bit flipped in each byte of the headers, and around the
		// image chunk header (after the ALPH chunk of a lossy+alpha file).
		offs := []int{}
		for off := 0; off < 48 && off < len(data); off++ {
			offs = append(offs, off)
		}
		if i := bytes.Index(data, []byte("VP8 ")); i > 48 {
			for off := i; off < i+20 && off < len(data); off++ {
				offs = append(offs, off)
			}
		}
		for _, off := range offs {
			for bit := 0; bit < 8; bit++ {
				if testing.Short() && bit%3 != 0 {
					continue
				}
				m := bytes.Clone(data)
				m[off] ^= 1 << bit
				in[fmt.Sprintf("%s^%d.%d", base, off, bit)] = m
			}
		}
		// Raw bitstreams (no RIFF header) and their truncations.
		for _, tag := range []string{"VP8 ", "VP8L"} {
			if i := bytes.Index(data, []byte(tag)); i >= 12 && i+8 <= len(data) {
				raw := data[i+8:]
				in[base+"/raw"] = raw
				for _, n := range []int{8, 10, 11, 16, 64, len(raw) / 2, len(raw) - 1} {
					if n > 0 && n < len(raw) {
						in[fmt.Sprintf("%s/raw[:%d]", base, n)] = raw[:n]
					}
				}
			}
		}
	}

	// Not WebP at all.
	for _, name := range []string{"source.jpg", "logo.jpg"} {
		data, err := os.ReadFile("../test_data/images/" + name)
		if err != nil {
			t.Fatal(err)
		}
		in[name] = data
	}
	img := image.NewNRGBA(image.Rect(0, 0, 300, 200))
	for i := range img.Pix {
		img.Pix[i] = byte(i * 13)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	in["png"] = buf.Bytes()
	buf = bytes.Buffer{}
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	in["gif"] = buf.Bytes()
	for n := 0; n <= 13; n++ {
		in[fmt.Sprintf("jpeg[:%d]", n)] = in["source.jpg"][:n]
	}
	in["text"] = bytes.Repeat([]byte("not a webp file at all "), 1000)
	big := make([]byte, 100<<10)
	copy(big, "RIFF\xf4\x8f\x01\x00WAVEfmt ")
	in["wav"] = big
	for _, size := range []uint32{0, 3, 4, 11, 0xfffffff7, 0xffffffff} {
		m := bytes.Clone(big)
		copy(m, "RIFF")
		binary.LittleEndian.PutUint32(m[4:], size)
		copy(m[8:], "WEBPVP8 ")
		in[fmt.Sprintf("riffsize%#x", size)] = m
	}
	return in
}

// TestNewDecoderStopsEarly checks that NewDecoder, which stops reading once
// the bytes read so far show that the input is not valid, returns exactly
// what reading all of the input returns (the error message, its status
// code and detailed message; or the same features and data), with every
// kind of reader, and that it reads all of every valid input.
func TestNewDecoderStopsEarly(t *testing.T) {
	early, total := 0, 0
	for name, data := range streamCorpus(t) {
		want := newStreamWant(data)
		for _, sr := range streamReaders(data, uint64(len(data))) {
			d, err := NewDecoder(sr.r, nil)
			if diff := want.diff(sr, d, err); diff != "" {
				t.Fatalf("%s, %s reader: %s", name, sr.kind, diff)
			}
			switch n := sr.count.n; {
			case err == nil && n != len(data):
				t.Fatalf("%s, %s reader: read %d of %d bytes of a valid input", name, sr.kind, n, len(data))
			case n > len(data):
				t.Fatalf("%s, %s reader: read %d of %d bytes", name, sr.kind, n, len(data))
			case n < len(data):
				early++
			}
			total++
		}
	}
	t.Logf("%d of %d inputs and readers stopped early", early, total)
}

// TestNewDecoderRejectsNonWebP checks how much of a non-WebP stream
// NewDecoder reads and allocates: the 12-byte header, not the 456 KB file.
func TestNewDecoderRejectsNonWebP(t *testing.T) {
	in := streamCorpus(t)
	for _, name := range []string{"source.jpg", "png", "gif", "text", "wav",
		"riffsize0x0", "riffsize0x3", "riffsize0x4", "riffsize0xb", "riffsize0xfffffff7", "riffsize0xffffffff"} {
		data := in[name]
		for _, sr := range streamReaders(data, 1) {
			if sr.kind == "known" {
				continue
			}
			_, err := NewDecoder(sr.r, nil)
			if status.CodeOf(err) != utils.Vp8StatusBitstreamError {
				t.Fatalf("%s, %s reader: error %v, want a bitstream error", name, sr.kind, err)
			}
			if n, limit := sr.count.n, 12; n > limit {
				t.Errorf("%s, %s reader: read %d of %d bytes, want <= %d", name, sr.kind, n, len(data), limit)
			}
		}
	}
	// It used to buffer all of it, in 1.1 MB of growing buffers.
	data := in["source.jpg"]
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	for i := 0; i < 10; i++ {
		_, _ = NewDecoder(struct{ io.Reader }{bytes.NewReader(data)}, nil)
	}
	runtime.ReadMemStats(&m1)
	if b := (m1.TotalAlloc - m0.TotalAlloc) / 10; b > 4096 {
		t.Errorf("NewDecoder of a %d-byte JPEG stream allocated %d bytes, want <= 4096", len(data), b)
	}
}

// TestNewDecoderFile checks NewDecoder on regular files, whose size is
// known: for every input of streamCorpus it returns what v2.0.3 returned,
// reads a valid file whole into one allocation, and reads only the 12-byte
// header of a file that is not WebP, before allocating anything for it.
func TestNewDecoderFile(t *testing.T) {
	name := filepath.Join(t.TempDir(), "in")
	open := func(data []byte) *os.File {
		t.Helper()
		if err := os.WriteFile(name, data, 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	in := streamCorpus(t)
	early := 0
	for key, data := range in {
		f := open(data)
		want, wantErr := refNewDecoder(f, nil)
		f.Close()
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		d, err := NewDecoder(f, nil)
		off, _ := f.Seek(0, io.SeekCurrent)
		f.Close()
		if diff := sameResult(d, err, want, wantErr); diff != "" {
			t.Fatalf("%s: %s", key, diff)
		}
		switch {
		case err == nil && cap(d.data) != len(data)+1:
			t.Fatalf("%s: cap %d, want %d (one allocation sized from the file)", key, cap(d.data), len(data)+1)
		case err == nil && off != int64(len(data)):
			t.Fatalf("%s: read %d of %d bytes of a valid file", key, off, len(data))
		case off < int64(len(data)):
			early++
		}
	}
	t.Logf("%d of %d files read in part", early, len(in))

	for _, key := range []string{"source.jpg", "logo.jpg", "png", "gif", "text",
		"riffsize0x0", "riffsize0xb", "riffsize0xfffffff7", "riffsize0xffffffff"} {
		f := open(in[key])
		_, err := NewDecoder(f, nil)
		off, _ := f.Seek(0, io.SeekCurrent)
		f.Close()
		if status.CodeOf(err) != utils.Vp8StatusBitstreamError || off != 12 {
			t.Errorf("%s: read %d of %d bytes, error %v; want 12 bytes and a bitstream error", key, off, len(in[key]), err)
		}
	}
	// v2.0.3 read all of it into a buffer as large as the file.
	data := in["source.jpg"]
	f := open(data)
	defer f.Close()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	for i := 0; i < 10; i++ {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		_, _ = NewDecoder(f, nil)
	}
	runtime.ReadMemStats(&m1)
	if b := (m1.TotalAlloc - m0.TotalAlloc) / 10; b > 4096 {
		t.Errorf("NewDecoder of a %d-byte JPEG file allocated %d bytes, want <= 4096", len(data), b)
	}
}

// TestNewDecoderReadError checks that an error of the reader is returned as
// is, and that it is not seen when the input has been rejected before it.
func TestNewDecoderReadError(t *testing.T) {
	errRead := errors.New("read failed")
	data := readFile(t, "webp-logo-lossy.webp")
	for _, n := range []int{0, 5, 12, 100, 4096, len(data) - 1} {
		for _, kind := range []string{"plain", "onebyte"} {
			var r io.Reader = io.MultiReader(bytes.NewReader(data[:n]), iotest.ErrReader(errRead))
			if kind == "onebyte" {
				r = iotest.OneByteReader(r)
			}
			if _, err := NewDecoder(r, nil); err != errRead {
				t.Errorf("%s reader failing after %d bytes: error %v, want %v", kind, n, err, errRead)
			}
		}
	}
	// io.ErrUnexpectedEOF in the 12-byte header ends the input like io.EOF,
	// as when io.ReadFull read the header; after it, it is an error.
	for _, n := range []int{0, 1, 4, 7, 11, 12, 13, 100} {
		for _, kind := range []string{"plain", "onebyte"} {
			mk := func() io.Reader {
				var r io.Reader = &failReader{r: bytes.NewReader(data[:n]), err: io.ErrUnexpectedEOF}
				if kind == "onebyte" {
					r = iotest.OneByteReader(r)
				}
				return r
			}
			_, wantErr := refNewDecoder(mk(), nil)
			if _, err := NewDecoder(mk(), nil); err == nil || err.Error() != wantErr.Error() {
				t.Errorf("%s reader ending with io.ErrUnexpectedEOF after %d bytes: error %v, want %v", kind, n, err, wantErr)
			}
			if (n < 12) == (wantErr == io.ErrUnexpectedEOF) {
				t.Errorf("after %d bytes: v2.0.3 returned %v", n, wantErr)
			}
		}
	}
	// A JPEG is rejected after its first 12 bytes, before the reader fails.
	jpg := readFile(t, "source.jpg")
	r := io.MultiReader(bytes.NewReader(jpg[:100]), iotest.ErrReader(errRead))
	_, err := NewDecoder(r, nil)
	_, wantErr := refNewDecoder(bytes.NewReader(jpg), nil)
	if err == nil || err.Error() != wantErr.Error() {
		t.Errorf("JPEG stream failing after 100 bytes: error %v, want %v", err, wantErr)
	}
}
