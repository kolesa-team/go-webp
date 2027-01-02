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

package encoder

import (
	"crypto/sha256"
	"fmt"
	"image"
	"math"
	"testing"
	"time"
)

// driftClip returns n frames of a slow fade with a moving sprite, for
// TestAnimationEncoderDriftLong: the background of the corpus (translucent
// in a band if alpha) fades out, frame i scaling its colors by
// (2n - i) / 2n, from 1 down to about 1/2 (by less than half a level a
// frame for n = 300), and a 24 x 24 gradient square, opaque or of alpha
// 200, bounces across it by (3, 2) a frame.
func driftClip(t testing.TB, w, h, n int, alpha bool) []*image.NRGBA {
	bg := corpusBackground(t, w, h)
	spriteA := byte(255)
	if alpha {
		spriteA = 200
		for y := range h {
			for x := range w {
				if (x+2*y)%97 < 40 {
					bg.Pix[bg.PixOffset(x, y)+3] = byte(60 + x%150)
				}
			}
		}
	}
	var fs []*image.NRGBA
	x, y, dx, dy := 5, 7, 3, 2
	for i := range n {
		f := cloneNRGBA(bg)
		for p := 0; p < len(f.Pix); p += 4 {
			for c := range 3 {
				f.Pix[p+c] = byte((int(bg.Pix[p+c])*(2*n-i) + n) / (2 * n))
			}
		}
		for yy := y; yy < y+24; yy++ {
			for xx := x; xx < x+24; xx++ {
				copy(f.Pix[f.PixOffset(xx, yy):], []byte{byte(8 * (xx - x)), byte(8 * (yy - y)), 180, spriteA})
			}
		}
		fs = append(fs, f)
		x, y = x+dx, y+dy
		if x < 0 || x+24 > w {
			dx = -dx
			x += 2 * dx
		}
		if y < 0 || y+24 > h {
			dy = -dy
			y += 2 * dy
		}
	}
	return fs
}

// driftCheck is what checkDriftBound measures of an animation.
type driftCheck struct {
	psnr   []float64 // of each input frame, as shown
	codec  float64   // the largest codec error inside a frame's rectangle
	excess float64   // the largest error over maxdiff and the codec's at its pixel
}

// checkDriftBound decodes the lossy animation that e wrote as data for
// the frames in, kept as groups, and returns the PSNR of each input frame
// as shown, and the largest excess of a pixel's error over its bound,
// which is negative (or 0) when every pixel is within it.
//
// The bound of a pixel is maxdiff of the quality, plus the error the
// codec made at that pixel when the frame that last covered it was
// coded: the frame shows the pixel of an input frame j (the first of its
// group), coded with that error, and the painted reference holds the
// pixel of j, so a later input i keeps it only while it is similar to
// j's (within maxdiff). The errors are weighted by alpha, as similarity
// is (pixelsAreSimilar: |a - b| x alpha <= maxdiff x 255), and alpha is
// exact. With the reference libwebp keeps (the previous input), a pixel
// similar to each previous one could drift away from the one shown, by
// up to the whole fade.
func checkDriftBound(t *testing.T, e *AnimationEncoder, in *animFrames, groups [][]int, data []byte, maxdiff int) driftCheck {
	t.Helper()
	out := decodeAnim(t, data)
	w, h := e.width, e.height
	r := driftCheck{psnr: lossyShown(t, in, groups, out), excess: math.Inf(-1)}
	codec := make([]float64, w*h) // at each pixel, when last coded
	for k, g := range groups {
		f := &e.frames[k]
		if f.Blend {
			t.Fatal("a filler")
		}
		shown := out.frames[k]
		first := toNRGBA(in.imgs[g[0]])
		for y := int(f.Y); y < int(f.Y+f.Height); y++ {
			for x := int(f.X); x < int(f.X+f.Width); x++ {
				codec[y*w+x] = weightedError(shown, first, x, y)
				r.codec = max(r.codec, codec[y*w+x])
			}
		}
		for _, i := range g {
			img := toNRGBA(in.imgs[i])
			for y := range h {
				for x := range w {
					if a, b := shown.Pix[shown.PixOffset(x, y)+3], img.Pix[img.PixOffset(x, y)+3]; a != b {
						t.Fatalf("frame %d, input %d: alpha %d at (%d, %d), input %d", k, i, a, x, y, b)
					}
					r.excess = max(r.excess, weightedError(shown, img, x, y)-float64(maxdiff)-codec[y*w+x])
				}
			}
		}
	}
	return r
}

// weightedError returns the largest difference of the colors of a and b
// at (x, y), times the alpha of b over 255.
func weightedError(a, b *image.NRGBA, x, y int) float64 {
	pa, pb := a.Pix[a.PixOffset(x, y):][:4], b.Pix[b.PixOffset(x, y):][:4]
	d := 0
	for c := range 3 {
		d = max(d, abs(int(pa[c])-int(pb[c])))
	}
	return float64(d) * float64(pb[3]) / 255
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func minOf(ps []float64) float64 {
	lo := math.Inf(1)
	for _, p := range ps {
		lo = min(lo, p)
	}
	return lo
}

// TestAnimationEncoderDriftLong checks that the error of a lossy
// animation does not build up (§9 item 12), on clips of 300 frames
// (driftClip), opaque and with alpha, at qualities 50, 75 and 90: the
// lowest PSNR of the last 100 frames is at least that of frames 50 to 150
// less 0.5 dB, and every pixel of every frame is within maxdiff of the
// quality plus the codec's error at that pixel when last coded
// (checkDriftBound). The same bound holds on the sprite, fade and
// spritefade clips of the prototype corpus at those qualities, whose
// lowest PSNR is logged (spritefade at quality 75 is gated at 30 dB by
// TestAnimationEncoderLossyDrift), and at quality 75 the files have the
// sizes of the prototype's (protoLossy75).
//
// The corpus clips get no PSNR window: on 24 to 30 frames the content
// moves the PSNR more than the window allows. Without any drift, the
// lowest PSNR of their last third is up to 1.83 dB under that of their
// first third (sprite at quality 90, whose frames are all kept, and 0.7
// dB on fade and spritefade at quality 50). On them the per-pixel bound
// is the check of drift: the libwebp-style reference (the previous input,
// painted whole after every frame) takes pixels of fade and spritefade 19
// to 26 levels past it.
func TestAnimationEncoderDriftLong(t *testing.T) {
	if testing.Short() {
		t.Skip("300 frames at 3 qualities")
	}
	const w, h, n = 160, 120, 300
	clips := map[string][]*image.NRGBA{
		"opaque": driftClip(t, w, h, n, false),
		"alpha":  driftClip(t, w, h, n, true),
	}
	for _, name := range []string{"opaque", "alpha"} {
		in := &animFrames{}
		for _, f := range clips[name] {
			in.add(f, 40*time.Millisecond)
		}
		for _, q := range []float32{50, 75, 90} {
			label := fmt.Sprintf("%s q%v", name, q)
			o, _ := NewLossyEncoderOptions(PresetDefault, q)
			data, e, groups := encodeAnim(t, w, h, o, nil, in)
			r := checkDriftBound(t, e, in, groups, data, qualityToMaxDiff(q))
			early, late := minOf(r.psnr[50:150]), minOf(r.psnr[n-100:])
			t.Logf("%s: %d bytes, %d frames kept; min PSNR %.2f dB (frames 50-150), %.2f dB (last 100); codec error up to %.1f, excess %.1f",
				label, len(data), len(groups), early, late, r.codec, r.excess)
			if late < early-0.5 {
				t.Errorf("%s: min PSNR %.2f dB over the last 100 frames, %.2f over frames 50-150: the error builds up", label, late, early)
			}
			if r.excess > 1e-9 {
				t.Errorf("%s: a pixel %.1f over maxdiff %d and the codec's error", label, r.excess, qualityToMaxDiff(q))
			}
		}
	}

	bg := corpusBackground(t, 480, 320)
	corpus := map[string][]*image.NRGBA{
		"sprite":     protoSpriteFrames(bg, 24),
		"fade":       protoFadeFrames(bg, 30),
		"spritefade": protoSpriteFadeFrames(bg, 30),
	}
	for _, name := range protoClips {
		in := &animFrames{}
		for _, f := range corpus[name] {
			in.add(f, 100*time.Millisecond)
		}
		for _, q := range []float32{50, 75, 90} {
			o, _ := NewLossyEncoderOptions(PresetDefault, q)
			data, e, groups := encodeAnim(t, 480, 320, o, nil, in)
			r := checkDriftBound(t, e, in, groups, data, qualityToMaxDiff(q))
			t.Logf("%s q%v: %d bytes, %d frames kept, min PSNR %.2f dB, excess %.1f", name, q, len(data), len(groups), minOf(r.psnr), r.excess)
			if r.excess > 1e-9 {
				t.Errorf("%s q%v: a pixel %.1f over maxdiff and the codec's error", name, q, r.excess)
			}
			if want := protoLossy75[name]; q == 75 && len(data) != want {
				t.Errorf("%s q75: %d bytes, the prototype's file has %d (§7.5)", name, len(data), want)
			}
		}
	}
}

// protoClips are the clips of the prototype corpus
// (encoder_proto_judge), in its order.
var protoClips = []string{"sprite", "fade", "spritefade"}

// protoLossy75 are the sizes of the prototype's lossy files at quality 75
// with the painted reference and without blending (§7.5).
var protoLossy75 = map[string]int{"sprite": 20256, "fade": 50378, "spritefade": 61930}

// protoSpriteFrames, protoFadeFrames and protoSpriteFadeFrames return the
// clips of the prototype corpus, as its generator draws them, on bg (the
// 480 x 320 center of the corpus picture): an opaque 60 x 60 gradient
// square moving by (7, 5) a frame from (13, 21); the picture brightening
// by 1 a frame; both, where the picture brightens outside the pixels of
// blue 200 and alpha 255 (the square's, and any of the picture's).
func protoSpriteFrames(bg *image.NRGBA, n int) []*image.NRGBA {
	w, h := bg.Rect.Dx(), bg.Rect.Dy()
	var fs []*image.NRGBA
	for i := range n {
		f := cloneNRGBA(bg)
		x0, y0 := 13+7*i, 21+5*i
		for y := y0; y < min(y0+60, h); y++ {
			for x := x0; x < min(x0+60, w); x++ {
				copy(f.Pix[f.PixOffset(x, y):], []byte{byte(4 * (x - x0)), byte(4 * (y - y0)), 200, 255})
			}
		}
		fs = append(fs, f)
	}
	return fs
}

func protoFadeFrames(bg *image.NRGBA, n int) []*image.NRGBA {
	var fs []*image.NRGBA
	for i := range n {
		f := cloneNRGBA(bg)
		for p := 0; p < len(f.Pix); p += 4 {
			for c := range 3 {
				f.Pix[p+c] = byte(min(255, int(f.Pix[p+c])+i))
			}
		}
		fs = append(fs, f)
	}
	return fs
}

func protoSpriteFadeFrames(bg *image.NRGBA, n int) []*image.NRGBA {
	fs := protoSpriteFrames(bg, n)
	for i, f := range fs {
		for p := 0; p < len(f.Pix); p += 4 {
			if f.Pix[p+2] == 200 && f.Pix[p+3] == 255 {
				continue
			}
			for c := range 3 {
				f.Pix[p+c] = byte(min(255, int(bg.Pix[p+c])+i))
			}
		}
	}
	return fs
}

// TestProtoCorpusFrames pins the frames of the prototype corpus clips to
// the SHA-256 of the frames the prototype wrote (the PNG files of
// encoder_proto_judge's out directory, decoded), so that the generators
// keep giving the clips whose files TestAnimSizeTable compared with the
// prototype's figures (§7.5). The sizes of the lossy files at quality 75
// are checked too, by TestAnimationEncoderLossyDrift (spritefade) and
// TestAnimationEncoderDriftLong (sprite and fade).
func TestProtoCorpusFrames(t *testing.T) {
	bg := corpusBackground(t, 480, 320)
	for _, c := range []struct {
		name   string
		frames []*image.NRGBA
		sha256 string
	}{
		{"sprite", protoSpriteFrames(bg, 24), "43f86f2b51c40a487d1d0360aa06a2a59f5f382fab49de71ff78f0bba5becde7"},
		{"fade", protoFadeFrames(bg, 30), "b55516355b29a9f1f45e8aec2f2787053c462d39fbd8c543410db8d9da0b1a20"},
		{"spritefade", protoSpriteFadeFrames(bg, 30), "d74710388e2489a4669b661b488250685f36da6d65209575e12faa169bba02d4"},
	} {
		h := sha256.New()
		for _, f := range c.frames {
			h.Write(f.Pix)
		}
		if got := fmt.Sprintf("%x", h.Sum(nil)); got != c.sha256 {
			t.Errorf("%s: frames %s, the prototype's %s", c.name, got, c.sha256)
		}
	}
}
