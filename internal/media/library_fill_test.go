package media

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLibraryFillLocalWaiterReadsTheFillersItem(t *testing.T) {
	g := &fillGate{}
	var have atomic.Bool
	has := func(context.Context) bool { return have.Load() }
	first := g.begin(context.Background(), LibrarySFX, "h1", time.Second, has)
	if first.Filled {
		t.Fatal("the first asker must fill the item")
	}
	var second *libraryFill
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		second = g.begin(context.Background(), LibrarySFX, "h1", 5*time.Second, has)
	}()
	time.Sleep(50 * time.Millisecond)
	have.Store(true) // the filler kept it in the library
	first.Done()
	wg.Wait()
	if !second.Filled {
		t.Fatal("the waiter must read the item the filler made")
	}
	second.Done()
	first.Done() // twice is safe
}

func TestLibraryFillWaiterGivesUpAndMakesIt(t *testing.T) {
	g := &fillGate{}
	has := func(context.Context) bool { return false }
	first := g.begin(context.Background(), LibraryVideo, "h2", time.Second, has)
	defer first.Done()
	start := time.Now()
	second := g.begin(context.Background(), LibraryVideo, "h2", 80*time.Millisecond, has)
	if second.Filled {
		t.Fatal("nothing was filled; the waiter must make it itself")
	}
	if time.Since(start) > time.Second {
		t.Fatal("the wait must stop at its bound")
	}
}

func TestLibraryFillPollsAnotherReplicaWithBackoff(t *testing.T) {
	var waits []time.Duration
	g := &fillGate{
		lock: func(context.Context, string, time.Duration) (func(), bool, error) { return nil, false, nil },
		sleep: func(_ context.Context, d time.Duration) bool {
			waits = append(waits, d)
			return true
		},
	}
	polls := 0
	has := func(context.Context) bool { polls++; return polls == 3 }
	f := g.begin(context.Background(), LibrarySFX, "h3", time.Hour, has)
	defer f.Done()
	if !f.Filled || len(waits) != 3 {
		t.Fatalf("filled=%v waits=%v; want the item after three polls", f.Filled, waits)
	}
	if waits[1] < libraryPollFirst*2 || waits[2] < waits[1] || waits[2] > libraryPollMax*6/5 {
		t.Fatalf("waits must double with jitter under the cap: %v", waits)
	}
}

func TestLibraryFillGivesUpOnAnotherReplicaAtTheBound(t *testing.T) {
	g := &fillGate{
		lock: func(context.Context, string, time.Duration) (func(), bool, error) { return nil, false, nil },
	}
	g.sleep = func(context.Context, time.Duration) bool { time.Sleep(time.Millisecond); return true }
	polls := 0
	f := g.begin(context.Background(), LibrarySFX, "h4", 30*time.Millisecond, func(context.Context) bool { polls++; return false })
	defer f.Done()
	if f.Filled {
		t.Fatal("never filled: the asker makes it itself")
	}
	if polls == 0 || polls > 100 {
		t.Fatalf("polls=%d; want a bounded number", polls)
	}
}

func TestLibraryFillLeaseOutageFillsAlone(t *testing.T) {
	released := false
	g := &fillGate{lock: func(context.Context, string, time.Duration) (func(), bool, error) {
		return nil, false, errors.New("redis down")
	}}
	f := g.begin(context.Background(), LibrarySFX, "h5", time.Second, func(context.Context) bool { return false })
	if f.Filled {
		t.Fatal("an unreachable lease store must not block the fill")
	}
	f.Done()
	g2 := &fillGate{lock: func(context.Context, string, time.Duration) (func(), bool, error) {
		return func() { released = true }, true, nil
	}}
	f2 := g2.begin(context.Background(), LibrarySFX, "h6", time.Second, func(context.Context) bool { return false })
	f2.Done()
	if !released {
		t.Fatal("the filler must release its lease")
	}
}
