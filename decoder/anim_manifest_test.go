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
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The animated fixtures (testdata/anim/*.webp, made by testdata/anim/gen.sh)
// and their golden manifest, testdata/anim/manifest.txt: what libwebp
// 1.6.0's WebPAnimDecoder (MODE_RGBA) makes of each of them, as
// testdata/anim/anim_raw.c dumps it. TestInteropAnimManifest writes the
// manifest and checks that the committed one is what anim_raw gives; the
// tests here check the manifest against the fixtures without any tool.

const (
	animDir          = "testdata/anim"
	animManifestPath = "testdata/anim/manifest.txt"

	// animNoError is the ErrFrame of a file whose every frame decoded.
	animNoError = -2
)

// animFrameInfo is a frame as libwebp's demuxer sees it (WebPIterator).
type animFrameInfo struct {
	X, Y, W, H int
	Duration   int
	Dispose    bool // WEBP_MUX_DISPOSE_BACKGROUND
	Blend      bool // WEBP_MUX_BLEND
	HasAlpha   bool
	Size       int // bytes of the frame's ALPH and VP8 chunks, or VP8L chunk
}

// animOutput is a canvas returned by WebPAnimDecoderGetNext.
type animOutput struct {
	Timestamp int
	SHA256    string // of the canvas: W*H*4 bytes of non-premultiplied RGBA
}

// animManifestEntry is the record of one fixture.
type animManifestEntry struct {
	Name   string // file name in testdata/anim
	Size   int
	SHA256 string // of the file

	// ErrFrame is where libwebp failed: -1 when WebPDemux or
	// WebPAnimDecoderNew rejected the file (nothing else is recorded then),
	// k >= 0 when WebPAnimDecoderGetNext failed on frame k (from 0) after
	// returning Outputs[:k], animNoError when every frame decoded.
	ErrFrame int

	CanvasW, CanvasH int
	Loop             int
	Background       uint32 // 0xAARRGGBB, as WebPDemuxGetI returns it
	FrameCount       int
	Flags            uint32 // of VP8X
	Frames           []animFrameInfo
	Outputs          []animOutput
}

const animManifestHeader = `# What libwebp 1.6.0's WebPAnimDecoder (MODE_RGBA) makes of the fixtures
# of this directory, as anim_raw.c dumps it. Written by
# TestInteropAnimManifest (decoder/anim_interop_test.go) when
# ANIM_MANIFEST_UPDATE=1; see gen.sh. One record per file:
#
# file NAME size BYTES sha256 HEX
# error -1
#     WebPDemux or WebPAnimDecoderNew rejected the file; or:
# canvas W H loop N bgcolor 0xAARRGGBB frames N flags 0xVP8X_FLAGS
# frame N x X y Y w W h H dur MS dispose 0|1 blend 0|1 alpha 0|1 size BYTES
#     each frame (from 1) as WebPDemux sees it: dispose 1 is to the
#     background, blend 1 is WEBP_MUX_BLEND, alpha is has_alpha, size the
#     bytes of its ALPH and VP8 chunks or of its VP8L chunk
# out K ts MS sha256 HEX
#     each frame (from 0) that WebPAnimDecoderGetNext returned: its
#     timestamp and the SHA-256 of the canvas, W*H*4 bytes of RGBA
# error K
#     GetNext failed on frame K (from 0), after the K frames before it
`

// formatAnimManifest writes the manifest of entries.
func formatAnimManifest(entries []animManifestEntry) string {
	var b strings.Builder
	b.WriteString(animManifestHeader)
	for _, e := range entries {
		fmt.Fprintf(&b, "\nfile %s size %d sha256 %s\n", e.Name, e.Size, e.SHA256)
		if e.ErrFrame == -1 {
			b.WriteString("error -1\n")
			continue
		}
		fmt.Fprintf(&b, "canvas %d %d loop %d bgcolor 0x%08x frames %d flags 0x%x\n",
			e.CanvasW, e.CanvasH, e.Loop, e.Background, e.FrameCount, e.Flags)
		for i, f := range e.Frames {
			fmt.Fprintf(&b, "frame %d x %d y %d w %d h %d dur %d dispose %d blend %d alpha %d size %d\n",
				i+1, f.X, f.Y, f.W, f.H, f.Duration, animBit(f.Dispose), animBit(f.Blend), animBit(f.HasAlpha), f.Size)
		}
		for k, o := range e.Outputs {
			fmt.Fprintf(&b, "out %d ts %d sha256 %s\n", k, o.Timestamp, o.SHA256)
		}
		if e.ErrFrame >= 0 {
			fmt.Fprintf(&b, "error %d\n", e.ErrFrame)
		}
	}
	return b.String()
}

// animBit is 1 for true, 0 for false.
func animBit(b bool) int {
	if b {
		return 1
	}
	return 0
}

// parseAnimManifest reads a manifest. Lines are split into fields
// (strings.Fields), so CRLF line ends (a Windows checkout) are fine.
func parseAnimManifest(r io.Reader) ([]animManifestEntry, error) {
	var entries []animManifestEntry
	sc := bufio.NewScanner(r)
	n := 0
	for sc.Scan() {
		n++
		f := strings.Fields(sc.Text())
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		var e *animManifestEntry
		if len(entries) > 0 {
			e = &entries[len(entries)-1]
		}
		if err := parseAnimManifestLine(&entries, e, f); err != nil {
			return nil, fmt.Errorf("manifest line %d: %v", n, err)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for i := range entries {
		if err := entries[i].check(); err != nil {
			return nil, fmt.Errorf("manifest: %s: %v", entries[i].Name, err)
		}
	}
	return entries, nil
}

func parseAnimManifestLine(entries *[]animManifestEntry, e *animManifestEntry, f []string) error {
	if f[0] != "file" && e == nil {
		return fmt.Errorf("%q before the first file line", f[0])
	}
	if e != nil && e.ErrFrame != animNoError && f[0] != "file" {
		return fmt.Errorf("%q after the error line", f[0])
	}
	switch f[0] {
	case "file":
		v, err := animFields(f, 2, "size", "sha256")
		if err != nil {
			return err
		}
		size, err := strconv.Atoi(v[0])
		if err != nil {
			return err
		}
		*entries = append(*entries, animManifestEntry{Name: f[1], Size: size, SHA256: v[1], ErrFrame: animNoError})
	case "canvas":
		if e.FrameCount != 0 || e.CanvasW != 0 {
			return errors.New("second canvas line")
		}
		if len(f) < 3 {
			return errors.New("short canvas line")
		}
		v, err := animFields(f, 3, "loop", "bgcolor", "frames", "flags")
		if err != nil {
			return err
		}
		if e.CanvasW, e.CanvasH, err = animAtoi2(f[1], f[2]); err != nil {
			return err
		}
		if e.Loop, e.FrameCount, err = animAtoi2(v[0], v[2]); err != nil {
			return err
		}
		bg, err := strconv.ParseUint(strings.TrimPrefix(v[1], "0x"), 16, 32)
		if err != nil {
			return err
		}
		flags, err := strconv.ParseUint(strings.TrimPrefix(v[3], "0x"), 16, 32)
		if err != nil {
			return err
		}
		e.Background, e.Flags = uint32(bg), uint32(flags)
	case "frame":
		v, err := animFields(f, 2, "x", "y", "w", "h", "dur", "dispose", "blend", "alpha", "size")
		if err != nil {
			return err
		}
		if f[1] != strconv.Itoa(len(e.Frames)+1) {
			return fmt.Errorf("frame %s, want %d", f[1], len(e.Frames)+1)
		}
		var n [9]int
		for i := range v {
			if n[i], err = strconv.Atoi(v[i]); err != nil {
				return err
			}
		}
		for _, i := range []int{5, 6, 7} {
			if n[i] != 0 && n[i] != 1 {
				return fmt.Errorf("%s %d, want 0 or 1", []string{"dispose", "blend", "alpha"}[i-5], n[i])
			}
		}
		e.Frames = append(e.Frames, animFrameInfo{
			X: n[0], Y: n[1], W: n[2], H: n[3], Duration: n[4],
			Dispose: n[5] == 1, Blend: n[6] == 1, HasAlpha: n[7] == 1, Size: n[8],
		})
	case "out":
		v, err := animFields(f, 2, "ts", "sha256")
		if err != nil {
			return err
		}
		if f[1] != strconv.Itoa(len(e.Outputs)) {
			return fmt.Errorf("out %s, want %d", f[1], len(e.Outputs))
		}
		ts, err := strconv.Atoi(v[0])
		if err != nil {
			return err
		}
		e.Outputs = append(e.Outputs, animOutput{Timestamp: ts, SHA256: v[1]})
	case "error":
		if len(f) != 2 {
			return errors.New("malformed error line")
		}
		k, err := strconv.Atoi(f[1])
		if err != nil {
			return err
		}
		if k < -1 {
			return fmt.Errorf("error %d", k)
		}
		e.ErrFrame = k
	default:
		return fmt.Errorf("unknown line %q", f[0])
	}
	return nil
}

// animFields checks that f[skip:] is the key-value pairs keys, in this
// order, and returns their values.
func animFields(f []string, skip int, keys ...string) ([]string, error) {
	if len(f) != skip+2*len(keys) {
		return nil, fmt.Errorf("%s line with %d fields, want %d", f[0], len(f), skip+2*len(keys))
	}
	v := make([]string, len(keys))
	for i, k := range keys {
		if f[skip+2*i] != k {
			return nil, fmt.Errorf("%s line: %q where %q goes", f[0], f[skip+2*i], k)
		}
		v[i] = f[skip+2*i+1]
	}
	return v, nil
}

// animAtoi2 parses two decimal numbers.
func animAtoi2(a, b string) (int, int, error) {
	x, err := strconv.Atoi(a)
	if err != nil {
		return 0, 0, err
	}
	y, err := strconv.Atoi(b)
	return x, y, err
}

// check checks that a record is complete: every frame of the demuxer
// listed, and an output for each frame before the error, if any.
func (e *animManifestEntry) check() error {
	if len(e.SHA256) != 64 {
		return fmt.Errorf("file sha256 %q", e.SHA256)
	}
	if e.ErrFrame == -1 {
		if e.CanvasW != 0 || len(e.Frames) != 0 || len(e.Outputs) != 0 {
			return errors.New("error -1 with a demuxed file")
		}
		return nil
	}
	if e.CanvasW <= 0 || e.CanvasH <= 0 {
		return errors.New("no canvas line")
	}
	if len(e.Frames) != e.FrameCount {
		return fmt.Errorf("%d frame lines, %d frames", len(e.Frames), e.FrameCount)
	}
	want := e.FrameCount
	if e.ErrFrame >= 0 {
		if e.ErrFrame >= e.FrameCount {
			return fmt.Errorf("error %d with %d frames", e.ErrFrame, e.FrameCount)
		}
		want = e.ErrFrame
	}
	if len(e.Outputs) != want {
		return fmt.Errorf("%d out lines, want %d", len(e.Outputs), want)
	}
	for k, o := range e.Outputs {
		if len(o.SHA256) != 64 {
			return fmt.Errorf("out %d: sha256 %q", k, o.SHA256)
		}
	}
	return nil
}

// readAnimManifest reads testdata/anim/manifest.txt.
func readAnimManifest(t testing.TB) []animManifestEntry {
	t.Helper()
	data, err := os.ReadFile(animManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := parseAnimManifest(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// animSHA256 is the SHA-256 of b in hexadecimal.
func animSHA256(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// TestAnimManifest checks the manifest against the fixtures: one record
// per file, for the file's bytes, in the canonical form, with the
// properties of libwebp's output that the decoder's tests rely on.
func TestAnimManifest(t *testing.T) {
	data, err := os.ReadFile(animManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := parseAnimManifest(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := formatAnimManifest(entries), strings.ReplaceAll(string(data), "\r\n", "\n"); got != want {
		t.Errorf("the manifest is not in the form TestInteropAnimManifest writes it")
	}

	files, err := filepath.Glob(filepath.Join(animDir, "*.webp"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	if !slices.IsSorted(names) {
		t.Errorf("manifest records not sorted by name: %v", names)
	}
	byName := map[string]animManifestEntry{}
	for _, e := range entries {
		if _, dup := byName[e.Name]; dup {
			t.Errorf("%s: two records", e.Name)
		}
		byName[e.Name] = e
	}
	errFrames := map[int]int{}
	for _, file := range files {
		name := filepath.Base(file)
		e, ok := byName[name]
		if !ok {
			t.Errorf("%s: no record in the manifest", name)
			continue
		}
		delete(byName, name)
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) != e.Size || animSHA256(b) != e.SHA256 {
			t.Errorf("%s: %d bytes, sha256 %s; the manifest has %d bytes, sha256 %s (regenerate it, see gen.sh)",
				name, len(b), animSHA256(b), e.Size, e.SHA256)
		}
		errFrames[min(e.ErrFrame, 1)]++
		checkAnimEntry(t, e)
	}
	for name := range byName {
		t.Errorf("%s: in the manifest but not in %s", name, animDir)
	}
	// The manifest covers rejected files, a failure on frame 1 (no
	// poster), a failure on a later frame (the poster decodes) and files
	// that decode whole.
	for k, what := range map[int]string{-1: "rejected", 0: "failing on frame 0", 1: "failing on a later frame", animNoError: "decoding whole"} {
		if errFrames[k] == 0 {
			t.Errorf("no fixture %s", what)
		}
	}
}

// checkAnimEntry checks properties of libwebp's demuxer and decoder that
// hold for every file it accepts.
func checkAnimEntry(t *testing.T, e animManifestEntry) {
	t.Helper()
	ts := 0
	for i, f := range e.Frames {
		if f.X < 0 || f.Y < 0 || f.W <= 0 || f.H <= 0 || f.X+f.W > e.CanvasW || f.Y+f.H > e.CanvasH {
			t.Errorf("%s: frame %d (%d,%d)+%dx%d outside the %dx%d canvas", e.Name, i+1, f.X, f.Y, f.W, f.H, e.CanvasW, e.CanvasH)
		}
		if f.X%2 != 0 || f.Y%2 != 0 {
			t.Errorf("%s: frame %d at odd offset (%d,%d)", e.Name, i+1, f.X, f.Y)
		}
		// The timestamp of a frame is the sum of the durations up to it.
		ts += f.Duration
		if i < len(e.Outputs) && e.Outputs[i].Timestamp != ts {
			t.Errorf("%s: out %d at %d ms, want %d", e.Name, i, e.Outputs[i].Timestamp, ts)
		}
	}
}

// anmfFrame is a frame of an animated file as its ANMF chunk gives it.
type anmfFrame struct {
	x, y, w, h int
	lossy      bool   // VP8 (after ALPH or not); VP8L otherwise
	off        int    // offset of the ANMF payload in the file
	vp8l       []byte // payload of the VP8L chunk of a lossless frame
}

// anmfFrames lists the ANMF frames of a well-formed animated file.
func anmfFrames(data []byte) ([]anmfFrame, error) {
	var frames []anmfFrame
	for off := 12; off+8 <= len(data); {
		tag := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4:]))
		if off+8+size > len(data) || tag == "ANMF" && size < 16+8 {
			return nil, fmt.Errorf("chunk %q at %d: bad size %d", tag, off, size)
		}
		if tag == "ANMF" {
			p := data[off+8 : off+8+size]
			u24 := func(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }
			f := anmfFrame{x: 2 * u24(p), y: 2 * u24(p[3:]), w: 1 + u24(p[6:]), h: 1 + u24(p[9:]), off: off + 8}
			sub := p[16:]
			if string(sub[:4]) == "ALPH" {
				n := int(binary.LittleEndian.Uint32(sub[4:]))
				if 8+n+n&1+8 > len(sub) {
					return nil, fmt.Errorf("ANMF at %d: bad ALPH size %d", off, n)
				}
				sub = sub[8+n+n&1:]
			}
			switch n := int(binary.LittleEndian.Uint32(sub[4:])); {
			case 8+n > len(sub):
				return nil, fmt.Errorf("ANMF at %d: bad %q size %d", off, sub[:4], n)
			case string(sub[:4]) == "VP8L":
				f.vp8l = sub[8 : 8+n]
			default:
				f.lossy = string(sub[:4]) == "VP8 "
			}
			frames = append(frames, f)
		}
		off += 8 + size + size&1
	}
	return frames, nil
}

// TestAnimWideLossyFixtures checks that the fixtures keep lossy frames of
// 130 px and more at non-zero offsets on a 160x96 canvas (§8.4 of the
// design): the AVX-512 VBMI fancy upsampler only runs on rows of 65 px and
// more (internal/vp8/yuv_amd64.go), and every other fixture is at most 64
// px wide. One file has frame 1 at an offset, the other frame 1 over the
// whole canvas.
func TestAnimWideLossyFixtures(t *testing.T) {
	manifest := map[string]animManifestEntry{}
	for _, e := range readAnimManifest(t) {
		manifest[e.Name] = e
	}
	for _, name := range []string{"mux_wide_lossy.webp", "mux_wide_lossy_full.webp"} {
		data, err := os.ReadFile(filepath.Join(animDir, name))
		if err != nil {
			t.Fatal(err)
		}
		frames, err := anmfFrames(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		e := manifest[name]
		if e.ErrFrame != animNoError || e.CanvasW != 160 || e.CanvasH != 96 || len(e.Frames) != len(frames) {
			t.Fatalf("%s: %+v, want a 160x96 animation that decodes, with %d frames", name, e, len(frames))
		}
		wide := 0
		for i, f := range frames {
			g := e.Frames[i]
			if f.x != g.X || f.y != g.Y || f.w != g.W || f.h != g.H {
				t.Errorf("%s: frame %d: ANMF (%d,%d)+%dx%d, demux (%d,%d)+%dx%d", name, i+1, f.x, f.y, f.w, f.h, g.X, g.Y, g.W, g.H)
			}
			if f.lossy && f.w >= 130 && f.x > 0 && f.y > 0 {
				wide++
			}
		}
		if wide < 2 {
			t.Errorf("%s: %d lossy frames of 130 px and more at non-zero offsets, want 2 or more", name, wide)
		}
		if full := frames[0].w == 160 && frames[0].h == 96; full != (name == "mux_wide_lossy_full.webp") {
			t.Errorf("%s: frame 1 covers the canvas: %v", name, full)
		}
	}
}

// animKeyFrames reports which frames of e libwebp 1.6.0's WebPAnimDecoder
// treats as keyframes, decoded onto a cleared canvas without blending
// (IsKeyFrame, src/demux/anim_decode.c:198-213).
func animKeyFrames(e animManifestEntry) []bool {
	full := func(f animFrameInfo) bool { return f.W == e.CanvasW && f.H == e.CanvasH }
	key := make([]bool, len(e.Frames))
	for i, f := range e.Frames {
		switch {
		case i == 0:
			key[i] = true
		case (!f.HasAlpha || !f.Blend) && full(f):
			key[i] = true
		default:
			prev := e.Frames[i-1]
			key[i] = prev.Dispose && (full(prev) || key[i-1])
		}
	}
	return key
}

func TestAnimKeyFrames(t *testing.T) {
	// Frame 1 always is a keyframe. Frame 2 of mux_keyframe_dispose
	// follows a keyframe disposed to the background; frames 2 and 4 of
	// mux_keyframe_full cover the canvas without alpha or without
	// blending, and so does frame 2 of craft_vp8l_alpha_hint_off, whose
	// hint is cleared. Frame 2 of mux_bg_then_fa covers the canvas, but is
	// blended and has alpha; so does frame 2 of mux_keyframe_chain, which
	// is disposed to the background, so that frame 3 is a keyframe, and
	// frame 4 one for following it.
	want := map[string]string{
		"mux_keyframe_dispose.webp":      "110000",
		"mux_keyframe_full.webp":         "11010",
		"craft_vp8l_alpha_hint_off.webp": "110",
		"mux_bg_then_fa.webp":            "100",
		"mux_keyframe_chain.webp":        "1011",
	}
	for _, e := range readAnimManifest(t) {
		w, ok := want[e.Name]
		if !ok {
			continue
		}
		delete(want, e.Name)
		var got strings.Builder
		for _, k := range animKeyFrames(e) {
			got.WriteByte('0' + byte(animBit(k)))
		}
		if got.String() != w {
			t.Errorf("%s: keyframes %s, want %s", e.Name, got.String(), w)
		}
	}
	for name := range want {
		t.Errorf("%s: not in the manifest", name)
	}
}

// animHintOffFrame is a frame of a fixture that libwebp blends although
// its demuxer reports has_alpha 0 (see animHintOffFrames).
type animHintOffFrame struct {
	entry animManifestEntry
	frame int // from 0
	anmf  anmfFrame
}

// animHintOffFrames lists the frames of the fixtures that are VP8L,
// smaller than the canvas, blended and not keyframes, whose alpha hint is
// cleared (has_alpha 0) while their pixels have real alpha, as the Go
// decoder decodes them. libwebp blends them, as it would with the hint
// set, so they catch a compositor that writes a frame directly because
// has_alpha is 0 (§3.5 of the design).
func animHintOffFrames(t *testing.T) []animHintOffFrame {
	t.Helper()
	var found []animHintOffFrame
	for _, e := range readAnimManifest(t) {
		if e.ErrFrame == -1 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(animDir, e.Name))
		if err != nil {
			t.Fatal(err)
		}
		frames, err := anmfFrames(data)
		if err != nil {
			t.Fatalf("%s: %v", e.Name, err)
		}
		if len(frames) != len(e.Frames) {
			continue // demux dropped a frame: no ANMF chunk to match
		}
		key := animKeyFrames(e)
		for i, f := range e.Frames {
			a := frames[i]
			if i >= len(e.Outputs) || key[i] || !f.Blend || f.HasAlpha || a.vp8l == nil ||
				f.W == e.CanvasW && f.H == e.CanvasH {
				continue
			}
			// The hint: bit 28 of the 32-bit word after the 0x2f
			// signature, after the width and height (ReadImageInfo,
			// src/dec/vp8l_dec.c:134-143).
			if len(a.vp8l) < 5 || a.vp8l[4]&0x10 != 0 {
				t.Fatalf("%s: frame %d: has_alpha 0 with the VP8L alpha hint set", e.Name, i+1)
			}
			if animMinAlpha(t, a.vp8l) < 0xff {
				found = append(found, animHintOffFrame{e, i, a})
			}
		}
	}
	return found
}

// animMinAlpha decodes a VP8L bitstream and returns its smallest alpha.
func animMinAlpha(t *testing.T, vp8l []byte) uint8 {
	t.Helper()
	pad := len(vp8l) & 1
	riff := make([]byte, 0, 20+len(vp8l)+pad)
	riff = append(riff, "RIFF"...)
	riff = binary.LittleEndian.AppendUint32(riff, uint32(12+len(vp8l)+pad))
	riff = append(riff, "WEBPVP8L"...)
	riff = binary.LittleEndian.AppendUint32(riff, uint32(len(vp8l)))
	riff = append(riff, vp8l...)
	riff = append(riff, make([]byte, pad)...)
	d, err := NewDecoderBytes(riff, nil)
	if err != nil {
		t.Fatal(err)
	}
	img, err := d.Decode()
	if err != nil {
		t.Fatal(err)
	}
	m := img.(*image.NRGBA)
	a := uint8(0xff)
	for y := range m.Rect.Dy() {
		for x := range m.Rect.Dx() {
			a = min(a, m.Pix[y*m.Stride+4*x+3])
		}
	}
	return a
}

// TestAnimHintOffFixture checks that a fixture keeps a frame of
// animHintOffFrames, and that the hint changes nothing in libwebp's
// canvases: craft_vp8l_alpha_hint_off_sub is mux_blend_over_opaque with
// the hint of frame 2 cleared, and the two have the same canvases. (Its
// sibling craft_vp8l_alpha_hint_off does not test this: its hint-off
// frames cover the canvas, so they are keyframes.)
func TestAnimHintOffFixture(t *testing.T) {
	found := animHintOffFrames(t)
	if len(found) == 0 {
		t.Fatal("no fixture has a blended VP8L frame smaller than the canvas, not a keyframe, " +
			"with the alpha hint cleared and real alpha")
	}
	byName := map[string]animManifestEntry{}
	for _, e := range readAnimManifest(t) {
		byName[e.Name] = e
	}
	sub, base := byName["craft_vp8l_alpha_hint_off_sub.webp"], byName["mux_blend_over_opaque.webp"]
	if len(sub.Outputs) == 0 || !slices.Equal(sub.Outputs, base.Outputs) {
		t.Errorf("craft_vp8l_alpha_hint_off_sub: canvases %v, want those of mux_blend_over_opaque, %v", sub.Outputs, base.Outputs)
	}
	for _, h := range found {
		t.Logf("%s: frame %d", h.entry.Name, h.frame+1)
	}
}

// findAnimRaw picks the anim_raw binary for TestInteropAnimManifest: the
// file $ANIM_RAW names, else anim_raw from PATH. required reports whether
// a missing anim_raw must fail the test rather than skip it: so it must
// when ANIM_RAW or CI is set (GitHub Actions sets CI=true), where it means
// that the step that builds anim_raw failed or did not export ANIM_RAW,
// and a skip would let the gate pass unchecked.
func findAnimRaw(getenv func(string) string, lookPath func(string) (string, error)) (path string, required bool, err error) {
	env := getenv("ANIM_RAW")
	required = env != "" || getenv("CI") != ""
	name := "anim_raw"
	if env != "" {
		name = env
	}
	path, err = lookPath(name)
	if err != nil {
		return "", required, fmt.Errorf("anim_raw (ANIM_RAW=%q): %w", env, err)
	}
	return path, required, nil
}

func TestFindAnimRaw(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "anim_raw")
	inPath := func(name string) (string, error) {
		if name == "anim_raw" {
			return bin, nil
		}
		if name == bin {
			return name, nil
		}
		return "", exec.ErrNotFound
	}
	notInPath := func(name string) (string, error) {
		if name == bin {
			return name, nil
		}
		return "", exec.ErrNotFound
	}
	for _, c := range []struct {
		env      map[string]string
		lookPath func(string) (string, error)
		path     string
		required bool
	}{
		{nil, notInPath, "", false},
		{nil, inPath, bin, false},
		{map[string]string{"CI": "true"}, notInPath, "", true},
		{map[string]string{"CI": "true"}, inPath, bin, true},
		{map[string]string{"ANIM_RAW": bin}, notInPath, bin, true},
		{map[string]string{"ANIM_RAW": filepath.Join(dir, "missing")}, inPath, "", true},
		{map[string]string{"ANIM_RAW": filepath.Join(dir, "missing"), "CI": "true"}, inPath, "", true},
	} {
		path, required, err := findAnimRaw(func(k string) string { return c.env[k] }, c.lookPath)
		if path != c.path || required != c.required || (err == nil) != (c.path != "") {
			t.Errorf("env %v: findAnimRaw = %q, %v, %v; want %q, %v", c.env, path, required, err, c.path, c.required)
		}
		if err != nil && !errors.Is(err, exec.ErrNotFound) {
			t.Errorf("env %v: error %v, want one wrapping exec.ErrNotFound", c.env, err)
		}
	}
}

// checkAnimFixtureTools reports why gen.sh cannot regenerate the fixtures
// here (TestAnimFixturesRegen): a tool it runs is missing from PATH, or is
// not libwebp 1.6.0 by its -version output (gen.sh's own check, which
// fails the script). nil means it can run.
func checkAnimFixtureTools(lookPath func(string) (string, error), version func(path string) (string, error)) error {
	for _, tool := range []string{"cwebp", "webpmux", "img2webp", "gif2webp"} {
		path, err := lookPath(tool)
		if err != nil {
			return fmt.Errorf("%s: %w", tool, err)
		}
		v, err := version(path)
		if err != nil {
			return fmt.Errorf("%s -version: %v", tool, err)
		}
		if !strings.Contains(v, "1.6.0") {
			return fmt.Errorf("%s is not libwebp 1.6.0: %s", tool, strings.TrimSpace(v))
		}
	}
	if _, err := lookPath("go"); err != nil {
		return fmt.Errorf("go: %w", err)
	}
	return nil
}

func TestCheckAnimFixtureTools(t *testing.T) {
	// What libwebp 1.6.0's tools print for -version.
	v160 := map[string]string{
		"cwebp":    "1.6.0\nlibsharpyuv: 0.4.2\n",
		"webpmux":  "1.6.0\n",
		"img2webp": "[no output file specified]   [0 frames, 0 bytes].\nWebP Encoder version: 1.6.0\nWebP Mux version: 1.6.0\nlibsharpyuv: 0.4.2\n",
		"gif2webp": "WebP Encoder version: 1.6.0\nWebP Mux version: 1.6.0\nlibsharpyuv: 0.4.2\n",
	}
	for _, c := range []struct {
		name    string
		missing string            // tool not in PATH
		version map[string]string // -version output that replaces v160's
		fail    string            // -version fails for this tool
		err     string            // "" for nil
	}{
		{name: "1.6.0"},
		{name: "no cwebp", missing: "cwebp", err: "cwebp: "},
		{name: "no gif2webp", missing: "gif2webp", err: "gif2webp: "},
		{name: "no go", missing: "go", err: "go: "},
		{name: "ubuntu", version: map[string]string{"cwebp": "1.3.2\n"}, err: "cwebp is not libwebp 1.6.0: 1.3.2"},
		{name: "1.7.0", version: map[string]string{"img2webp": "WebP Encoder version: 1.7.0\nWebP Mux version: 1.7.0\n"},
			err: "img2webp is not libwebp 1.6.0: WebP Encoder version: 1.7.0"},
		{name: "broken", fail: "webpmux", err: "webpmux -version: "},
	} {
		lookPath := func(name string) (string, error) {
			if name == c.missing {
				return "", exec.ErrNotFound
			}
			return "/bin/" + name, nil
		}
		version := func(path string) (string, error) {
			tool := filepath.Base(path)
			if tool == c.fail {
				return "", errors.New("exit status 1")
			}
			if v, ok := c.version[tool]; ok {
				return v, nil
			}
			return v160[tool], nil
		}
		err := checkAnimFixtureTools(lookPath, version)
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%s: checkAnimFixtureTools = %v, want %q", c.name, err, c.err)
		}
		if c.missing != "" && !errors.Is(err, exec.ErrNotFound) {
			t.Errorf("%s: error %v, want one wrapping exec.ErrNotFound", c.name, err)
		}
	}
}
