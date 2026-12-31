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

package pipeline

import (
	"image"
	"sync"

	"github.com/kolesa-team/go-webp/v2/internal/resample"
	"github.com/kolesa-team/go-webp/v2/internal/status"
	"github.com/kolesa-team/go-webp/v2/utils"
)

// maxAllocableMemory is libwebp's WEBP_MAX_ALLOCABLE_MEMORY (default
// build): 1<<34 bytes where size_t is 64-bit, (1<<31) - (1<<16) on 32-bit
// targets (below INT_MAX). On 32-bit Go targets this also keeps the output
// image below math.MaxInt bytes, which image.NewNRGBA would panic on. wasm
// takes the 32-bit value, as libwebp built for wasm32 does, although its
// int is 64-bit: its heap is a linear memory of at most 4 GiB, so without
// the limit a larger output ended in a makeslice panic, or in a fatal out
// of memory once it no longer fitted beside the rest of the heap, instead
// of VP8_STATUS_OUT_OF_MEMORY.
const maxAllocableMemory = uint64(1<<34)*(sizeTBits/64) + uint64(1<<31-1<<16)*(1-sizeTBits/64)

// maxOutputBytes bounds the output image allocation (libwebp's
// WebPAllocateDecBuffer reports VP8_STATUS_OUT_OF_MEMORY above
// WEBP_MAX_ALLOCABLE_MEMORY) and the rescalers' buffers (see
// checkRescalerSize). It is a variable so that tests can lower it.
var maxOutputBytes = maxAllocableMemory

// SetMaxOutputBytesForTest sets the allocation cap that CheckImageSize and
// the sinks check, libwebp's WEBP_MAX_ALLOCABLE_MEMORY by default, to n and
// returns the previous one, so that the tests of other packages can see on
// 64-bit targets what only 32-bit targets and wasm refuse. Tests only, and
// not concurrently with a decode.
func SetMaxOutputBytesForTest(n uint64) uint64 {
	old := maxOutputBytes
	maxOutputBytes = n
	return old
}

// addressSpaceCap is AddressSpaceCap: the allocation cap where the address
// space is at most 4 GiB (32-bit targets and wasm), 0 on 64-bit targets.
// It is a variable so that tests can set it.
var addressSpaceCap = maxAllocableMemory * (1 - sizeTBits/64)

// AddressSpaceCap returns the bound of the bytes that a decoder that
// keeps several large buffers at once (the canvas of an animation, its
// output, the working memory of the codecs) may plan to allocate in all,
// or 0 if there is none. On 32-bit targets and wasm it is the allocation
// cap, just under 2 GiB: two buffers that each pass the cap may not fit
// together in an address space of 4 GiB, and Go reports that as a fatal
// error, which no recover catches. libwebp checks each allocation alone.
func AddressSpaceCap() uint64 { return addressSpaceCap }

// SetAddressSpaceCapForTest sets the bound of AddressSpaceCap to n (0 for
// none) and returns the previous one, so that tests can check on 64-bit
// targets what only 32-bit targets and wasm refuse. Tests only, and not
// concurrently with a decode.
func SetAddressSpaceCapForTest(n uint64) uint64 {
	old := addressSpaceCap
	addressSpaceCap = n
	return old
}

// Params describes the transformations applied to a decoded frame, in
// libwebp's order: crop, then scale, then vertical flip.
type Params struct {
	// SrcW, SrcH are the dimensions of the decoded frame.
	SrcW, SrcH int
	// Crop selects the rectangle to keep (proper rectangle semantics: Min is
	// the top-left corner, Dx/Dy the size). An empty rectangle disables
	// cropping. A rectangle not fully inside the frame is an InvalidParam
	// error, like libwebp's WebPCheckCropDimensions. For lossy (VP8)
	// frames libwebp snaps the corner to even coordinates first; apply
	// SnapCropForYUV before calling NewSink to match it.
	Crop image.Rectangle
	// ScaleW, ScaleH > 0 enable libwebp's rescaler on the (cropped) frame.
	// When exactly one of them is 0 it is derived from the other keeping
	// the aspect ratio (WebPRescalerGetScaledDimensions). Negative values
	// are an InvalidParam error.
	ScaleW, ScaleH int
	// Flip mirrors the output vertically.
	Flip bool
	// Premultiply rescales alpha-premultiplied samples (then
	// un-premultiplies the result), which is what libwebp does for lossless
	// (VP8L) frames. libwebp rescales lossy frames in the YUV domain with
	// non-premultiplied alpha; leave Premultiply false for them.
	Premultiply bool
	// Dst, if not nil, lends its pixel memory to the output image (see
	// newOutput): no allocation when cap(Dst.Pix) is large enough. Dst
	// itself is never modified.
	Dst *image.NRGBA
	// YUVPlanes announces that the rows of a scaled frame will come
	// through CommitYUV (see YUVSink) in 3 planes, Y'CbCr, or 4, Y'CbCr
	// and alpha, rather than through Buffer and Commit (0). Their
	// rescalers then count towards the allocation limit already in
	// NewSink, which refuses them before allocating anything; CommitYUV
	// refuses unannounced ones too, but only once the RGBA rescaler is
	// allocated. Other values are an InvalidParam error.
	YUVPlanes int
}

// SnapCropForYUV returns r with its top-left corner rounded down to even
// coordinates and the same size, as libwebp does for crops of lossy (YUV
// 4:2:0) frames ("crop_left & ~1", "crop_top & ~1").
func SnapCropForYUV(r image.Rectangle) image.Rectangle {
	if r.Empty() {
		return r
	}
	x, y := r.Min.X&^1, r.Min.Y&^1
	return image.Rect(x, y, x+r.Dx(), y+r.Dy())
}

// CropFromV1 converts the v1 decoder.Options.Crop convention (Min = left/top,
// Max = width/height, passed to libwebp as crop_left/crop_top/crop_width/
// crop_height) to a proper rectangle for Params.Crop.
func CropFromV1(r image.Rectangle) image.Rectangle {
	return image.Rectangle{Min: r.Min, Max: r.Min.Add(r.Max)}
}

// NewSink returns a sink receiving the full-width rows of a SrcW x SrcH frame
// and producing the final image, which the returned function gives back once
// all needed rows are committed.
//
// Without crop, scale or flip the sink is a Direct sink over a freshly
// allocated image (zero copy). Flip alone also decodes in place and mirrors
// the rows once the last one is committed. Crop copies only the kept part of
// the needed rows (or writes in place when the full width is kept) and
// NeedRows reports the crop bottom. Scaling keeps only O(width) state besides
// the output image.
func NewSink(p Params) (Sink, func() *image.NRGBA, error) {
	crop, w, h, err := p.Output()
	if err != nil {
		return nil, nil, err
	}
	cw, ch := crop.Dx(), crop.Dy()
	if p.ScaleW > 0 || p.ScaleH > 0 {
		s := &scaleSink{
			base:    newBase(p.SrcW, crop, w, h),
			flip:    p.Flip,
			premult: p.Premultiply,
		}
		s.reuse = p.Dst
		s.work = getWork(resample.BufferSize(w, 4))
		if err := s.rs.Init(cw, ch, w, h, 4, *s.work); err != nil {
			s.releaseWork()
			return nil, nil, status.InvalidParam("invalid scaled dimensions")
		}
		return s, s.image, nil
	}
	if !p.Flip && cw == p.SrcW && ch == p.SrcH {
		d := &lazyDirect{w: cw, h: ch, reuse: p.Dst}
		return d, d.image, nil
	}
	s := &cropSink{
		base:      newBase(p.SrcW, crop, cw, ch),
		flip:      p.Flip,
		fullWidth: cw == p.SrcW,
	}
	s.reuse = p.Dst
	return s, s.image, nil
}

// CheckImageSize reports the VP8_STATUS_OUT_OF_MEMORY error of NewSink for
// a w x h image that libwebp would refuse to allocate: for the canvas of an
// animation, which libwebp's WebPAnimDecoderNew allocates whatever the
// output is.
func CheckImageSize(w, h int) error { return checkImageSize(w, h) }

// checkImageSize reports an OutOfMemory error for output images libwebp
// would refuse to allocate.
func checkImageSize(w, h int) error {
	if uint64(w)*uint64(h)*4 > maxOutputBytes {
		return status.New(utils.Vp8StatusOutOfMemory, "output image too large")
	}
	return nil
}

// checkRescalerSize reports an OutOfMemory error when the buffers of the
// rescalers of an output w pixels wide, fed RGBA rows (yuvPlanes 0) or
// Y'CbCr(A) planes, exceed maxOutputBytes (see rescalerBytes). libwebp
// allocates its rescaler state with WebPSafeMalloc, which fails above
// WEBP_MAX_ALLOCABLE_MEMORY; besides the rescaler structs it counts at
// most 36 bytes per output column (2 * 4 channels * w uint32 work cells
// and a row of w RGBA pixels, or per plane 2 * w cells and w bytes). The
// Go buffers take more, so at libwebp's limits this refuses every width
// libwebp refuses, and also the widths whose Go buffers alone would pass
// the limit: on 32-bit targets and wasm, allocating those could end in a
// fatal out of memory instead of an error.
func checkRescalerSize(w, yuvPlanes int) error {
	if rescalerBytes(w, yuvPlanes) > maxOutputBytes {
		return status.New(utils.Vp8StatusOutOfMemory, "rescaler too large")
	}
	return nil
}

// rescalerBytes returns the size of the buffers a scaling sink allocates
// for an output w pixels wide besides the output image: the work buffer of
// the RGBA rescaler (in NewSink) and, when the rows come as yuvPlanes
// planes (3, or 4 with alpha; 0 for RGBA rows), the work buffer of the
// plane rescalers and their 4 output rows of w bytes (in initYUV),
// allocated while the first one is still held. A work buffer holds the
// rows of accumulators, the column table and the record tables of the
// SIMD kernels its rescaler picks, so its size depends on the kernel
// level (see resample.BufferBytes): 40 bytes per column for 4 channels
// (48 with the AVX-512 VBMI shrink), 16 for 1 channel without record
// tables (32-bit targets, wasm, purego) and about 40 with them (arm64,
// amd64). With alpha that makes 108 bytes per column on 32-bit targets and
// wasm, and about 204 on arm64 and amd64 (212 with VBMI).
func rescalerBytes(w, yuvPlanes int) uint64 {
	n := resample.BufferBytes(w, 4)
	if yuvPlanes > 0 {
		n += uint64(yuvPlanes)*resample.BufferBytes(w, 1) + 4*uint64(w)
	}
	return n
}

// lazyDirect is a Direct sink whose image is allocated on the first Buffer
// call, so that a bitstream rejected before its first row is decoded never
// allocates the (possibly huge) output frame. libwebp likewise validates the
// frame headers before WebPAllocateDecBuffer.
type lazyDirect struct {
	img   *image.NRGBA
	w, h  int
	reuse *image.NRGBA // Params.Dst
}

func (d *lazyDirect) image() *image.NRGBA {
	if d.img == nil {
		d.img = newOutput(d.w, d.h, d.reuse)
	}
	return d.img
}

// Buffer implements Sink.
func (d *lazyDirect) Buffer(y, n int) []byte {
	img := d.image()
	s := img.Stride
	end := min((y+n)*s, len(img.Pix))
	return img.Pix[y*s : end]
}

// Stride implements Sink.
func (d *lazyDirect) Stride() int { return d.w * 4 }

// Commit implements Sink.
func (d *lazyDirect) Commit(y, n int) error { return nil }

// NeedRows implements Sink.
func (d *lazyDirect) NeedRows() int { return d.h }

// scratchPool recycles row-batch buffers between decodes.
var scratchPool sync.Pool // of *[]byte

// workPool recycles rescaler work buffers (rows and column tables, see
// resample.BufferSize) between decodes.
var workPool sync.Pool // of *[]uint32

// getWork returns a pooled rescaler work buffer of at least n cells.
func getWork(n int) *[]uint32 {
	w, ok := workPool.Get().(*[]uint32)
	if !ok {
		w = new([]uint32)
	}
	if cap(*w) < n {
		*w = make([]uint32, n)
	}
	return w
}

// base holds the geometry and scratch buffer shared by the sinks.
type base struct {
	srcStride   int
	left4, w4   int // crop left and width, in bytes
	top, bottom int
	scratch     *[]byte
	done        bool
	// dst is the output image, allocated on first use (see lazyDirect).
	dst        *image.NRGBA
	dstW, dstH int
	reuse      *image.NRGBA // Params.Dst
}

func newBase(srcW int, crop image.Rectangle, dstW, dstH int) base {
	return base{
		srcStride: srcW * 4,
		left4:     crop.Min.X * 4,
		w4:        crop.Dx() * 4,
		top:       crop.Min.Y,
		bottom:    crop.Max.Y,
		dstW:      dstW,
		dstH:      dstH,
	}
}

// out returns the output image, allocating it on the first call.
func (b *base) out() *image.NRGBA {
	if b.dst == nil {
		b.dst = newOutput(b.dstW, b.dstH, b.reuse)
	}
	return b.dst
}

// Stride implements Sink.
func (b *base) Stride() int { return b.srcStride }

// NeedRows implements Sink.
func (b *base) NeedRows() int { return b.bottom }

// scratchRows returns a scratch buffer for n full-width rows.
func (b *base) scratchRows(n int) []byte { return takeScratch(&b.scratch, n*b.srcStride) }

// release returns the scratch buffer to the pool.
func (b *base) release() { putScratch(&b.scratch) }

// takeScratch returns n bytes of the scratch buffer *p, which it takes from
// scratchPool first when *p is nil, and grows if needed.
func takeScratch(p **[]byte, n int) []byte {
	if *p == nil {
		if v, ok := scratchPool.Get().(*[]byte); ok {
			*p = v
		} else {
			*p = new([]byte)
		}
	}
	if cap(**p) < n {
		**p = make([]byte, n)
	}
	return (**p)[:n]
}

// putScratch gives the scratch buffer *p, if any, back to scratchPool.
func putScratch(p **[]byte) {
	if *p != nil {
		scratchPool.Put(*p)
		*p = nil
	}
}

// keptRows returns the source rows of the batch [y, y+n) that lie inside the
// crop.
func (b *base) keptRows(y, n int) (int, int) {
	return max(y, b.top), min(y+n, b.bottom)
}

// cropSink implements crop and/or flip without scaling.
type cropSink struct {
	base
	flip      bool
	fullWidth bool
	direct    bool // the last Buffer call returned dst memory
}

func (s *cropSink) image() *image.NRGBA { return s.out() }

// Buffer implements Sink.
func (s *cropSink) Buffer(y, n int) []byte {
	if s.fullWidth && y >= s.top && y+n <= s.bottom {
		// Rows land at their final place (flip is applied at the end).
		s.direct = true
		off := (y - s.top) * s.srcStride
		return s.out().Pix[off : off+n*s.srcStride]
	}
	s.direct = false
	return s.scratchRows(n)
}

// Commit implements Sink.
func (s *cropSink) Commit(y, n int) error {
	if !s.direct && s.scratch != nil {
		src := *s.scratch
		dst := s.out()
		ch := dst.Rect.Dy()
		from, to := s.keptRows(y, n)
		for r := from; r < to; r++ {
			dy := r - s.top
			if s.flip && !s.fullWidth {
				dy = ch - 1 - dy
			}
			o := (r - y) * s.srcStride
			copy(dst.Pix[dy*dst.Stride:dy*dst.Stride+s.w4], src[o+s.left4:o+s.left4+s.w4])
		}
	}
	if !s.done && y+n >= s.bottom {
		s.done = true
		if s.flip && s.fullWidth {
			flipRows(s.out())
		}
	}
	if s.done {
		// Also after rows past the bottom, which a lossy decoder may
		// deliver (it stops at a macroblock row): they took a scratch
		// buffer again.
		s.release()
	}
	return nil
}

// flipRows mirrors img vertically in place.
func flipRows(img *image.NRGBA) {
	h, w4 := img.Rect.Dy(), img.Rect.Dx()*4
	tmp := make([]byte, w4)
	for a, b := 0, h-1; a < b; a, b = a+1, b-1 {
		ra := img.Pix[a*img.Stride : a*img.Stride+w4]
		rb := img.Pix[b*img.Stride : b*img.Stride+w4]
		copy(tmp, ra)
		copy(ra, rb)
		copy(rb, tmp)
	}
}

// scaleSink implements crop + rescale (+ flip).
type scaleSink struct {
	base
	flip    bool
	premult bool
	preDone bool // rows arrive premultiplied (see PremultipliedSink)
	rs      resample.Rescaler
	yuv     yuvScaler // YUV-domain path, see YUVSink
	// work backs the rescalers of rs or yuv (from workPool); nil once
	// released.
	work *[]uint32
}

// releaseWork returns the rescaler work buffer to the pool once the last
// output row is out. The rescalers are reset first: a zero Rescaler
// imports and exports nothing, so a late call cannot touch the buffer
// after another decode took it.
func (s *scaleSink) releaseWork() {
	if s.work == nil {
		return
	}
	s.rs = resample.Rescaler{}
	q := &s.yuv
	q.ry, q.ru, q.rv, q.ra = resample.Rescaler{}, resample.Rescaler{}, resample.Rescaler{}, resample.Rescaler{}
	workPool.Put(s.work)
	s.work = nil
}

func (s *scaleSink) image() *image.NRGBA { return s.out() }

// Buffer implements Sink.
func (s *scaleSink) Buffer(y, n int) []byte { return s.scratchRows(n) }

// Commit implements Sink.
func (s *scaleSink) Commit(y, n int) error {
	if s.done {
		// Rows past the bottom (see cropSink.Commit).
		s.release()
		return nil
	}
	if s.scratch == nil {
		return nil
	}
	src := *s.scratch
	from, to := s.keptRows(y, n)
	for r := from; r < to; r++ {
		o := (r-y)*s.srcStride + s.left4
		row := src[o : o+s.w4]
		if s.premult && !s.preDone {
			resample.PremultiplyRGBA(row)
		}
		s.rs.ImportRow(row)
		s.export()
	}
	if y+n >= s.bottom {
		s.done = true
		s.release()
		s.releaseWork()
	}
	return nil
}

// export drains the rescaler's pending output rows into dst.
func (s *scaleSink) export() {
	dst := s.out()
	h, w4 := dst.Rect.Dy(), dst.Rect.Dx()*4
	for s.rs.HasPendingOutput() {
		dy := s.rs.DstY()
		if s.flip {
			dy = h - 1 - dy
		}
		out := dst.Pix[dy*dst.Stride : dy*dst.Stride+w4]
		s.rs.ExportRow(out)
		if s.premult {
			resample.UnpremultiplyRGBA(out)
		}
	}
}
