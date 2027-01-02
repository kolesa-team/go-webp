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
	"image/color"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// animWebpmuxEnv sets the number of random animations of
// TestInteropAnimWebpmux (40 by default, 12 with -short), and
// animWebpmuxSeedEnv the seed of their generator (1 by default).
const (
	animWebpmuxEnv     = "ANIM_WEBPMUX_N"
	animWebpmuxSeedEnv = "ANIM_WEBPMUX_SEED"
)

// TestInteropAnimWebpmux builds random animations the way users make them,
// with libwebp 1.6.0's cwebp and webpmux, and requires AnimationDecoder to
// give what anim_raw (its WebPAnimDecoder) gives, byte for byte: Info,
// every frame with its FrameInfo, and io.EOF or the error after them.
// The frames have random sizes and offsets (odd ones too, which webpmux
// rounds down), durations, dispose and blend methods; they are lossy or
// lossless, opaque or with alpha that takes values other than powers of
// two and 0 over random colors, encoded with and without -exact (lossy
// ones with a quantized alpha plane too). The animations have a random
// loop count and background color, and are decoded with and without
// threads. An animation of one frame comes out of webpmux as a still
// picture, which AnimationDecoder decodes as Decode does (AnimationInfo
// differs from libwebp's there). The number of animations and the seed
// come from the environment (animWebpmuxEnv, animWebpmuxSeedEnv), to run
// more.
func TestInteropAnimWebpmux(t *testing.T) {
	bin := animRawBinary(t)
	cwebp := animTool(t, "CWEBP", "cwebp")
	webpmux := animTool(t, "WEBPMUX", "webpmux")
	n := 40
	if testing.Short() {
		n = 12
	}
	seed := uint64(1)
	for _, v := range []struct {
		env string
		p   *int
		q   *uint64
	}{{animWebpmuxEnv, &n, nil}, {animWebpmuxSeedEnv, nil, &seed}} {
		s := os.Getenv(v.env)
		if s == "" {
			continue
		}
		u, err := strconv.ParseUint(s, 10, 63)
		if err != nil {
			t.Fatalf("%s=%q: %v", v.env, s, err)
		}
		if v.p != nil {
			*v.p = int(u)
		} else {
			*v.q = u
		}
	}
	r := rand.New(rand.NewPCG(seed, 35))
	frames, stills := 0, 0
	for i := range n {
		dir := filepath.Join(t.TempDir(), strconv.Itoa(i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		file, desc := webpmuxRandomAnim(t, r, cwebp, webpmux, dir)
		threads := r.IntN(2) == 1
		want := webpmuxAnimRaw(t, bin, file, dir, threads)
		data := readPath(t, file)
		msg := fmt.Sprintf("animation %d (seed %d, %s, threads %v)", i, seed, desc, threads)
		a, err := NewAnimationDecoder(bytes.NewReader(data), &Options{UseThreads: threads, Limits: noLimits})
		if want.rejected {
			if err == nil {
				t.Fatalf("%s: accepted; libwebp rejects it", msg)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", msg, err)
		}
		var total time.Duration
		for _, f := range want.frames {
			total += time.Duration(f.duration) * time.Millisecond
		}
		wantInfo := AnimationInfo{
			CanvasWidth: want.w, CanvasHeight: want.h, Width: want.w, Height: want.h,
			FrameCount: len(want.frames), LoopCount: want.loop, Background: animBackgroundColor(want.background), Duration: total,
		}
		if a.comp == nil {
			// webpmux writes an animation of one frame as a still
			// picture, of the frame's size: Info then holds no loop
			// count and no background (AnimationInfo), unlike libwebp's.
			wantInfo.LoopCount, wantInfo.Background = 1, color.NRGBA{}
			stills++
		}
		if info := a.Info(); info != wantInfo {
			t.Fatalf("%s: Info %+v, libwebp's %+v", msg, info, wantInfo)
		}
		for k, o := range want.outputs {
			img, fi, err := a.Next()
			if err != nil {
				t.Fatalf("%s: frame %d: %v", msg, k, err)
			}
			if !bytes.Equal(img.Pix[:4*want.w*want.h], o.pix) {
				t.Fatalf("%s: frame %d differs from libwebp's (%s)", msg, k, file)
			}
			f := want.frames[k]
			wantFI := FrameInfo{
				Index:    k,
				Start:    time.Duration(o.timestamp-f.duration) * time.Millisecond,
				Duration: time.Duration(f.duration) * time.Millisecond,
				Rect:     f.rect,
			}
			if fi != wantFI {
				t.Fatalf("%s: frame %d: %+v, libwebp's %+v", msg, k, fi, wantFI)
			}
		}
		_, _, err = a.Next()
		if want.errFrame >= 0 {
			prefix := fmt.Sprintf("decoder: frame %d: VP8_STATUS_", want.errFrame)
			if err == nil || !strings.HasPrefix(err.Error(), prefix) {
				t.Fatalf("%s: %v, want an error that starts with %q", msg, err, prefix)
			}
		} else if err != io.EOF {
			t.Fatalf("%s: after the last frame: %v, want io.EOF", msg, err)
		}
		frames += len(want.outputs)
	}
	t.Logf("%d animations (%d of one frame, written as still pictures), %d frames", n, stills, frames)
	if n >= 10 && stills > n/2 {
		t.Errorf("%d of %d animations are still pictures", stills, n)
	}
}

// animTool returns the path of a tool of libwebp: the file the environment
// variable env names, else name from PATH. Like anim_raw, it is required
// when ANIM_RAW or CI is set, and the test is skipped without it otherwise.
func animTool(t *testing.T, env, name string) string {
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
	return p
}

// webpmuxRandomAnim writes into dir the frames of a random animation,
// encoded by cwebp, and the animation that webpmux makes of them, and
// returns its path and a description of it.
func webpmuxRandomAnim(t *testing.T, r *rand.Rand, cwebp, webpmux, dir string) (string, string) {
	t.Helper()
	n := 1 + r.IntN(6)
	var args []string
	var desc []string
	for k := range n {
		w, h := 1+r.IntN(40), 1+r.IntN(40)
		img := webpmuxPicture(r, w, h)
		pam := filepath.Join(dir, fmt.Sprintf("frame%d.pam", k))
		if err := os.WriteFile(pam, append(pamHeader(w, h), img.Pix...), 0o644); err != nil {
			t.Fatal(err)
		}
		var enc []string
		if r.IntN(2) == 0 {
			enc = append(enc, "-lossless", "-q", strconv.Itoa(r.IntN(101)), "-m", strconv.Itoa(r.IntN(5)))
		} else {
			enc = append(enc, "-q", strconv.Itoa(5+r.IntN(95)), "-m", strconv.Itoa(r.IntN(7)))
			if r.IntN(3) == 0 {
				enc = append(enc, "-alpha_q", strconv.Itoa(r.IntN(100)))
			}
			if r.IntN(3) == 0 {
				enc = append(enc, "-alpha_filter", []string{"none", "fast", "best"}[r.IntN(3)])
			}
		}
		if r.IntN(2) == 0 {
			enc = append(enc, "-exact")
		}
		frame := filepath.Join(dir, fmt.Sprintf("frame%d.webp", k))
		webpmuxRun(t, cwebp, append(enc, "-quiet", pam, "-o", frame)...)
		x, y := r.IntN(24), r.IntN(24)
		dur := []int{0, 1, 40, 100, 0xFFFFFF, r.IntN(1000)}[r.IntN(6)]
		blend := []string{"+b", "-b"}[r.IntN(2)]
		dispose := r.IntN(2)
		args = append(args, "-frame", frame, fmt.Sprintf("+%d+%d+%d+%d%s", dur, x, y, dispose, blend))
		desc = append(desc, fmt.Sprintf("%dx%d+%d+%d %s dispose %d %s", w, h, x, y, strings.Join(enc, " "), dispose, blend))
	}
	loop := []int{0, 1, 3, 65535}[r.IntN(4)]
	bg := fmt.Sprintf("%d,%d,%d,%d", r.IntN(256), r.IntN(256), r.IntN(256), r.IntN(256))
	out := filepath.Join(dir, "anim.webp")
	webpmuxRun(t, webpmux, append(args, "-loop", strconv.Itoa(loop), "-bgcolor", bg, "-o", out)...)
	return out, fmt.Sprintf("loop %d bgcolor %s, frames %s", loop, bg, strings.Join(desc, "; "))
}

// webpmuxPicture returns a w x h picture of random colors: opaque, or with
// an alpha channel of random values, or of 0, 3, 77, 129, 250 and 255
// (random colors under alpha 0 too), or of a gradient.
func webpmuxPicture(r *rand.Rand, w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	mode := r.IntN(4)
	for y := range h {
		for x := range w {
			p := img.Pix[y*img.Stride+4*x:]
			p[0], p[1], p[2] = byte(r.Uint32()), byte(r.Uint32()), byte(r.Uint32())
			switch mode {
			case 0:
				p[3] = 255
			case 1:
				p[3] = byte(r.Uint32())
			case 2:
				p[3] = []byte{0, 3, 77, 129, 250, 255}[r.IntN(6)]
			default:
				p[3] = byte((x*37 + y*11) % 256)
			}
		}
	}
	return img
}

// webpmuxRun runs a tool of libwebp and fails the test if it fails.
func webpmuxRun(t *testing.T, tool string, args ...string) {
	t.Helper()
	if out, err := exec.Command(tool, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v\n%s", tool, strings.Join(args, " "), err, out)
	}
}

// webpmuxAnim is what anim_raw reports of an animation.
type webpmuxAnim struct {
	rejected   bool // by WebPDemux or WebPAnimDecoderNew
	w, h       int
	loop       int
	background uint32
	frames     []webpmuxFrame
	outputs    []webpmuxOutput
	errFrame   int // the frame whose GetNext failed, -1 if none did
}

type webpmuxFrame struct {
	rect     image.Rectangle
	duration int
}

type webpmuxOutput struct {
	timestamp int
	pix       []byte // the canvas, RGBA
}

// webpmuxAnimRaw runs anim_raw (with -mt when threads is set) on file,
// writing its output into a new directory in dir, and parses it.
func webpmuxAnimRaw(t *testing.T, bin, file, dir string, threads bool) webpmuxAnim {
	t.Helper()
	out := filepath.Join(dir, "anim_raw")
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{file, out}
	if threads {
		args = append([]string{"-mt"}, args...)
	}
	cmd := exec.Command(bin, args...)
	stderr, err := cmd.CombinedOutput()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Fatalf("%v: %v\n%s", cmd, err, stderr)
		}
	}
	info, err := os.ReadFile(filepath.Join(out, "info.txt"))
	if err != nil {
		t.Fatalf("%v: no info.txt: %v\n%s", cmd, err, stderr)
	}
	a := webpmuxAnim{errFrame: -1}
	sc := bufio.NewScanner(bytes.NewReader(info))
	for sc.Scan() {
		line := sc.Text()
		f := strings.Fields(line)
		var err error
		switch {
		case len(f) == 0:
			err = errors.New("empty")
		case f[0] == "demux_error" || f[0] == "animdec_new_error":
			a.rejected = true
		case f[0] == "canvas":
			_, err = fmt.Sscanf(line, "canvas %d %d", &a.w, &a.h)
		case f[0] == "loop":
			_, err = fmt.Sscanf(line, "loop %d", &a.loop)
		case f[0] == "bgcolor":
			_, err = fmt.Sscanf(line, "bgcolor 0x%x", &a.background)
		case f[0] == "frames" || f[0] == "flags":
		case f[0] == "iter":
			var k, x, y, w, h, dur, dispose, alpha, size int
			var blend string
			_, err = fmt.Sscanf(line, "iter %d x %d y %d w %d h %d dur %d dispose %d blend %s has_alpha %d size %d",
				&k, &x, &y, &w, &h, &dur, &dispose, &blend, &alpha, &size)
			if err == nil && k != len(a.frames)+1 {
				err = fmt.Errorf("frame %d, want %d", k, len(a.frames)+1)
			}
			a.frames = append(a.frames, webpmuxFrame{rect: image.Rect(x, y, x+w, y+h), duration: dur})
		case f[0] == "out":
			var k, ts int
			_, err = fmt.Sscanf(line, "out %d ts %d", &k, &ts)
			if err == nil && k != len(a.outputs) {
				err = fmt.Errorf("canvas %d, want %d", k, len(a.outputs))
			}
			pam := readPath(t, filepath.Join(out, fmt.Sprintf("frame_%04d.pam", k)))
			a.outputs = append(a.outputs, webpmuxOutput{timestamp: ts, pix: readFramePAMBytes(t, pam, a.w, a.h)})
		case f[0] == "getnext_error":
			_, err = fmt.Sscanf(line, "getnext_error %d", &a.errFrame)
		default:
			err = errors.New("unknown")
		}
		if err != nil {
			t.Fatalf("%v: info.txt line %q: %v\n%s", cmd, line, err, info)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if !a.rejected && a.errFrame < 0 && len(a.outputs) != len(a.frames) {
		t.Fatalf("%v: %d canvases of %d frames\n%s", cmd, len(a.outputs), len(a.frames), info)
	}
	return a
}
