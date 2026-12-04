// Package costledger records what each tenant's AI use really costs the platform (owner,
// 2026-12-04, decisions log "Plans and credits review"): every model call's estimated cost and
// every media job's provider cost, per tenant, per UTC day and per kind of use, in Redis. A
// bounded background job sends each finished day to subscriptions-api as one usage event
// (metric ai_cost_usd, service marketflow, the kinds in metadata), so plans and credit prices
// can be checked against measured costs. The month-to-date cost of free turns also drives the
// free-use budget (chatallowance).
//
// Attribution uses a scope on the request context: the HTTP middleware installs an empty one,
// the handlers fill in the tenant and the kind once they know them, and the model router records
// every call against it. A call with no tenant (platform work, a job that records its own
// total) is not recorded here.
package costledger

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// Kinds of use. A kind ending in "_free" is free to the tenant and counts toward the free-use
// budget.
const (
	KindChatFree  = "chat_free" // a chat turn inside the free daily allowance
	KindChatPaid  = "chat_paid" // a chat turn paid with credits
	KindHelpFree  = "help_free" // a small AI help call inside the free allowance
	KindHelpPaid  = "help_paid" // a small AI help call paid with credits
	KindTeam      = "team"      // Marketing team work (credits)
	KindScript    = "script"    // a video ad script (fixed credits)
	KindMedia     = "media"     // a render, poster or storyboard job's provider cost
	KindOther     = "other"     // anything not tagged yet
	freeKindTail  = "_free"
	MetricAICost  = "ai_cost_usd"
	ServiceName   = "marketflow"
	keepFor       = 40 * 24 * time.Hour
	dayLayout     = "20060102"
	monthLayout   = "200601"
	maxPerFlush   = 500
	maxAttempts   = 8
	maxRunBackoff = 6 * time.Hour
)

// IsFree reports a kind that is free to the tenant.
func IsFree(kind string) bool { return strings.HasSuffix(kind, freeKindTail) }

type scope struct {
	mu     sync.Mutex
	tenant uuid.UUID
	kind   string
}

type scopeKey struct{}

// WithScope installs an empty scope (the HTTP middleware does this for every request).
func WithScope(ctx context.Context) context.Context {
	return context.WithValue(ctx, scopeKey{}, &scope{})
}

// With returns a context with its own scope for tenant and kind (background work).
func With(ctx context.Context, tenantID uuid.UUID, kind string) context.Context {
	return context.WithValue(ctx, scopeKey{}, &scope{tenant: tenantID, kind: kind})
}

// SetTenant names the tenant of the request's scope; nothing happens without a scope.
func SetTenant(ctx context.Context, tenantID uuid.UUID) {
	if s, ok := ctx.Value(scopeKey{}).(*scope); ok && tenantID != uuid.Nil {
		s.mu.Lock()
		s.tenant = tenantID
		s.mu.Unlock()
	}
}

// SetKind names the kind of use for the calls that follow on the request's scope.
func SetKind(ctx context.Context, kind string) {
	if s, ok := ctx.Value(scopeKey{}).(*scope); ok && kind != "" {
		s.mu.Lock()
		s.kind = kind
		s.mu.Unlock()
	}
}

// Of returns the scope's tenant and kind (KindOther when none was set).
func Of(ctx context.Context) (uuid.UUID, string) {
	s, ok := ctx.Value(scopeKey{}).(*scope)
	if !ok {
		return uuid.Nil, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kind := s.kind
	if kind == "" {
		kind = KindOther
	}
	return s.tenant, kind
}

// Ledger keeps the per tenant, per day costs in Redis.
type Ledger struct {
	rdb    *redis.Client
	ns     string
	logger *zap.Logger
	nowFn  func() time.Time
}

// New builds a ledger; a nil Redis client makes every call a no-op.
func New(rdb *redis.Client, namespace string, logger *zap.Logger) *Ledger {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Ledger{rdb: rdb, ns: namespace, logger: logger.Named("costledger"), nowFn: time.Now}
}

func (l *Ledger) dayKey(day string, tenantID uuid.UUID) string {
	return fmt.Sprintf("%s:aicost:%s:%s", l.ns, day, tenantID)
}
func (l *Ledger) freeKey(month string, tenantID uuid.UUID) string {
	return fmt.Sprintf("%s:aicost-free:%s:%s", l.ns, month, tenantID)
}
func (l *Ledger) pendingKey() string  { return l.ns + ":aicost:pending" }
func (l *Ledger) attemptsKey() string { return l.ns + ":aicost:attempts" }

// Record adds usd to the scope's tenant and kind; no tenant on ctx records nothing.
func (l *Ledger) Record(ctx context.Context, usd float64) {
	tenantID, kind := Of(ctx)
	l.Add(ctx, tenantID, kind, usd)
}

// Add adds usd to a tenant's day under kind. Errors are logged, never returned: the ledger
// must not fail the work it measures.
func (l *Ledger) Add(ctx context.Context, tenantID uuid.UUID, kind string, usd float64) {
	if l == nil || l.rdb == nil || tenantID == uuid.Nil || usd <= 0 {
		return
	}
	if kind == "" {
		kind = KindOther
	}
	now := l.nowFn().UTC()
	day := now.Format(dayLayout)
	ctx = context.WithoutCancel(ctx)
	pipe := l.rdb.TxPipeline()
	dk := l.dayKey(day, tenantID)
	pipe.HIncrByFloat(ctx, dk, kind, usd)
	pipe.Expire(ctx, dk, keepFor)
	pipe.SAdd(ctx, l.pendingKey(), day+":"+tenantID.String())
	if IsFree(kind) {
		fk := l.freeKey(now.Format(monthLayout), tenantID)
		pipe.IncrByFloat(ctx, fk, usd)
		pipe.Expire(ctx, fk, keepFor)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		l.logger.Debug("ai cost not recorded", zap.String("tenant_id", tenantID.String()), zap.Error(err))
	}
}

// FreeMonthUSD is the tenant's month-to-date cost of free use (UTC month). ok is false when it
// could not be read: callers then keep the free turns (the allowance itself still applies).
func (l *Ledger) FreeMonthUSD(ctx context.Context, tenantID uuid.UUID) (float64, bool) {
	if l == nil || l.rdb == nil {
		return 0, false
	}
	v, err := l.rdb.Get(ctx, l.freeKey(l.nowFn().UTC().Format(monthLayout), tenantID)).Float64()
	if err == redis.Nil {
		return 0, true
	}
	if err != nil {
		return 0, false
	}
	return v, true
}

// Day is one tenant's recorded cost for one day, by kind.
type Day struct {
	Day    time.Time
	Tenant uuid.UUID
	ByKind map[string]float64
	// Counts are the units of each kind that day (chat turns, help calls, team turns, scripts,
	// media jobs), so the cost of one unit can be read.
	Counts map[string]int64
	Total  float64
}

// Reporter sends one finished day to subscriptions-api; the key makes a resend a no-op.
type Reporter interface {
	ReportAICost(ctx context.Context, d Day, idempotencyKey string) error
}

// Flush sends every finished UTC day still pending (at most maxPerFlush per run). A day that
// fails is tried again on the next run, up to maxAttempts runs; after that it is dropped from
// the queue and logged (its Redis hash stays until it expires). It returns how many were sent
// and the last error.
func (l *Ledger) Flush(ctx context.Context, rep Reporter) (int, error) {
	if l == nil || l.rdb == nil || rep == nil {
		return 0, nil
	}
	members, err := l.rdb.SRandMemberN(ctx, l.pendingKey(), maxPerFlush).Result()
	if err != nil {
		return 0, err
	}
	today := l.nowFn().UTC().Format(dayLayout)
	sent := 0
	var lastErr error
	for _, m := range members {
		if ctx.Err() != nil {
			return sent, ctx.Err()
		}
		dayStr, tenantStr, ok := strings.Cut(m, ":")
		tenantID, perr := uuid.Parse(tenantStr)
		day, derr := time.Parse(dayLayout, dayStr)
		if !ok || perr != nil || derr != nil {
			_ = l.rdb.SRem(ctx, l.pendingKey(), m).Err()
			continue
		}
		if dayStr >= today {
			continue // the day is still running
		}
		raw, err := l.rdb.HGetAll(ctx, l.dayKey(dayStr, tenantID)).Result()
		if err != nil {
			lastErr = err
			continue
		}
		d := Day{Day: day, Tenant: tenantID, ByKind: map[string]float64{}, Counts: map[string]int64{}}
		for k, v := range raw {
			if kind, ok := strings.CutPrefix(k, countPrefix); ok {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
					d.Counts[kind] = n
				}
				continue
			}
			if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
				d.ByKind[k] = f
				d.Total += f
			}
		}
		if d.Total <= 0 && len(d.Counts) == 0 {
			_ = l.rdb.SRem(ctx, l.pendingKey(), m).Err()
			continue
		}
		key := fmt.Sprintf("%s:%s:%s:%s", ServiceName, MetricAICost, dayStr, tenantID)
		if err := rep.ReportAICost(ctx, d, key); err != nil {
			lastErr = err
			n, _ := l.rdb.HIncrBy(ctx, l.attemptsKey(), m, 1).Result()
			if n >= maxAttempts {
				l.logger.Error("ai cost day dropped after repeated failures",
					zap.String("day", dayStr), zap.String("tenant_id", tenantStr), zap.Float64("usd", d.Total), zap.Error(err))
				_ = l.rdb.SRem(ctx, l.pendingKey(), m).Err()
				_ = l.rdb.HDel(ctx, l.attemptsKey(), m).Err()
			}
			continue
		}
		_ = l.rdb.SRem(ctx, l.pendingKey(), m).Err()
		_ = l.rdb.HDel(ctx, l.attemptsKey(), m).Err()
		sent++
	}
	return sent, lastErr
}

// Run flushes every interval until ctx ends. A run that fails doubles the wait before the next
// one, up to six hours; a clean run goes back to interval. Each day has at most maxAttempts
// tries, so nothing is retried for ever.
func (l *Ledger) Run(ctx context.Context, rep Reporter, interval time.Duration) {
	if l == nil || l.rdb == nil || rep == nil {
		return
	}
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	wait := time.Minute // a first run soon after start sends what a restart left
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		sent, err := l.Flush(rctx, rep)
		cancel()
		switch {
		case err != nil:
			wait = min(max(wait*2, interval), maxRunBackoff)
			l.logger.Warn("ai cost flush incomplete", zap.Int("sent", sent), zap.Duration("next_in", wait), zap.Error(err))
		default:
			wait = interval
			if sent > 0 {
				l.logger.Info("ai cost days sent", zap.Int("sent", sent))
			}
		}
	}
}

// countPrefix marks a day's count of units of a kind (a chat turn, a script, a media job) next
// to its cost, so a report can read the cost of one unit.
const countPrefix = "n:"

// Count adds one unit of kind to a tenant's day.
func (l *Ledger) Count(ctx context.Context, tenantID uuid.UUID, kind string) {
	if l == nil || l.rdb == nil || tenantID == uuid.Nil || kind == "" {
		return
	}
	ctx = context.WithoutCancel(ctx)
	day := l.nowFn().UTC().Format(dayLayout)
	dk := l.dayKey(day, tenantID)
	pipe := l.rdb.TxPipeline()
	pipe.HIncrBy(ctx, dk, countPrefix+kind, 1)
	pipe.Expire(ctx, dk, keepFor)
	pipe.SAdd(ctx, l.pendingKey(), day+":"+tenantID.String())
	if _, err := pipe.Exec(ctx); err != nil {
		l.logger.Debug("ai use not counted", zap.String("tenant_id", tenantID.String()), zap.Error(err))
	}
}

var (
	defaultMu sync.RWMutex
	def       *Ledger
)

// SetDefault makes l the ledger CountUnit writes to (the app wires it once).
func SetDefault(l *Ledger) {
	defaultMu.Lock()
	def = l
	defaultMu.Unlock()
}

// CountUnit counts one unit of the request scope's current kind for its tenant on the default
// ledger (a chat turn, a help call, a team turn, a script). Nothing happens without a scope,
// a tenant or a default ledger.
func CountUnit(ctx context.Context) {
	defaultMu.RLock()
	l := def
	defaultMu.RUnlock()
	tenantID, kind := Of(ctx)
	l.Count(ctx, tenantID, kind)
}
