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
	"fmt"
	"image"
	"math"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/encoder"
	"github.com/kolesa-team/go-webp/v2/internal/alpha"
	"github.com/kolesa-team/go-webp/v2/internal/workers"
)

// lossyAlphaPicture returns a w x h picture whose colours and alpha vary
// with k, for lossy frames with alpha.
func lossyAlphaPicture(w, h, k int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			p := img.Pix[y*img.Stride+4*x:]
			p[0], p[1], p[2], p[3] = byte(x+3*k), byte(y-k), byte(x*y/97+k), 255
			if (x+y+5*k)%50 < 9 {
				p[3] = byte(x*7 + k)
			}
		}
	}
	return img
}

// lossyAlphaChunks returns the ALPH and VP8 chunks of img encoded lossy at
// quality 80, with the alpha plane compressed (1, losslessly) or not (0)
// and filtered with the encoder's filter (0 none, 1 fast, 2 best; the
// encoder does not filter raw planes). With levels the ALPH header claims
// quantized levels, so that alpha dithering smooths the whole plane.
func lossyAlphaChunks(t testing.TB, img *image.NRGBA, compression, filter int, levels bool) []byte {
	t.Helper()
	o, err := encoder.NewLossyEncoderOptions(encoder.PresetDefault, 80)
	if err != nil {
		t.Fatal(err)
	}
	o.AlphaCompression, o.AlphaFiltering = compression, filter
	var buf bytes.Buffer
	if err := encodeTo(&buf, img, o); err != nil {
		t.Fatal(err)
	}
	c := stillImageChunks(buf.Bytes())
	if string(c[:4]) != "ALPH" || int(c[8]&3) != compression {
		t.Fatalf("no ALPH chunk of compression %d: %q", compression, c[:9])
	}
	if levels {
		c[8] |= 0x10
	}
	return c
}

// rawAlphaChunks returns the ALPH and VP8 chunks of img encoded lossy at
// quality 80, with the alpha plane raw and filtered with filter (package
// alpha), which the encoder does not do.
func rawAlphaChunks(t testing.TB, img *image.NRGBA, filter int) []byte {
	t.Helper()
	c := lossyAlphaChunks(t, img, 0, 0, false)
	n := int(binary.LittleEndian.Uint32(c[4:]))
	vp8 := c[8+n+n&1:]
	w, h := img.Rect.Dx(), img.Rect.Dy()
	plane := make([]byte, w*h)
	for i := range plane {
		plane[i] = img.Pix[4*i+3]
	}
	alph := make([]byte, 1+w*h)
	alph[0] = byte(filter << 2)
	alpha.Filter(filter, plane, w, h, w, alph[1:], w)
	return append(riffChunk("ALPH", alph), vp8...)
}

// staticPin is the cost of one call: allocations and bytes.
type staticPin struct{ allocs, bytes uint64 }

// staticPins are the allocations and bytes of one-shot decodes, measured
// on arm64 before the AnimationDecoder kept the working memory of lossy
// frames and of their alpha planes: that memory is the AnimationDecoder's,
// and Decode must not pay for it. A key is "input/options/entry point".
var staticPins = map[string]staticPin{
	"alpha-100x150/crop/Decode":                {9, 21232},
	"alpha-100x150/crop/DecodeNYCbCrA":         {8, 13168},
	"alpha-100x150/dither/Decode":              {9, 66288},
	"alpha-100x150/dither/DecodeNYCbCrA":       {8, 41840},
	"alpha-100x150/flip/Decode":                {10, 66768},
	"alpha-100x150/none/Decode":                {9, 66288},
	"alpha-100x150/none/DecodeNYCbCrA":         {8, 41840},
	"alpha-100x150/scale/Decode":               {12, 315168},
	"alpha-100x150/threads/Decode":             {9, 66288},
	"alpha-100x150/threads/DecodeNYCbCrA":      {8, 41840},
	"alpha-levels/crop/Decode":                 {9, 21232},
	"alpha-levels/crop/DecodeNYCbCrA":          {8, 13168},
	"alpha-levels/dither/Decode":               {9, 1229552},
	"alpha-levels/dither/DecodeNYCbCrA":        {8, 770928},
	"alpha-levels/flip/Decode":                 {10, 1232304},
	"alpha-levels/none/Decode":                 {9, 1229552},
	"alpha-levels/none/DecodeNYCbCrA":          {8, 770928},
	"alpha-levels/scale/Decode":                {12, 315168},
	"alpha-levels/threads/Decode":              {22, 1230728},
	"alpha-levels/threads/DecodeNYCbCrA":       {21, 772104},
	"alpha-lossless/crop/Decode":               {9, 21232},
	"alpha-lossless/crop/DecodeNYCbCrA":        {8, 13168},
	"alpha-lossless/dither/Decode":             {9, 1229552},
	"alpha-lossless/dither/DecodeNYCbCrA":      {8, 770928},
	"alpha-lossless/flip/Decode":               {10, 1232304},
	"alpha-lossless/none/Decode":               {9, 1229552},
	"alpha-lossless/none/DecodeNYCbCrA":        {8, 770928},
	"alpha-lossless/scale/Decode":              {12, 315168},
	"alpha-lossless/threads/Decode":            {22, 1230728},
	"alpha-lossless/threads/DecodeNYCbCrA":     {21, 772104},
	"alpha-raw-filtered/crop/Decode":           {8, 21184},
	"alpha-raw-filtered/crop/DecodeNYCbCrA":    {7, 13120},
	"alpha-raw-filtered/dither/Decode":         {8, 1229504},
	"alpha-raw-filtered/dither/DecodeNYCbCrA":  {7, 770880},
	"alpha-raw-filtered/flip/Decode":           {9, 1232256},
	"alpha-raw-filtered/none/Decode":           {8, 1229504},
	"alpha-raw-filtered/none/DecodeNYCbCrA":    {7, 770880},
	"alpha-raw-filtered/scale/Decode":          {11, 315120},
	"alpha-raw-filtered/threads/Decode":        {21, 1230680},
	"alpha-raw-filtered/threads/DecodeNYCbCrA": {20, 772056},
	"alpha-raw/crop/Decode":                    {8, 21184},
	"alpha-raw/crop/DecodeNYCbCrA":             {7, 13120},
	"alpha-raw/dither/Decode":                  {8, 1229504},
	"alpha-raw/dither/DecodeNYCbCrA":           {7, 770880},
	"alpha-raw/flip/Decode":                    {9, 1232256},
	"alpha-raw/none/Decode":                    {8, 1229504},
	"alpha-raw/none/DecodeNYCbCrA":             {7, 770880},
	"alpha-raw/scale/Decode":                   {11, 315120},
	"alpha-raw/threads/Decode":                 {15, 1230008},
	"alpha-raw/threads/DecodeNYCbCrA":          {14, 771384},
	"lossless/crop/Decode":                     {6, 20976},
	"lossless/dither/Decode":                   {6, 1229232},
	"lossless/flip/Decode":                     {7, 1231984},
	"lossless/none/Decode":                     {6, 1229232},
	"lossless/scale/Decode":                    {6, 313488},
	"lossless/threads/Decode":                  {14, 1230016},
	"lossy/crop/Decode":                        {6, 20912},
	"lossy/crop/DecodeNYCbCrA":                 {6, 12864},
	"lossy/dither/Decode":                      {6, 1229232},
	"lossy/dither/DecodeNYCbCrA":               {6, 770624},
	"lossy/flip/Decode":                        {7, 1231984},
	"lossy/none/Decode":                        {6, 1229232},
	"lossy/none/DecodeNYCbCrA":                 {6, 770624},
	"lossy/scale/Decode":                       {9, 314848},
	"lossy/threads/Decode":                     {13, 1229736},
	"lossy/threads/DecodeNYCbCrA":              {13, 771128},
	"poster/crop/Decode":                       {10, 21344},
	"poster/dither/Decode":                     {10, 1229600},
	"poster/flip/Decode":                       {11, 1232352},
	"poster/none/Decode":                       {10, 1229600},
	"poster/scale/Decode":                      {10, 313856},
	"poster/threads/Decode":                    {23, 1230776},
}

// scaleTableSlack is the bytes that a Scale may allocate beyond its pin,
// measured on arm64 (NEON): the kernel tables of the rescalers differ
// with the architecture and the x86 level (internal/resample,
// archTableSize; 256 bytes more on amd64 at the SSE4.1 level, a few KiB
// with AVX-512 VBMI).
const scaleTableSlack = 16 << 10

// TestDecodeAllocsPinned checks that one-shot decodes of still pictures
// and posters allocate no more than they did before AnimationDecoder
// kept its own lossy and alpha working memory (staticPins): lossy
// pictures with and without alpha (compressed and filtered, raw, raw and
// filtered, quantized levels), lossless pictures and the poster of a
// lossy+alpha animation, without options, with threads, Crop, Scale,
// Flip and dithering, through Decode and, for lossy pictures,
// DecodeNYCbCrA. It runs on one P with the collector off, after the
// pools are warm, so that the counts are exact; the bytes are pinned on
// 64-bit targets.
func TestDecodeAllocsPinned(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops items at random under the race detector")
	}
	const w, h = 640, 480
	pic := lossyAlphaPicture(w, h, 1)
	opaque := image.NewNRGBA(pic.Rect)
	copy(opaque.Pix, pic.Pix)
	for i := 3; i < len(opaque.Pix); i += 4 {
		opaque.Pix[i] = 255
	}
	still := func(chunks []byte) []byte {
		if string(chunks[:4]) == "VP8L" {
			return riffFile(chunks)
		}
		return riffFile(append(vp8xChunk(0x10, w, h), chunks...))
	}
	inputs := []struct {
		name string
		data []byte
	}{
		{"lossy", riffFile(posterFrameChunks(t, opaque, false))},
		{"alpha-lossless", still(lossyAlphaChunks(t, pic, 1, 1, false))},
		{"alpha-raw", still(lossyAlphaChunks(t, pic, 0, 0, false))},
		{"alpha-raw-filtered", still(rawAlphaChunks(t, pic, alpha.FilterGradient))},
		{"alpha-levels", still(lossyAlphaChunks(t, pic, 1, 0, true))},
		{"alpha-100x150", readFile(t, "100x150_lossy.webp")},
		{"lossless", riffFile(posterFrameChunks(t, pic, true))},
		{"poster", animFile(w, h, animFrame{0, 0, w, h, lossyAlphaChunks(t, pic, 1, 1, false)},
			animFrame{0, 0, w, h, lossyAlphaChunks(t, lossyAlphaPicture(w, h, 2), 1, 1, false)})},
	}
	options := []struct {
		name string
		o    Options
	}{
		{"none", Options{}},
		{"threads", Options{UseThreads: true}},
		{"crop", Options{Crop: cropOpt(9, 13, 60, 80)}},
		{"scale", Options{Scale: image.Rect(0, 0, 320, 240)}},
		{"flip", Options{Flip: true}},
		{"dither", Options{DitheringStrength: 50, AlphaDitheringStrength: 60}},
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	// Helpers start on the one P, so the threaded paths run too.
	defer workers.SetLimitForTest(workers.SetLimitForTest(4))
	got := map[string]staticPin{}
	for _, in := range inputs {
		for _, opt := range options {
			o := opt.o
			entries := []struct {
				name string
				f    func(d *Decoder) error
			}{
				{"Decode", func(d *Decoder) error { _, err := d.Decode(); return err }},
			}
			if strings.HasPrefix(in.name, "alpha") || in.name == "lossy" {
				if o.Scale.Empty() && !o.Flip {
					entries = append(entries, struct {
						name string
						f    func(d *Decoder) error
					}{"DecodeNYCbCrA", func(d *Decoder) error { _, err := d.DecodeNYCbCrA(); return err }})
				}
			}
			for _, e := range entries {
				call := func() {
					d, err := NewDecoderBytes(in.data, &o)
					if err == nil {
						err = e.f(d)
					}
					if err != nil {
						t.Fatalf("%s/%s/%s: %v", in.name, opt.name, e.name, err)
					}
				}
				call()
				call()
				allocs := testing.AllocsPerRun(5, call)
				// The least of two measures. With the collector off, a
				// one-off allocation can still land in a measure: the
				// next sentinel of package bufpool's GC hook (8 bytes, on
				// the finalizer goroutine, when a collection of the setup
				// ends just before the switch to one P), or one of the
				// runtime's own. It lands in one of the two at most.
				perCall := uint64(math.MaxUint64)
				for range 2 {
					var m0, m1 runtime.MemStats
					runtime.ReadMemStats(&m0)
					for range 5 {
						call()
					}
					runtime.ReadMemStats(&m1)
					perCall = min(perCall, (m1.TotalAlloc-m0.TotalAlloc)/5)
				}
				got[in.name+"/"+opt.name+"/"+e.name] = staticPin{uint64(allocs), perCall}
			}
		}
	}
	var keys []string
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var table strings.Builder
	for _, k := range keys {
		g := got[k]
		fmt.Fprintf(&table, "\t%q: {%d, %d},\n", k, g.allocs, g.bytes)
		p, ok := staticPins[k]
		limit := p.bytes
		if strings.Contains(k, "/scale/") {
			// The tables of the rescaler's kernels depend on the
			// architecture and the SIMD level (archTableSize).
			limit += scaleTableSlack
		}
		switch {
		case !ok:
			t.Errorf("%s: no pin (%d allocations, %d bytes)", k, g.allocs, g.bytes)
		case g.allocs > p.allocs:
			t.Errorf("%s: %d allocations, pinned at %d", k, g.allocs, p.allocs)
		case strconv.IntSize == 64 && g.bytes > limit:
			t.Errorf("%s: %d bytes, pinned at %d", k, g.bytes, limit)
		}
	}
	if t.Failed() || testing.Verbose() {
		t.Logf("measured:\n%s", table.String())
	}
}
