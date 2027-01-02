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
	"bytes"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// cwebpPath returns the cwebp to run, or skips the test.
func cwebpPath(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("CWEBP"); p != "" {
		return p
	}
	p, err := exec.LookPath("cwebp")
	if err != nil {
		t.Skip("cwebp not found")
	}
	return p
}

// dwebpTransformArgs returns the dwebp flags of the Crop, Scale and Flip of
// o: none for an incomplete Crop or Scale, which Decode ignores.
func dwebpTransformArgs(o Options) []string {
	var args []string
	if o.Crop.Max.X > 0 && o.Crop.Max.Y > 0 {
		args = append(args, "-crop", strconv.Itoa(o.Crop.Min.X), strconv.Itoa(o.Crop.Min.Y),
			strconv.Itoa(o.Crop.Max.X), strconv.Itoa(o.Crop.Max.Y))
	}
	if o.Scale.Max.X > 0 && o.Scale.Max.Y > 0 {
		args = append(args, "-scale", strconv.Itoa(o.Scale.Max.X), strconv.Itoa(o.Scale.Max.Y))
	}
	if o.Flip {
		args = append(args, "-flip")
	}
	return args
}

// pamHeader is the header of a w x h RGBA PAM file as anim_raw and
// "dwebp -pam" write it.
func pamHeader(w, h int) []byte {
	return fmt.Appendf(nil, "P7\nWIDTH %d\nHEIGHT %d\nDEPTH 4\nMAXVAL 255\nTUPLTYPE RGB_ALPHA\nENDHDR\n", w, h)
}

// readFramePAMBytes returns the pixels of a w x h RGBA PAM file.
func readFramePAMBytes(t *testing.T, b []byte, w, h int) []byte {
	t.Helper()
	hdr := pamHeader(w, h)
	if !bytes.HasPrefix(b, hdr) || len(b) != len(hdr)+4*w*h {
		t.Fatalf("not a %dx%d RGBA PAM file", w, h)
	}
	return b[len(hdr):]
}

// premulDiff returns the largest difference between two RGBA pixels of a
// scaled picture once both are premultiplied (each color times alpha / 255,
// rounded), and the largest difference of their alpha.
func premulDiff(a, b []byte) (color, alpha int) {
	for i := 0; i+4 <= len(a); i += 4 {
		alpha = max(alpha, absDiff(a[i+3], b[i+3]))
		for c := range 3 {
			pa := (int(a[i+c])*int(a[i+3]) + 127) / 255
			pb := (int(b[i+c])*int(b[i+3]) + 127) / 255
			color = max(color, max(pa-pb, pb-pa))
		}
	}
	return color, alpha
}

func absDiff(a, b byte) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// TestInteropPosterTransforms checks Crop, Scale and Flip on the poster
// against libwebp 1.6.0. dwebp refuses animated files, so the oracle is,
// as §9 of the design says, dwebp -crop, -scale and -flip on a lossless
// still copy of the canvas: anim_raw's frame_0000, the first image of
// WebPAnimDecoder, re-encoded by cwebp -lossless -exact. dwebp decodes the
// copy back to frame_0000 exactly (checked here, as is the poster without
// options), crops it at any corner (libwebp rounds the corner to even for
// lossy pictures only), scales it on premultiplied RGBA (the rescaling of
// VP8L) and flips the result: the definition of these options on an
// animation, whatever frame 1 is.
//
// Every file with a poster is checked: the fixtures, posterSynthetic, the
// accepted posterVariants and the img2webp files, so frame 1 is lossy or
// lossless, covers the canvas or not, and is cut by the crop or outside
// it; with the Crop, Scale and Flip of posterTransforms (without its codec
// options), which take each path of the poster. Crop and Flip must give
// dwebp's pixels exactly. So must Scale with INTEROP_EXACT_RESCALE=1,
// which requires a dwebp whose rescaler runs libwebp's portable C code
// (as in internal/pipeline's interop tests; DWEBP names another dwebp):
// dwebp runs with -noasm, which on x86 clears VP8GetCPUInfo and so leaves
// the C rescaler, and CI's x86-64 interop job runs this test so. On arm64
// libwebp always uses its NEON rescaler, -noasm or not: it rounds by 1
// differently in rare cases, which un-premultiplying amplifies at low
// alpha, so without INTEROP_EXACT_RESCALE a scaled poster must be within
// 1 of dwebp's once both are premultiplied, and at most 1 scaled set in
// 100 may differ at all (libwebp 1.6.0's NEON rescaler: 2 of 1680). A
// Crop that leaves the canvas is refused by both, with INVALID_PARAM by
// the poster.
func TestInteropPosterTransforms(t *testing.T) {
	bin := animRawBinary(t)
	cwebp, dwebp := cwebpPath(t), dwebpPath(t)
	exact := os.Getenv("INTEROP_EXACT_RESCALE") == "1"
	files := posterFiles(t)
	for name, v := range posterVariants(t) {
		if v.code == 0 {
			files[name] = v.data
		}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	type result struct {
		compared, scaled, differ, refused int
		paths                             [3]int // fast, canvas, rows
		maxColor, maxAlpha                int
	}
	results := make([]result, len(names))
	t.Run("files", func(t *testing.T) {
		for i, name := range names {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				data := files[name]
				res := &results[i]
				pix, w, h := animRawPoster(t, bin, data)
				if pix == nil {
					t.Fatal("anim_raw gives no frame_0000")
				}
				plain, err := newDec(t, data, nil).Decode()
				if err != nil || !bytes.Equal(plain.(*image.NRGBA).Pix, pix) {
					t.Fatalf("the poster without options differs from frame_0000 (%v)", err)
				}
				dir := t.TempDir()
				pam, still, out := filepath.Join(dir, "frame_0000.pam"), filepath.Join(dir, "still.webp"), filepath.Join(dir, "out.pam")
				if err := os.WriteFile(pam, append(pamHeader(w, h), pix...), 0o600); err != nil {
					t.Fatal(err)
				}
				if msg, err := exec.Command(cwebp, "-quiet", "-lossless", "-exact", pam, "-o", still).CombinedOutput(); err != nil {
					t.Fatalf("cwebp -lossless -exact: %v\n%s", err, msg)
				}
				run := func(args ...string) ([]byte, error) {
					os.Remove(out)
					cmd := exec.Command(dwebp, append(append([]string{still}, args...), "-noasm", "-pam", "-quiet", "-o", out)...)
					if msg, err := cmd.CombinedOutput(); err != nil {
						return nil, fmt.Errorf("%v: %v\n%s", cmd, err, msg)
					}
					return os.ReadFile(out)
				}
				if b, err := run(); err != nil || !bytes.Equal(b, append(pamHeader(w, h), pix...)) {
					t.Fatalf("dwebp does not decode the lossless copy back to frame_0000 (%v)", err)
				}
				_, frame := firstFrame(t, data)
				opts := []Options{}
				for _, o := range posterTransforms(w, h) {
					o = Options{Crop: o.Crop, Scale: o.Scale, Flip: o.Flip}
					if !slices.Contains(opts, o) {
						opts = append(opts, o)
					}
				}
				// Crops leaving the canvas.
				invalid := []Options{
					{Crop: cropOpt(w-3, 0, 4, h)},
					{Crop: cropOpt(0, h, 1, 1), Flip: true},
					{Crop: cropOpt(1, 1, w, 2), Scale: image.Rect(0, 0, 5, 5)},
				}
				for _, o := range append(opts, invalid...) {
					args := dwebpTransformArgs(o)
					b, derr := run(args...)
					got, err := newDec(t, data, &o).Decode()
					if slices.Contains(invalid, o) {
						if derr == nil || status.CodeOf(err) != utils.Vp8StatusInvalidParam {
							t.Errorf("%v: dwebp error %v, poster error %v; want both refused, INVALID_PARAM", args, derr, err)
						}
						res.refused++
						continue
					}
					if derr != nil {
						t.Fatal(derr)
					}
					if err != nil {
						t.Fatalf("%v: %v", args, err)
					}
					var ow, oh int
					if _, err := fmt.Sscanf(string(b), "P7\nWIDTH %d\nHEIGHT %d\n", &ow, &oh); err != nil {
						t.Fatalf("%v: dwebp's output: %v", args, err)
					}
					want := readFramePAMBytes(t, b, ow, oh)
					img := got.(*image.NRGBA)
					if img.Rect != image.Rect(0, 0, ow, oh) {
						t.Fatalf("%v: the poster is %v, dwebp's picture %dx%d", args, img.Rect, ow, oh)
					}
					res.compared++
					switch {
					case frame == image.Rect(0, 0, w, h):
						res.paths[0]++
					case o.Scale.Max.X > 0 && o.Scale.Max.Y > 0 || o.Flip:
						res.paths[2]++
					default:
						res.paths[1]++
					}
					if bytes.Equal(img.Pix, want) {
						if o.Scale.Max.X > 0 && o.Scale.Max.Y > 0 {
							res.scaled++
						}
						continue
					}
					scaled := o.Scale.Max.X > 0 && o.Scale.Max.Y > 0
					if !scaled || exact {
						t.Errorf("%v: the poster differs from dwebp's picture", args)
						continue
					}
					res.scaled++
					res.differ++
					c, a := premulDiff(img.Pix, want)
					res.maxColor, res.maxAlpha = max(res.maxColor, c), max(res.maxAlpha, a)
					if c > 1 || a > 1 {
						t.Errorf("%v: the scaled poster differs from dwebp's by %d in a premultiplied color and %d in alpha, want at most 1", args, c, a)
					}
				}
			})
		}
	})
	var sum result
	for _, r := range results {
		sum.compared += r.compared
		sum.scaled += r.scaled
		sum.differ += r.differ
		sum.refused += r.refused
		for i := range sum.paths {
			sum.paths[i] += r.paths[i]
		}
		sum.maxColor, sum.maxAlpha = max(sum.maxColor, r.maxColor), max(sum.maxAlpha, r.maxAlpha)
	}
	if sum.paths[0] == 0 || sum.paths[1] == 0 || sum.paths[2] == 0 || sum.refused == 0 {
		t.Errorf("paths fast %d, canvas %d, rows %d, %d crops refused: want each", sum.paths[0], sum.paths[1], sum.paths[2], sum.refused)
	}
	if sum.scaled == 0 {
		t.Error("no scaled poster compared")
	}
	if sum.differ*100 > sum.scaled {
		t.Errorf("%d of %d scaled posters differ from dwebp's, want at most 1 in 100", sum.differ, sum.scaled)
	}
	t.Logf("%d files, %d option sets compared with dwebp (%d scaled, %d of them not exact: premultiplied colors within %d, alpha within %d); paths fast %d, canvas %d, rows %d; %d crops refused by both",
		len(names), sum.compared, sum.scaled, sum.differ, sum.maxColor, sum.maxAlpha, sum.paths[0], sum.paths[1], sum.paths[2], sum.refused)
}
