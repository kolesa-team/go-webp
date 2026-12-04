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

package resample

import (
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// forEachLevel runs f as a subtest at every kernel configuration of this
// machine (see levels; Go first), so that the selected kernels are
// compared with the Go reference at each of them. Rescalers must be
// created inside f: they keep the level they were initialized with.
func forEachLevel(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	for _, l := range levels() {
		restore := l.set()
		t.Run(l.name, f)
		restore()
	}
}

// eachLevel is forEachLevel without subtests, for fuzz targets.
func eachLevel(f func()) {
	for _, l := range levels() {
		func() {
			defer l.set()()
			f()
		}()
	}
}

// kernelLevel is one configuration of the kernels: an x86Level and, at
// the AVX512 level, whether shrink4Z16VBMI may run.
type kernelLevel struct {
	name  string
	level cpuinfo.Level
	vbmi  bool
}

// set selects l and returns a function restoring the previous
// configuration.
func (l kernelLevel) set() (restore func()) {
	level, vbmi := x86Level, x86VBMI
	x86Level, x86VBMI = l.level, l.vbmi
	return func() { x86Level, x86VBMI = level, vbmi }
}

// levels returns the configurations the tests run at: allLevels, or
// under the race detector only Go and the best one (the last, which runs
// shrink4Z16VBMI on a machine with VBMI). The race detector does
// not see the memory accesses of assembly, the wrappers are the same Go
// code at every level, and the plain test run covers the others (with all
// four levels the package's race run took twice as long on an AVX-512
// machine).
func levels() []kernelLevel {
	ls := allLevels()
	if raceEnabled && len(ls) > 2 {
		ls = []kernelLevel{ls[0], ls[len(ls)-1]}
	}
	return ls
}

// allLevels returns every kernel configuration of this machine, Go first
// and the machine's best last: every level it supports and, when it has
// VBMI, the AVX-512 one first without VBMI (the AVX2 kernels at that
// level) and then with it.
func allLevels() []kernelLevel {
	var ls []kernelLevel
	for _, l := range cpuinfo.Levels() {
		vbmi := l == cpuinfo.AVX512 && cpuinfo.X86.HasAVX512VBMI
		if vbmi {
			ls = append(ls, kernelLevel{"avx512-novbmi", l, false})
		}
		ls = append(ls, kernelLevel{l.String(), l, vbmi})
	}
	return ls
}

// benchLevels returns the names of the levels to benchmark the selected
// kernels at, and a function selecting the i-th one (restore with
// restoreLevel).
func benchLevels() ([]string, func(i int)) {
	ls := cpuinfo.Levels()[1:]
	names := make([]string, len(ls))
	for i, l := range ls {
		names[i] = l.String()
	}
	return names, func(i int) { x86Level = ls[i] }
}

// restoreLevel resets the kernel level to the machine's best.
func restoreLevel() { x86Level = cpuinfo.Max }
