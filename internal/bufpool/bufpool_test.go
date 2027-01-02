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

package bufpool

import (
	"math"
	"math/bits"
	"math/rand"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fresh resets the global state for a test and restores it afterwards.
func fresh(t *testing.T, lim int64, idle time.Duration) {
	t.Helper()
	Trim()
	prevLimit := SetLimit(lim)
	prevIdle := SetMaxIdle(idle)
	t.Cleanup(func() {
		Trim()
		SetLimit(prevLimit)
		SetMaxIdle(prevIdle)
	})
}

func TestClassOf(t *testing.T) {
	prev := -1
	for n := 0; n < 1<<16; n++ {
		c := classOf(n)
		if c < prev || c >= numClasses {
			t.Fatalf("classOf(%d) = %d after %d", n, c, prev)
		}
		prev = c
	}
	// four classes per power of two
	for b := 3; b < bits.UintSize-2; b++ {
		lo := 1 << b
		for k := 0; k < 4; k++ {
			n := lo + k*(lo/4)
			if c := classOf(n); c != 4*b+k {
				t.Fatalf("classOf(%d) = %d, want %d", n, c, 4*b+k)
			}
			if c := classOf(n + lo/4 - 1); c != 4*b+k {
				t.Fatalf("classOf(%d) = %d, want %d", n+lo/4-1, c, 4*b+k)
			}
		}
	}
	if c := classOf(int(^uint(0) >> 1)); c >= numClasses {
		t.Fatalf("classOf(MaxInt) = %d", c)
	}
}

func TestGetPutReuse(t *testing.T) {
	fresh(t, DefaultLimit, time.Hour)
	var p Pool[uint32]
	if b := p.Get(0); b != nil {
		t.Fatal("Get(0) != nil")
	}
	p.Put(nil) // no-op

	b := p.Get(1000)
	if len(b) != 1000 || cap(b) != 1000 {
		t.Fatalf("fresh buffer: len %d cap %d, want exact size", len(b), cap(b))
	}
	b[0] = 42
	p.Put(b)
	if r := Retained(); r != 4000 {
		t.Fatalf("Retained = %d, want 4000", r)
	}
	// Same class, too large for the pooled buffer: a fresh one.
	if c := p.Get(1010); &c[0] == &b[0] {
		t.Fatal("buffer too small was returned")
	}
	// Same class, smaller: reused, contents kept.
	c := p.Get(990)
	if &c[0] != &b[0] || len(c) != 990 || c[0] != 42 {
		t.Fatal("pooled buffer not reused")
	}
	if r := Retained(); r != 0 {
		t.Fatalf("Retained after Get = %d", r)
	}
	// A buffer of the next class serves the request.
	big := make([]uint32, 1100)
	p.Put(big)
	if d := p.Get(1010); &d[0] != &big[0] {
		t.Fatal("next class not used")
	}
	// Two classes up is too wasteful.
	huge := make([]uint32, 1500)
	p.Put(huge)
	if d := p.Get(1010); &d[0] == &huge[0] {
		t.Fatal("buffer two classes up was used")
	}
	// LIFO within a class.
	x, y := make([]uint32, 2000), make([]uint32, 2000)
	p.Put(x)
	p.Put(y)
	if d := p.Get(2000); &d[0] != &y[0] {
		t.Fatal("not LIFO")
	}
}

func TestBudget(t *testing.T) {
	fresh(t, 1<<20, time.Hour) // 1 MiB
	var p Pool[byte]
	p.Put(make([]byte, 1<<20+1))
	if Retained() != 0 {
		t.Fatal("buffer above the budget retained")
	}
	// A single buffer may take the whole budget.
	whole := make([]byte, 1<<20)
	p.Put(whole)
	if Retained() != 1<<20 {
		t.Fatal("buffer of the size of the budget not retained")
	}
	if b := p.Get(1 << 20); &b[0] != &whole[0] {
		t.Fatal("buffer of the size of the budget not reused")
	}
	for i := 0; i < 10; i++ {
		p.Put(make([]byte, 100<<10))
	}
	if r := Retained(); r != 1000<<10 {
		t.Fatalf("Retained = %d", r)
	}
	p.Put(make([]byte, 100<<10)) // over budget: dropped
	if r := Retained(); r != 1000<<10 {
		t.Fatalf("Retained over budget = %d", r)
	}
	var q Pool[uint64] // the budget is shared by all pools
	q.Put(make([]uint64, 3<<10))
	if r := Retained(); r != 1000<<10+24<<10 {
		t.Fatalf("Retained with two pools = %d", r)
	}
	// Lowering the limit empties the pools.
	SetLimit(1 << 10)
	if r := Retained(); r != 0 {
		t.Fatalf("Retained after SetLimit = %d", r)
	}
	SetLimit(0) // disabled
	p.Put(make([]byte, 10))
	if r := Retained(); r != 0 {
		t.Fatalf("Retained with pooling disabled = %d", r)
	}
}

func TestTrimIdle(t *testing.T) {
	fresh(t, DefaultLimit, time.Hour)
	var p Pool[byte]
	old := make([]byte, 100)
	p.Put(old)
	// Sleep on both sides of the cutoff: trim keeps a buffer put at the
	// cutoff itself, which a coarse clock could otherwise produce.
	time.Sleep(time.Millisecond)
	cut := now()
	time.Sleep(time.Millisecond)
	young := make([]byte, 100)
	p.Put(young)
	trimAll(cut)
	if r := Retained(); r != 100 {
		t.Fatalf("Retained = %d, want 100", r)
	}
	if b := p.Get(100); &b[0] != &young[0] {
		t.Fatal("the young buffer was dropped")
	}
	if b := p.Get(100); &b[0] == &old[0] {
		t.Fatal("the idle buffer was kept")
	}
}

// TestTrimOnGC checks that garbage collections drop idle buffers without
// any further call.
func TestTrimOnGC(t *testing.T) {
	fresh(t, DefaultLimit, time.Hour)
	var p Pool[byte]
	for i := 0; i < 10; i++ {
		p.Put(make([]byte, 1<<20))
	}
	if Retained() != 10<<20 {
		t.Fatal("not retained")
	}
	SetMaxIdle(0)
	deadline := time.Now().Add(10 * time.Second)
	for Retained() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("still %d bytes retained after GCs", Retained())
		}
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
	// still armed for the following cycles
	p.Put(make([]byte, 1<<20))
	for Retained() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("GC hook not re-armed")
		}
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
}

func TestConcurrent(t *testing.T) {
	fresh(t, 4<<20, time.Hour)
	var p8 Pool[byte]
	var p16 Pool[int16]
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(g)))
			var held [][]byte
			for i := 0; i < 2000; i++ {
				n := 1 + rng.Intn(64<<10)
				b := p8.Get(n)
				if len(b) != n {
					t.Errorf("len %d, want %d", len(b), n)
					return
				}
				for k := range b {
					b[k] = byte(g)
				}
				held = append(held, b)
				if len(held) > 4 {
					for _, h := range held[:2] {
						for _, v := range h {
							if v != byte(g) {
								t.Error("buffer shared between goroutines")
								return
							}
						}
						p8.Put(h)
					}
					held = held[2:]
				}
				s := p16.Get(1 + rng.Intn(1000))
				p16.Put(s)
				if i%500 == 0 {
					trimAll(now())
				}
			}
			for _, h := range held {
				p8.Put(h)
			}
		}()
	}
	wg.Wait()
	if r := Retained(); r < 0 || r > 4<<20 {
		t.Fatalf("Retained = %d out of [0, limit]", r)
	}
	Trim()
	if r := Retained(); r != 0 {
		t.Fatalf("Retained after Trim = %d (accounting drift)", r)
	}
}

type obj struct {
	size int
	buf  []byte
}

func TestList(t *testing.T) {
	fresh(t, 1<<20, time.Hour)
	var l List[*obj]
	if _, ok := l.Get(nil); ok {
		t.Fatal("Get on an empty list")
	}
	a, b, c := &obj{size: 1}, &obj{size: 2}, &obj{size: 1}
	for _, o := range []*obj{a, b, c} {
		if !l.Put(o, 100<<10) {
			t.Fatal("Put within the budget refused")
		}
	}
	if r := Retained(); r != 300<<10 || l.Len() != 3 {
		t.Fatalf("Retained = %d, Len = %d", r, l.Len())
	}
	// The most recent object that fits.
	if o, ok := l.Get(func(o *obj) bool { return o.size == 2 }); !ok || o != b {
		t.Fatal("fit not honored")
	}
	if o, ok := l.Get(nil); !ok || o != c {
		t.Fatal("not LIFO")
	}
	if _, ok := l.Get(func(o *obj) bool { return o.size == 3 }); ok {
		t.Fatal("object that does not fit returned")
	}
	if r := Retained(); r != 100<<10 {
		t.Fatalf("Retained after Gets = %d", r)
	}
	// Lists and pools share the budget; one object may take all of it.
	var p Pool[byte]
	p.Put(make([]byte, 924<<10)) // with a: the whole budget
	if l.Put(&obj{}, 1) {
		t.Fatal("Put over the budget kept")
	}
	Trim()
	if r := Retained(); r != 0 || l.Len() != 0 {
		t.Fatalf("Retained after Trim = %d, Len = %d", r, l.Len())
	}
	if !l.Put(&obj{}, 1<<20) || l.Put(&obj{}, 1) {
		t.Fatal("an object of the size of the budget must fill it")
	}
	// Idle trimming.
	Trim()
	old := &obj{}
	l.Put(old, 10)
	time.Sleep(time.Millisecond)
	cut := now()
	time.Sleep(time.Millisecond)
	young := &obj{}
	l.Put(young, 20)
	trimAll(cut)
	if r := Retained(); r != 20 || l.Len() != 1 {
		t.Fatalf("Retained = %d, Len = %d after the idle trim", r, l.Len())
	}
	if o, _ := l.Get(nil); o != young {
		t.Fatal("young object dropped")
	}
}

// TestListTrimOnGC checks that garbage collections drop idle list objects.
func TestListTrimOnGC(t *testing.T) {
	fresh(t, DefaultLimit, time.Hour)
	var l List[*obj]
	l.Put(&obj{buf: make([]byte, 1<<20)}, 1<<20)
	SetMaxIdle(0)
	deadline := time.Now().Add(10 * time.Second)
	for Retained() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("still %d bytes retained after GCs", Retained())
		}
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
	SetMaxIdle(time.Hour)
	// A recent object survives the collections.
	o := &obj{}
	l.Put(o, 1)
	runtime.GC()
	runtime.GC()
	time.Sleep(10 * time.Millisecond)
	if g, ok := l.Get(nil); !ok || g != o {
		t.Fatal("recent object dropped")
	}
}

// holdGCHook keeps the GC hook (onGC) from running until the test ends. A
// finalizer of its own blocks the goroutine that runs the finalizers: a
// single goroutine runs all the finalizers of a program, one after the
// other (runtime.SetFinalizer), so once that finalizer has started, no run
// of onGC is in progress, and none starts until the test ends. The
// collections go on; the run of onGC they make due waits, with the other
// finalizers of the test binary. When the test ends, holdGCHook checks
// that onGC did not run (GCTrims).
func holdGCHook(t *testing.T) {
	t.Helper()
	held, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) }) // also if the finalizer runs late
	runtime.SetFinalizer(new(gcSentinel), func(*gcSentinel) {
		close(held)
		<-release
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		runtime.GC()
		select {
		case <-held:
			runs := GCTrims()
			t.Cleanup(func() { // before the release
				if n := GCTrims() - runs; n != 0 {
					t.Errorf("the GC hook ran %d times while held", n)
				}
			})
			return
		case <-time.After(time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("no finalizer ran in 10 s")
		}
	}
}

// TestMemoryLimit checks that the default budget follows the Go memory
// limit (an eighth of it, when lower than DefaultLimit), read again by Put
// after limitRefresh, and that an explicit limit does not.
//
// The GC hook reads the memory limit again too (TestMemoryLimitOnGC), so
// the test holds it. Before, the test failed in about 0.5% of its runs:
// the hook had made the refresh just before the Put that follows the
// 32 MiB limit, and stored the new budget but not yet trimmed, so the Put
// found the 6 MiB still counted and dropped its byte (as a Put may during
// a lowering). The collection that the test now runs before that Put has
// the hook make the refresh in nearly every run, unless the hook is held.
func TestMemoryLimit(t *testing.T) {
	fresh(t, -1, time.Hour)
	prevML := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(prevML)
	holdGCHook(t)
	if prevML == math.MaxInt64 && Limit() != DefaultLimit {
		t.Fatalf("Limit = %d without a memory limit, want %d", Limit(), int64(DefaultLimit))
	}
	debug.SetMemoryLimit(64 << 20)
	SetLimit(-1) // recomputed at once
	if Limit() != 8<<20 {
		t.Fatalf("Limit = %d with a 64 MiB memory limit, want 8 MiB", Limit())
	}
	var p Pool[byte]
	p.Put(make([]byte, 6<<20))
	if Retained() != 6<<20 {
		t.Fatal("buffer within the budget not kept")
	}
	// A lower memory limit is followed after limitRefresh: the pools are
	// emptied when they hold more than the new budget.
	debug.SetMemoryLimit(32 << 20)
	if Limit() != 8<<20 {
		t.Fatal("memory limit read again before limitRefresh")
	}
	limitAt.Store(now() - limitRefresh)
	runtime.GC()
	time.Sleep(time.Millisecond) // time for the hook to run, were it not held
	at := now()
	p.Put(make([]byte, 1))
	if l, r, by := Limit(), Retained(), limitAt.Load(); l != 4<<20 || r != 1 || by < at {
		t.Fatalf("after the refresh: Limit = %d, Retained = %d, made by the Put: %v", l, r, by >= at)
	}
	// A high memory limit does not raise the budget above DefaultLimit.
	debug.SetMemoryLimit(1 << 40)
	SetLimit(-1)
	if Limit() != DefaultLimit {
		t.Fatalf("Limit = %d with a 1 TiB memory limit", Limit())
	}
	// An explicit limit ignores the memory limit, and SetLimit returns the
	// setting so that it can be restored.
	debug.SetMemoryLimit(64 << 20)
	if prev := SetLimit(100 << 20); prev != -1 {
		t.Fatalf("SetLimit returned %d for the default, want -1", prev)
	}
	limitAt.Store(now() - limitRefresh)
	p.Put(make([]byte, 1))
	if Limit() != 100<<20 {
		t.Fatalf("explicit Limit changed to %d", Limit())
	}
	SetLimit(SetLimit(5))
	if Limit() != 100<<20 {
		t.Fatal("SetLimit(SetLimit(n)) did not restore the explicit limit")
	}
	SetLimit(-1)
	if Limit() != 8<<20 {
		t.Fatalf("default not restored: Limit = %d", Limit())
	}
}

// TestMemoryLimitOnGC checks that garbage collections, too, have the
// default budget follow a lower Go memory limit after limitRefresh, and
// empty the pools when they hold more than the new budget, without any
// further call.
func TestMemoryLimitOnGC(t *testing.T) {
	fresh(t, -1, time.Hour)
	prevML := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(prevML)
	debug.SetMemoryLimit(64 << 20)
	SetLimit(-1)
	var p Pool[byte]
	p.Put(make([]byte, 6<<20))
	if Limit() != 8<<20 || Retained() != 6<<20 {
		t.Fatalf("with a 64 MiB memory limit: Limit = %d, Retained = %d", Limit(), Retained())
	}
	debug.SetMemoryLimit(32 << 20)
	limitAt.Store(now() - limitRefresh)
	deadline := time.Now().Add(10 * time.Second)
	for Limit() != 4<<20 || Retained() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("after collections in 10 s: Limit = %d, Retained = %d", Limit(), Retained())
		}
		runtime.GC()
		time.Sleep(time.Millisecond)
	}
}

// The tests below cover a Put during which the budget is lowered. A Put
// first reserves the object's bytes under the budget it read (reserve),
// then adds the object with the lock of its pool or list held, where it
// checks the budget again. TestLoweredDuringPut runs a lowering between the
// two steps, or before or after the Put; TestLowerLimitDuringPuts and
// TestFirstPutDuringLowering let them race.

// lowSize is the size of the object put in TestLoweredDuringPut: within
// the budget before each lowering, above it after.
const lowSize = 6 << 20

// budgetChange is a way to lower the budget below lowSize from at least
// lowSize, and to raise it back.
type budgetChange struct {
	name                string
	setup, lower, raise func(t *testing.T)
}

func setLimitTo(n int64) func(*testing.T) {
	return func(t *testing.T) {
		t.Helper()
		SetLimit(n)
		if Limit() != n {
			t.Fatalf("Limit = %d after SetLimit(%d)", Limit(), n)
		}
	}
}

// memoryLimitTo sets the Go memory limit to n and has the default budget
// follow it at once, as the next Put or garbage collection would after
// limitRefresh. The test must hold the GC hook (holdGCHook): a refresh
// that the hook makes trims after it has released limitMu, and nothing
// waits for the hook, so the test could check the bytes retained before
// that trim. memoryLimitTo checks that its own call made the refresh. A
// collection, and 1 ms, come before that call: the hook, were it not
// held, would make the refresh first in nearly every call.
func memoryLimitTo(n int64) func(*testing.T) {
	return func(t *testing.T) {
		t.Helper()
		debug.SetMemoryLimit(n)
		limitAt.Store(now() - limitRefresh)
		runtime.GC()
		time.Sleep(time.Millisecond) // time for the hook to run, were it not held
		at := now()
		refreshLimit(at)
		if l, by := Limit(), limitAt.Load(); l != n/memLimitShare || by != at {
			t.Fatalf("Limit = %d with a memory limit of %d, refresh made by this call: %v", l, n, by == at)
		}
	}
}

func budgetChanges() []budgetChange {
	explicit := func(t *testing.T) { fresh(t, DefaultLimit, time.Hour) }
	// The default budget, an eighth of a memory limit of 64 MiB (8 MiB),
	// then of 32 MiB (4 MiB).
	byDefault := func(t *testing.T) {
		fresh(t, -1, time.Hour)
		holdGCHook(t) // see memoryLimitTo
		prev := debug.SetMemoryLimit(-1)
		t.Cleanup(func() { debug.SetMemoryLimit(prev) }) // before fresh's and the release
		memoryLimitTo(64 << 20)(t)
	}
	return []budgetChange{
		{"SetLimit(0)", explicit, setLimitTo(0), setLimitTo(DefaultLimit)},
		{"SetLimit(1MiB)", explicit, setLimitTo(1 << 20), setLimitTo(DefaultLimit)},
		{"memory limit", byDefault, memoryLimitTo(32 << 20), memoryLimitTo(64 << 20)},
	}
}

// reserved runs put, a call to Put, with step run between the reservation
// and the check under the lock (if the reservation is made: it reports
// whether step ran).
func reserved(step, put func()) (ran bool) {
	testHookReserved = func() {
		testHookReserved = nil
		ran = true
		step()
	}
	defer func() { testHookReserved = nil }()
	put()
	return ran
}

// registered reports whether trimAll trims t.
func registered(t trimmer) bool {
	registry.Lock()
	defer registry.Unlock()
	return slices.Contains(registry.pools, t)
}

// TestLoweredDuringPut lowers the budget during, after and before Puts to
// new pools and lists. When the lowering (with its trim) comes between the
// reservation and the add, the Put must drop the object and undo the
// reservation exactly: before the check under the lock, it kept its object
// above the new budget until the next trim. When the Put comes first, the
// lowering's trim must find the object, so the Put must have registered
// its pool; and it must do so before the check, even if the check fails
// (registered after the add, an object could escape a trim that ran in
// between, see TestFirstPutDuringLowering). A lowering undone before the
// add must not make the Put drop the object.
//
// The memory-limit subtests hold the GC hook (see memoryLimitTo). Before,
// they failed now and then under load, "lowered after the Put: Retained =
// 6291456": the hook had made the refresh, and the check came before its
// trim.
func TestLoweredDuringPut(t *testing.T) {
	big := make([]byte, lowSize)
	for _, c := range budgetChanges() {
		t.Run(c.name+"/pool", func(t *testing.T) {
			forgetNewPools(t)
			c.setup(t)
			kept := func(p *Pool[byte]) bool { return &p.Get(lowSize)[0] == &big[0] }

			var p Pool[byte]
			if !reserved(func() { c.lower(t) }, func() { p.Put(big) }) {
				t.Fatal("Put refused an object within the budget")
			}
			if r := Retained(); r != 0 {
				t.Fatalf("lowered during the Put: Retained = %d, Limit = %d", r, Limit())
			}
			if !registered(&p) {
				t.Fatal("the pool was not registered by a Put that dropped its object")
			}
			if kept(&p) {
				t.Fatal("lowered during the Put: the object was kept")
			}

			c.raise(t)
			var q Pool[byte]
			q.Put(big)
			if r := Retained(); r != lowSize {
				t.Fatalf("Retained = %d after a Put within the budget", r)
			}
			c.lower(t)
			if r := Retained(); r != 0 || kept(&q) {
				t.Fatalf("lowered after the Put: Retained = %d, Limit = %d", r, Limit())
			}

			c.raise(t)
			var u Pool[byte]
			reserved(func() { c.lower(t); c.raise(t) }, func() { u.Put(big) })
			if r := Retained(); r != lowSize || !kept(&u) {
				t.Fatalf("lowered and raised during the Put: Retained = %d, Limit = %d", r, Limit())
			}

			c.lower(t)
			var w Pool[byte]
			w.Put(big)
			if r := Retained(); r != 0 || kept(&w) {
				t.Fatalf("lowered before the Put: Retained = %d, Limit = %d", r, Limit())
			}
		})
		t.Run(c.name+"/list", func(t *testing.T) {
			forgetNewPools(t)
			c.setup(t)
			o := new(obj)

			var l List[*obj]
			ok := true
			if !reserved(func() { c.lower(t) }, func() { ok = l.Put(o, lowSize) }) {
				t.Fatal("Put refused an object within the budget")
			}
			if ok {
				t.Fatal("lowered during the Put: Put reported the object kept")
			}
			if r, n := Retained(), l.Len(); r != 0 || n != 0 {
				t.Fatalf("lowered during the Put: Retained = %d, Len = %d, Limit = %d", r, n, Limit())
			}
			if !registered(&l) {
				t.Fatal("the list was not registered by a Put that dropped its object")
			}

			c.raise(t)
			var m List[*obj]
			if !m.Put(o, lowSize) || Retained() != lowSize {
				t.Fatalf("Put within the budget: Retained = %d", Retained())
			}
			c.lower(t)
			if r, n := Retained(), m.Len(); r != 0 || n != 0 {
				t.Fatalf("lowered after the Put: Retained = %d, Len = %d, Limit = %d", r, n, Limit())
			}

			c.raise(t)
			var u List[*obj]
			reserved(func() { c.lower(t); c.raise(t) }, func() { ok = u.Put(o, lowSize) })
			if !ok || Retained() != lowSize || u.Len() != 1 {
				t.Fatalf("lowered and raised during the Put: Retained = %d, Len = %d", Retained(), u.Len())
			}

			c.lower(t)
			var w List[*obj]
			if w.Put(o, lowSize) || Retained() != 0 || w.Len() != 0 {
				t.Fatalf("lowered before the Put: Retained = %d, Len = %d", Retained(), w.Len())
			}
		})
	}
}

// TestLowerLimitDuringPuts lowers the budget to 0 while goroutines put
// objects into a pool and a list: once the Puts have returned, nothing may
// be retained. Without the check under the lock, a Put that had read the old
// budget could add its object after the lowering had trimmed the pools:
// nearly every run of this test failed, in 5% to 98% of its rounds
// (depending on GOMAXPROCS and the race detector). The Puts return the same
// buffer and object again and again: nothing takes them back with Get, which
// would hide an object kept above the budget.
//
// The budget is lowered by SetLimit, and by the default budget following a
// Go memory limit of 0 (refreshLimit). Each must store the new budget
// before it reads the bytes retained and trims: refreshLimit trimming
// first failed the second subtest in every run, and TestLoweredDuringPut,
// whose lowering runs whole before the check, does not see the order.
//
// The second subtest holds the GC hook. Under load, the hook sometimes made
// the refresh before the test did, and the round checked the bytes
// retained before the hook's trim, which comes after it releases limitMu:
// the subtest failed in about 0.5% of its runs, in 1 round of 300. Once
// the hook's trim had run, nothing was retained.
func TestLowerLimitDuringPuts(t *testing.T) {
	t.Run("SetLimit", func(t *testing.T) {
		forgetNewPools(t)
		fresh(t, DefaultLimit, time.Hour)
		lowerDuringPuts(t, func() { SetLimit(DefaultLimit) }, func() { SetLimit(0) })
	})
	t.Run("memory limit", func(t *testing.T) {
		forgetNewPools(t)
		fresh(t, -1, time.Hour)
		holdGCHook(t)
		prev := debug.SetMemoryLimit(math.MaxInt64)
		t.Cleanup(func() { debug.SetMemoryLimit(prev) }) // before fresh's and the release
		lowerDuringPuts(t, func() { SetLimit(-1) }, func() {
			debug.SetMemoryLimit(0)
			limitAt.Store(now() - limitRefresh)
			refreshLimit(now())
			// Restore the memory limit (at 0 the collector runs nonstop),
			// but keep the budget at 0 until the next round. Taking
			// limitMu waits for the refresh if a Put made it instead (the
			// Put trims before it returns), and limitAt an hour ahead
			// stops the next ones.
			limitMu.Lock()
			debug.SetMemoryLimit(math.MaxInt64)
			limitAt.Store(now() + int64(time.Hour))
			limitMu.Unlock()
		})
	})
}

// lowerDuringPuts runs the rounds of TestLowerLimitDuringPuts: reset sets
// the budget to DefaultLimit, lower lowers it to 0 while the Puts run.
// lower must not stop the test: the goroutines would go on putting, and
// their reservations would make the next test fail.
func lowerDuringPuts(t *testing.T, reset, lower func()) {
	rounds := 300
	if testing.Short() {
		rounds = 100
	}
	var (
		p   Pool[byte]
		l   List[*obj]
		buf = make([]byte, 1<<10)
		o   = new(obj)
	)
	over := 0
	for range rounds {
		reset()
		if lim := Limit(); lim != DefaultLimit {
			t.Fatalf("Limit = %d at the start of a round, want %d", lim, DefaultLimit)
		}
		var (
			puts atomic.Int64
			stop atomic.Bool
			wg   sync.WaitGroup
		)
		for g := range 8 {
			// Bounded, so that the round also ends on one thread without
			// preemption (js/wasm).
			wg.Go(func() {
				for i := 0; i < 2000 && !stop.Load(); i++ {
					if g%2 == 0 {
						p.Put(buf)
					} else {
						l.Put(o, int64(len(buf)))
					}
					puts.Add(1)
				}
			})
		}
		for puts.Load() < 64 {
			runtime.Gosched()
		}
		lower()
		stop.Store(true)
		wg.Wait()
		if lim := Limit(); lim != 0 {
			t.Fatalf("Limit = %d once the Puts returned, want 0", lim)
		}
		if Retained() != 0 {
			over++
		}
		Trim()
		if r := Retained(); r != 0 {
			t.Fatalf("Retained = %d after Trim (accounting drift)", r)
		}
	}
	if over > 0 {
		t.Fatalf("bytes retained above a budget lowered to 0 during Puts, in %d of %d rounds", over, rounds)
	}
}

// forgetNewPools removes the pools and lists that the test registers from
// the registry once it ends, for the tests that make new ones on every run
// or round. Otherwise every later Trim and garbage collection goes through
// all of them (and a Pool through its 256 size classes): with the 1000
// lists of each run of TestFirstPutDuringLowering, a run took 8 s instead
// of 0.05 s by the 25th under the race detector, and the other tests slowed
// down too. Call it before fresh, so that fresh's Trim has emptied them by
// then. The registry gets a new array, since trimAll may still be going
// through the old one.
func forgetNewPools(t *testing.T) {
	registry.Lock()
	n := len(registry.pools)
	registry.Unlock()
	t.Cleanup(func() {
		registry.Lock()
		registry.pools = slices.Clone(registry.pools[:n])
		registry.Unlock()
	})
}

// TestFirstPutDuringLowering lowers the budget to 0 while goroutines make
// the first Puts to a new list. The first Put registers the list for
// trimming: registered after the Put had released its lock, a list could
// hold an object that the lowering's trim, run in between, did not see.
// This test caught that in half of its runs or more, but rarely under the
// race detector.
func TestFirstPutDuringLowering(t *testing.T) {
	workers := min(4, runtime.GOMAXPROCS(0)-1) // the goroutines spin
	if workers < 1 {
		t.Skip("needs two threads")
	}
	forgetNewPools(t)
	fresh(t, DefaultLimit, time.Hour)
	rounds := 1000
	if testing.Short() {
		rounds = 300
	}
	o := new(obj)
	over := 0
	for range rounds {
		SetLimit(DefaultLimit)
		var (
			l     List[*obj] // a new list each round
			ready atomic.Int32
			start atomic.Bool
			wg    sync.WaitGroup
		)
		for range workers {
			wg.Go(func() {
				ready.Add(1)
				for !start.Load() {
				}
				l.Put(o, 1)
			})
		}
		for ready.Load() < int32(workers) {
			runtime.Gosched()
		}
		start.Store(true)
		SetLimit(0)
		wg.Wait()
		if Retained() != 0 {
			over++
		}
		Trim()
	}
	if over > 0 {
		t.Fatalf("bytes retained above a budget lowered to 0 during the first Puts to a list, in %d of %d rounds", over, rounds)
	}
}

func BenchmarkGetPut(b *testing.B) {
	Trim()
	var p Pool[byte]
	for b.Loop() {
		p.Put(p.Get(1 << 20))
	}
}

func TestDefaultLimitByWordSize(t *testing.T) {
	want := int64(256 << 20)
	if strconv.IntSize == 32 {
		want = 64 << 20
	}
	if DefaultLimit != want {
		t.Fatalf("DefaultLimit = %d, want %d on %d-bit", int64(DefaultLimit), want, strconv.IntSize)
	}
}

// smallSink keeps the objects of TestTrimAfterGOMAXPROCSDecrease on the heap.
var smallSink atomic.Pointer[*byte]

// TestTrimAfterGOMAXPROCSDecrease checks that the trimming after garbage
// collections keeps running when GOMAXPROCS decreases in the middle of a
// sweep. The runtime queues the cleanups of runtime.AddCleanup in per-P
// blocks, and a decrease strands the blocks of the destroyed Ps until
// GOMAXPROCS grows back (Go 1.27): a hook armed with AddCleanup stopped for
// good in about one round in five here.
func TestTrimAfterGOMAXPROCSDecrease(t *testing.T) {
	if runtime.GOARCH == "wasm" {
		// The allocating goroutines below never block, and wasm, on one
		// thread without preemption, would never run the test again.
		t.Skip("wasm runs on one thread without preemption")
	}
	fresh(t, DefaultLimit, 0)
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))
	defer debug.SetGCPercent(debug.SetGCPercent(10)) // a sweep is usually in progress
	rounds := 60
	if testing.Short() {
		rounds = 20
	}
	var p Pool[byte]
	for round := range rounds {
		runtime.GOMAXPROCS(8)
		var stop atomic.Bool
		var wg sync.WaitGroup
		for range 8 {
			// Objects of the size class of gcSentinel, so that every P
			// sweeps spans of that class.
			wg.Go(func() {
				for !stop.Load() {
					for i := range 256 {
						b := new(*byte)
						if i == 0 {
							smallSink.Store(b)
						}
					}
				}
			})
		}
		time.Sleep(time.Duration(round%5) * 300 * time.Microsecond)
		runtime.GOMAXPROCS(1)
		stop.Store(true)
		wg.Wait()
		p.Put(make([]byte, 1<<10))
		deadline := time.Now().Add(5 * time.Second)
		for Retained() != 0 {
			if time.Now().After(deadline) {
				t.Fatalf("round %d: the collections no longer trim after GOMAXPROCS went from 8 to 1", round)
			}
			runtime.GC()
			time.Sleep(time.Millisecond)
		}
	}
}

// TestPoison checks SetPoisonForTest: Get fills the buffers it returns,
// new and reused, of integers, floating-point numbers and arrays of them
// with 0xAA bytes, and leaves those of other types alone; off, a new
// buffer is zero and a reused one keeps its contents.
func TestPoison(t *testing.T) {
	fresh(t, 1<<20, time.Hour)
	defer SetPoisonForTest(SetPoisonForTest(true))
	var bytesPool Pool[byte]
	var u32 Pool[uint32]
	var f64 Pool[float64]
	var arr Pool[[3]int16]
	var bools Pool[bool]
	type pair struct{ a, b int32 }
	var structs Pool[pair]
	all := func(p []byte, v byte) bool {
		for _, c := range p {
			if c != v {
				return false
			}
		}
		return true
	}
	for round := range 2 { // new, then reused
		b := bytesPool.Get(100)
		if !all(b, 0xaa) {
			t.Errorf("round %d: []byte not poisoned", round)
		}
		w := u32.Get(9)
		if w[0] != 0xaaaaaaaa || w[8] != 0xaaaaaaaa {
			t.Errorf("round %d: []uint32 %x", round, w)
		}
		if f := f64.Get(2); math.Float64bits(f[1]) != 0xaaaaaaaaaaaaaaaa {
			t.Errorf("round %d: []float64 %v", round, f)
		}
		if a := arr.Get(4); a[3][2] != -0x5556 {
			t.Errorf("round %d: [][3]int16 %v", round, a)
		}
		bs := bools.Get(5)
		if slices.Contains(bs, true) {
			t.Errorf("round %d: []bool poisoned: %v", round, bs)
		}
		if s := structs.Get(3); s[2] != (pair{}) {
			t.Errorf("round %d: []pair poisoned: %v", round, s)
		}
		b[0] = 1
		bytesPool.Put(b)
		u32.Put(w)
	}
	if bytesPool.Get(0) != nil {
		t.Error("Get(0) with the poison")
	}
	SetPoisonForTest(false)
	b := bytesPool.Get(100)
	if b[0] != 1 || !all(b[1:], 0xaa) {
		t.Errorf("reused []byte without the poison: %v", b[:4])
	}
	if !all(bytesPool.Get(4000), 0) {
		t.Error("a new []byte without the poison is not zero")
	}
}
