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

//go:build interop && !purego

package decoder

import (
	"fmt"
	"image"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/container"
)

// TestInteropAnimComposeRandom runs anim_raw (libwebp 1.6.0's
// WebPAnimDecoder) on random animations (randomAnimComposeCase) and
// requires the reference model and animCompositor, on the whole canvas,
// to give its verdicts, canvases and timestamps: the manifest's check of
// the reference model, on inputs that the fixtures do not have.
func TestInteropAnimComposeRandom(t *testing.T) {
	bin := animRaw(t)
	n := 1000
	if testing.Short() {
		n = 200
	}
	r := rand.New(rand.NewPCG(27, 28))
	next := func(n int) int { return r.IntN(n) }
	dir := t.TempDir()
	frames := 0
	for i := range n {
		c := randomAnimComposeCase(t, next)
		file := filepath.Join(dir, fmt.Sprintf("random%04d.webp", i))
		if err := os.WriteFile(file, c.data, 0o644); err != nil {
			t.Fatal(err)
		}
		var flags []string
		if c.threads {
			flags = append(flags, "-mt")
		}
		want := animRawEntry(t, bin, file, flags...)
		cfg := &Config{UseThreads: c.threads}
		ref := refAnimEntry(c.data, cfg)
		got := composeAnimEntry(c.data, cfg, c.scratch)
		for _, e := range []struct {
			name string
			e    animManifestEntry
		}{{"reference", ref}, {"compositor", got}} {
			if e.e.ErrFrame != want.ErrFrame || len(e.e.Outputs) != len(want.Outputs) {
				t.Fatalf("%s (%v): the %s fails at frame %d after %d canvases, libwebp at %d after %d", file, c, e.name, e.e.ErrFrame, len(e.e.Outputs), want.ErrFrame, len(want.Outputs))
			}
			for k, o := range e.e.Outputs {
				if o != want.Outputs[k] {
					t.Fatalf("%s (%v): canvas %d of the %s: ts %d sha256 %s, libwebp's ts %d sha256 %s", file, c, k, e.name, o.Timestamp, o.SHA256, want.Outputs[k].Timestamp, want.Outputs[k].SHA256)
				}
			}
		}
		frames += len(want.Outputs)
	}
	t.Logf("%d animations, %d canvases", n, frames)
}

// composeAnimEntry composes data with animCompositor on the whole canvas
// and returns what the manifest records of it: ErrFrame and the outputs.
func composeAnimEntry(data []byte, cfg *Config, scratch bool) animManifestEntry {
	dm, err := container.Demux(data, nil)
	if err != nil {
		return animManifestEntry{ErrFrame: -1}
	}
	e := animManifestEntry{ErrFrame: animNoError, CanvasW: dm.CanvasWidth, CanvasH: dm.CanvasHeight}
	a := newAnimCompositor(&dm, image.Rectangle{}, nil)
	a.forceScratch = scratch
	for {
		canvas, end, err := a.next(cfg, call{})
		switch {
		case err == io.EOF:
			return e
		case err != nil:
			e.ErrFrame = len(e.Outputs)
			return e
		}
		e.Outputs = append(e.Outputs, animOutput{Timestamp: int(int32(end)), SHA256: animSHA256(canvas.Pix)})
	}
}
