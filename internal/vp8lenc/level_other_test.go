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

//go:build (!amd64 && !arm64) || purego

package vp8lenc

import "github.com/kolesa-team/go-webp/v2/internal/cpuinfo"

// testLevels are the kernel levels the tests run: only the Go code here.
func testLevels() []cpuinfo.Level { return []cpuinfo.Level{cpuinfo.Go} }

// kernelLevels are the levels with kernels of their own: only the Go code.
func kernelLevels() []cpuinfo.Level { return []cpuinfo.Level{cpuinfo.Go} }

// levelName is the name of level l in the tests.
func levelName(l cpuinfo.Level) string { return l.String() }

func setLevel(cpuinfo.Level) (restore func()) { return func() {} }

func setPrefetch(int) (restore func()) { return func() {} }

func setAddRefsMin(int) (restore func()) { return func() {} }

func setLz77ReachMin(int) (restore func()) { return func() {} }

func setChunks(int) (restore func()) { return func() {} }
