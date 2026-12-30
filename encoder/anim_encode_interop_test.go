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

//go:build interop

package encoder

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// interopTool returns the path of a libwebp 1.6.0 tool: the file the
// variable env names, else name from PATH, whose -version must print
// version. It is required when env, ANIM_RAW or CI is set; the test is
// skipped without it otherwise.
func interopTool(t *testing.T, env, name, version string) string {
	t.Helper()
	if p := os.Getenv(env); p != "" {
		name = p
	}
	bin, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv(env) != "" || os.Getenv("ANIM_RAW") != "" || os.Getenv("CI") != "" {
			t.Fatalf("%s: %v; %s, ANIM_RAW or CI is set, so libwebp's tools must be there", name, err, env)
		}
		t.Skipf("%s: %v", name, err)
	}
	out, err := exec.Command(bin, "-version").CombinedOutput()
	if got := strings.TrimSpace(string(out)); err != nil || got != version {
		t.Fatalf("%s -version = %q, %v; want %q", bin, got, err, version)
	}
	return bin
}

// libwebpAnim runs anim_raw (decoder/testdata/anim/anim_raw.c), libwebp's
// WebPAnimDecoder, on data and returns the lines of its info.txt and the
// canvases it wrote, w*h*4 bytes of RGBA each.
func libwebpAnim(t *testing.T, bin string, data []byte) ([]string, [][]byte) {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.webp")
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := exec.Command(bin, in, dir).CombinedOutput(); err != nil {
		t.Fatalf("anim_raw: %v\n%s", err, msg)
	}
	info, err := os.ReadFile(filepath.Join(dir, "info.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var canvases [][]byte
	for k := 0; ; k++ {
		pam, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("frame_%04d.pam", k)))
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		end := bytes.Index(pam, []byte("ENDHDR\n"))
		if end < 0 {
			t.Fatalf("frame_%04d.pam is not a PAM file", k)
		}
		canvases = append(canvases, pam[end+len("ENDHDR\n"):])
	}
	return strings.Split(strings.TrimSpace(string(info)), "\n"), canvases
}

// webpinfoOutput runs webpinfo -diag on data: it must find no error. It
// returns the warnings.
func webpinfoOutput(t *testing.T, bin string, data []byte) []string {
	t.Helper()
	in := filepath.Join(t.TempDir(), "in.webp")
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	var o, e bytes.Buffer
	cmd := exec.Command(bin, "-diag", "-bitstream_info", in)
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil || !strings.Contains(o.String(), "No error detected.") {
		t.Fatalf("webpinfo: %v\n%s\n%s", err, o.String(), e.String())
	}
	var warnings []string
	for _, l := range strings.Split(e.String(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			warnings = append(warnings, l)
		}
	}
	return warnings
}

// webpmuxMetadata returns the ICC profile, EXIF and XMP chunks that
// webpmux -get extracts from data, which has the three of them.
func webpmuxMetadata(t *testing.T, bin string, data []byte) utils.Metadata {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.webp")
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	get := func(what string) []byte {
		out := filepath.Join(dir, what)
		if msg, err := exec.Command(bin, "-get", what, in, "-o", out).CombinedOutput(); err != nil {
			t.Fatalf("webpmux -get %s: %v\n%s", what, err, msg)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	return utils.Metadata{ICCProfile: get("icc"), EXIF: get("exif"), XMP: get("xmp")}
}

// interopAnimCase is an animation to encode and check with libwebp.
type interopAnimCase struct {
	name string
	w, h int
	o    *Options
	a    *AnimationOptions
	in   *animFrames
}

func interopAnimCases(t *testing.T) []interopAnimCase {
	exact, _ := NewLosslessEncoderOptions(PresetDefault, 2)
	exact.Exact = 1
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 6)
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 75)
	lossy30, _ := NewLossyEncoderOptions(PresetPhoto, 30)
	lossy30.Method = 6
	var cs []interopAnimCase
	a := &AnimationOptions{LoopCount: 7, Background: color.NRGBA{200, 10, 20, 128}}
	for k, s := range [][2]int{{1, 1}, {2, 3}, {17, 9}, {64, 48}, {97, 61}} {
		for _, o := range []*Options{exact, lossless, lossy, lossy30} {
			cs = append(cs, interopAnimCase{fmt.Sprintf("random %dx%d lossless=%v exact=%d q%v", s[0], s[1], o.Lossless, o.Exact, o.Quality),
				s[0], s[1], o, a, randomAnim(uint64(100+k), s[0], s[1], 16)})
		}
	}
	bg := corpusBackground(t, 480, 320)
	for _, sprite := range []bool{true, false} {
		in := &animFrames{}
		for _, f := range spriteFadeFrames(bg, 8, sprite) {
			in.add(f, time.Second/24)
		}
		for _, o := range []*Options{exact, lossy} {
			cs = append(cs, interopAnimCase{fmt.Sprintf("spritefade sprite=%v lossless=%v", sprite, o.Lossless), 480, 320, o, nil, in})
		}
	}
	// K9: an opaque box on a transparent canvas, which changes color in
	// place.
	in := &animFrames{}
	for _, r := range []byte{200, 100, 50} {
		img := image.NewNRGBA(image.Rect(0, 0, 64, 48))
		draw.Draw(img, image.Rect(20, 12, 44, 30), image.NewUniform(color.NRGBA{r, 100, 50, 255}), image.Point{}, draw.Src)
		in.add(img, 100*time.Millisecond)
	}
	for _, o := range []*Options{lossless, lossy} {
		cs = append(cs, interopAnimCase{fmt.Sprintf("K9 lossless=%v", o.Lossless), 64, 48, o, nil, in})
	}
	// Fillers: merged durations past 2^24 ms.
	fs := spriteSeqFrames(32, 24, 2, 8, 1, 1, 3, 2)
	fill := &animFrames{}
	fill.add(fs[0], 16777215*time.Millisecond)
	fill.add(fs[0], 2*time.Millisecond)
	fill.add(fs[0], 16777214*time.Millisecond)
	fill.add(fs[1], 10*time.Millisecond)
	for _, o := range []*Options{lossless, lossy} {
		cs = append(cs, interopAnimCase{fmt.Sprintf("filler lossless=%v", o.Lossless), 32, 24, o, nil, fill})
	}
	// Metadata, with an animation and with a still.
	meta := &utils.Metadata{ICCProfile: []byte("icc"), EXIF: []byte("Exif\x00\x00MM"), XMP: []byte("<x/>")}
	withMeta, _ := NewLossyEncoderOptions(PresetDefault, 75)
	withMeta.Metadata = meta
	still := &animFrames{}
	still.add(fs[0], time.Second)
	still.add(fs[0], time.Second)
	cs = append(cs, interopAnimCase{"metadata", 32, 24, withMeta, nil, fill},
		interopAnimCase{"metadata still", 32, 24, withMeta, nil, still})
	return cs
}

// TestInteropAnimationEncoder checks AnimationEncoder's files against
// libwebp 1.6.0: webpinfo finds no error and no warning, but "Alpha flag
// is set with no alpha data present" when only an input frame had
// transparency (K9); anim_raw (WebPAnimDecoder) reports the canvas, the
// loop count, the background and the frames written, ends them at the
// rounded schedule, and composes the canvases that AnimationDecoder
// composes, which are the input frames for lossless (bit for bit with
// Exact, their visible pixels without); webpmux -get finds the metadata
// chunks as they were given, and so does AnimationDecoder.
func TestInteropAnimationEncoder(t *testing.T) {
	animRaw := interopTool(t, "ANIM_RAW", "anim_raw", "decoder 1.6.0 demux 1.6.0")
	webpinfo := interopTool(t, "WEBPINFO", "webpinfo", "WebP Decoder version: 1.6.0")
	webpmux := interopTool(t, "WEBPMUX", "webpmux", "1.6.0")
	for _, c := range interopAnimCases(t) {
		t.Run(c.name, func(t *testing.T) {
			data, e, groups := encodeAnim(t, c.w, c.h, c.o, c.a, c.in)
			payloadAlpha := false
			for _, f := range e.frames {
				payloadAlpha = payloadAlpha || f.ALPH != nil || f.Lossless && f.Image[4]&0x10 != 0
			}
			warnings := webpinfoOutput(t, webpinfo, data)
			k9 := len(e.frames) > 1 && e.hasAlpha && !payloadAlpha
			if want := "Warning: Alpha flag is set with no alpha data present."; k9 && (len(warnings) != 1 || warnings[0] != want) ||
				!k9 && len(warnings) != 0 {
				t.Errorf("webpinfo warnings %q (K9: %v)", warnings, k9)
			}
			if strings.HasPrefix(c.name, "K9") && !k9 {
				t.Error("the K9 case has alpha in a payload")
			}

			lines, canvases := libwebpAnim(t, animRaw, data)
			out := decodeAnim(t, data)
			if len(canvases) != len(out.frames) {
				t.Fatalf("anim_raw composed %d canvases, AnimationDecoder %d", len(canvases), len(out.frames))
			}
			for k, cv := range canvases {
				if !bytes.Equal(cv, out.frames[k].Pix) {
					t.Fatalf("canvas %d: anim_raw and AnimationDecoder differ", k)
				}
			}
			if m := c.o.Metadata; m != nil {
				for _, got := range []utils.Metadata{webpmuxMetadata(t, webpmux, data), out.meta} {
					if !bytes.Equal(got.ICCProfile, m.ICCProfile) || !bytes.Equal(got.EXIF, m.EXIF) || !bytes.Equal(got.XMP, m.XMP) {
						t.Errorf("metadata %q, want %q", got, *m)
					}
				}
			}
			var opt AnimationOptions
			if c.a != nil {
				opt = *c.a
			}
			var want []string
			if len(e.frames) > 1 {
				b := opt.Background
				want = append(want, fmt.Sprintf("canvas %d %d", c.w, c.h), fmt.Sprintf("loop %d", opt.LoopCount),
					fmt.Sprintf("bgcolor 0x%02x%02x%02x%02x", b.A, b.R, b.G, b.B), fmt.Sprintf("frames %d", len(e.frames)))
				ts := int64(0)
				var outs []string
				for i, f := range e.frames {
					blend := "noblend"
					if f.Blend {
						blend = "blend"
					}
					want = append(want, fmt.Sprintf("iter %d x %d y %d w %d h %d dur %d dispose 0 blend %s", i+1, f.X, f.Y, f.Width, f.Height, f.Duration, blend))
					ts += int64(f.Duration)
					outs = append(outs, fmt.Sprintf("out %d ts %d", i, ts))
				}
				want = append(want, outs...)
			}
			var got []string
			for _, l := range lines {
				if strings.HasPrefix(l, "flags ") {
					continue
				}
				if strings.HasPrefix(l, "iter ") {
					l = l[:strings.Index(l, " has_alpha")]
				}
				got = append(got, l)
			}
			if len(e.frames) > 1 && strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("anim_raw:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}

			// The schedule: frames end at the rounded running total; the
			// fillers split the merged durations.
			if !strings.HasPrefix(c.name, "filler") && !strings.HasPrefix(c.name, "metadata") && len(e.frames) > 1 {
				ends := roundedEnds(c.in.durs)
				for k, g := range groups {
					if l := fmt.Sprintf("out %d ts %d", k, ends[g[len(g)-1]]); !strings.Contains("\n"+strings.Join(lines, "\n")+"\n", "\n"+l+"\n") {
						t.Errorf("anim_raw has no %q", l)
					}
				}
			}
			if c.o.Lossless && !strings.HasPrefix(c.name, "filler") && !strings.HasPrefix(c.name, "metadata") {
				for k, g := range groups {
					for _, i := range g {
						img := &image.NRGBA{Pix: canvases[k], Stride: 4 * c.w, Rect: image.Rect(0, 0, c.w, c.h)}
						want := toNRGBA(c.in.imgs[i])
						if c.o.Exact != 0 && !bytesEqualNRGBA(img, want) || c.o.Exact == 0 && !visibleEqual(img, want) {
							t.Fatalf("canvas %d (input %d): libwebp composes another picture", k, i)
						}
					}
				}
			}
		})
	}
}
