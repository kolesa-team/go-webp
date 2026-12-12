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

package container

import (
	"io"
	"math"

	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// Still is a coded still picture, as WriteExtended writes it.
type Still struct {
	// Width and Height are the size of the picture, which is the canvas of
	// the VP8X chunk, if one is written.
	Width, Height int
	// Lossless tells whether Image is a VP8L payload rather than a VP8
	// one.
	Lossless bool
	// Image is the payload of the "VP8 " or VP8L chunk.
	Image []byte
	// ALPH is the payload of the ALPH chunk of a lossy picture, its 1-byte
	// header included; nil if there is none.
	ALPH []byte
}

// extendedLayout is what WriteExtended writes for a Still and its
// metadata.
type extendedLayout struct {
	flags byte   // VP8X flags; no VP8X chunk if zero
	riff  uint64 // RIFF payload size
}

// layoutExtended checks s and meta and returns the layout of the file:
// the VP8X flags, derived from the chunks the file has, as libwebp's
// CreateVP8XChunk (src/mux/muxedit.c) derives them, and the RIFF size,
// within the limit of the 32-bit RIFF size field, as cwebp checks it before
// it writes the metadata (examples/cwebp.c).
func layoutExtended(s *Still, meta *utils.Metadata) (extendedLayout, error) {
	tag := "VP8"
	if s.Lossless {
		tag = "VP8L"
	}
	if len(s.Image) == 0 {
		return extendedLayout{}, status.InvalidParam("empty " + tag + " payload")
	}
	if s.ALPH != nil {
		if s.Lossless {
			return extendedLayout{}, status.InvalidParam("ALPH chunk with a VP8L payload")
		}
		if len(s.ALPH) == 0 {
			return extendedLayout{}, status.InvalidParam("empty ALPH payload")
		}
	}
	var l extendedLayout
	l.riff = tagSize + chunkDiskSize(len(s.Image))
	add := func(p []byte, flag byte) {
		if len(p) > 0 {
			l.flags |= flag
			l.riff += chunkDiskSize(len(p))
		}
	}
	add(s.ALPH, alphaFlag)
	if meta != nil {
		add(meta.ICCProfile, iccpFlag)
		add(meta.EXIF, exifFlag)
		add(meta.XMP, xmpFlag)
	}
	if l.flags != 0 {
		// Only metadata or alpha calls for a VP8X chunk: a VP8L picture
		// with alpha and without metadata stays a simple file, as with
		// libwebp, whose decoders read its alpha bit from the VP8L header.
		// Once there is a VP8X chunk, its alpha flag tells about the VP8L
		// header's alpha bit too, as VP8LGetInfo reads it (MuxHasAlpha in
		// CreateVP8XChunk; cwebp reads the same bit).
		if s.Width < 1 || s.Height < 1 || s.Width > MaxDimension || s.Height > MaxDimension {
			return extendedLayout{}, status.InvalidParam("invalid canvas dimensions")
		}
		if _, _, alpha, _ := vp8lInfo(s.Image); s.Lossless && alpha {
			l.flags |= alphaFlag
		}
		l.riff += chunkHeaderSize + vp8xChunkSize
	}
	if l.riff > maxRIFFPayload {
		return extendedLayout{}, status.InvalidParam("payload too large")
	}
	return l, nil
}

// chunkDiskSize returns the size of a chunk of n bytes of payload on disk:
// header, payload and padding (libwebp's ChunkDiskSize).
func chunkDiskSize(n int) uint64 { return chunkHeaderSize + padded(n) }

// ExtendedSize returns the size of the file WriteExtended writes for s
// and meta, or the error it returns for them.
func ExtendedSize(s *Still, meta *utils.Metadata) (int, error) {
	l, err := layoutExtended(s, meta)
	if err != nil {
		return 0, err
	}
	n := l.riff + chunkHeaderSize
	if n > math.MaxInt {
		return 0, status.InvalidParam("payload too large")
	}
	return int(n), nil
}

// CheckMetadata returns the error ExtendedSize returns for every picture
// with the metadata meta, or nil if some picture fits with it: it checks
// the file of meta's chunks around the smallest picture against the RIFF
// size limit and, as ExtendedSize does, against math.MaxInt bytes, which
// is the stricter limit on 32-bit platforms. Only the lengths of meta's
// slices are read, and they are added in uint64, so a caller can check
// metadata before it copies the bytes, even slices that alias each other
// and whose lengths add up to more than math.MaxInt.
func CheckMetadata(meta *utils.Metadata) error {
	smallest := [1]byte{}
	_, err := ExtendedSize(&Still{Width: 1, Height: 1, Image: smallest[:]}, meta)
	return err
}

// WriteExtended writes the still picture s with the metadata chunks of
// meta (nil means none), laid out as libwebp's WebPMuxAssemble (webpmux
// -set) and cwebp -metadata lay them out:
//
//	RIFF, VP8X, ICCP, ALPH, VP8 or VP8L, EXIF, XMP
//
// A chunk is written only if its payload is not empty, and so is its VP8X
// flag. The VP8X chunk (exactly 10 bytes, canvas s.Width x s.Height,
// reserved bits zero) is written only if a chunk calls for it, as in
// libwebp's CreateVP8XChunk: an ICCP, EXIF, XMP or ALPH chunk. Its flags
// tell which of them the file has (ICC profile 0x20, EXIF 0x08, XMP
// 0x04), and its alpha flag (0x10) is set for an ALPH chunk and for a VP8L
// payload whose header has the alpha bit set. Without any of those
// chunks, the file is the simple file WriteLossless or WriteLossy writes
// for the payload; with an ALPH chunk and no metadata, it is the file
// WriteLossy writes. Odd-sized chunks are padded with a zero byte.
//
// Everything is checked, the RIFF size limit included, before anything is
// written: on error, nothing is. The file is written in several Write
// calls: the payloads and the headers between them.
func WriteExtended(w io.Writer, s *Still, meta *utils.Metadata) error {
	l, err := layoutExtended(s, meta)
	if err != nil {
		return err
	}
	if l.flags == 0 {
		if s.Lossless {
			return WriteLossless(w, s.Image)
		}
		return WriteLossy(w, s.Width, s.Height, s.Image, nil)
	}
	var c muxWriter
	putRIFF(c.hdr[:], uint32(l.riff))
	putVP8X(c.hdr[riffHeaderSize:], l.flags, s.Width, s.Height)
	c.n = riffHeaderSize + chunkHeaderSize + vp8xChunkSize
	tag := "VP8 "
	if s.Lossless {
		tag = "VP8L"
	}
	var m utils.Metadata
	if meta != nil {
		m = *meta
	}
	c.chunk("ICCP", m.ICCProfile)
	c.chunk("ALPH", s.ALPH)
	c.chunk(tag, s.Image)
	c.chunk("EXIF", m.EXIF)
	c.chunk("XMP ", m.XMP)
	return c.write(w)
}

// putVP8X puts a VP8X chunk, header included, with the given flags and
// canvas size (each in [1, 1<<24]) at the start of b.
func putVP8X(b []byte, flags byte, width, height int) {
	_ = b[chunkHeaderSize+vp8xChunkSize-1]
	putChunkHeader(b, "VP8X", vp8xChunkSize)
	b[8], b[9], b[10], b[11] = flags, 0, 0, 0
	putLE24(b[12:], uint32(width-1))
	putLE24(b[15:], uint32(height-1))
}

// muxMaxChunks is the number of chunks a muxWriter takes at most.
const muxMaxChunks = 5

// muxWriter writes a file made of a few chunks with as few Write calls
// as possible: the headers, and the padding byte of the payload before
// each, are put together between the payloads.
type muxWriter struct {
	// hdr holds the RIFF header, the VP8X chunk and the headers and
	// padding of the chunks.
	hdr [riffHeaderSize + chunkHeaderSize + vp8xChunkSize + muxMaxChunks*(chunkHeaderSize+1)]byte
	// n is the number of bytes of hdr in use; hdr[start:n] has yet to be
	// added to parts.
	n, start int
	parts    [2*muxMaxChunks + 1][]byte
	np       int
}

// chunk adds a chunk with payload p, unless p is empty.
func (c *muxWriter) chunk(tag string, p []byte) {
	if len(p) == 0 {
		return
	}
	putChunkHeader(c.hdr[c.n:], tag, len(p))
	c.n += chunkHeaderSize
	c.parts[c.np], c.parts[c.np+1] = c.hdr[c.start:c.n], p
	c.np += 2
	c.start = c.n
	if len(p)&1 != 0 {
		c.hdr[c.n] = 0
		c.n++
	}
}

// write writes the chunks to w.
func (c *muxWriter) write(w io.Writer) error {
	if c.start < c.n {
		c.parts[c.np] = c.hdr[c.start:c.n]
		c.np++
	}
	return writeAll(w, c.parts[:c.np]...)
}
