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
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// libwebpEncoderTool returns the path of img2webp or gif2webp of libwebp
// 1.6.0: the file env names, else name from PATH. The test is skipped
// without it, unless env or CI is set.
func libwebpEncoderTool(t *testing.T, env, name string) string {
	t.Helper()
	if p := os.Getenv(env); p != "" {
		name = p
	}
	bin, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv(env) != "" || os.Getenv("CI") != "" {
			t.Fatalf("%s: %v", name, err)
		}
		t.Skipf("%s: %v", name, err)
	}
	out, err := exec.Command(bin, "-version").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "WebP Encoder version: 1.6.0") {
		t.Fatalf("%s -version = %q, %v; want libwebp 1.6.0", bin, out, err)
	}
	return bin
}

// sizeClip is an input of the size table: full-canvas frames and their
// durations in milliseconds, and for gif2webp the same clip as a GIF.
type sizeClip struct {
	name   string
	group  string
	frames []*image.NRGBA
	ms     []int
	gif    []byte
}

// gifLikeClip returns a sticker as GIF files have them: 30 frames of 240 x
// 180 on a transparent canvas, from a palette of 8 colors, each frame
// showing 60 ms. An opaque badge stays in place while its eyes blink and
// its mouth changes color, sparkles blink in the four corners and a ball
// bounces along the bottom, so a frame changes several small areas far
// apart. The GIF has one full-screen frame each, disposed to the
// background, and its decoded frames are the clip's.
func gifLikeClip(t *testing.T) sizeClip {
	t.Helper()
	pal := color.Palette{
		color.NRGBA{}, color.NRGBA{30, 60, 140, 255}, color.NRGBA{250, 250, 250, 255},
		color.NRGBA{20, 20, 20, 255}, color.NRGBA{220, 60, 80, 255}, color.NRGBA{250, 150, 40, 255},
		color.NRGBA{250, 230, 60, 255}, color.NRGBA{200, 30, 30, 255},
	}
	const w, h, n = 240, 180, 30
	g := &gif.GIF{Config: image.Config{ColorModel: pal, Width: w, Height: h}, LoopCount: 0}
	clip := sizeClip{name: "GIF-like sticker 240x180", group: "GIF-like"}
	for i := range n {
		p := image.NewPaletted(image.Rect(0, 0, w, h), pal)
		for y := range h {
			for x := range w {
				dx, dy := x-120, y-85
				switch r2 := dx*dx + dy*dy; {
				case r2 <= 47*47:
					p.SetColorIndex(x, y, 1)
				case r2 <= 50*50:
					p.SetColorIndex(x, y, 2)
				}
			}
		}
		eye := 12
		if i%10 >= 7 {
			eye = 2 // closed
		}
		for _, x0 := range []int{100, 132} {
			for y := 66 + 12 - eye; y < 78; y++ {
				for x := x0; x < x0+8; x++ {
					p.SetColorIndex(x, y, 3)
				}
			}
		}
		for y := 105; y < 111; y++ {
			for x := 100; x < 140; x++ {
				p.SetColorIndex(x, y, uint8(4+i/5%2))
			}
		}
		for k, c := range [][2]int{{15, 15}, {210, 20}, {20, 150}, {205, 155}} {
			if (i+3*k)%8 >= 2 {
				continue
			}
			for d := -3; d <= 3; d++ {
				p.SetColorIndex(c[0]+d, c[1], 6)
				p.SetColorIndex(c[0], c[1]+d, 6)
			}
		}
		bx, by := 10+7*i, 160-[]int{0, 6, 10, 12, 10, 6}[i%6]
		for y := by; y < by+12; y++ {
			for x := bx; x < bx+12; x++ {
				if dx, dy := 2*(x-bx)-11, 2*(y-by)-11; dx*dx+dy*dy <= 121 {
					p.SetColorIndex(x, y, 7)
				}
			}
		}
		g.Image = append(g.Image, p)
		g.Delay = append(g.Delay, 6)
		g.Disposal = append(g.Disposal, gif.DisposalBackground)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	clip.gif = b.Bytes()
	d, err := gif.DecodeAll(bytes.NewReader(clip.gif))
	if err != nil {
		t.Fatal(err)
	}
	for k, p := range d.Image {
		f := toNRGBA(p)
		if !bytes.Equal(f.Pix, toNRGBA(g.Image[k]).Pix) {
			t.Fatalf("GIF frame %d does not decode to the clip's", k)
		}
		clip.frames = append(clip.frames, f)
		clip.ms = append(clip.ms, 10*d.Delay[k])
	}
	return clip
}

// sizeClips returns the inputs of the size table: the prototype corpus of
// the design (§7.5, 480 x 320), the animated fixtures of package decoder
// but gif_ticker.webp (as AnimationDecoder composes them), and
// gifLikeClip.
func sizeClips(t *testing.T) []sizeClip {
	t.Helper()
	bg := corpusBackground(t, 480, 320)
	var cs []sizeClip
	for _, name := range protoClips {
		c := sizeClip{name: name + " 480x320", group: "corpus"}
		switch name {
		case "sprite":
			c.frames = protoSpriteFrames(bg, 24)
		case "fade":
			c.frames = protoFadeFrames(bg, 30)
		case "spritefade":
			c.frames = protoSpriteFadeFrames(bg, 30)
		}
		for range c.frames {
			c.ms = append(c.ms, 100)
		}
		cs = append(cs, c)
	}
	files, err := filepath.Glob("../decoder/testdata/anim/*.webp")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasPrefix(filepath.Base(f), "craft_") {
			continue // malformed on purpose
		}
		if filepath.Base(f) == "gif_ticker.webp" {
			// A 480x40 fixture for the decoder's blend benchmark
			// (BenchmarkAnimationDecoder/ticker480x40), not one of the
			// small clips that the table's fixtures row sums.
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out := decodeAnim(t, data)
		c := sizeClip{name: fmt.Sprintf("%s %dx%d", strings.TrimSuffix(filepath.Base(f), ".webp"), out.info.Width, out.info.Height), group: "fixtures"}
		for k, img := range out.frames {
			if ms := int(out.infos[k].Duration / time.Millisecond); ms > 0 {
				// img2webp refuses a frame of 0 ms, which is never shown.
				c.frames = append(c.frames, img)
				c.ms = append(c.ms, ms)
			}
		}
		cs = append(cs, c)
	}
	return append(cs, gifLikeClip(t))
}

// sizeResult is one cell of the size table: a file, its frames, and the
// lowest PSNR over the input frames of what it shows during each.
type sizeResult struct {
	bytes, frames int
	psnr          float64
}

// measureSize decodes data with AnimationDecoder (which composes as
// libwebp does) and compares what it shows at the start of each input
// frame with that frame: the PSNR of premultiplied RGB, so that the colors
// under transparent pixels do not count; +Inf when every frame is shown
// exactly. It fails the test if the file does not last as long as the
// input or if the alpha of a shown frame differs.
func measureSize(t *testing.T, c sizeClip, data []byte) sizeResult {
	t.Helper()
	out := decodeAnim(t, data)
	r := sizeResult{bytes: len(data), frames: len(out.frames), psnr: math.Inf(1)}
	total := 0
	for _, ms := range c.ms {
		total += ms
	}
	if len(out.frames) > 1 && out.info.Duration != time.Duration(total)*time.Millisecond {
		t.Errorf("%s: %d bytes last %v, want %d ms", c.name, len(data), out.info.Duration, total)
	}
	start, k := 0, 0
	for i, f := range c.frames {
		if c.ms[i] == 0 {
			continue // never shown
		}
		at := time.Duration(start) * time.Millisecond
		for k+1 < len(out.frames) && out.infos[k+1].Start <= at {
			k++
		}
		start += c.ms[i]
		var se float64
		alpha := true
		for p := 0; p < len(f.Pix); p += 4 {
			got, want := out.frames[k].Pix[p:p+4], f.Pix[p:p+4]
			alpha = alpha && got[3] == want[3]
			for ch := range 3 {
				d := (float64(got[ch])*float64(got[3]) - float64(want[ch])*float64(want[3])) / 255
				se += d * d
			}
		}
		if !alpha {
			t.Errorf("%s: frame %d shows another alpha", c.name, i)
		}
		if se > 0 {
			r.psnr = math.Min(r.psnr, 10*math.Log10(255*255*float64(3*len(f.Pix)/4)/se))
		}
	}
	return r
}

// encodeSizeClip encodes c with AnimationEncoder.
func encodeSizeClip(t *testing.T, c sizeClip, o *Options) []byte {
	t.Helper()
	b := c.frames[0].Rect
	e, err := NewAnimationEncoder(b.Dx(), b.Dy(), o, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Release()
	for i, f := range c.frames {
		if err := e.AddFrame(f, time.Duration(c.ms[i])*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := e.Encode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// runTool runs a libwebp tool whose last arguments are "-o" and the file
// it writes, and returns that file.
func runTool(t *testing.T, bin string, args ...string) []byte {
	t.Helper()
	out := args[len(args)-1]
	if msg, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v\n%s", filepath.Base(bin), strings.Join(args, " "), err, msg)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestAnimSizeTable prints the size table of the v2.3.0 release notes:
// each clip of sizeClips encoded by AnimationEncoder and by libwebp 1.6.0's
// img2webp (and gif2webp, for the GIF), lossless and lossy at the same
// settings (quality 75, method 4: the defaults of the tools, and
// NewLossyEncoderOptions(PresetDefault, 75); lossless level 6 is method 4
// and quality 75 too), with the frames each file keeps and the lowest
// PSNR of what it shows. libwebp is also run with the keyframes of
// -kmin 3 -kmax 5, its own way to bound the drift of lossy animations. It
// is informational: it fails only if a lossless file does not show its
// input exactly or a file does not decode to the input's duration and
// alpha. Its name does not match -run Interop, so CI's interop job does
// not run it; run it with
//
//	go test -tags interop -run '^TestAnimSizeTable$' -v ./encoder
func TestAnimSizeTable(t *testing.T) {
	img2webp := libwebpEncoderTool(t, "IMG2WEBP", "img2webp")
	gif2webp := libwebpEncoderTool(t, "GIF2WEBP", "gif2webp")
	lossless, _ := NewLosslessEncoderOptions(PresetDefault, 6)
	lossless.Method, lossless.Quality = 4, 75
	lossy, _ := NewLossyEncoderOptions(PresetDefault, 75)
	rows := []string{
		"| Clip | Frames | Mode | This encoder | img2webp | img2webp -kmin 3 -kmax 5 | gif2webp |",
		"|---|---|---|---|---|---|---|",
	}
	cell := func(r sizeResult, lossy bool) string {
		if !lossy {
			return fmt.Sprintf("%d B, %d fr.", r.bytes, r.frames)
		}
		return fmt.Sprintf("%d B, %d fr., %.2f dB", r.bytes, r.frames, r.psnr)
	}
	type total struct{ clips, ours, lib int }
	sums := map[string]*total{}
	groups := []string{"corpus", "fixtures", "GIF-like", "all clips"}
	for _, g := range groups {
		for _, m := range []string{"lossless", "lossy q75"} {
			sums[g+" "+m] = &total{}
		}
	}
	for _, c := range sizeClips(t) {
		dir := t.TempDir()
		var frameArgs []string
		for i, f := range c.frames {
			p := filepath.Join(dir, fmt.Sprintf("f%04d.png", i))
			w, err := os.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(w, f); err != nil {
				t.Fatal(err)
			}
			w.Close()
			frameArgs = append(frameArgs, "-d", fmt.Sprint(c.ms[i]), p)
		}
		var gifPath string
		if c.gif != nil {
			gifPath = filepath.Join(dir, "in.gif")
			if err := os.WriteFile(gifPath, c.gif, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, isLossy := range []bool{false, true} {
			mode, o, flags := "lossless", lossless, []string{"-lossless"}
			if isLossy {
				mode, o, flags = "lossy q75", lossy, []string{"-lossy", "-q", "75"}
			}
			ours := measureSize(t, c, encodeSizeClip(t, c, o))
			lib := measureSize(t, c, runTool(t, img2webp, append(append([]string{"-loop", "0"}, flags...), append(frameArgs, "-o", filepath.Join(dir, "img2webp.webp"))...)...))
			if !isLossy && (!math.IsInf(ours.psnr, 1) || !math.IsInf(lib.psnr, 1)) {
				t.Errorf("%s: a lossless file is not exact (%.2f dB, img2webp %.2f dB)", c.name, ours.psnr, lib.psnr)
			}
			for _, g := range []string{c.group, "all clips"} {
				s := sums[g+" "+mode]
				s.clips++
				s.ours += ours.bytes
				s.lib += lib.bytes
			}
			key := "–"
			if isLossy {
				r := measureSize(t, c, runTool(t, img2webp, append(append([]string{"-loop", "0", "-kmin", "3", "-kmax", "5"}, flags...), append(frameArgs, "-o", filepath.Join(dir, "img2webp-k.webp"))...)...))
				key = cell(r, true)
			}
			g := "–"
			if gifPath != "" {
				gflags := []string{}
				if isLossy {
					gflags = []string{"-lossy", "-q", "75"}
				}
				r := measureSize(t, c, runTool(t, gif2webp, append(append([]string{"-quiet"}, gflags...), gifPath, "-o", filepath.Join(dir, "gif2webp.webp"))...))
				if !isLossy && !math.IsInf(r.psnr, 1) {
					t.Errorf("%s: gif2webp's lossless file is not exact (%.2f dB)", c.name, r.psnr)
				}
				g = cell(r, isLossy)
			}
			rows = append(rows, fmt.Sprintf("| %s | %d | %s | %s (%+.1f%%) | %s | %s | %s |", c.name, len(c.frames), mode,
				cell(ours, isLossy), 100*(float64(ours.bytes)/float64(lib.bytes)-1), cell(lib, isLossy), key, g))
		}
	}
	for _, g := range groups {
		for _, mode := range []string{"lossless", "lossy q75"} {
			s := sums[g+" "+mode]
			rows = append(rows, fmt.Sprintf("| %s, total | %d clips | %s | %d B (%+.1f%%) | %d B | | |", g, s.clips, mode, s.ours, 100*(float64(s.ours)/float64(s.lib)-1), s.lib))
		}
	}
	t.Log("\n" + strings.Join(rows, "\n"))
}
