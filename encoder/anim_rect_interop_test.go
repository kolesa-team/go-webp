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
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// refineRectBin returns the refine_rect harness (testdata/anim/refine_rect.c,
// built against the static libraries of libwebp 1.6.0 as its comment
// says): the file $REFINE_RECT names, else refine_rect from PATH. As
// anim_raw for the decoder's interop tests, it is required when
// REFINE_RECT or CI is set, and the test is skipped without it otherwise.
func refineRectBin(t *testing.T) string {
	t.Helper()
	env := os.Getenv("REFINE_RECT")
	name := "refine_rect"
	if env != "" {
		name = env
	}
	bin, err := exec.LookPath(name)
	if err != nil {
		if env != "" || os.Getenv("CI") != "" {
			t.Fatalf("refine_rect (REFINE_RECT=%q): %v; REFINE_RECT or CI is set, so refine_rect must be there", env, err)
		}
		t.Skipf("refine_rect: %v; build it as testdata/anim/refine_rect.c says", err)
	}
	out, err := exec.Command(bin, "-version").CombinedOutput()
	if err != nil {
		t.Fatalf("%s -version: %v\n%s", bin, err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "encoder 1.6.0 mux 1.6.0" {
		t.Fatalf("%s -version = %q, want libwebp 1.6.0 (encoder 1.6.0 mux 1.6.0)", bin, got)
	}
	return bin
}

// refineOracle is a running refine_rect -batch, which answers one case at
// a time.
type refineOracle struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func startRefineOracle(t *testing.T) *refineOracle {
	t.Helper()
	cmd := exec.Command(refineRectBin(t), "-batch")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	o := &refineOracle{cmd: cmd, in: in, out: bufio.NewReader(out)}
	t.Cleanup(func() {
		o.in.Close()
		if err := o.cmd.Wait(); err != nil {
			t.Errorf("refine_rect -batch: %v", err)
		}
	})
	return o
}

// refine returns libwebp's WebPAnimEncoderRefineRect of c.
func (o *refineOracle) refine(t *testing.T, c *refineCase) animRect {
	t.Helper()
	if _, err := io.WriteString(o.in, c.line()); err != nil {
		t.Fatal(err)
	}
	if _, err := o.in.Write(c.prev); err != nil {
		t.Fatal(err)
	}
	if _, err := o.in.Write(c.curr); err != nil {
		t.Fatal(err)
	}
	line, err := o.out.ReadString('\n')
	if err != nil {
		t.Fatalf("refine_rect: %v", err)
	}
	var ok int
	var r animRect
	if _, err := fmt.Sscanf(line, "ok %d rect %d %d %d %d", &ok, &r.x, &r.y, &r.w, &r.h); err != nil || ok != 1 {
		t.Fatalf("refine_rect: %q (%v)", line, err)
	}
	return r
}

// TestInteropRefineRect compares the port's rectangles with libwebp's
// WebPAnimEncoderRefineRect: the cases of refineCases, and the frames of
// animSeqs, where the oracle runs the encoder's search with its own
// reference (the lossless rectangle from the whole canvas, then for a
// lossy sequence the lossy one from it, as GetSubRects does, with the
// first frame's empty rectangle made the pixel at (0, 0)), painted with
// the frames of the rectangles it found. Both must also be what
// refineVectorsPath holds; with REFINE_RECT_UPDATE=1 the test writes
// libwebp's results there instead.
//
// A libwebp whose QualityToMaxDiff is fused into a multiply-add (see
// qualityToMaxDiff; Homebrew's on Apple silicon is) gives other
// rectangles at the few qualities where that changes max_diff. With such
// a libwebp, the cases are compared with the port's search on the fused
// max_diff instead, and the vectors and the sequences only where both
// max_diffs agree; the vectors must come from one that is not fused.
func TestInteropRefineRect(t *testing.T) {
	o := startRefineOracle(t)
	update := os.Getenv("REFINE_RECT_UPDATE") == "1"
	var v *refineVectors
	if update {
		v = &refineVectors{seqs: map[string][]animRect{}}
	} else {
		v = readRefineVectors(t)
	}
	maxDiff := qualityToMaxDiff
	probe := probeCase(2.25)
	switch d := probeMaxDiff(o.refine(t, &probe)); d {
	case qualityToMaxDiff(2.25):
	case fusedMaxDiff(2.25):
		if update {
			t.Fatal("this libwebp computes QualityToMaxDiff with a fused multiply-add: make the vectors with one that does not, such as an x86-64 build")
		}
		t.Log("this libwebp computes QualityToMaxDiff with a fused multiply-add: the port's search is compared on the fused max_diff")
		maxDiff = fusedMaxDiff
	default:
		t.Fatalf("libwebp's max_diff at quality 2.25 is %d, neither %d nor %d (fused)", d, qualityToMaxDiff(2.25), fusedMaxDiff(2.25))
	}
	// differs reports whether the max_diff of c's quality is not the port's.
	differs := func(lossless bool, q float32) bool { return !lossless && maxDiff(q) != qualityToMaxDiff(q) }

	cs := refineCases()
	if update {
		v.inputs = casesHash(cs)
	} else if got := casesHash(cs); got != v.inputs {
		t.Fatalf("the cases hash to %016x, the vectors were made from %016x: regenerate them (REFINE_RECT_UPDATE=1)", got, v.inputs)
	}
	skipped := 0
	for i := range cs {
		want := o.refine(t, &cs[i])
		if got := refineRectWith(&cs[i], maxDiff); got != want {
			t.Errorf("case %d (%s): rect %s, libwebp %s", i, strings.TrimSpace(cs[i].line()), formatRect(got), formatRect(want))
		}
		switch {
		case update:
			v.rects = append(v.rects, want)
		case differs(cs[i].lossless, cs[i].quality):
			skipped++
		case v.rects[i] != want:
			t.Errorf("case %d: libwebp %s, the vectors %s", i, formatRect(want), formatRect(v.rects[i]))
		}
	}
	if skipped > 0 {
		t.Logf("%d cases not compared with the vectors: the fused max_diff is not the port's", skipped)
	}

	for _, s := range animSeqs() {
		if differs(s.lossless, s.quality) {
			t.Logf("%s: not compared: the fused max_diff is not the port's", s.name)
			continue
		}
		want := seqOracle(t, o, &s)
		got := seqRects(t, &s)
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s: frame %d: rect %s, libwebp %s", s.name, i, formatRect(got[i]), formatRect(want[i]))
			}
		}
		if update {
			v.seqs[s.name] = want
			continue
		}
		vs := v.seqs[s.name]
		if len(vs) != len(want) {
			t.Errorf("%s: %d vectors for %d frames", s.name, len(vs), len(want))
			continue
		}
		for i := range want {
			if vs[i] != want[i] {
				t.Errorf("%s: frame %d: libwebp %s, the vectors %s", s.name, i, formatRect(want[i]), formatRect(vs[i]))
			}
		}
	}
	if update && !t.Failed() {
		writeRefineVectors(t, v)
	}
}

// seqOracle returns libwebp's rectangle of each frame of s (the empty one
// for a frame merged into the previous one), from a reference of its own.
func seqOracle(t *testing.T, o *refineOracle, s *animSeq) []animRect {
	t.Helper()
	ref := make([]byte, 4*s.w*s.h) // transparent black, as prev_canvas
	var rs []animRect
	for i, f := range s.frames() {
		first := i == 0
		sub := func(lossless bool, r animRect) animRect {
			c := refineCase{w: s.w, h: s.h, prev: ref, curr: f.Pix, lossless: lossless, quality: s.quality, r: r}
			if r.empty() {
				return animRect{} // GetSubRect: nothing to minimize
			}
			r = o.refine(t, &c)
			if r.empty() && first {
				r = animRect{w: 1, h: 1}
			}
			return r
		}
		r := sub(true, animRect{w: s.w, h: s.h})
		if !s.lossless {
			r = sub(false, r)
		}
		if !r.empty() {
			for y := r.y; y < r.y+r.h; y++ {
				copy(ref[4*(y*s.w+r.x):4*(y*s.w+r.x+r.w)], f.Pix[f.PixOffset(r.x, y):])
			}
		}
		rs = append(rs, r)
	}
	return rs
}
