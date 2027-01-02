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
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"image"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/status"
)

// decodeIdentityDirs are the directories (from the repository root) whose
// .webp files TestDecodeIdentity decodes: stills of every kind (lossy with
// and without alpha, lossless, raw-looking and VP8X files, broken ones),
// and the animated fixtures, whose posters Decode returns.
var decodeIdentityDirs = []string{
	"test_data/images",
	"decoder/testdata",
	"decoder/testdata/anim",
	"internal/container/testdata",
	"internal/vp8/testdata",
	"internal/vp8l/testdata/alpha",
	"internal/vp8l/testdata/lossless",
}

// TestDecodeIdentity pins what Decode makes of the files of
// decodeIdentityDirs, as the release branch made it before decodeFrame
// (8f8f3bc, rows 1.0 to 1.4 on v2.1.0): the pixels (SHA-256) or the error
// text, with its detail, for every option the decoder has (filtering,
// upsampling, dithering, threads, flip, a crop of the whole frame and a
// part of it, downscaling and upscaling, and their mixes), and for
// truncated and corrupted copies of the small files. DecodeIntoContext
// into a dirty image, with a context that can be cancelled, must give
// what Decode gives. In -short mode only the files of at most 256K pixels
// are decoded.
//
// Set DECODER_PRINT_DECODE_HASHES to print the hashes.
func TestDecodeIdentity(t *testing.T) {
	files := decodeIdentityFiles(t)
	got := map[string]string{}
	for _, name := range files {
		data, err := os.ReadFile(filepath.Join("..", name))
		if err != nil {
			t.Fatal(err)
		}
		if testing.Short() && decodeIdentityArea(data) > 1<<18 {
			continue
		}
		h := sha256.New()
		for _, o := range decodeIdentityOptions(data) {
			decodeIdentityRun(t, h, name, data, o, true)
		}
		if len(data) <= 64<<10 {
			// Truncated and corrupted copies, without and with threads.
			var variants [][]byte
			for _, n := range []int{len(data) - 1, len(data) * 3 / 4, len(data) / 2} {
				if n > 0 {
					variants = append(variants, data[:n:n])
				}
			}
			for _, i := range []int{len(data) / 3, len(data) / 2, len(data) * 2 / 3, len(data) - 2} {
				if i >= 20 {
					c := slices.Clone(data)
					c[i] ^= 0x55
					variants = append(variants, c)
				}
			}
			for k, v := range variants {
				for _, o := range []*Options{nil, {UseThreads: true}} {
					fmt.Fprintf(h, "variant %d ", k)
					decodeIdentityRun(t, h, name, v, o, false)
				}
			}
		}
		got[name] = hex.EncodeToString(h.Sum(nil)[:8])
	}
	if os.Getenv("DECODER_PRINT_DECODE_HASHES") != "" {
		for _, name := range files {
			if h, ok := got[name]; ok {
				fmt.Printf("\t%q: %q,\n", name, h)
			}
		}
	}
	for _, name := range files {
		if _, ok := decodeIdentity[name]; !ok {
			t.Errorf("%s: no reference hash", name)
		}
	}
	if len(files) != len(decodeIdentity) {
		t.Errorf("%d files, %d reference hashes", len(files), len(decodeIdentity))
	}
	for name, h := range got {
		if want := decodeIdentity[name]; h != want {
			t.Errorf("%s: the decodes hash to %s, want %s", name, h, want)
		}
	}
	if !testing.Short() && len(got) != len(files) {
		t.Errorf("%d of %d files decoded", len(got), len(files))
	}
}

// decodeIdentityFiles lists the files of decodeIdentityDirs, from the
// repository root, sorted.
func decodeIdentityFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	for _, dir := range decodeIdentityDirs {
		m, err := filepath.Glob(filepath.Join("..", dir, "*.webp"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range m {
			files = append(files, filepath.ToSlash(strings.TrimPrefix(f, ".."+string(filepath.Separator))))
		}
	}
	slices.Sort(files)
	if len(files) < 100 {
		t.Fatalf("only %d files in %v", len(files), decodeIdentityDirs)
	}
	return files
}

// decodeIdentityArea returns the canvas area that the headers of data
// declare, 0 if they cannot be read.
func decodeIdentityArea(data []byte) int {
	d, err := NewDecoderBytes(data, nil)
	if err != nil {
		return 0
	}
	f := d.GetFeatures()
	return f.Width * f.Height
}

// decodeIdentityOptions returns the options TestDecodeIdentity decodes
// data with: each option alone, and mixes, with crops and scales taken
// from the size of the picture. A file whose headers do not give a size
// gets the options that do not depend on it.
func decodeIdentityOptions(data []byte) []*Options {
	opts := []*Options{
		nil,
		{UseThreads: true},
		{NoFancyUpsampling: true},
		{BypassFiltering: true},
		{DitheringStrength: 100, AlphaDitheringStrength: 100},
		{DitheringStrength: 50, UseThreads: true},
		{Flip: true},
		{Flip: true, UseThreads: true, NoFancyUpsampling: true},
	}
	d, err := NewDecoderBytes(data, nil)
	if err != nil {
		return opts
	}
	f := d.GetFeatures()
	w, h := f.Width, f.Height
	if w*h > 1<<26 {
		// The bombs: a corner, a small scale, and the whole frame only
		// with the default options and threads (an output of up to 1 GB,
		// when they get that far).
		corner := image.Rectangle{Max: image.Pt(16, 16)}
		return []*Options{nil, {UseThreads: true}, {Crop: corner}, {Crop: corner, UseThreads: true}, {Scale: image.Rectangle{Max: image.Pt(64, 64)}}}
	}
	whole := image.Rectangle{Max: image.Pt(w, h)}
	part := image.Rectangle{Min: image.Pt(w/3, h/5), Max: image.Pt(max(1, w/2), max(1, h/2))}
	half := image.Rectangle{Max: image.Pt(max(1, w/2), max(1, h/3))}
	opts = append(opts,
		&Options{Crop: whole},
		&Options{Crop: whole, Flip: true, UseThreads: true},
		&Options{Crop: part},
		&Options{Crop: part, Flip: true, UseThreads: true, BypassFiltering: true},
		&Options{Scale: half},
		&Options{Scale: half, Flip: true, UseThreads: true},
		&Options{Crop: part, Scale: half},
	)
	if w*h <= 1<<20 {
		up := image.Rectangle{Max: image.Pt(w*3/2+1, h+1)}
		opts = append(opts, &Options{Scale: up}, &Options{Scale: up, Flip: true, AlphaDitheringStrength: 80})
	}
	return opts
}

// decodeIdentityRun decodes data with o and writes the outcome to h:
// the size and SHA-256 of the pixels, or the error with its detail
// (exact) or its status code only (for threaded decodes of broken
// files, where a helper may stop on another error first). It then
// decodes again with DecodeIntoContext into a dirty image, with a
// context that can be cancelled, and fails the test if the outcome
// differs.
//
// The whole frame of a bomb (and of its truncated and corrupted copies)
// is an output of up to 1 GiB, so for those each output is freed, and
// returned to the operating system, before the next decode (compare
// TestAlphaDecodedWithVP8Rows): on 32-bit targets the next GC goal
// (twice the live heap seen while a frame was being filled) would
// otherwise exceed the address space, and on 64-bit ones the test would
// keep about 3 GB resident instead of about 1 GB.
func decodeIdentityRun(t *testing.T, h hash.Hash, name string, data []byte, o *Options, exact bool) {
	t.Helper()
	huge := decodeIdentityArea(data) > 1<<24
	outcome := func(img *image.NRGBA, err error) string {
		if err != nil {
			s := "error " + status.CodeOf(err).String()
			if exact || o == nil || !o.UseThreads {
				s = "error " + err.Error()
				if u := errors.Unwrap(err); u != nil {
					s += " | " + u.Error()
				}
			}
			return s
		}
		sum := sha256.Sum256(img.Pix)
		return fmt.Sprintf("%v %d %x", img.Rect, img.Stride, sum)
	}
	var want string
	d, err := NewDecoderBytes(data, o)
	if err != nil {
		want = "new " + outcome(nil, err)
	} else {
		// Each decode in a function of its own, so that its output is
		// unreachable once the function returns.
		reclaim := func() {
			if huge {
				debug.FreeOSMemory()
			}
		}
		reclaim()
		want = func() string {
			img, err := d.Decode()
			var m *image.NRGBA
			if err == nil {
				m = img.(*image.NRGBA)
			}
			return outcome(m, err)
		}()
		reclaim()
		got := func() string {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			dst := &image.NRGBA{Pix: make([]byte, 64, 1<<16)}
			for i := range dst.Pix[:cap(dst.Pix)] {
				dst.Pix[:cap(dst.Pix)][i] = byte(i)
			}
			into, err := d.DecodeIntoContext(ctx, dst)
			return outcome(into, err)
		}()
		reclaim()
		if got != want {
			t.Errorf("%s %+v: DecodeIntoContext: %s, Decode: %s", name, o, got, want)
		}
	}
	// The fields one by one, so that a field added to Options later does
	// not change the hashes.
	var desc string
	if o != nil {
		desc = fmt.Sprintf("bypass %v nofancy %v crop %v scale %v threads %v flip %v dither %d alpha dither %d",
			o.BypassFiltering, o.NoFancyUpsampling, o.Crop, o.Scale, o.UseThreads, o.Flip, o.DitheringStrength, o.AlphaDitheringStrength)
	}
	var n [8]byte
	binary.LittleEndian.PutUint64(n[:], uint64(len(data)))
	h.Write(n[:])
	fmt.Fprintf(h, "%s: %s\n", desc, want)
}

// decodeIdentity holds, for each file of decodeIdentityFiles, the first 8
// bytes of the SHA-256 of what TestDecodeIdentity writes for it, as the
// release branch decoded it before decodeFrame (8f8f3bc). The hashes of
// the animated files have changed since, on purpose: 8f8f3bc said that
// animations are not supported, and row 1.7 decodes their posters (frame
// 1 on a transparent canvas, the first image of libwebp's WebPAnimDecoder,
// which TestDecodePoster checks against anim_raw), with the errors of the
// demuxer for the files it refuses. The default MaxPixels (1<<28) refuses
// the corrupted copy of craft_zero_frames.webp with the byte at len/3
// flipped, which declares a canvas of 356518912 pixels, with a
// *LimitError (VP8_STATUS_OUT_OF_MEMORY) before the demuxer runs. The
// hashes of the still pictures are those of 8f8f3bc; those of
// mux_keyframe_chain.webp, spr_clear_opaque_*.webp and gif_ticker.webp,
// fixtures added later, are those of their posters when they were added.
var decodeIdentity = map[string]string{
	"decoder/testdata/alpha_bomb_vp8_truncated.webp":            "11b26fdadff761b6",
	"decoder/testdata/alpha_truncated_both.webp":                "56a8693cdfa32c91",
	"decoder/testdata/anim/craft_alph_unknown_vp8.webp":         "a5590fa35e9527ef",
	"decoder/testdata/anim/craft_alph_vp8l.webp":                "10268d32218f7b9d",
	"decoder/testdata/anim/craft_anim_flag_off.webp":            "862aad20cf1175d2",
	"decoder/testdata/anim/craft_anmf_dims_mismatch.webp":       "3ebf5adf1b5bdeab",
	"decoder/testdata/anim/craft_frame_exceeds_canvas.webp":     "45c71ed895c855b4",
	"decoder/testdata/anim/craft_no_anim_chunk.webp":            "4f4ad3ee13dfc509",
	"decoder/testdata/anim/craft_offset_exceeds_canvas.webp":    "6d476fff6b84e4ae",
	"decoder/testdata/anim/craft_truncated.webp":                "22b5d7eda80910a6",
	"decoder/testdata/anim/craft_unknown_in_anmf.webp":          "6b981d6035a42e25",
	"decoder/testdata/anim/craft_vp8l_alpha_hint_off.webp":      "120521c13a26f983",
	"decoder/testdata/anim/craft_vp8l_alpha_hint_off_sub.webp":  "3ebf5adf1b5bdeab",
	"decoder/testdata/anim/craft_vp8l_garbage_frame1.webp":      "f2ff5b5a63bf17bc",
	"decoder/testdata/anim/craft_vp8l_garbage_frame2.webp":      "3ebf5adf1b5bdeab",
	"decoder/testdata/anim/craft_vp8x_alpha_flag_off.webp":      "8e057fa1dc13c4fa",
	"decoder/testdata/anim/craft_zero_frames.webp":              "bebe86defb2dc3c6",
	"decoder/testdata/anim/gif_lossy.webp":                      "4caa4944bfc82e0f",
	"decoder/testdata/anim/gif_ticker.webp":                     "f41f1e313868ce61",
	"decoder/testdata/anim/mux_bg_then_fa.webp":                 "120521c13a26f983",
	"decoder/testdata/anim/mux_blend_over_opaque.webp":          "3ebf5adf1b5bdeab",
	"decoder/testdata/anim/mux_blend_translucent.webp":          "cfd7ed200791e974",
	"decoder/testdata/anim/mux_durations_loop_bg.webp":          "a33a124d266ee970",
	"decoder/testdata/anim/mux_findblendrange.webp":             "120521c13a26f983",
	"decoder/testdata/anim/mux_keyframe_chain.webp":             "91fcc3904210928e",
	"decoder/testdata/anim/mux_keyframe_dispose.webp":           "590c336d54aa2e5a",
	"decoder/testdata/anim/mux_keyframe_full.webp":              "2bfe46c9ca42cae7",
	"decoder/testdata/anim/mux_odd_offsets.webp":                "1d9c5dbac0b79523",
	"decoder/testdata/anim/mux_wide_lossy.webp":                 "4c3ee2c92bbccc66",
	"decoder/testdata/anim/mux_wide_lossy_full.webp":            "be5590d2d740d314",
	"decoder/testdata/anim/seq_lossless_exact.webp":             "d7534e025e01dcc0",
	"decoder/testdata/anim/seq_minsize_dur.webp":                "ee789760f4224f67",
	"decoder/testdata/anim/spr_clear_lossy.webp":                "8e057fa1dc13c4fa",
	"decoder/testdata/anim/spr_clear_mixed_k12.webp":            "4bb4c001cf12bb80",
	"decoder/testdata/anim/spr_clear_opaque_lossless.webp":      "40209c59f8991adf",
	"decoder/testdata/anim/spr_clear_opaque_lossy.webp":         "1cf707ab79de0aa5",
	"decoder/testdata/bigvalue_flip.webp":                       "d2446c76f4e1b302",
	"decoder/testdata/bigvalue_truncated.webp":                  "15f6b494304f4712",
	"decoder/testdata/huge_alpha.webp":                          "d552f3b8c096c9de",
	"decoder/testdata/huge_lossless_patched.webp":               "c8d006661cfd203d",
	"decoder/testdata/huge_lossy_patched.webp":                  "0759cf48638ae625",
	"decoder/testdata/webpmux_alpha.webp":                       "16d72c5363cda3a0",
	"decoder/testdata/webpmux_anim.webp":                        "503fdcc15a20dcdd",
	"decoder/testdata/webpmux_lossless.webp":                    "c302c2f65bc05bce",
	"decoder/testdata/webpmux_lossy.webp":                       "f04f3167af28b081",
	"internal/container/testdata/anim.webp":                     "f52c5f5f61375130",
	"internal/container/testdata/grad_17x33_q70.webp":           "1e4fee49f3ad97a6",
	"internal/container/testdata/grada_17x33_ll.webp":           "efbfd081c6525896",
	"internal/container/testdata/grada_17x33_q70.webp":          "1eea09e355268053",
	"internal/container/testdata/grada_1x1_ll.webp":             "de3abf512ff44fd4",
	"internal/container/testdata/grada_3x7_q70.webp":            "a9b231d1885a8251",
	"internal/container/testdata/meta_exif.webp":                "378cffbc84ee52fa",
	"internal/container/testdata/meta_xmp.webp":                 "501af6698268b682",
	"internal/vp8/testdata/alpha_64x48_a.webp":                  "f61b0283150785ff",
	"internal/vp8/testdata/grad_129x65_o7.webp":                 "a6331721cde0f2b3",
	"internal/vp8/testdata/grad_250x199_o9.webp":                "5f938fbb9c0f6f7a",
	"internal/vp8/testdata/grad_2x2_o7.webp":                    "852538953d86165c",
	"internal/vp8/testdata/grad_3x7_o5.webp":                    "6c04f0608477d6e7",
	"internal/vp8/testdata/mix_129x65_p2s.webp":                 "a34d04ee1b49749c",
	"internal/vp8/testdata/mix_17x33_p3.webp":                   "5442b45b36965f58",
	"internal/vp8/testdata/mix_1x1_o0.webp":                     "7c5c00ed34730601",
	"internal/vp8/testdata/mix_1x300_o6.webp":                   "2295da4a224b17bf",
	"internal/vp8/testdata/mix_250x199_o4.webp":                 "e07bda3493d76e4e",
	"internal/vp8/testdata/mix_31x17_o8.webp":                   "c6fa659fee3d3622",
	"internal/vp8/testdata/mix_64x48_p1.webp":                   "797587d20675c6b1",
	"internal/vp8/testdata/noise_1000x1_o2.webp":                "5a700a9a765ee362",
	"internal/vp8/testdata/noise_129x65_o7.webp":                "4c78f5cd807a90ff",
	"internal/vp8/testdata/noise_64x48_o1.webp":                 "656a7c2562728215",
	"internal/vp8l/testdata/alpha/alpha_257x129_aq30.webp":      "5992ab2225df19d4",
	"internal/vp8l/testdata/alpha/alpha_64x64_aq10.webp":        "b4d7eb324855bc6c",
	"internal/vp8l/testdata/alpha/alpha_64x64_aq30.webp":        "9df781db48e49e73",
	"internal/vp8l/testdata/alpha/alpha_64x64_aq60f.webp":       "c99fd35327b93d2a",
	"internal/vp8l/testdata/alpha/alpha_64x64_best.webp":        "56ac106f4184b79d",
	"internal/vp8l/testdata/alpha/alpha_64x64_fast.webp":        "dc62f4146c8583e1",
	"internal/vp8l/testdata/alpha/alpha_64x64_none.webp":        "dc62f4146c8583e1",
	"internal/vp8l/testdata/alpha/pal3_17x33_aq10.webp":         "b6ce287ab2ca2ca8",
	"internal/vp8l/testdata/alpha/pal4_257x129_aq10.webp":       "ad717268e40a2946",
	"internal/vp8l/testdata/lossless/alpha_17x33_nl60.webp":     "31b596815754fbc2",
	"internal/vp8l/testdata/lossless/alpha_17x33_z0.webp":       "82ca2dbeacba8b0d",
	"internal/vp8l/testdata/lossless/alpha_257x129_z6.webp":     "3e0c1f2a35efd9a1",
	"internal/vp8l/testdata/lossless/alpha_3x7_z6.webp":         "5e4377f09ccb6cb6",
	"internal/vp8l/testdata/lossless/alpha_64x64_exact_z9.webp": "f95b76d81c7c68d5",
	"internal/vp8l/testdata/lossless/grad_1000x1_z0.webp":       "0fa07c0c1ccbc35a",
	"internal/vp8l/testdata/lossless/grad_1x1000_exact_z9.webp": "ca42067be6351d33",
	"internal/vp8l/testdata/lossless/grad_1x1_z6.webp":          "aa86c2056e6b9cdc",
	"internal/vp8l/testdata/lossless/grad_257x129_nl20.webp":    "9dad30a845069562",
	"internal/vp8l/testdata/lossless/grad_257x129_z1.webp":      "15d9087acaa2f911",
	"internal/vp8l/testdata/lossless/noise_17x33_z6.webp":       "0a76ec03da536a73",
	"internal/vp8l/testdata/lossless/noise_64x64_exact_z9.webp": "e42245275422b710",
	"internal/vp8l/testdata/lossless/noise_64x64_z0.webp":       "d1abc1a5c9e5a555",
	"internal/vp8l/testdata/lossless/noise_64x64_z3.webp":       "49f3f7ebd91a969a",
	"internal/vp8l/testdata/lossless/pal16_500x375_z2.webp":     "c56d4fe3f6a22b85",
	"internal/vp8l/testdata/lossless/pal16_64x64_z6.webp":       "b852dc4838bcfe31",
	"internal/vp8l/testdata/lossless/pal200_257x129_z8.webp":    "118d8db33cada601",
	"internal/vp8l/testdata/lossless/pal200_64x64_z6.webp":      "d0ff9c8f216d22f3",
	"internal/vp8l/testdata/lossless/pal2_1000x1_z6.webp":       "0d36f03820496501",
	"internal/vp8l/testdata/lossless/pal2_257x129_z6.webp":      "31611905e2e81d61",
	"internal/vp8l/testdata/lossless/pal3_1x1000_z6.webp":       "337e7a842306543a",
	"internal/vp8l/testdata/lossless/pal4_17x33_exact_z9.webp":  "2db982dd3b401d98",
	"internal/vp8l/testdata/lossless/slide_16383x110.webp":      "cb58c7bfc7cb2446",
	"internal/vp8l/testdata/lossless/slide_2000x1000.webp":      "53f81ad10846459c",
	"test_data/images/100x150_lossless.webp":                    "de3e55fee3a7af44",
	"test_data/images/100x150_lossy.webp":                       "82333c68d3ec39ff",
	"test_data/images/invalid.webp":                             "5c1e263e118cd1db",
	"test_data/images/m4_q75.webp":                              "cb981ff97d7c8fbe",
	"test_data/images/webp-logo-lossless.webp":                  "1d55338a8cd34d2a",
	"test_data/images/webp-logo-lossy.webp":                     "b856c862146c3d7d",
}
