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
	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// Metadata returns the first ICCP, EXIF and XMP chunks of the file, each
// only when its VP8X flag is set (libwebp's WebPDemuxGetChunk; since
// v2.3.0). A simple (non-VP8X) file has none. Every call returns new copies,
// which belong to the caller: they never alias the input, also for a Decoder
// of NewDecoderBytes, whose data may be reused once the Decoders are done.
// Metadata allocates only when called, at most three slices of the chunks'
// sizes. Like the decode calls, it reads the input.
func (d *Decoder) Metadata() utils.Metadata {
	iccp, exif, xmp := container.MetadataChunks(d.data)
	return utils.Metadata{ICCProfile: copyChunk(iccp), EXIF: copyChunk(exif), XMP: copyChunk(xmp)}
}

// copyChunk returns a copy of b that shares no memory with it, or nil if b is
// empty (a chunk of 0 bytes is no chunk, as for the encoder).
func copyChunk(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	c := make([]byte, len(b))
	copy(c, b)
	return c
}
