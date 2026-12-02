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

//go:build amd64 && !purego

package vp8enc

import (
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// trellisSetting is a kernel setting for the trellis tests: name, how to
// select it, and whether the trellis kernel runs with it.
type trellisSetting struct {
	name   string
	set    func()
	kernel bool
}

// trellisSettings returns every kernel level of this machine; the AVX512
// level runs trellisModesAVX512.
func trellisSettings() []trellisSetting {
	var s []trellisSetting
	for _, l := range kernelLevels() {
		s = append(s, trellisSetting{l.String(), func() { x86Level = l }, l >= cpuinfo.AVX512})
	}
	return s
}

// restoreTrellisSetting selects the default level again.
func restoreTrellisSetting() { x86Level = x86MaxLevel }

// useTrellisKernel selects the AVX512 level, or skips tb without one.
func useTrellisKernel(tb testing.TB) {
	if x86MaxLevel < cpuinfo.AVX512 {
		tb.Skip("no AVX512 level")
	}
	x86Level = cpuinfo.AVX512
}

func TestTrellisW256(t *testing.T) {
	for i, w := range kWeightTrellis {
		if trellisW256[i] != rdDistoMult*int64(w) {
			t.Fatalf("trellisW256[%d] = %d", i, trellisW256[i])
		}
	}
}
