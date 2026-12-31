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

// Algorithm adapted from libwebp (BSD-3-Clause): src/demux/demux.c
// (ParseVP8XChunks, ParseAnimationFrame, StoreFrame).

import "encoding/binary"

// anmfHeaderSize is the size of the frame header at the start of an ANMF
// payload (libwebp's ANMF_CHUNK_SIZE).
const anmfHeaderSize = 16

// chunkWalk walks the chunks that follow the VP8X chunk of a file, framed
// the way libwebp's demuxer frames them (ParseVP8XChunks in
// src/demux/demux.c): each chunk takes its padded size; the walk ends at
// the end of the RIFF payload, ignoring the bytes past it (demux.c:395-398),
// and stops at a chunk cut short or larger than MAX_CHUNK_PAYLOAD, where the
// demuxer stops too. An ANMF chunk is entered: the chunks of its payload
// follow it in the walk, as the demuxer reads them after the frame header
// (ParseAnimationFrame and StoreFrame, which hand whatever they leave of
// the payload back to ParseVP8XChunks).
//
// Only the framing is checked. What the demuxer checks besides (one VP8X,
// ANIM before the frames, no image chunk at the top level of an animation,
// the frames themselves) is left to the caller: on a file the demuxer
// rejects, the walk goes on as long as the chunks are well framed.
type chunkWalk struct {
	rest []byte // the chunks not walked yet, up to the end of the RIFF payload
}

// walkVP8X returns the walk of the chunks of data after its VP8X chunk, and
// the VP8X flags. ok is false if data does not start with a RIFF header and
// a complete VP8X chunk of at least 10 bytes (libwebp's ReadHeader and
// ParseVP8X): a simple file, a raw bitstream, or one cut short in its
// headers.
func walkVP8X(data []byte) (w chunkWalk, flags byte, ok bool) {
	if len(data) < riffHeaderSize || !tagIs(data, "RIFF") || !tagIs(data[8:], "WEBP") {
		return chunkWalk{}, 0, false
	}
	size := binary.LittleEndian.Uint32(data[4:])
	if size < chunkHeaderSize || size > maxChunkPayload {
		return chunkWalk{}, 0, false
	}
	if end := uint64(size) + chunkHeaderSize; end < uint64(len(data)) {
		data = data[:end]
	}
	w.rest = data[riffHeaderSize:]
	hdr, payload, ok := w.next()
	if !ok || !tagIs(hdr, "VP8X") || len(payload) < vp8xChunkSize {
		return chunkWalk{}, 0, false
	}
	return w, payload[0], true
}

// next returns the header and the payload (without its padding byte) of
// the next chunk; both alias the input. ok is false at the end of the walk.
// For an ANMF chunk, payload is the whole ANMF payload, and the walk goes
// on with the chunks inside it.
func (w *chunkWalk) next() (hdr, payload []byte, ok bool) {
	if len(w.rest) < chunkHeaderSize {
		w.rest = nil
		return nil, nil, false
	}
	size := binary.LittleEndian.Uint32(w.rest[4:])
	padded := uint64(size) + uint64(size&1)
	if size > maxChunkPayload || padded > uint64(len(w.rest)-chunkHeaderSize) {
		w.rest = nil
		return nil, nil, false
	}
	hdr = w.rest[:chunkHeaderSize:chunkHeaderSize]
	end := chunkHeaderSize + int(size)
	payload = w.rest[chunkHeaderSize:end:end]
	skip := chunkHeaderSize + int(padded)
	if tagIs(hdr, "ANMF") && padded >= anmfHeaderSize {
		skip = chunkHeaderSize + anmfHeaderSize
	}
	w.rest = w.rest[skip:]
	return hdr, payload, true
}

// MetadataChunks returns the payloads of the first ICCP, EXIF and XMP
// chunks of data, each only when its VP8X flag is set: the chunks that
// libwebp's demuxer keeps (demux.c:503-514) and WebPDemuxGetChunk returns
// first. A file without a VP8X chunk has none. A missing chunk is nil, a
// chunk of 0 bytes is empty but not nil; the payloads alias data and leave
// out the padding byte.
//
// The chunks are looked for as chunkWalk frames them: on a file cut short,
// up to the first chunk that is not complete (as WebPDemuxPartial would
// keep them), and on a file that libwebp's demuxer rejects for its
// content, in all its well-framed chunks. It allocates nothing.
func MetadataChunks(data []byte) (iccp, exif, xmp []byte) {
	w, flags, ok := walkVP8X(data)
	if !ok {
		return nil, nil, nil
	}
	// The kinds still looked for.
	want := flags & (iccpFlag | exifFlag | xmpFlag)
	for want != 0 {
		hdr, payload, ok := w.next()
		switch {
		case !ok:
			return iccp, exif, xmp
		case want&iccpFlag != 0 && tagIs(hdr, "ICCP"):
			iccp, want = payload, want&^iccpFlag
		case want&exifFlag != 0 && tagIs(hdr, "EXIF"):
			exif, want = payload, want&^exifFlag
		case want&xmpFlag != 0 && tagIs(hdr, "XMP "):
			xmp, want = payload, want&^xmpFlag
		}
	}
	return iccp, exif, xmp
}

// AnimBackground returns the background colour of the first ANIM chunk of
// data, as Demuxed.Background holds it (the little-endian value of its
// bytes: blue, green, red, alpha in the file), and whether there is one.
// The chunks are walked as chunkWalk frames them, up to the first ANIM or
// ANMF chunk: like libwebp's demuxer, which rejects a frame before ANIM,
// the first ANIM counts and one after a frame does not. An ANIM chunk too
// short for the demuxer (6 bytes with its padding) gives none, and so does
// a file without VP8X. It allocates nothing and reports no error: the
// verdict on the file is Parse's and the demuxer's.
func AnimBackground(data []byte) (bg uint32, ok bool) {
	w, _, ok := walkVP8X(data)
	if !ok {
		return 0, false
	}
	for {
		hdr, payload, ok := w.next()
		switch {
		case !ok || tagIs(hdr, "ANMF"):
			return 0, false
		case tagIs(hdr, "ANIM"):
			if len(payload)+len(payload)&1 < animChunkSize {
				return 0, false
			}
			return binary.LittleEndian.Uint32(payload), true
		}
	}
}
