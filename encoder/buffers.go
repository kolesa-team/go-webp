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

package encoder

import "github.com/kolesa-team/go-webp/v2/internal/bufpool"

// SetBufferLimit sets the budget of bytes that the encoders keep between
// calls for reuse, and returns the previous setting (since v2.2.0). They
// keep their working sets, alpha planes, the snapshots of source pictures
// that Encoder.Release hands back, and the canvases that
// AnimationEncoder.Release hands back. The budget is shared by the whole
// process: the main program sets it, not a library.
//
// A budget of 0 keeps nothing that the budget covers (RetainedBuffers says
// what it does not cover); a negative one restores the default: 256 MiB
// (64 MiB on 32-bit platforms), or an eighth of the Go memory limit
// (GOMEMLIMIT, debug.SetMemoryLimit) when that is lower, read again at most
// once a second. SetBufferLimit returns -1 when the default was in effect,
// so that SetBufferLimit(SetBufferLimit(n)) restores it. When the new
// budget is below the bytes kept, everything kept is dropped, left to the
// garbage collector; the encodes in progress keep their buffers when they
// end only within the new budget.
//
// The default budget lets a large encode keep its whole working set (about
// 200 MB for a 12 MP lossless picture) for the next one, which reuses it.
// With a budget of 0, or one smaller than that working set, each large
// encode allocates its working set anew: more allocation and garbage
// collection work, which can cost throughput when the processors are busy.
// Large encodes run one after another can then peak higher, since the next
// working set is allocated before the collector has reclaimed the previous
// one (as under a tight GOMEMLIMIT). With several encodes at once, the
// bytes no longer kept can lower the peak instead.
//
// SetBufferLimit is safe for concurrent use, also while encodes run.
func SetBufferLimit(bytes int64) int64 { return bufpool.SetLimit(bytes) }

// BufferLimit returns the budget in effect (since v2.2.0): the one set with
// SetBufferLimit, or the default, as computed from the Go memory limit
// when it was last read. It is safe for concurrent use.
func BufferLimit() int64 { return bufpool.Limit() }

// RetainedBuffers returns the number of bytes that the encoders keep for
// reuse under the budget (since v2.2.0), including the snapshots that
// Encoder.Release and the canvases that AnimationEncoder.Release handed
// back, and the buffers being handed back at the time of the call. It does
// not count the buffers of the encodes in progress, nor the canvases of the
// AnimationEncoders not yet released, nor what the encoders recycle through
// sync.Pools, outside the budget: per-encode state of up to about 1 MiB, and
// the lossless encoder's working set for pictures of up to 2 megapixels (in
// lossless encodes, and for the alpha of lossy ones) when the budget does
// not take it. The garbage collector empties those sync.Pools on its own,
// over two collections. RetainedBuffers is safe for concurrent use.
func RetainedBuffers() int64 { return bufpool.Retained() }

// ReleaseBuffers drops the buffers that the encoders keep under the budget
// (those that RetainedBuffers counts; since v2.2.0), including the snapshots
// that Encoder.Release and the canvases that AnimationEncoder.Release handed
// back, and leaves them to the garbage collector. The buffers of the encodes
// in progress are not affected: they are kept or dropped under the budget
// when those encodes end. Nor are the sync.Pools that RetainedBuffers names,
// which only the garbage collector empties. The budget does not change.
// Without ReleaseBuffers, buffers unused for 15 seconds are dropped at the
// next garbage collection, which the runtime forces at least every two
// minutes.
//
// ReleaseBuffers only empties the pools: their buffers become garbage,
// which the Go runtime collects and returns to the operating system
// gradually, like the rest of the freed heap. To return the memory at once,
// call runtime.GC and then debug.FreeOSMemory after ReleaseBuffers: the
// sync.Pools take two collections to drop what they hold, and
// debug.FreeOSMemory runs the second one before it returns the freed heap
// to the operating system.
//
// The encodes that follow find nothing to reuse and allocate their working
// sets anew, so calling ReleaseBuffers while encoding continues raises
// allocations and garbage collection work: it is meant for when the work
// stops. It is safe for concurrent use, also while encodes run.
func ReleaseBuffers() { bufpool.Trim() }
