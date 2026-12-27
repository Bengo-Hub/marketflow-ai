package providers

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	// RefreshEvery is how long a value built from the platform settings is used before they are read
	// again, so a key changed on /platform/providers is picked up without a restart.
	RefreshEvery = 5 * time.Minute
	// RetryFirst is the wait after a read that failed; it doubles up to RefreshEvery.
	RetryFirst = 15 * time.Second
)

// ErrUnread means the platform settings could not be read: marketflow-api is down, starting or
// slow. Nothing is known about the provider then, which is not the same as a provider without a key.
var ErrUnread = errors.New("platform provider settings could not be read")

// Live is a value built from the platform settings (a model client, a search tool). It is read when
// first used and again every RefreshEvery. A read that fails keeps what load returns, normally the
// value in use, and is tried again within seconds.
//
// Do not read platform settings once at startup instead: after a node reboot marketflow-api can be
// a few seconds behind this service, and what was missing then stays missing until the next restart.
type Live[T any] struct {
	// load returns the new value, or the best one it can offer with an error when a read failed.
	load func(ctx context.Context, prev T) (T, error)
	now  func() time.Time

	mu         sync.Mutex
	val        T
	loaded     bool
	refreshing bool
	next       time.Time
	retry      time.Duration
}

// NewLive returns a value read through load. now is time.Now except in tests; nil means time.Now.
func NewLive[T any](now func() time.Time, load func(ctx context.Context, prev T) (T, error)) *Live[T] {
	if now == nil {
		now = time.Now
	}
	return &Live[T]{load: load, now: now}
}

// Get returns the value, reading the settings when they are due. One caller reads at a time and the
// others keep using the value they have, so a slow read never stalls them.
func (l *Live[T]) Get(ctx context.Context) T {
	l.mu.Lock()
	if l.now().Before(l.next) || (l.loaded && l.refreshing) {
		defer l.mu.Unlock()
		return l.val
	}
	l.refreshing = true
	prev := l.val
	l.mu.Unlock()

	next, err := l.load(ctx, prev)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.val, l.loaded, l.refreshing = next, true, false
	if err != nil {
		l.retry = min(max(2*l.retry, RetryFirst), RefreshEvery)
		l.next = l.now().Add(l.retry)
	} else {
		l.retry, l.next = 0, l.now().Add(RefreshEvery)
	}
	return next
}
