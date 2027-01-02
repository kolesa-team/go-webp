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
	"errors"
	"fmt"
	"image"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
)

// replayEnv names the directories of more inputs for
// TestInteropReplayCorpus, separated like PATH: the corpora that fuzzing
// the targets of replayCorpora leaves in the fuzzing cache, one directory
// per target, such as $C/decoder/FuzzDecode and
// $C/internal/container/FuzzDemux with C set to
// $(go env GOCACHE)/fuzz/github.com/kolesa-team/go-webp/v2 (or the
// corpus directories of a campaign); or raw files (internal/cmd/fuzzraw
// writes them from a corpus). Corpus files without a []byte or string
// value, those of the targets that take numbers only, are skipped and
// counted (replayFileInput), so $C itself works too, though it also
// replays the byte inputs of targets that read no WebP file.
const replayEnv = "REPLAY_CORPUS"

// replayCorpora are the committed corpus directories of the fuzz targets
// whose first argument is a WebP file; a corpus file there without a
// []byte value is an error. The other fuzz targets of the module take
// pixels, bitstreams without a RIFF header, the choices of a generator of
// animations (FuzzAnimCompose), or numbers only. A new fuzz target that
// reads WebP files adds its directory here.
var replayCorpora = []string{
	"testdata/fuzz/FuzzDecode",
	"testdata/fuzz/FuzzNewDecoderStream",
	"testdata/fuzz/FuzzNewDecoderBytes",
	"testdata/fuzz/FuzzAnimDecode",
	"../internal/container/testdata/fuzz/FuzzDemux",
	"../internal/container/testdata/fuzz/FuzzParse",
}

// Inputs whose replay would cost too much are left out. anim_raw
// allocates two canvases once its demuxer has accepted a file, clears one
// and writes it out per frame; a fuzzer finds files of any declared size.
// A file that container.Demux accepts is replayed with a canvas of at most
// 8 Mpx (FuzzDecode's 4096 x 2048 seed fits), at most 4096 frames, and at
// most 32 Mpx of canvases in all. A file it refuses costs libwebp nothing
// when libwebp refuses it too, so it is replayed up to the largest still
// picture, 1<<28 pixels: beyond, libwebp could ask for 2 x 16 GiB if it
// accepted the file.
const (
	replayMaxCanvas  = 1 << 23
	replayMaxPixels  = 1 << 25
	replayMaxFrames  = 1 << 12
	replayMaxRefused = 1 << 28
)

// replayInputs returns the inputs of TestInteropReplayCorpus by name: the
// files the fuzz targets of this package and of internal/container are
// seeded with, and their synthetic seeds; the corpus files committed in
// replayCorpora; and the files under the directories of replayEnv, corpus
// files or raw.
func replayInputs(t *testing.T) map[string][]byte {
	inputs := map[string][]byte{}
	for _, glob := range []string{
		"../test_data/images/*.webp", "../internal/container/testdata/*.webp",
		"testdata/*.webp", "testdata/anim/*.webp",
	} {
		names, err := filepath.Glob(glob)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			inputs[name] = readPath(t, name)
		}
	}
	for name, data := range posterSynthetic(t) {
		inputs["posterSynthetic/"+name] = data
	}
	for name, v := range posterVariants(t) {
		inputs["posterVariants/"+name] = v.data
	}
	for _, a := range animParseRefused(3, 2) {
		inputs["animParseRefused/"+a.name] = a.data
	}
	for _, dir := range replayCorpora {
		names, err := filepath.Glob(filepath.Join(dir, "*"))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			data, err := fuzzCorpusInput(readPath(t, name))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			inputs[name] = data
		}
	}
	skipped := 0
	for _, dir := range filepath.SplitList(os.Getenv(replayEnv)) {
		if dir == "" {
			continue
		}
		n, skips := len(inputs), 0
		err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			input, skip, err := replayFileInput(data)
			switch {
			case err != nil:
				return fmt.Errorf("%s: %v", path, err)
			case skip:
				skips++
			default:
				inputs[path] = input
			}
			return nil
		})
		if err != nil {
			t.Fatalf("%s=%s: %v", replayEnv, dir, err)
		}
		if len(inputs) == n {
			t.Fatalf("%s=%s: no inputs (%d corpus files without a []byte or string value)", replayEnv, dir, skips)
		}
		skipped += skips
	}
	if skipped > 0 {
		t.Logf("%s: skipped %d corpus files without a []byte or string value (fuzz targets that read no WebP file)", replayEnv, skipped)
	}
	return inputs
}

// replayExcluded reports why the replay leaves data out, or "".
func replayExcluded(data []byte) string {
	f, err := container.GetFeatures(data)
	if err != nil {
		return ""
	}
	area := f.Width * f.Height
	if area > replayMaxRefused {
		return "canvas"
	}
	d, err := container.Demux(data, nil)
	if err != nil {
		return ""
	}
	switch {
	case area > replayMaxCanvas:
		return "canvas"
	case d.FrameCount > replayMaxFrames:
		return "frames"
	case area*d.FrameCount > replayMaxPixels:
		return "pixels"
	}
	return ""
}

// replayAnimRaw runs anim_raw on data and returns the lines of its
// info.txt and frame_0000, the first canvas of WebPAnimDecoder (nil when
// there is none).
func replayAnimRaw(t *testing.T, bin string, data []byte) (info []string, poster []byte) {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "in.webp")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, in, out)
	msg, err := cmd.CombinedOutput()
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Fatalf("%v: %v\n%s", cmd, err, msg)
		}
	}
	b, err := os.ReadFile(filepath.Join(out, "info.txt"))
	if err != nil {
		t.Fatalf("%v: no info.txt: %v\n%s", cmd, err, msg)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		info = append(info, strings.Join(strings.Fields(line), " "))
	}
	if b, err = os.ReadFile(filepath.Join(out, "frame_0000.pam")); err == nil {
		var w, h int
		if _, err := fmt.Sscanf(string(b), "P7\nWIDTH %d\nHEIGHT %d\n", &w, &h); err != nil {
			t.Fatalf("%v: frame_0000.pam: %v", cmd, err)
		}
		poster = readFramePAMBytes(t, b, w, h)
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return info, poster
}

// replayDemuxLines returns what Demux makes of data in the lines of
// anim_raw's info.txt, up to the last iter line, or nil if it fails; and
// the timestamp of each frame, the sum of the durations up to it.
func replayDemuxLines(data []byte) (lines []string, ts []uint32) {
	d, err := container.Demux(data, nil)
	if err != nil {
		return nil, nil
	}
	lines = []string{
		fmt.Sprintf("canvas %d %d", d.CanvasWidth, d.CanvasHeight),
		fmt.Sprintf("loop %d", d.LoopCount),
		fmt.Sprintf("bgcolor 0x%08x", d.Background),
		fmt.Sprintf("frames %d", d.FrameCount),
		fmt.Sprintf("flags 0x%x", d.Flags),
	}
	var sum uint32
	for i, f := range d.Frames {
		blend := "noblend"
		if f.Blend {
			blend = "blend"
		}
		lines = append(lines, fmt.Sprintf("iter %d x %d y %d w %d h %d dur %d dispose %d blend %s has_alpha %d size %d",
			i+1, f.X, f.Y, f.Width, f.Height, f.Duration, animBit(f.DisposeBackground), blend, animBit(f.HasAlpha), len(f.Fragment)))
		sum += uint32(f.Duration)
		ts = append(ts, sum)
	}
	return lines, ts
}

// TestInteropReplayCorpus replays the inputs of the fuzz targets through
// libwebp 1.6.0's WebPAnimDecoder (anim_raw) and checks, for each one,
// that libwebp and this package agree: container.Demux accepts the file
// exactly when WebPDemux and WebPAnimDecoderNew do, with the same canvas,
// loop count, background, frame count, flags and frame table; each canvas
// libwebp returns has the timestamp that the durations of Demux's frames
// add up to, modulo 2^32 (libwebp sums them in an int); and on a file with
// the VP8X animation flag, Decode returns a poster exactly when libwebp
// returns its first canvas, and the same pixels. The inputs are the
// committed seeds (see replayInputs) and the directories that
// REPLAY_CORPUS names; replayExcluded leaves out the ones too large to
// replay.
func TestInteropReplayCorpus(t *testing.T) {
	bin := animRawBinary(t)
	inputs := replayInputs(t)
	names := make([]string, 0, len(inputs))
	for name := range inputs {
		names = append(names, name)
	}
	slices.Sort(names)
	type result struct {
		excluded string // why replayExcluded left the input out
		accepted bool   // by both demuxers
		poster   int    // 0: no animation flag; 1: no poster from either; 2: the same poster from both
	}
	results := make([]result, len(names))
	t.Run("inputs", func(t *testing.T) {
		for i, name := range names {
			data := inputs[name]
			if results[i].excluded = replayExcluded(data); results[i].excluded != "" {
				continue
			}
			t.Run(strings.ReplaceAll(name, "/", "_"), func(t *testing.T) {
				t.Parallel()
				res := &results[i]
				info, ref := replayAnimRaw(t, bin, data)
				var want, outs []string
				rejected := false
				for _, line := range info {
					switch w := strings.Fields(line); w[0] {
					case "demux_error", "animdec_new_error":
						rejected = true
					case "out":
						outs = append(outs, line)
					case "getnext_error":
					default:
						want = append(want, line)
					}
				}
				if rejected {
					want = nil
				}
				got, ts := replayDemuxLines(data)
				if strings.Join(got, "\n") != strings.Join(want, "\n") {
					t.Fatalf("Demux:\n%s\nlibwebp 1.6.0:\n%s", strings.Join(got, "\n"), strings.Join(info, "\n"))
				}
				res.accepted = got != nil
				for k, line := range outs {
					var n, v int64
					if _, err := fmt.Sscanf(line, "out %d ts %d", &n, &v); err != nil || n != int64(k) || k >= len(ts) {
						t.Fatalf("anim_raw: %q", line)
					}
					if uint32(v) != ts[k] {
						t.Errorf("libwebp's canvas %d has timestamp %d, the durations of Demux's frames add up to %d", k, v, ts[k])
					}
				}
				if f, err := container.GetFeatures(data); err != nil || !f.HasAnimation {
					return
				}
				pix, err := decodeReplay(data)
				switch {
				case err != nil && ref != nil:
					t.Errorf("Decode: %v; libwebp returns the first canvas", err)
				case err == nil && ref == nil:
					t.Errorf("Decode returns a poster, libwebp no canvas:\n%s", strings.Join(info, "\n"))
				case err == nil && !bytes.Equal(pix, ref):
					t.Errorf("the poster differs from libwebp's first canvas")
				case err == nil:
					res.poster = 2
				default:
					res.poster = 1
				}
			})
		}
	})
	excluded := map[string]int{}
	var accepted, refused, posters, noPosters int
	for _, r := range results {
		switch {
		case r.excluded != "":
			excluded[r.excluded]++
		case r.accepted:
			accepted++
		default:
			refused++
		}
		switch r.poster {
		case 1:
			noPosters++
		case 2:
			posters++
		}
	}
	t.Logf("%d inputs: %d accepted by both demuxers with the same frame table, %d refused by both; "+
		"of the animations, %d with the same poster from both, %d with no poster from either; left out %v",
		len(names), accepted, refused, posters, noPosters, excluded)
}

// decodeReplay decodes the poster of data with the default options and
// returns its pixels.
func decodeReplay(data []byte) ([]byte, error) {
	d, err := NewDecoder(bytes.NewReader(data), nil)
	if err != nil {
		return nil, err
	}
	img, err := d.Decode()
	if err != nil {
		return nil, err
	}
	return img.(*image.NRGBA).Pix, nil
}
