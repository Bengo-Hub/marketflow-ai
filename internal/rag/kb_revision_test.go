package rag

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// A knowledge base change reaches the cache keys within kbRevTTL, the database is read at most once
// a minute per tenant, and a failed read keeps the last revision instead of stopping the chat.
func TestKBRevisionChangesTheCacheKeys(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	reads, rev, fail := 0, "a", false
	r := newKBRevisions(nil, zap.NewNop())
	r.now = func() time.Time { return now }
	r.read = func(context.Context, uuid.UUID) (string, error) {
		reads++
		if fail {
			return "", errors.New("database slow")
		}
		return rev, nil
	}
	p := &Pipeline{kbRevs: r}
	ctx, tenant := context.Background(), uuid.New()
	pub := ChatInput{TenantID: tenant, PublicMode: true}

	first := p.cacheAudience(ctx, pub)
	if first != "pub@a" || p.cacheAudience(ctx, ChatInput{TenantID: tenant}) != "prv@a" || reads != 1 {
		t.Fatalf("first %q, reads %d", first, reads)
	}
	rev = "b" // the owner edits an entry
	if got := p.cacheAudience(ctx, pub); got != first || reads != 1 {
		t.Fatalf("within the minute: %q after %d reads, want the same key and no read", got, reads)
	}
	now = now.Add(kbRevTTL)
	if got := p.cacheAudience(ctx, pub); got != "pub@b" || reads != 2 {
		t.Fatalf("after the minute: %q after %d reads, want pub@b", got, reads)
	}
	fail, now = true, now.Add(kbRevTTL)
	if got := p.cacheAudience(ctx, pub); got != "pub@b" {
		t.Fatalf("failed read: %q, want the last revision", got)
	}
	if got := p.cacheAudience(ctx, ChatInput{TenantID: uuid.New(), PublicMode: true}); got != "pub@0" {
		t.Fatalf("failed first read: %q, want pub@0", got)
	}
	if got := (&Pipeline{}).cacheAudience(ctx, pub); got != "pub@0" {
		t.Fatalf("no revisions: %q", got)
	}
}

// The revision moves when an entry is added, becomes searchable or is rewritten.
func TestKBRevisionKey(t *testing.T) {
	at := sql.NullTime{Time: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC), Valid: true}
	base := kbRevisionKey(10, 9, at)
	for name, other := range map[string]string{
		"added":    kbRevisionKey(11, 9, at),
		"embedded": kbRevisionKey(10, 10, at),
		"edited":   kbRevisionKey(10, 9, sql.NullTime{Time: at.Time.Add(time.Second), Valid: true}),
	} {
		if other == base {
			t.Errorf("%s: revision did not change (%s)", name, base)
		}
	}
	if kbRevisionKey(0, 0, sql.NullTime{}) != "0.0.0" {
		t.Errorf("empty: %s", kbRevisionKey(0, 0, sql.NullTime{}))
	}
}
