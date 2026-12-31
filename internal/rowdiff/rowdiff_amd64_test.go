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

package rowdiff

import (
	"slices"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// minPixels is the shortest row, in pixels, that the kernel of each x86
// level takes.
var minPixels = map[cpuinfo.Level]int{cpuinfo.SSE41: 4, cpuinfo.AVX2: 8, cpuinfo.AVX512: 1}

// TestAsmKernels calls each x86 kernel that the CPU can run directly
// (checkKernel), so that it is tested even if lossy did not choose it.
func TestAsmKernels(t *testing.T) {
	for _, k := range []struct {
		level cpuinfo.Level
		f     asmKernel
	}{
		{cpuinfo.SSE41, lossySSE41},
		{cpuinfo.AVX2, lossyAVX2},
		{cpuinfo.AVX512, lossyAVX512},
	} {
		t.Run(k.level.String(), func(t *testing.T) {
			if cpuinfo.Max < k.level {
				t.Skipf("the CPU goes up to %v", cpuinfo.Max)
			}
			checkKernel(t, k.f, minPixels[k.level])
		})
	}
}

// wantLevel returns the level whose kernel lossy should run on a row of n
// pixels when the level l is selected: the highest one up to l whose
// kernel takes the row (minPixels), or Go if none does.
func wantLevel(l cpuinfo.Level, n int) cpuinfo.Level {
	for k := l; k > cpuinfo.Go; k-- {
		if n >= minPixels[k] {
			return k
		}
	}
	return cpuinfo.Go
}

// TestKernelChoice checks, at every x86 level, which kernel lossy runs
// on a row of each length up to 4099 pixels: that of wantLevel. So the
// tests and benchmarks of a level run its kernel on every row of 16
// pixels or more. Only the choice runs, so the levels above the CPU's
// are checked too.
func TestKernelChoice(t *testing.T) {
	defer func(l cpuinfo.Level) { level = l }(level)
	for _, l := range []cpuinfo.Level{cpuinfo.Go, cpuinfo.SSE41, cpuinfo.AVX2, cpuinfo.AVX512} {
		level = l
		for n := range 4100 {
			// lossy's switch, which TestLossyDispatch checks.
			got := cpuinfo.Go
			switch {
			case runsAVX512(n):
				got = cpuinfo.AVX512
			case runsAVX2(n):
				got = cpuinfo.AVX2
			case runsSSE41(n):
				got = cpuinfo.SSE41
			}
			if want := wantLevel(l, n); got != want {
				t.Fatalf("level %v, %d pixels: kernel %v, want %v", l, n, got, want)
			}
			if n >= 16 && got != l {
				t.Fatalf("level %v, %d pixels: kernel %v", l, n, got)
			}
		}
	}
}

// TestKernelRuns checks at run time that lossy runs an assembly kernel
// exactly where it should, with each kernel of Kernels selected by
// SetKernelForTest, as the encoder's tests and ANIM_BENCH_DIFF select
// them: on every row of rowLengths that a level up to the selected one
// takes (wantLevel), and the Go code on the others (ranKernel). It
// cannot tell one kernel from another; TestLossyDispatch and
// TestKernelChoice do.
func TestKernelRuns(t *testing.T) {
	for _, k := range Kernels() {
		t.Run(k, func(t *testing.T) {
			levels := cpuinfo.Levels()
			i := slices.IndexFunc(levels, func(l cpuinfo.Level) bool { return l.String() == k })
			if i < 0 {
				t.Fatalf("no level %s in %v", k, levels)
			}
			l := levels[i]
			defer SetKernelForTest(k)()
			for _, n := range rowLengths {
				if got, want := ranKernel(t, n), wantLevel(l, n) != cpuinfo.Go; got != want {
					t.Fatalf("%d pixels: kernel ran %v, want %v", n, got, want)
				}
			}
		})
	}
}
