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

package decoder

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// The options of AnimationDecoder on every frame against libwebp 1.6.0.
// libwebp's WebPAnimDecoder takes no codec option but use_threads, and
// dwebp refuses animated files, so the oracles are, as §6.1 and §9 of the
// design say:
//   - for the codec options, each frame as "webpmux -get frame N" extracts
//     it, decoded by dwebp with the option (WebPDecode of the frame alone),
//     then composed by the reference model (libwebp's GetNext); and, when
//     ANIM_OPTS names it, anim_opts (testdata/anim/anim_opts.c), which is
//     WebPAnimDecoder itself with the options set in its decoder config;
//   - for Crop, Scale and Flip, dwebp -crop, -scale and -flip on a lossless
//     still copy of each canvas (cwebp -lossless -exact), as for the poster
//     (TestInteropPosterTransforms).
// They test the Go code, so they run with -tags purego too.

// errAnimFrame is the error of a frame that libwebp's animation decoder
// fails on: anim_raw reports no status code.
var errAnimFrame = errors.New("libwebp fails on the frame")

// errAnimRejected is the error of a file that libwebp's demuxer or
// WebPAnimDecoderNew rejects.
var errAnimRejected = errors.New("libwebp rejects the file")

// animOptsBinary returns the anim_opts that ANIM_OPTS names, checked to be
// built against libwebp 1.6.0, or "" when ANIM_OPTS is not set. It needs
// libwebp's source tree to build (see anim_opts.c), which CI does not
// download.
func animOptsBinary(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("ANIM_OPTS")
	if bin == "" {
		return ""
	}
	out, err := exec.Command(bin, "-version").CombinedOutput()
	if err != nil {
		t.Fatalf("%s -version: %v\n%s", bin, err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "decoder 1.6.0 demux 1.6.0" {
		t.Fatalf("%s -version = %q, want libwebp 1.6.0", bin, got)
	}
	return bin
}

// runAnimRaw runs bin, anim_raw or anim_opts, with flags on the file at
// path and returns the canvases it writes, then errAnimFrame if libwebp
// fails on the next frame, or errAnimRejected if it rejects the file.
func runAnimRaw(t *testing.T, bin, path string, flags ...string) animCanvases {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command(bin, append(slices.Clone(flags), path, dir)...)
	msg, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("%v: %v\n%s", cmd, err, msg)
		}
		code = ee.ExitCode()
	}
	info, err := os.ReadFile(filepath.Join(dir, "info.txt"))
	if err != nil {
		t.Fatalf("%v: exit status %d and no info.txt: %v\n%s", cmd, code, err, msg)
	}
	var c animCanvases
	sc := bufio.NewScanner(bytes.NewReader(info))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "canvas":
			if _, err := fmt.Sscanf(sc.Text(), "canvas %d %d", &c.w, &c.h); err != nil {
				t.Fatalf("%v: %q: %v", cmd, sc.Text(), err)
			}
		case "out":
			pam := filepath.Join(dir, fmt.Sprintf("frame_%04d.pam", len(c.frames)))
			c.frames = append(c.frames, readFramePAM(t, pam, c.w, c.h))
		case "getnext_error":
			c.err = errAnimFrame
		case "demux_error", "animdec_new_error":
			c.err = errAnimRejected
		}
	}
	if (code == 1) != (c.err != nil) || code > 1 {
		t.Fatalf("%v: exit status %d with info.txt\n%s%s", cmd, code, info, msg)
	}
	return c
}

// webpmuxFrames extracts frames 1 to n of the animated file at path with
// "webpmux -get frame" into dir and returns the paths of the still files,
// or nil when webpmux refuses the file: it validates the VP8X flags, which
// WebPAnimDecoder does not (craft_vp8x_alpha_flag_off, see
// TestInteropDecodeFrame).
func webpmuxFrames(t *testing.T, webpmux, path, dir string, n int) []string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	frames := make([]string, n)
	for k := range frames {
		frames[k] = filepath.Join(dir, fmt.Sprintf("frame%d.webp", k+1))
		if msg, err := exec.Command(webpmux, "-get", "frame", strconv.Itoa(k+1), path, "-o", frames[k]).CombinedOutput(); err != nil {
			if k == 0 {
				t.Logf("%s: webpmux refuses it: %s", filepath.Base(path), bytes.TrimSpace(msg))
				return nil
			}
			t.Fatalf("%s: webpmux -get frame %d: %v\n%s", path, k+1, err, msg)
		}
	}
	return frames
}

// dwebpStatus matches the status that dwebp prints when it fails.
var dwebpStatus = regexp.MustCompile(`Status: (\d+)`)

// dwebpCanvases composes data with the reference model from the frames
// that dwebp, run with flags (codec options), decodes from the still files
// of frames (webpmuxFrames): libwebp's WebPDecode of each frame alone
// with the options, then libwebp's composition, which defines the codec
// options on an animation. A frame that dwebp refuses fails with the
// status code dwebp prints.
func dwebpCanvases(t *testing.T, dwebp string, data []byte, frames []string, flags string) animCanvases {
	t.Helper()
	pam := filepath.Join(t.TempDir(), "frame.pam")
	decode := func(frameNum int, parsed *container.Image, sink *refRGBASink) error {
		if frameNum > len(frames) {
			t.Fatalf("frame %d was not extracted (%d were)", frameNum, len(frames))
		}
		os.Remove(pam)
		args := append(strings.Fields(flags), frames[frameNum-1], "-pam", "-o", pam)
		if msg, err := exec.Command(dwebp, args...).CombinedOutput(); err != nil {
			m := dwebpStatus.FindSubmatch(msg)
			if m == nil {
				t.Fatalf("dwebp %v: %v\n%s", args, err, msg)
			}
			code, _ := strconv.Atoi(string(m[1]))
			return status.New(utils.VP8StatusCode(code), "dwebp")
		}
		pix := readFramePAM(t, pam, sink.width, sink.height)
		for y := range sink.height {
			copy(sink.Buffer(y, 1)[:4*sink.width], pix[y*4*sink.width:])
		}
		return nil
	}
	return refAnimCanvases(t, data, &Config{}, decode)
}

// sameCanvases requires two oracles to agree: the same canvases, and a
// failure on the same frame or none.
func sameCanvases(t *testing.T, msg string, a, b animCanvases) {
	t.Helper()
	if a.w != b.w || a.h != b.h || len(a.frames) != len(b.frames) || (a.err == nil) != (b.err == nil) {
		t.Fatalf("%s: %dx%d, %d canvases, then %v; and %dx%d, %d canvases, then %v", msg, a.w, a.h, len(a.frames), a.err, b.w, b.h, len(b.frames), b.err)
	}
	for k := range a.frames {
		if !bytes.Equal(a.frames[k], b.frames[k]) {
			t.Fatalf("%s: canvas %d differs", msg, k)
		}
	}
}

// writeAnimFiles writes files into dir and returns the path of each.
func writeAnimFiles(t *testing.T, dir string, files map[string][]byte) map[string]string {
	t.Helper()
	paths := map[string]string{}
	for name, data := range files {
		paths[name] = filepath.Join(dir, strings.TrimSuffix(name, ".webp")+".webp")
		if err := os.WriteFile(paths[name], data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

// TestInteropAnimationCodecOptions checks the codec options on every
// frame of the fixtures that libwebp's demuxer accepts and of
// animDitherFile against libwebp: the frames of AnimationDecoder with each
// set of animCodecModes are the composition of dwebp's frames with the
// same flags (dwebpCanvases), which fails on the same frame with the same
// code; without options that composition is anim_raw's. With ANIM_OPTS,
// anim_opts with the flags must give the same canvases, which holds the
// definition to WebPAnimDecoder itself. Every set must change a frame.
func TestInteropAnimationCodecOptions(t *testing.T) {
	bin := animRawBinary(t)
	webpmux, dwebp := webpmuxPath(t), dwebpPath(t)
	animOpts := animOptsBinary(t)
	if animOpts == "" {
		t.Log("ANIM_OPTS is not set: anim_opts is not compared")
	}
	files := animOptionFiles(t)
	paths := writeAnimFiles(t, t.TempDir(), files)
	changed := make([]int, len(animCodecModes))
	var compared, fromOpts, failures int
	for _, name := range sortedNames(files) {
		data, path := files[name], paths[name]
		raw := runAnimRaw(t, bin, path)
		if raw.err == errAnimRejected {
			t.Fatalf("%s: libwebp rejects it", name)
		}
		n := len(raw.frames)
		if raw.err != nil {
			n++ // and the frame that fails
		}
		frames := webpmuxFrames(t, webpmux, path, path+".frames", n)
		var plain animCanvases
		for i, m := range animCodecModes {
			msg := fmt.Sprintf("%s %q", name, m.flags)
			var want animCanvases
			switch {
			case frames != nil:
				want = dwebpCanvases(t, dwebp, data, frames, m.flags)
				if i == 0 {
					sameCanvases(t, msg+": the composition of dwebp's frames, and anim_raw", want, raw)
				}
				if animOpts != "" {
					sameCanvases(t, msg+": the composition of dwebp's frames, and anim_opts", want, runAnimRaw(t, animOpts, path, strings.Fields(m.flags)...))
					fromOpts++
				}
			case i == 0:
				want = raw
			case animOpts != "":
				want = runAnimRaw(t, animOpts, path, strings.Fields(m.flags)...)
				fromOpts++
			default:
				// No oracle: TestAnimationCodecOptions holds the file to
				// the reference model.
				continue
			}
			imgs, err := decodeAnimation(t, data, &m.o)
			checkAnimFrames(t, msg, imgs, err, want, false, nil)
			compared += len(want.frames)
			if want.err != nil {
				failures++
			}
			if i == 0 {
				plain = want
				continue
			}
			for k := range want.frames {
				if !bytes.Equal(want.frames[k], plain.frames[k]) {
					changed[i]++
				}
			}
		}
	}
	t.Logf("%d files, %d canvases compared, %d failures; %d option sets also compared with anim_opts; frames each set changed: %v", len(files), compared, failures, fromOpts, changed)
	if compared < 500 || failures < 2*len(animCodecModes) {
		t.Errorf("%d canvases compared and %d failures, want at least 500 and %d", compared, failures, 2*len(animCodecModes))
	}
	for i, m := range animCodecModes[1:] {
		if changed[i+1] == 0 {
			t.Errorf("%q changed no frame: it checks nothing", m.flags)
		}
	}
}

// animTransformSets returns the Crop, Scale and Flip options of
// TestInteropAnimationTransforms for a w x h canvas: those of
// posterTransforms that are complete (AnimationDecoder refuses the
// others), without their codec options.
func animTransformSets(w, h int) []Options {
	var sets []Options
	for _, o := range posterTransforms(w, h) {
		o = Options{Crop: o.Crop, Scale: o.Scale, Flip: o.Flip}
		if (o.Crop.Max.X == 0) != (o.Crop.Max.Y == 0) || (o.Scale.Max.X == 0) != (o.Scale.Max.Y == 0) || slices.Contains(sets, o) {
			continue
		}
		sets = append(sets, o)
	}
	return sets
}

// TestInteropAnimationTransforms checks Crop, Scale and Flip on every
// frame against libwebp 1.6.0, as TestInteropPosterTransforms does on the
// poster: each canvas of anim_raw is re-encoded by cwebp -lossless -exact
// (which dwebp decodes back to it, checked), and dwebp -crop, -scale and
// -flip on that still copy give the frame of AnimationDecoder with the
// same options, on the fixtures that libwebp's demuxer accepts (up to the
// frame libwebp fails on, where AnimationDecoder must fail too: at that
// frame, or with Crop also later or never) and on animDitherFile, with
// every complete set of posterTransforms. With codec options too, on the
// canvases composed from dwebp's frames (dwebpCanvases), each with a
// third of the transform sets: the fixtures change only under -nofancy
// and -nofilter (alone or in the last set), and the dithering sets change
// animDitherFile alone, so each fixture is checked with one set of
// animCodecModes in turn and animDitherFile with every set, each set
// meeting another third. Every set must change a canvas that is checked
// so (else the canvas is anim_raw's, which is checked without options).
// Crops that leave the canvas are refused by both, with
// VP8_STATUS_INVALID_PARAM by Animation.
//
// Crop and Flip must give dwebp's pixels exactly. So must Scale with
// INTEROP_EXACT_RESCALE=1, which requires a dwebp whose rescaler runs
// libwebp's portable C code (dwebp runs with -noasm; CI's x86-64 job runs
// this test so); otherwise a scaled frame must be within 1 of dwebp's once
// both are premultiplied, and at most 1 scaled set in 100 may differ at
// all, as on the poster.
func TestInteropAnimationTransforms(t *testing.T) {
	bin := animRawBinary(t)
	cwebp, dwebp, webpmux := cwebpPath(t), dwebpPath(t), webpmuxPath(t)
	exact := os.Getenv("INTEROP_EXACT_RESCALE") == "1"
	files := animOptionFiles(t)
	names := sortedNames(files)
	type result struct {
		frames, compared, scaled, differ, refused int
		// codec counts the frames compared with codec options, and
		// codecChanged those of them on canvases that the options
		// changed; changed counts these canvases per animCodecModes.
		codec, codecChanged int
		changed             []int
		maxColor, maxAlpha  int
	}
	results := make([]result, len(names))
	t.Run("files", func(t *testing.T) {
		for i, name := range names {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				data, res := files[name], &results[i]
				res.changed = make([]int, len(animCodecModes))
				dir := t.TempDir()
				path := writeAnimFiles(t, dir, map[string][]byte{name: data})[name]
				raw := runAnimRaw(t, bin, path)
				// A source is a set of animCodecModes and the canvases
				// that libwebp makes with it; third picks the third of
				// the transform sets that a codec source is checked with.
				type source struct {
					mode, third int
					c           animCanvases
				}
				sources := []source{{0, 0, raw}}
				n := len(raw.frames)
				if raw.err != nil {
					n++
				}
				if frames := webpmuxFrames(t, webpmux, path, path+".frames", n); frames != nil {
					modes := []int{1 + i%(len(animCodecModes)-1)}
					if name == animDitherName {
						modes = modes[:0]
						for mi := 1; mi < len(animCodecModes); mi++ {
							modes = append(modes, mi)
						}
					}
					for _, mi := range modes {
						third := i % 3
						if name == animDitherName {
							third = (i + mi) % 3
						}
						sources = append(sources, source{mi, third, dwebpCanvases(t, dwebp, data, frames, animCodecModes[mi].flags)})
					}
				}
				out := filepath.Join(dir, "out.pam")
				run := func(still string, args ...string) ([]byte, error) {
					os.Remove(out)
					cmd := exec.Command(dwebp, append(append([]string{still}, args...), "-noasm", "-pam", "-quiet", "-o", out)...)
					if msg, err := cmd.CombinedOutput(); err != nil {
						return nil, fmt.Errorf("%v: %v\n%s", cmd, err, msg)
					}
					return os.ReadFile(out)
				}
				for si, src := range sources {
					c, mode := src.c, animCodecModes[src.mode]
					w, h := c.w, c.h
					// changed[k]: canvas k is not anim_raw's.
					changed := make([]bool, len(c.frames))
					if si > 0 {
						for k, canvas := range c.frames {
							changed[k] = k >= len(raw.frames) || !bytes.Equal(canvas, raw.frames[k])
							if changed[k] {
								res.changed[src.mode]++
							}
						}
					}
					stills := make([]string, len(c.frames))
					for k, canvas := range c.frames {
						pam := filepath.Join(dir, fmt.Sprintf("canvas%d_%d.pam", si, k))
						stills[k] = filepath.Join(dir, fmt.Sprintf("canvas%d_%d.webp", si, k))
						if err := os.WriteFile(pam, append(pamHeader(w, h), canvas...), 0o600); err != nil {
							t.Fatal(err)
						}
						if msg, err := exec.Command(cwebp, "-quiet", "-lossless", "-exact", pam, "-o", stills[k]).CombinedOutput(); err != nil {
							t.Fatalf("cwebp -lossless -exact: %v\n%s", err, msg)
						}
						if b, err := run(stills[k]); err != nil || !bytes.Equal(b, append(pamHeader(w, h), canvas...)) {
							t.Fatalf("%q: dwebp does not decode the lossless copy of canvas %d back to it (%v)", mode.flags, k, err)
						}
					}
					res.frames += len(c.frames)
					sets := animTransformSets(w, h)
					if si > 0 {
						var some []Options
						for k, o := range sets {
							if k%3 == src.third {
								some = append(some, o)
							}
						}
						sets = some
					}
					for _, tr := range sets {
						o := mode.o
						o.Crop, o.Scale, o.Flip = tr.Crop, tr.Scale, tr.Flip
						args := dwebpTransformArgs(o)
						msg := fmt.Sprintf("%q %v", mode.flags, args)
						imgs, err := decodeAnimation(t, data, &o)
						cropped := o.Crop.Max.X > 0
						scaled := o.Scale.Max.X > 0
						switch {
						case c.err == nil && len(imgs) == len(c.frames) && err == io.EOF:
						case c.err != nil && len(imgs) == len(c.frames) && err != io.EOF:
						case c.err != nil && cropped && len(imgs) > len(c.frames):
						default:
							t.Fatalf("%s: %d frames, then %v; libwebp: %d, then %v", msg, len(imgs), err, len(c.frames), c.err)
						}
						for k, still := range stills {
							b, err := run(still, args...)
							if err != nil {
								t.Fatal(err)
							}
							var ow, oh int
							if _, err := fmt.Sscanf(string(b), "P7\nWIDTH %d\nHEIGHT %d\n", &ow, &oh); err != nil {
								t.Fatalf("%s: dwebp's output: %v", msg, err)
							}
							want := readFramePAMBytes(t, b, ow, oh)
							img := imgs[k]
							if img.Rect != image.Rect(0, 0, ow, oh) {
								t.Fatalf("%s: frame %d is %v, dwebp's picture %dx%d", msg, k, img.Rect, ow, oh)
							}
							res.compared++
							if si > 0 {
								res.codec++
								if changed[k] {
									res.codecChanged++
								}
							}
							if scaled {
								res.scaled++
							}
							if bytes.Equal(img.Pix, want) {
								continue
							}
							if !scaled || exact {
								t.Fatalf("%s: frame %d differs from dwebp's picture", msg, k)
							}
							res.differ++
							col, a := premulDiff(img.Pix, want)
							res.maxColor, res.maxAlpha = max(res.maxColor, col), max(res.maxAlpha, a)
							if col > 1 || a > 1 {
								t.Errorf("%s: scaled frame %d differs from dwebp's by %d in a premultiplied color and %d in alpha, want at most 1", msg, k, col, a)
							}
						}
					}
					// Crops leaving the canvas.
					for _, tr := range []Options{
						{Crop: cropOpt(w-3, 0, 4, h)},
						{Crop: cropOpt(0, h, 1, 1), Flip: true},
						{Crop: cropOpt(1, 1, w, 2), Scale: image.Rect(0, 0, 5, 5)},
					} {
						o := mode.o
						o.Crop, o.Scale, o.Flip = tr.Crop, tr.Scale, tr.Flip
						d, err := NewDecoderBytes(data, nil)
						if err != nil {
							t.Fatal(err)
						}
						a, err := d.Animation(&o)
						if a != nil || status.CodeOf(err) != utils.Vp8StatusInvalidParam {
							t.Errorf("%+v: Animation: %v, want INVALID_PARAM", o, err)
						}
						if len(stills) > 0 {
							if _, derr := run(stills[0], dwebpTransformArgs(o)...); derr == nil {
								t.Errorf("%+v: dwebp accepts the crop", o)
							}
						}
						res.refused++
					}
				}
			})
		}
	})
	sum := result{changed: make([]int, len(animCodecModes))}
	for _, r := range results {
		sum.frames += r.frames
		sum.compared += r.compared
		sum.scaled += r.scaled
		sum.differ += r.differ
		sum.refused += r.refused
		sum.codec += r.codec
		sum.codecChanged += r.codecChanged
		for mi, n := range r.changed {
			sum.changed[mi] += n
		}
		sum.maxColor, sum.maxAlpha = max(sum.maxColor, r.maxColor), max(sum.maxAlpha, r.maxAlpha)
	}
	if sum.scaled == 0 || sum.codecChanged == 0 || sum.refused == 0 {
		t.Errorf("%d scaled frames, %d on canvases that codec options changed, %d crops refused: want each", sum.scaled, sum.codecChanged, sum.refused)
	}
	for mi, m := range animCodecModes[1:] {
		if sum.changed[mi+1] == 0 {
			t.Errorf("%q changed no canvas that dwebp -crop, -scale and -flip check: it checks nothing", m.flags)
		}
	}
	if sum.differ*100 > sum.scaled {
		t.Errorf("%d of %d scaled frames differ from dwebp's, want at most 1 in 100", sum.differ, sum.scaled)
	}
	t.Logf("%d files, %d canvases, %d frames compared with dwebp (%d with codec options, %d of them on canvases the options changed; %d scaled, %d of them not exact: premultiplied colors within %d, alpha within %d); %d crops refused by both; canvases each set of codec options changed: %v",
		len(names), sum.frames, sum.compared, sum.codec, sum.codecChanged, sum.scaled, sum.differ, sum.maxColor, sum.maxAlpha, sum.refused, sum.changed[1:])
}

// TestInteropAnimationStillAlphaFlag checks why the godoc gives
// WebPAnimDecoder's images and verdicts for animated files only: a still
// VP8X picture with an ALPH chunk and the alpha flag of its VP8X chunk
// cleared is Decode's image with its alpha for AnimationDecoder, as for
// dwebp, while libwebp's WebPAnimDecoder (anim_raw) drops the ALPH chunk
// and gives the same colors fully opaque.
func TestInteropAnimationStillAlphaFlag(t *testing.T) {
	bin, dwebp := animRawBinary(t), dwebpPath(t)
	data := bytes.Clone(alphaFiles(t, 67, 45)["67x45 comp1 filter2"])
	if string(data[12:16]) != "VP8X" || data[20]&0x10 == 0 {
		t.Fatal("not a VP8X file with the alpha flag set")
	}
	data[20] &^= 0x10
	path := filepath.Join(t.TempDir(), "still_alpha_flag_off.webp")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	want := decode(t, data, nil)
	translucent := 0
	for i := 3; i < len(want.Pix); i += 4 {
		if want.Pix[i] != 255 {
			translucent++
		}
	}
	if translucent == 0 {
		t.Fatal("Decode gives an opaque image")
	}
	pam := filepath.Join(t.TempDir(), "still.pam")
	if msg, err := exec.Command(dwebp, path, "-pam", "-o", pam).CombinedOutput(); err != nil {
		t.Fatalf("dwebp: %v\n%s", err, msg)
	}
	if !bytes.Equal(readFramePAM(t, pam, 67, 45), want.Pix) {
		t.Fatal("Decode's image is not dwebp's")
	}
	for _, ctor := range animCtors {
		a, err := ctor.make(data, nil)
		if err != nil {
			t.Fatalf("%s: %v", ctor.name, err)
		}
		img, _, err := a.Next()
		if err != nil || !bytes.Equal(img.Pix, want.Pix) {
			t.Fatalf("%s: %v, or not Decode's image", ctor.name, err)
		}
	}

	c := runAnimRaw(t, bin, path)
	opaque := bytes.Clone(want.Pix)
	for i := 3; i < len(opaque); i += 4 {
		opaque[i] = 255
	}
	if c.err != nil || c.w != 67 || c.h != 45 || len(c.frames) != 1 || !bytes.Equal(c.frames[0], opaque) {
		t.Fatalf("anim_raw: %dx%d, %d canvases, %v; want Decode's colors, opaque", c.w, c.h, len(c.frames), c.err)
	}
	t.Logf("%d of %d pixels translucent for Decode and AnimationDecoder, opaque for WebPAnimDecoder", translucent, 67*45)
}
