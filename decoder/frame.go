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
	"image"

	"github.com/kolesa-team/go-webp/v2/internal/container"
	"github.com/kolesa-team/go-webp/v2/internal/pipeline"
	"github.com/kolesa-team/go-webp/v2/internal/vp8"
	"github.com/kolesa-team/go-webp/v2/internal/vp8l"
)

// decodeFrame decodes the whole bitstream of parsed, a still picture or a
// frame of an animation (container.ParseInto of its fragment), into sink.
// It is the part of a decode that runs the codecs and nothing else: it
// applies the codec options of c (filtering, upsampling, dithering, alpha
// dithering, threads), while the crop, scale and flip of c, and cl.dst,
// are the caller's to build into the sink.
//
// A lossless picture goes to the sink as it is: the sink may crop, scale
// and flip, and must then rescale premultiplied samples (pipeline.NewSink
// with Premultiply) as libwebp does for VP8L. A lossy picture is decoded
// from its first row down to its last (or to the sink's NeedRows), with
// its ALPH chunk as alpha: the crops snapped to even coordinates and the
// Y'CbCr rescaling of a still picture are decodeLossy's (vp8.DecodeRegion
// and vp8.DecodeYUV), not this function's. ALPH is ignored for lossless
// pictures, as libwebp does.
//
// cl.ctx, if it can be cancelled, is checked after each batch of rows
// committed to sink. A lossless picture, or the lossless alpha plane of a
// lossy one, is decoded in the working memory cl.lossless when it is not
// nil.
func decodeFrame(parsed *container.Image, sink pipeline.Sink, c *Config, cl call) error {
	if parsed.VP8L != nil {
		return vp8l.DecodeWithOptions(parsed.VP8L, cl.wrap(sink), &vp8l.Options{UseThreads: c.UseThreads, State: cl.lossless})
	}
	opts := vp8.Options{
		BypassFiltering:   c.BypassFiltering,
		NoFancyUpsampling: c.NoFancyUpsampling,
		DitheringStrength: c.DitheringStrength,
		UseThreads:        c.UseThreads,
	}
	// The alpha plane is decoded incrementally, as the VP8 decoder emits
	// rows (like libwebp's VP8DecompressAlphaRows), so that a truncated or
	// broken VP8 stream never pays for a full-frame alpha decode.
	if parsed.ALPH != nil {
		w, h := parsed.Width, parsed.Height
		la := newLazyAlpha(parsed.ALPH, w, h, image.Rect(0, 0, w, h), c, cl.lossless)
		defer la.release()
		opts.Alpha = la.get
	}
	return vp8.Decode(parsed.VP8, nil, &opts, cl.wrap(sink))
}
