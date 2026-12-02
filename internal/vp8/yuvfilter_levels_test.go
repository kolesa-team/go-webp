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

package vp8

import (
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// testLevel is one configuration of a kernel selector: a level and, for
// yuvLevel at AVX512, whether the kernels needing AVX512-VBMI may run.
type testLevel struct {
	name  string
	level cpuinfo.Level
	vbmi  bool
}

// testLevels returns the configurations of the selector lvl: every level
// this machine supports (cpuinfo.Levels) and, for yuvLevel on a machine
// with AVX512-VBMI, the AVX512 level once more without it.
func testLevels(lvl *cpuinfo.Level) []testLevel {
	var ls []testLevel
	for _, l := range cpuinfo.Levels() {
		ls = append(ls, testLevel{l.String(), l, cpuinfo.X86.HasAVX512VBMI})
	}
	if lvl == &yuvLevel && cpuinfo.X86.HasAVX512VBMI {
		ls = append(ls, testLevel{"avx512-novbmi", cpuinfo.AVX512, false})
	}
	return ls
}

// set selects l on lvl and returns a function restoring the previous
// configuration.
func (l testLevel) set(lvl *cpuinfo.Level) (restore func()) {
	level, vbmi := *lvl, yuvVBMI
	*lvl = l.level
	if lvl == &yuvLevel {
		yuvVBMI = l.vbmi
	}
	return func() { *lvl, yuvVBMI = level, vbmi }
}

// withLevels runs fn as a subtest once per configuration of the selector
// lvl (testLevels: yuvLevel, filterLevel), and restores it afterwards. On
// non-x86 machines only the "go" level exists and the selector is ignored,
// so fn runs once on the platform's kernels.
func withLevels(t *testing.T, lvl *cpuinfo.Level, fn func(t *testing.T)) {
	t.Helper()
	for _, l := range testLevels(lvl) {
		restore := l.set(lvl)
		t.Run(l.name, fn)
		restore()
	}
}

// forLevels calls fn once per configuration of lvl, for fuzz targets
// (which cannot start subtests); fn gets the configuration's name for its
// failure messages.
func forLevels(lvl *cpuinfo.Level, fn func(level string)) {
	for _, l := range testLevels(lvl) {
		func() {
			defer l.set(lvl)()
			fn(l.name)
		}()
	}
}

// benchLevels runs fn as a sub-benchmark per configuration of lvl.
func benchLevels(b *testing.B, lvl *cpuinfo.Level, fn func(b *testing.B)) {
	for _, l := range testLevels(lvl) {
		restore := l.set(lvl)
		b.Run(l.name, fn)
		restore()
	}
}
