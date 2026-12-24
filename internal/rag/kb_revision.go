package rag

import (
	"context"
	"database/sql"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// A cached answer used to outlive the knowledge it came from: exact answers for 24 hours and
// similar-question answers for 48, so an owner who edited their knowledge base saw Vera repeat the
// old answer for up to two days (24 December 2026: a new Digitika part-time entry would have been
// hidden behind "I'm not seeing any part-time options"). The tenant's knowledge revision is now
// part of every answer and KB results key, so a created, changed, retired or newly embedded entry
// gives new keys within kbRevTTL. The old keys expire on their own TTL.

// kbRevTTL is how long one read of a tenant's knowledge revision is reused.
const kbRevTTL = time.Minute

// kbRevisions keeps each tenant's last read revision, so the database is asked at most once a
// minute per tenant.
type kbRevisions struct {
	mu    sync.Mutex
	byID  map[uuid.UUID]kbRevision
	now   func() time.Time
	read  func(ctx context.Context, tenantID uuid.UUID) (string, error)
	debug func(msg string, fields ...zap.Field)
}

type kbRevision struct {
	rev string
	at  time.Time
}

func newKBRevisions(db *sql.DB, logger *zap.Logger) *kbRevisions {
	r := &kbRevisions{byID: map[uuid.UUID]kbRevision{}, now: time.Now, debug: logger.Debug}
	if db != nil {
		r.read = func(ctx context.Context, tenantID uuid.UUID) (string, error) { return readKBRevision(ctx, db, tenantID) }
	}
	return r
}

// get returns the tenant's knowledge revision. With no database it is "0". A failed read keeps the
// last revision (or "0"), so a slow database never stops a chat; it is read again on the next call.
func (r *kbRevisions) get(ctx context.Context, tenantID uuid.UUID) string {
	if r == nil || r.read == nil {
		return "0"
	}
	r.mu.Lock()
	last, ok := r.byID[tenantID]
	r.mu.Unlock()
	if ok && r.now().Sub(last.at) < kbRevTTL {
		return last.rev
	}
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rev, err := r.read(rctx, tenantID)
	if err != nil {
		r.debug("knowledge revision not read; the last one is used", zap.String("tenant_id", tenantID.String()), zap.Error(err))
		if ok {
			return last.rev
		}
		return "0"
	}
	r.mu.Lock()
	r.byID[tenantID] = kbRevision{rev: rev, at: r.now()}
	r.mu.Unlock()
	return rev
}

// readKBRevision sums up what the tenant's chats can read: its own entries and the platform's.
// The count changes when an entry is added or removed, the embedded count when one becomes
// searchable, and the latest update when one is rewritten.
func readKBRevision(ctx context.Context, db *sql.DB, tenantID uuid.UUID) (string, error) {
	var total, embedded int64
	var latest sql.NullTime
	err := db.QueryRowContext(ctx, `
		SELECT count(*), count(*) FILTER (WHERE embedded), max(updated_at)
		FROM knowledge_base_entries
		WHERE scope = 'platform' OR tenant_id = $1`, tenantID).Scan(&total, &embedded, &latest)
	if err != nil {
		return "", err
	}
	return kbRevisionKey(total, embedded, latest), nil
}

// kbRevisionKey is the short form put in cache keys.
func kbRevisionKey(total, embedded int64, latest sql.NullTime) string {
	ms := int64(0)
	if latest.Valid {
		ms = latest.Time.UnixMilli()
	}
	return strconv.FormatInt(total, 36) + "." + strconv.FormatInt(embedded, 36) + "." + strconv.FormatInt(ms, 36)
}

// cacheAudience is the audience part of a cache key: who the answer is for and the knowledge
// revision it was written from.
func (p *Pipeline) cacheAudience(ctx context.Context, input ChatInput) string {
	return audienceOf(input) + "@" + p.kbRevs.get(ctx, input.TenantID)
}
