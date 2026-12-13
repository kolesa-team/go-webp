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
	"github.com/kolesa-team/go-webp/v2/internal/alpha"
	"github.com/kolesa-team/go-webp/v2/internal/vp8"
	"github.com/kolesa-team/go-webp/v2/internal/vp8l"
)

// codecState is the working memory of the codecs that an AnimationDecoder
// keeps from one frame to the next: that of the lossless decoder (the
// VP8L frames and the lossless alpha planes of VP8 frames), that of the
// lossy decoder, and that of the alpha planes of VP8 frames. A frame after
// the first then allocates almost nothing, whether or not the collector
// has emptied the package pools since the frame before, and the memory of
// a large frame is not allocated again for each frame. The memory comes
// from the package pools at the first frame and goes back to them at
// release, so that animations decoded one after the other reuse it as
// one-shot decodes do. A decode without a codecState (Decode, the poster)
// takes that memory from the pools and gives it back after each picture.
//
// The zero codecState is ready to use. It must not be used by two decodes
// at once.
type codecState struct {
	lossless vp8l.State
	lossy    vp8.State
	alpha    alphaState
}

// alphaState is the memory of the alpha planes of VP8 frames in a
// codecState: the lazyAlpha itself and its get method as a function value
// (vp8.Options.Alpha), the buffer of its rows (a ring, or the plane that
// alpha dithering needs; the largest so far), its lossless decoder (in
// the memory of codecState.lossless), the state of its helper goroutine
// with UseThreads and the scratch rows of alpha dithering.
type alphaState struct {
	la  lazyAlpha
	get func(rowStart, rowEnd int) ([]byte, int, error)
	buf []byte
	pp  *[]byte // buf as it came from planePool, if it did
	dec vp8l.AlphaDecoder
	hp  alphaHelper
	run func() error // la.runHelper(&hp), for workers.Spawn
	dq  alpha.Dequantizer
}

// losslessState returns the memory of the lossless decoder in s, or nil
// (the pool of package vp8l) if s is nil.
func (s *codecState) losslessState() *vp8l.State {
	if s == nil {
		return nil
	}
	return &s.lossless
}

// lossyState returns the memory of the lossy decoder in s, or nil (the
// pool of package vp8) if s is nil.
func (s *codecState) lossyState() *vp8.State {
	if s == nil {
		return nil
	}
	return &s.lossy
}

// release gives the memory of s back to the pools (or drops it); s may be
// used again.
func (s *codecState) release() {
	s.lossless.Release()
	s.lossy.Release()
	if pp := s.alpha.pp; pp != nil && cap(*pp) <= maxPooledPlane {
		planePool.Put(pp)
	}
	s.alpha.dq.Release()
	s.alpha = alphaState{}
}

// drop drops the memory of s without giving any of it to the pools, after
// a panic during a decode in it; s may be used again.
func (s *codecState) drop() {
	*s = codecState{}
}
