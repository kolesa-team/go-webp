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

package pipeline

import (
	"slices"
	"testing"

	"github.com/kolesa-team/go-webp/v2/internal/cpuinfo"
)

// TestBlendKernelsAMD64 pins the blending kernels of this machine to
// cpuinfo.Max: go, then sse41 and avx2 as far as Max reaches, the last of
// them the default. There is no AVX-512 kernel, so at that level the list
// still ends at avx2, the default. Every other test of the blend runs the
// kernels of this list (BlendKernels), and blendMaxLevel decides both the
// list and the default, so without this test a lower cap would leave the
// AVX2 kernel unused and untested while they all passed. It has its own
// file because with the purego tag BlendKernels is only go whatever Max
// is.
func TestBlendKernelsAMD64(t *testing.T) {
	want := []string{"go"}
	if cpuinfo.Max >= cpuinfo.SSE41 {
		want = append(want, "sse41")
	}
	if cpuinfo.Max >= cpuinfo.AVX2 {
		want = append(want, "avx2")
	}
	got, def := BlendKernels(), blendKernel()
	if !slices.Equal(got, want) || def != want[len(want)-1] {
		t.Fatalf("cpuinfo.Max %v: BlendKernels() = %v, default %s; want %v, default %s",
			cpuinfo.Max, got, def, want, want[len(want)-1])
	}
	t.Logf("cpuinfo.Max %v: kernels %v, default %s", cpuinfo.Max, got, def)
}
