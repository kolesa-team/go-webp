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

//go:build !(amd64 || arm64) || purego

package vp8enc

// trellisScratch, i16Batch, trellisMatrix and trellisCostTables are the
// workspaces and tables of the vector trellis, which this build does not
// have.
type (
	trellisScratch    struct{}
	i16Batch          struct{}
	trellisMatrix     struct{}
	trellisCostTables struct{}
)

func (*trellisMatrix) prepare(*matrix) {}

func (p *encProba) updateTrellisTables() {}

// trellisModes reports that there is no vector trellis: the 10 intra4
// candidates take trellisQuantizeBlock one by one.
func (it *iterator) trellisModes(ctx int, dqm *segmentInfo) (uint32, bool) {
	return 0, false
}

// trellisI16Modes reports that there is no vector trellis: each intra16
// candidate takes reconstructIntra16.
func (it *iterator) trellisI16Modes(dqm *segmentInfo) bool { return false }

func (it *iterator) reconstructI16From(rd *modeScore, yuvOut []byte, mode int) uint32 {
	panic("vp8enc: no vector trellis")
}
