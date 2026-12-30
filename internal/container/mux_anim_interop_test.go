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

package container

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image/color"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// muxTool returns the path of the libwebp 1.6.0 tool name, from the
// environment variable env or PATH. Like anim_raw, it must be there when
// ANIM_RAW or CI is set.
func muxTool(t *testing.T, env, name string) string {
	t.Helper()
	if p := os.Getenv(env); p != "" {
		name = p
	}
	p, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv("ANIM_RAW") != "" || os.Getenv("CI") != "" {
			t.Fatalf("%s: %v; ANIM_RAW or CI is set, so libwebp's tools must be there", name, err)
		}
		t.Skipf("%s: %v", name, err)
	}
	out, err := exec.Command(p, "-version").CombinedOutput()
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), " 1.6.0") && strings.TrimSpace(string(out)) != "1.6.0" {
		t.Fatalf("%s -version = %q, %v; want libwebp 1.6.0", p, out, err)
	}
	return p
}

// muxInteropFrame is a coded picture that libwebp wrote.
type muxInteropFrame struct {
	width, height int32
	lossless      bool
	image, alph   []byte
}

// muxInteropPool returns the pictures of the fixtures that libwebp's
// tools wrote: the stills of this package and the frames of the animated
// fixtures of the decoder; lossy and lossless, with alpha and without.
func muxInteropPool(t *testing.T) []muxInteropFrame {
	t.Helper()
	var pool []muxInteropFrame
	for _, name := range []string{"grad_17x33_q70.webp", "grada_17x33_q70.webp", "grada_17x33_ll.webp", "grada_3x7_q70.webp", "grada_1x1_ll.webp"} {
		img, err := Parse(readFixture(t, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		pool = append(pool, muxInteropFrame{int32(img.Width), int32(img.Height), img.VP8L != nil, img.Chunk(), img.ALPH})
	}
	names, err := filepath.Glob(filepath.Join(animFixtureDir, "[gms]*.webp"))
	if err != nil || len(names) < 15 {
		t.Fatalf("%d animated fixtures, %v", len(names), err)
	}
	for _, name := range names {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		d, err := Demux(data, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, f := range d.Frames {
			alph, img, lossless := splitFragment(f.Fragment)
			pool = append(pool, muxInteropFrame{f.Width, f.Height, lossless, img, alph})
		}
	}
	return pool
}

// muxInteropAnimation returns a random animation of frames of the pool
// whose canvas is the bounding box of its frames, as webpmux sizes it.
// One in four has only frames without alpha.
func muxInteropAnimation(r *rand.Rand, pool []muxInteropFrame) (*Animation, *utils.Metadata) {
	a := &Animation{
		LoopCount:  []int{0, 1, 65535, r.IntN(65536)}[r.IntN(4)],
		Background: color.NRGBA{uint8(r.Uint32()), uint8(r.Uint32()), uint8(r.Uint32()), uint8(r.Uint32())},
		HasAlpha:   r.IntN(3) == 0,
	}
	if r.IntN(4) == 0 {
		pool = slices.DeleteFunc(slices.Clone(pool), func(p muxInteropFrame) bool {
			return muxInteropAlpha(&AnimFrame{Lossless: p.lossless, Image: p.image, ALPH: p.alph})
		})
	}
	for range 1 + r.IntN(5) {
		p := pool[r.IntN(len(pool))]
		f := AnimFrame{
			X: 2 * int32(r.IntN(12)), Y: 2 * int32(r.IntN(12)), Width: p.width, Height: p.height,
			Duration: []int32{0, 1, 70, 1<<24 - 1, int32(r.IntN(1000))}[r.IntN(5)],
			Blend:    r.IntN(2) == 0, DisposeBackground: r.IntN(2) == 0,
			Lossless: p.lossless, Image: p.image, ALPH: p.alph,
		}
		a.Width, a.Height = max(a.Width, int(f.X+f.Width)), max(a.Height, int(f.Y+f.Height))
		a.Frames = append(a.Frames, f)
	}
	m := &utils.Metadata{}
	for _, p := range []*[]byte{&m.ICCProfile, &m.EXIF, &m.XMP} {
		switch r.IntN(3) {
		case 0:
			*p = make([]byte, 1+r.IntN(40))
			for i := range *p {
				(*p)[i] = byte(r.Uint32())
			}
		case 1:
			*p = []byte{} // no chunk
		}
	}
	return a, m
}

// muxInteropAlpha reports whether a frame has alpha: an ALPH chunk, or
// the alpha bit of its VP8L header.
func muxInteropAlpha(f *AnimFrame) bool {
	return f.ALPH != nil || f.Lossless && f.Image[4]&0x10 != 0
}

// muxInteropFragmentSize returns the size of the chunks of frame f.
func muxInteropFragmentSize(f *AnimFrame) int {
	n := len(muxTestChunk("VP8 ", f.Image))
	if f.ALPH != nil {
		n += len(muxTestChunk("ALPH", f.ALPH))
	}
	return n
}

// webpmuxAnimation makes with webpmux, in dir, the animation of a and
// meta, from its frames written as still images, and returns it.
func webpmuxAnimation(t *testing.T, webpmux, dir string, a *Animation, meta *utils.Metadata) []byte {
	t.Helper()
	out := filepath.Join(dir, "webpmux.webp")
	args := []string{"-loop", strconv.Itoa(a.LoopCount), "-bgcolor",
		fmt.Sprintf("%d,%d,%d,%d", a.Background.A, a.Background.R, a.Background.G, a.Background.B)}
	for i, f := range a.Frames {
		var still bytes.Buffer
		s := Still{Width: int(f.Width), Height: int(f.Height), Lossless: f.Lossless, Image: f.Image, ALPH: f.ALPH}
		if err := WriteExtended(&still, &s, nil); err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dir, fmt.Sprintf("frame%d.webp", i))
		if err := os.WriteFile(name, still.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		blend := "+b"
		if !f.Blend {
			blend = "-b"
		}
		args = append(args, "-frame", name, fmt.Sprintf("+%d+%d+%d+%d%s", f.Duration, f.X, f.Y, b2i(f.DisposeBackground), blend))
	}
	run := func(args ...string) {
		if out, err := exec.Command(webpmux, args...).CombinedOutput(); err != nil {
			t.Fatalf("webpmux %q: %v\n%s", args, err, out)
		}
	}
	run(append(args, "-o", out)...)
	for _, c := range []struct {
		opt string
		p   []byte
	}{{"icc", meta.ICCProfile}, {"exif", meta.EXIF}, {"xmp", meta.XMP}} {
		if len(c.p) == 0 {
			continue
		}
		name := filepath.Join(dir, c.opt+".bin")
		if err := os.WriteFile(name, c.p, 0o644); err != nil {
			t.Fatal(err)
		}
		run("-set", c.opt, name, out, "-o", out)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// webpmuxInfoLines returns what webpmux -info must print of the file
// WriteAnimation writes for a and meta.
func webpmuxInfoLines(a *Animation, meta *utils.Metadata) []string {
	flags := muxAnimFlags(a, meta)
	features := "Features present: animation"
	for _, f := range []struct {
		flag byte
		name string
	}{{iccpFlag, " ICC profile"}, {exifFlag, " EXIF metadata"}, {xmpFlag, " XMP metadata"}, {alphaFlag, " transparency"}} {
		if flags&f.flag != 0 {
			features += f.name
		}
	}
	lines := []string{
		fmt.Sprintf("Canvas size: %d x %d", a.Width, a.Height),
		features,
		fmt.Sprintf("Background color : 0x%.8X  Loop Count : %d", muxAnimBackground(a.Background), a.LoopCount),
		fmt.Sprintf("Number of frames: %d", len(a.Frames)),
		"No.: width height alpha x_offset y_offset duration   dispose blend image_size  compression",
	}
	for i, f := range a.Frames {
		alpha, dispose, blend, compression := "no", "none", "no", "lossy"
		if muxInteropAlpha(&f) {
			alpha = "yes"
		}
		if f.DisposeBackground {
			dispose = "background"
		}
		if f.Blend {
			blend = "yes"
		}
		if f.Lossless {
			compression = "lossless"
		}
		// The size of the still image that WebPMuxGetFrame synthesizes:
		// RIFF header, VP8X and ALPH chunks if there is alpha, image chunk.
		size := riffHeaderSize + muxInteropFragmentSize(&f)
		if f.ALPH != nil {
			size += chunkHeaderSize + vp8xChunkSize
		}
		lines = append(lines, fmt.Sprintf("%3d: %5d %5d %5s %8d %8d %8d %10s %5s %10d %11s",
			i+1, f.Width, f.Height, alpha, f.X, f.Y, f.Duration, dispose, blend, size, compression))
	}
	for _, c := range []struct {
		p    []byte
		name string
	}{{meta.ICCProfile, "ICC profile data"}, {meta.EXIF, "EXIF metadata"}, {meta.XMP, "XMP metadata"}} {
		if len(c.p) > 0 {
			lines = append(lines, fmt.Sprintf("Size of the %s: %d", c.name, len(c.p)))
		}
	}
	return lines
}

// animRawLines returns what anim_raw must report of the file
// WriteAnimation writes for a and meta, but the canvases' hashes: the
// demuxer's view, then the timestamp of each canvas.
func animRawLines(a *Animation, meta *utils.Metadata) []string {
	lines := []string{
		fmt.Sprintf("canvas %d %d", a.Width, a.Height),
		fmt.Sprintf("loop %d", a.LoopCount),
		fmt.Sprintf("bgcolor 0x%08x", muxAnimBackground(a.Background)),
		fmt.Sprintf("frames %d", len(a.Frames)),
		fmt.Sprintf("flags 0x%x", muxAnimFlags(a, meta)),
	}
	for i, f := range a.Frames {
		blend := "noblend"
		if f.Blend {
			blend = "blend"
		}
		lines = append(lines, fmt.Sprintf("iter %d x %d y %d w %d h %d dur %d dispose %d blend %s has_alpha %d size %d",
			i+1, f.X, f.Y, f.Width, f.Height, f.Duration, b2i(f.DisposeBackground), blend, b2i(muxInteropAlpha(&f)), muxInteropFragmentSize(&f)))
	}
	ts := 0
	for i, f := range a.Frames {
		ts += int(f.Duration)
		lines = append(lines, fmt.Sprintf("out %d ts %d", i, ts))
	}
	return lines
}

// animRaw runs anim_raw on data and returns the lines of its info.txt and
// the canvases it wrote, w*h*4 bytes of RGBA each.
func animRaw(t *testing.T, bin, dir string, data []byte) ([]string, [][]byte) {
	t.Helper()
	out := filepath.Join(dir, "anim_raw")
	if err := os.RemoveAll(out); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(dir, "in.webp")
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	// anim_raw exits with 1 when libwebp fails on the file, which info.txt
	// tells.
	if msg, err := exec.Command(bin, in, out).CombinedOutput(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Fatalf("anim_raw: %v\n%s", err, msg)
		}
	}
	info, err := os.ReadFile(filepath.Join(out, "info.txt"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(info)), "\n")
	var canvases [][]byte
	for k := 0; ; k++ {
		pam, err := os.ReadFile(filepath.Join(out, fmt.Sprintf("frame_%04d.pam", k)))
		if os.IsNotExist(err) {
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
	return lines, canvases
}

// webpinfoWarnings runs webpinfo on data, which must find no error, and
// returns its warnings. webpinfo runs twice: with -quiet -diag, it must
// exit with 0 and print nothing but the warnings, on stderr; with -diag,
// and -bitstream_info if bitstream is set (to parse the headers of the
// frames' ALPH, VP8 and VP8L chunks too), it must print "No error
// detected.", the same warnings, and their number.
func webpinfoWarnings(t *testing.T, webpinfo, dir string, data []byte, bitstream bool) []string {
	t.Helper()
	in := filepath.Join(dir, "webpinfo.webp")
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (stdout, stderr string, err error) {
		var o, e bytes.Buffer
		cmd := exec.Command(webpinfo, append(args, in)...)
		cmd.Stdout, cmd.Stderr = &o, &e
		err = cmd.Run()
		return o.String(), e.String(), err
	}
	stdout, stderr, err := run("-quiet", "-diag")
	if err != nil || stdout != "" {
		t.Fatalf("webpinfo -quiet -diag: %v\n%s\n%s", err, stdout, stderr)
	}
	var warnings []string
	for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
		if line != "" {
			warnings = append(warnings, line)
		}
	}
	args := []string{"-diag"}
	if bitstream {
		args = append(args, "-bitstream_info")
	}
	stdout, stderr2, err := run(args...)
	if err != nil || !strings.Contains(stdout, "\nNo error detected.\n") || stderr2 != stderr {
		t.Fatalf("webpinfo %s: %v\n%s\n%s", strings.Join(args, " "), err, stdout, stderr2)
	}
	if n := len(warnings); n > 0 && !strings.Contains(stdout, fmt.Sprintf("\nThere were %d warning(s).\n", n)) ||
		n == 0 && strings.Contains(stdout, " warning(s).") {
		t.Fatalf("webpinfo: %d warnings on stderr, but\n%s", n, stdout)
	}
	return warnings
}

// TestInteropWriteAnimation checks random animations of frames that
// libwebp wrote against libwebp 1.6.0's tools:
//
//   - webpmux, from the frames as still images and the same parameters
//     and metadata, writes the same file (but the alpha flag, which
//     webpmux sets only for frames with alpha), unless the animation has
//     one frame, which webpmux writes as a still (MuxCleanup: the canvas
//     is not set, so the frame is taken to cover it);
//   - webpinfo finds no error and no warning, but "Alpha flag is set with
//     no alpha data present." when HasAlpha is the only reason for the
//     flag (the container specification asks for the flag when a source
//     picture had transparency, which the frames may have lost);
//   - webpmux -info reports the canvas, features, background, loop count
//     and every frame as described;
//   - anim_raw demuxes the file as described, and decodes it to the
//     canvases of the file that webpmux wrote; on a larger canvas, to
//     those canvases with transparent pixels around.
func TestInteropWriteAnimation(t *testing.T) {
	animRawBin := demuxAnimRaw(t)
	webpmux := muxTool(t, "WEBPMUX", "webpmux")
	webpinfo := muxTool(t, "WEBPINFO", "webpinfo")
	pool := muxInteropPool(t)
	r := rand.New(rand.NewPCG(4, 2))
	dir := t.TempDir()
	forced, compared, larger := 0, 0, 0
	for i := range 60 {
		a, m := muxInteropAnimation(r, pool)
		var buf bytes.Buffer
		if err := WriteAnimation(context.Background(), &buf, a, m); err != nil {
			t.Fatalf("animation %d: %v", i, err)
		}
		data := buf.Bytes()
		name := fmt.Sprintf("animation %d (%dx%d, %d frames)", i, a.Width, a.Height, len(a.Frames))

		alpha := false
		for _, f := range a.Frames {
			alpha = alpha || muxInteropAlpha(&f)
		}
		var want []string
		if a.HasAlpha && !alpha {
			want = []string{"Warning: Alpha flag is set with no alpha data present."}
			forced++
		}
		if got := webpinfoWarnings(t, webpinfo, dir, data, true); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: webpinfo warnings %q, want %q", name, got, want)
		}

		// webpinfoWarnings has written data to webpinfo.webp.
		info, err := exec.Command(webpmux, "-info", filepath.Join(dir, "webpinfo.webp")).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: webpmux -info: %v\n%s", name, err, info)
		}
		if got, want := strings.TrimSpace(string(info)), strings.Join(webpmuxInfoLines(a, m), "\n"); got != want {
			t.Errorf("%s: webpmux -info:\n%s\nwant\n%s", name, got, want)
		}

		lines, canvases := animRaw(t, animRawBin, dir, data)
		if got, want := strings.Join(lines, "\n"), strings.Join(animRawLines(a, m), "\n"); got != want {
			t.Errorf("%s: anim_raw:\n%s\nwant\n%s", name, got, want)
		}

		if len(a.Frames) == 1 {
			continue // webpmux writes a still, whose canvas is the frame
		}
		compared++
		muxed := webpmuxAnimation(t, webpmux, dir, a, m)
		mine := bytes.Clone(data)
		if a.HasAlpha && !alpha {
			mine[20] &^= alphaFlag
		}
		if !bytes.Equal(mine, muxed) {
			t.Errorf("%s: WriteAnimation wrote\n%x\nwebpmux\n%x", name, data, muxed)
		}
		_, want2 := animRaw(t, animRawBin, dir, muxed)
		if len(canvases) != len(want2) {
			t.Fatalf("%s: %d canvases, %d from webpmux's file", name, len(canvases), len(want2))
		}
		for k := range canvases {
			if !bytes.Equal(canvases[k], want2[k]) {
				t.Errorf("%s: canvas %d differs from that of webpmux's file", name, k)
			}
		}

		// The same frames on a larger canvas.
		big := *a
		big.Width += 1 + r.IntN(9)
		big.Height += 1 + r.IntN(9)
		buf.Reset()
		if err := WriteAnimation(context.Background(), &buf, &big, nil); err != nil {
			t.Fatal(err)
		}
		if got := webpinfoWarnings(t, webpinfo, dir, buf.Bytes(), true); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s on a %dx%d canvas: webpinfo warnings %q, want %q", name, big.Width, big.Height, got, want)
		}
		lines, bigCanvases := animRaw(t, animRawBin, dir, buf.Bytes())
		if got, want := strings.Join(lines, "\n"), strings.Join(animRawLines(&big, nil), "\n"); got != want {
			t.Errorf("%s on a %dx%d canvas: anim_raw:\n%s\nwant\n%s", name, big.Width, big.Height, got, want)
		}
		for k, c := range bigCanvases {
			want := make([]byte, 4*big.Width*big.Height)
			for y := range a.Height {
				copy(want[4*y*big.Width:], want2[k][4*y*a.Width:4*(y+1)*a.Width])
			}
			if !bytes.Equal(c, want) {
				t.Errorf("%s on a %dx%d canvas: canvas %d is not that of webpmux's file with transparent pixels around", name, big.Width, big.Height, k)
			}
		}
		larger++
	}
	t.Logf("%d animations with the alpha flag forced, %d compared with webpmux, %d on a larger canvas", forced, compared, larger)
	if forced < 5 || compared < 40 || larger < 40 {
		t.Errorf("%d animations with the alpha flag forced, %d compared with webpmux, %d on a larger canvas; want 5, 40 and 40 at least", forced, compared, larger)
	}
}

// TestInteropWriteAnimationRemux remuxes the animated fixtures of the
// decoder that libwebp takes (WriteAnimation of what Demux reports), and
// checks that anim_raw decodes the remuxes to the canvases of the
// manifest, at the same timestamps, and webpinfo finds no error and no
// warning in them. The crafted fixtures are among them: their unknown
// chunks are dropped, a frame's ANMF size is that of its bitstream, and
// the alpha flag is set if a frame has alpha.
func TestInteropWriteAnimationRemux(t *testing.T) {
	animRawBin := demuxAnimRaw(t)
	webpinfo := muxTool(t, "WEBPINFO", "webpinfo")
	f, err := os.Open(filepath.Join(animFixtureDir, "manifest.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	outs := map[string][]string{}
	var name string
	s := bufio.NewScanner(f)
	for s.Scan() {
		w := strings.Fields(s.Text())
		switch {
		case len(w) == 6 && w[0] == "file":
			name = w[1]
		case len(w) == 2 && w[0] == "error", len(w) == 6 && w[0] == "out":
			outs[name] = append(outs[name], strings.Join(w, " "))
		}
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	remuxed := 0
	var changed []string
	for _, m := range readAnimManifest(t) {
		if m.reject {
			continue
		}
		data, err := os.ReadFile(filepath.Join(animFixtureDir, m.name))
		if err != nil {
			t.Fatal(err)
		}
		a, meta := remuxOf(data)
		var buf bytes.Buffer
		if err := WriteAnimation(context.Background(), &buf, a, meta); err != nil {
			t.Errorf("%s: %v", m.name, err)
			continue
		}
		if w := webpinfoWarnings(t, webpinfo, dir, buf.Bytes(), true); len(w) != 0 {
			t.Errorf("%s: webpinfo warnings %q", m.name, w)
		}
		lines, canvases := animRaw(t, animRawBin, dir, buf.Bytes())
		var got []string
		k := 0
		for _, line := range lines {
			switch w := strings.Fields(line); w[0] {
			case "out":
				sum := sha256.Sum256(canvases[k])
				got = append(got, line+" sha256 "+hex.EncodeToString(sum[:]))
				k++
			case "getnext_error":
				got = append(got, "error "+w[1])
			}
		}
		if strings.Join(got, "\n") != strings.Join(outs[m.name], "\n") {
			t.Errorf("%s: the remux decodes to\n%s\nthe manifest says\n%s", m.name, strings.Join(got, "\n"), strings.Join(outs[m.name], "\n"))
		}
		remuxed++
		if !bytes.Equal(buf.Bytes(), data) {
			changed = append(changed, m.name)
		}
	}
	if remuxed < 20 || len(changed) < 3 {
		t.Errorf("%d fixtures remuxed, %d of them changed; want 20 and 3 at least", remuxed, len(changed))
	}
	t.Logf("%d fixtures remuxed; changed: %s", remuxed, strings.Join(changed, ", "))
}

// TestInteropRemuxRefusals checks the animations of remuxRefusals, which
// Demux takes and WriteAnimation refuses to remux, against libwebp 1.6.0.
// Its demuxer takes each one as Demux does (anim_raw reports the same
// canvas, flags and frames), and webpinfo finds no error in the container.
// Its muxer (webpmux -info) refuses those with a 9-byte VP8 payload, as
// WriteAnimation does, and takes the others, whose fault is an empty ALPH
// chunk. Its decoder fails on the frame that WriteAnimation refuses, so
// the refusal loses no frame that libwebp decodes.
func TestInteropRemuxRefusals(t *testing.T) {
	bin := demuxAnimRaw(t)
	webpmux := muxTool(t, "WEBPMUX", "webpmux")
	webpinfo := muxTool(t, "WEBPINFO", "webpinfo")
	dir := t.TempDir()
	short := 0
	for _, c := range remuxRefusals() {
		want := libwebpDemux(t, bin, c.data)
		if got := demuxLines(c.data); want == nil || strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: Demux:\n%s\nlibwebp 1.6.0:\n%s", c.name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if w := webpinfoWarnings(t, webpinfo, dir, c.data, false); len(w) != 0 {
			t.Errorf("%s: webpinfo warnings %q", c.name, w)
		}
		a, _ := remuxOf(c.data)
		vp8x9 := slices.ContainsFunc(a.Frames, func(f AnimFrame) bool { return !f.Lossless && len(f.Image) == vp8FrameHeaderSize-1 })
		info, err := exec.Command(webpmux, "-info", filepath.Join(dir, "webpinfo.webp")).CombinedOutput()
		if refused := strings.Contains(string(info), "Failed to create mux object"); refused != vp8x9 || refused != (err != nil) {
			t.Errorf("%s: webpmux -info: %v\n%s\nwant it to refuse the file: %v", c.name, err, info, vp8x9)
		}
		if vp8x9 {
			short++
		}
		var n int
		if _, err := fmt.Sscanf(c.err, "frame %d:", &n); err != nil {
			t.Fatalf("%s: %q: %v", c.name, c.err, err)
		}
		lines, _ := animRaw(t, bin, dir, c.data)
		if last := lines[len(lines)-1]; last != fmt.Sprintf("getnext_error %d", n-1) {
			t.Errorf("%s: anim_raw ends with %q, want the decoder to fail on frame %d (getnext_error %d)", c.name, last, n, n-1)
		}
	}
	if n := len(remuxRefusals()); short != 4 || n-short != 1 {
		t.Errorf("%d of %d animations with a 9-byte VP8 payload, want 4 of 5", short, n)
	}
}

// TestInteropWriteAnimationLimits checks the animations of
// TestWriteAnimation, canvases and offsets at the limits included, with
// webpinfo and webpmux -info, which do not decode them: webpinfo finds no
// error and no warning (but that of a forced alpha flag), and webpmux
// reports them as described.
func TestInteropWriteAnimationLimits(t *testing.T) {
	webpmux := muxTool(t, "WEBPMUX", "webpmux")
	webpinfo := muxTool(t, "WEBPINFO", "webpinfo")
	dir := t.TempDir()
	for i, a := range muxAnimTests() {
		alpha := false
		for _, f := range a.Frames {
			alpha = alpha || muxInteropAlpha(&f)
		}
		var want []string
		if a.HasAlpha && !alpha {
			want = []string{"Warning: Alpha flag is set with no alpha data present."}
		}
		for _, m := range []*utils.Metadata{{}, {ICCProfile: []byte("icc"), EXIF: []byte("exif"), XMP: []byte("x")}} {
			var buf bytes.Buffer
			if err := WriteAnimation(context.Background(), &buf, a, m); err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("animation %d (%dx%d, %d frames)", i, a.Width, a.Height, len(a.Frames))
			if got := webpinfoWarnings(t, webpinfo, dir, buf.Bytes(), false); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("%s: webpinfo warnings %q, want %q", name, got, want)
			}
			info, err := exec.Command(webpmux, "-info", filepath.Join(dir, "webpinfo.webp")).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: webpmux -info: %v\n%s", name, err, info)
			}
			if got, want := strings.TrimSpace(string(info)), strings.Join(webpmuxInfoLines(a, m), "\n"); got != want {
				t.Errorf("%s: webpmux -info:\n%s\nwant\n%s", name, got, want)
			}
		}
	}
}
