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

import (
	"bytes"
	"context"
	"errors"
	"image"
	"runtime"
	"testing"
	"time"

	"github.com/kolesa-team/go-webp/v2/utils"
)

// Operations of FuzzEncoderLifecycle: each byte of its ops argument is
// op%lifecycleOps, applied to the Encoder of slot op/lifecycleOps%2.
const (
	opEncode         = iota // Encode
	opEncodeContext         // EncodeContext with a live context
	opEncodeCanceled        // EncodeContext with a canceled context
	opRelease               // Release
	opGC                    // runtime.GC, then let the finalizers run
	opDrop                  // drop the slot's Encoder unreleased, make a new one
	opGOMAXPROCS            // runtime.GOMAXPROCS(1 + op/lifecycleOps/2%8)
	opScribble              // take snapshot-sized buffers from the pools, overwrite and keep them
	lifecycleOps
)

// slot1 selects the second Encoder for an operation of FuzzEncoderLifecycle.
const slot1 = lifecycleOps

// FuzzEncoderLifecycle runs random sequences of calls on two Encoders at
// once, with garbage collections, GOMAXPROCS changes, Encoders dropped
// without Release and other users of the snapshot pool in between. The two
// Encoders have sources of the same kind and size (so their snapshots
// share a pool size class) but different pixels, so that storage owned by
// one Encoder but handed to the other (recycled too early, or put into the
// pool twice) changes the bytes of an encode.
//
// With flags bit 3, each Encoder also has its own Metadata, whose copy
// lives in the snapshot, also for the sources that are not copied.
//
// Before Release every encode gives the bytes of a fresh Encoder; after
// Release Encode fails with ErrReleased; a canceled context wins over
// everything. Release hands the snapshot back to the pools at once and
// exactly once; the snapshot of an Encoder dropped without Release never
// goes back (it is ordinary garbage).
func FuzzEncoderLifecycle(f *testing.F) {
	f.Add(uint8(17), uint8(9), uint8(2), uint8(0x30), int64(1), []byte{opEncode, opDrop, opGC, opEncode, opRelease, opEncode})
	f.Add(uint8(40), uint8(3), uint8(1), uint8(0x71), int64(2), []byte{opDrop, opDrop + slot1, opGC, opEncodeContext, opEncodeCanceled, opRelease, opRelease})
	f.Add(uint8(5), uint8(31), uint8(3), uint8(0x02), int64(3), []byte{opGOMAXPROCS + 10*slot1, opDrop, opEncode, opGC, opGOMAXPROCS, opEncode + slot1})
	f.Add(uint8(23), uint8(23), uint8(0), uint8(0x13), int64(4), []byte{opEncode, opRelease, opEncodeContext, opDrop, opEncode})
	f.Add(uint8(12), uint8(7), uint8(5), uint8(0xf2), int64(5), []byte{opEncode, opGC, opDrop, opGC, opEncode, opDrop})
	f.Add(uint8(17), uint8(9), uint8(2), uint8(0x30), int64(6), []byte{opEncode, opDrop + slot1, opEncode})
	f.Add(uint8(17), uint8(9), uint8(2), uint8(0x30), int64(7), []byte{opRelease, opGC, opGC, opDrop, opDrop + slot1, opEncode})
	f.Add(uint8(17), uint8(9), uint8(2), uint8(0x30), int64(8), []byte{opEncode, opScribble, opEncode, opEncode + slot1})
	f.Add(uint8(17), uint8(9), uint8(1), uint8(0x31), int64(9), []byte{opEncode, opDrop + slot1, opEncode, opRelease, opGC, opGC, opDrop, opDrop + slot1, opScribble, opEncode})
	f.Add(uint8(17), uint8(9), uint8(0), uint8(0x38), int64(10), []byte{opEncode, opDrop + slot1, opGC, opEncode + slot1, opRelease, opEncode, opDrop, opEncodeContext})
	f.Add(uint8(30), uint8(2), uint8(4), uint8(0x19), int64(11), []byte{opEncode + slot1, opRelease + slot1, opGC, opEncode, opDrop + slot1, opEncodeContext + slot1})
	f.Fuzz(func(t *testing.T, w, h, kind, flags uint8, seed int64, ops []byte) {
		if len(ops) > 24 {
			ops = ops[:24]
		}
		defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
		W, H := 1+int(w%40), 1+int(h%40)
		k := int(kind) % len(sourceImages(1, 1, 0))
		srcs := [2]image.Image{sourceImages(W, H, seed)[k], sourceImages(W, H, seed+1)[k]}
		var o *Options
		var err error
		if flags&1 != 0 {
			o, err = NewLosslessEncoderOptions(PresetDefault, int(flags>>4)%4) // levels 0-3, to keep it fast
		} else {
			o, err = NewLossyEncoderOptions(PresetDefault, float32(flags>>4)*6)
		}
		if err != nil {
			t.Fatal(err)
		}
		o.ThreadLevel = flags&2 != 0
		if flags&4 != 0 {
			o.Exact = 1
		}
		opts := [2]*Options{o, o}
		if flags&8 != 0 {
			for i := range opts {
				om := *o
				om.Metadata = &utils.Metadata{EXIF: []byte{byte(i), byte(seed)}, XMP: []byte{byte(seed >> 8)}}
				opts[i] = &om
			}
		}

		var want [2][]byte
		for i := range want {
			if want[i], err = encodeOnce(srcs[i], opts[i]); err != nil {
				t.Fatalf("reference encode: %v", err)
			}
		}

		// handedBack counts the snapshots that Release must have handed
		// back to the pools; snapshotsReleased counts those that were.
		start := snapshotsReleased.Load()
		handedBack := 0
		var (
			enc      [2]*Encoder
			snap     [2]bool // the Encoder holds a pooled snapshot
			released [2]bool
		)
		renew := func(i int) {
			e, err := NewEncoder(srcs[i], opts[i])
			if err != nil {
				t.Fatalf("NewEncoder: %v", err)
			}
			enc[i], snap[i], released[i] = e, e.snap != nil, false
		}
		release := func(i int) {
			before := snapshotsReleased.Load()
			enc[i].Release()
			if snap[i] && !released[i] {
				if snapshotsReleased.Load() == before {
					t.Fatalf("slot %d: Release did not hand the snapshot back at once", i)
				}
				handedBack++
			}
			released[i] = true
		}
		check := func(i int, op string, got []byte, err error) {
			t.Helper()
			switch {
			case released[i] && !errors.Is(err, ErrReleased):
				t.Fatalf("slot %d: %s after Release: %v, want ErrReleased", i, op, err)
			case !released[i] && err != nil:
				t.Fatalf("slot %d: %s: %v", i, op, err)
			case !released[i] && !bytes.Equal(got, want[i]):
				t.Fatalf("slot %d: %s: %d bytes differ from a fresh Encoder's %d", i, op, len(got), len(want[i]))
			}
		}
		renew(0)
		renew(1)
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		var held [][]byte
		for _, op := range ops {
			i := int(op/lifecycleOps) % 2
			switch op % lifecycleOps {
			case opEncode:
				var buf bytes.Buffer
				err := enc[i].Encode(&buf)
				check(i, "Encode", buf.Bytes(), err)
			case opEncodeContext:
				var buf bytes.Buffer
				err := enc[i].EncodeContext(context.Background(), &buf)
				check(i, "EncodeContext", buf.Bytes(), err)
			case opEncodeCanceled:
				var buf bytes.Buffer
				if err := enc[i].EncodeContext(canceled, &buf); !errors.Is(err, context.Canceled) || buf.Len() != 0 {
					t.Fatalf("slot %d: EncodeContext with a canceled context: %v, %d bytes written; want context.Canceled and none", i, err, buf.Len())
				}
			case opRelease:
				release(i)
			case opGC:
				runtime.GC()
				time.Sleep(100 * time.Microsecond) // let the finalizers run
			case opDrop:
				// The dropped Encoder is garbage now; its snapshot, unless
				// Release handed it back, must never reach the pools.
				renew(i)
			case opGOMAXPROCS:
				runtime.GOMAXPROCS(1 + int(op/lifecycleOps/2)%8)
			case opScribble:
				// Buffers of the snapshots' size taken from the pools and
				// never handed back: one that a live Encoder still uses
				// would change its next encode. The alpha planes of
				// *image.NYCbCrA snapshots come from planePool.
				for range 4 {
					for _, p := range [][]byte{pixPool.Get(4 * W * H), planePool.Get(W * H)} {
						for j := range p {
							p[j] = 0xa5
						}
						held = append(held, p)
					}
				}
			}
		}
		release(0)
		release(1)
		runtime.KeepAlive(held)

		// Exactly the released snapshots went back, each once, and none of
		// the dropped Encoders' snapshots, even after collections.
		runtime.GC()
		runtime.GC()
		time.Sleep(time.Millisecond)
		if got := snapshotsReleased.Load() - start; got != int64(handedBack) {
			t.Fatalf("%d snapshots went back to the pools, want %d (the released ones, once each)", got, handedBack)
		}
	})
}
