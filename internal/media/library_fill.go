package media

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"
)

// Filling the platform library once (2026-12-06). Two scenes of one ad, or two ads at the same
// time, can ask for the same library item (the same whoosh, the same generic b-roll clip) while
// it is not there yet. Without a guard both miss and both pay the provider for the same file. The
// first asker fills it; the others wait a bounded time for the file to appear, then read it. When
// the wait runs out, or the filler failed, a waiter makes the item itself, so a slow or broken
// filler never stalls a render.
//
// Within one process the waiters share a channel per item. Across replicas the filler also takes
// a fleet lease (LibraryFillLock, Redis in production) and a waiter on another replica polls the
// library with exponential backoff and jitter, capped, until its wait ends.

// LibraryFillLock takes a fleet-wide lease on key for ttl. held is false when another process
// holds it; an error means the lease store cannot be reached (the caller then fills alone).
type LibraryFillLock func(ctx context.Context, key string, ttl time.Duration) (release func(), held bool, err error)

// Bounded waits for an item another asker is filling: a sound is made in seconds, a clip in
// minutes. Past the wait the waiter makes the item itself.
var (
	libraryFillWaitSound = 45 * time.Second
	libraryFillWaitVideo = 4 * time.Minute
)

// Polling a filler on another replica: first after libraryPollFirst, doubling to libraryPollMax,
// each with up to a fifth of jitter.
const (
	libraryPollFirst = 2 * time.Second
	libraryPollMax   = 20 * time.Second
)

// libraryFillWait is the wait for one library kind.
func libraryFillWait(kind string) time.Duration {
	if kind == LibraryVideo {
		return libraryFillWaitVideo
	}
	return libraryFillWaitSound
}

// libraryFills is the process's fill gate; SetLibraryFillLock adds the fleet lease.
var libraryFills = &fillGate{}

// SetLibraryFillLock sets the fleet-wide lease used while an item is filled. Call once at start;
// nil keeps the guard within this process.
func SetLibraryFillLock(lock LibraryFillLock) {
	libraryFills.mu.Lock()
	libraryFills.lock = lock
	libraryFills.mu.Unlock()
}

// fillGate lets one asker fill each library item.
type fillGate struct {
	mu    sync.Mutex
	local map[string]chan struct{}
	lock  LibraryFillLock
	sleep func(ctx context.Context, d time.Duration) bool // tests shorten it
}

// libraryFill is one asker's turn at an item.
type libraryFill struct {
	// Filled is true when another asker put the item in the library while this one waited: read
	// it from the library. False: make it (and keep it) as before.
	Filled bool
	done   func()
}

// Done ends the turn: the next asker for the item goes on. Safe to call more than once.
func (f *libraryFill) Done() {
	if f != nil && f.done != nil {
		f.done()
		f.done = nil
	}
}

// begin takes this asker's turn at the item kind/hash. has reports whether the library holds it
// now. The wait is bounded by wait and by ctx; it never fails.
func (g *fillGate) begin(ctx context.Context, kind, hash string, wait time.Duration, has func(ctx context.Context) bool) *libraryFill {
	key := kind + "/" + hash
	g.mu.Lock()
	if g.local == nil {
		g.local = map[string]chan struct{}{}
	}
	if ch, busy := g.local[key]; busy {
		g.mu.Unlock()
		// Another scene in this process is filling it: wait for it, then look.
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ch:
		case <-t.C:
		case <-ctx.Done():
		}
		return &libraryFill{Filled: ctx.Err() == nil && has(ctx)}
	}
	ch := make(chan struct{})
	g.local[key] = ch
	lock := g.lock
	g.mu.Unlock()
	var once sync.Once
	finish := func(release func()) func() {
		return func() {
			once.Do(func() {
				if release != nil {
					release()
				}
				g.mu.Lock()
				delete(g.local, key)
				g.mu.Unlock()
				close(ch)
			})
		}
	}
	if lock == nil {
		return &libraryFill{done: finish(nil)}
	}
	// The lease outlives the wait a little so a slow filler keeps it while others give up.
	release, held, err := lock(ctx, "marketflow:media-library-fill:"+key, wait+time.Minute)
	if err != nil || held {
		return &libraryFill{done: finish(release)}
	}
	// Another replica is filling it: poll the library until it appears or the wait ends.
	deadline := time.Now().Add(wait)
	delay := libraryPollFirst
	for time.Now().Before(deadline) {
		d := delay + time.Duration(rand.Int64N(int64(delay)/5+1))
		if left := time.Until(deadline); d > left {
			d = left
		}
		if !g.wait(ctx, d) {
			break
		}
		if has(ctx) {
			f := &libraryFill{Filled: true, done: finish(nil)}
			return f
		}
		delay = min(delay*2, libraryPollMax)
	}
	// Given up: this asker makes it, and this process's other askers wait for it.
	return &libraryFill{done: finish(nil)}
}

func (g *fillGate) wait(ctx context.Context, d time.Duration) bool {
	if g.sleep != nil {
		return g.sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
