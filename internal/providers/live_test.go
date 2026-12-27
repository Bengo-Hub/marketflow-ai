package providers

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLiveRetriesAFailedReadWithBackoff(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	reads, fail := 0, true
	l := NewLive(func() time.Time { return now }, func(_ context.Context, prev int) (int, error) {
		reads++
		if fail {
			return prev, errors.New("starting")
		}
		return prev + 1, nil
	})
	get := func(after time.Duration, want, wantReads int) {
		t.Helper()
		now = now.Add(after)
		if got := l.Get(context.Background()); got != want || reads != wantReads {
			t.Fatalf("value %d after %d reads, want %d after %d", got, reads, want, wantReads)
		}
	}
	get(0, 0, 1)
	get(RetryFirst-time.Second, 0, 1) // not due yet
	get(time.Second, 0, 2)            // 15s
	get(2*RetryFirst-time.Second, 0, 2)
	get(time.Second, 0, 3) // doubled to 30s
	for range 10 {         // never slower than a normal refresh
		now = now.Add(RefreshEvery)
		_ = l.Get(context.Background())
	}
	if reads != 13 {
		t.Fatalf("%d reads, want one per RefreshEvery at most backoff", reads)
	}
	fail = false
	get(RefreshEvery, 1, 14)
	get(RefreshEvery-time.Second, 1, 14)
	get(time.Second, 2, 15)
	fail = true
	get(RefreshEvery, 2, 16)
	get(RetryFirst, 2, 17) // a good read reset the backoff
}

// While one caller reads, the others use the value they have.
func TestLiveDoesNotStallOtherCallers(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	started, release := make(chan struct{}), make(chan struct{})
	first := true
	l := NewLive(func() time.Time { return now }, func(_ context.Context, prev string) (string, error) {
		if first {
			first = false
			return "old", nil
		}
		close(started)
		<-release
		return "new", nil
	})
	_ = l.Get(context.Background())
	now = now.Add(RefreshEvery)
	done := make(chan string)
	go func() { done <- l.Get(context.Background()) }()
	<-started
	if got := l.Get(context.Background()); got != "old" {
		t.Fatalf("got %q while another caller reads", got)
	}
	close(release)
	if got := <-done; got != "new" {
		t.Fatalf("the reading caller got %q", got)
	}
}
