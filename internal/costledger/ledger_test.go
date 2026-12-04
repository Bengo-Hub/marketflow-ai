package costledger

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type fakeReporter struct {
	days []Day
	keys []string
	err  error
}

func (f *fakeReporter) ReportAICost(_ context.Context, d Day, key string) error {
	if f.err != nil {
		return f.err
	}
	f.days = append(f.days, d)
	f.keys = append(f.keys, key)
	return nil
}

func newLedger(t *testing.T) (*Ledger, *time.Time) {
	t.Helper()
	mr := miniredis.RunT(t)
	l := New(redis.NewClient(&redis.Options{Addr: mr.Addr()}), "t", nil)
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	l.nowFn = func() time.Time { return now }
	return l, &now
}

func TestScopeRecordsAgainstTenantAndKind(t *testing.T) {
	l, _ := newLedger(t)
	tenant := uuid.New()
	ctx := WithScope(context.Background())
	l.Record(ctx, 0.5) // no tenant yet: not recorded
	SetTenant(ctx, tenant)
	SetKind(ctx, KindChatFree)
	l.Record(ctx, 0.01)
	l.Record(ctx, 0.02)
	SetKind(ctx, KindTeam)
	l.Record(ctx, 0.3)
	free, ok := l.FreeMonthUSD(context.Background(), tenant)
	if !ok || free < 0.0299 || free > 0.0301 {
		t.Fatalf("free month = %v %v, want 0.03", free, ok)
	}
	if other, _ := l.FreeMonthUSD(context.Background(), uuid.New()); other != 0 {
		t.Fatalf("an unknown tenant has no free use, got %v", other)
	}
}

func TestFlushSendsOnlyFinishedDaysOnce(t *testing.T) {
	l, now := newLedger(t)
	tenant := uuid.New()
	l.Add(context.Background(), tenant, KindChatFree, 0.1)
	l.Add(context.Background(), tenant, KindMedia, 0.4)
	SetDefault(l)
	defer SetDefault(nil)
	CountUnit(With(context.Background(), tenant, KindChatFree))
	CountUnit(With(context.Background(), tenant, KindChatFree))
	rep := &fakeReporter{}
	if n, err := l.Flush(context.Background(), rep); n != 0 || err != nil {
		t.Fatalf("today is still running: sent %d, %v", n, err)
	}
	*now = now.Add(24 * time.Hour)
	if n, err := l.Flush(context.Background(), rep); n != 1 || err != nil {
		t.Fatalf("sent %d, %v; want 1", n, err)
	}
	d := rep.days[0]
	if d.Tenant != tenant || d.ByKind[KindMedia] != 0.4 || d.Total < 0.499 || d.Total > 0.501 || d.Counts[KindChatFree] != 2 {
		t.Fatalf("day = %+v", d)
	}
	if rep.keys[0] != "marketflow:ai_cost_usd:20261204:"+tenant.String() {
		t.Fatalf("key = %s", rep.keys[0])
	}
	if n, _ := l.Flush(context.Background(), rep); n != 0 {
		t.Fatal("a sent day must not be sent again")
	}
}

func TestFlushGivesUpAfterMaxAttempts(t *testing.T) {
	l, now := newLedger(t)
	l.Add(context.Background(), uuid.New(), KindTeam, 1)
	*now = now.Add(48 * time.Hour)
	rep := &fakeReporter{err: errors.New("down")}
	for i := 0; i < maxAttempts; i++ {
		if _, err := l.Flush(context.Background(), rep); err == nil {
			t.Fatal("a failed report must return its error")
		}
	}
	if left, _ := l.rdb.SCard(context.Background(), l.pendingKey()).Result(); left != 0 {
		t.Fatalf("the day must leave the queue after %d tries, %d left", maxAttempts, left)
	}
}

func TestNoRedisIsANoOp(t *testing.T) {
	l := New(nil, "t", nil)
	l.Add(context.Background(), uuid.New(), KindTeam, 1)
	if _, ok := l.FreeMonthUSD(context.Background(), uuid.New()); ok {
		t.Fatal("without Redis the free use cannot be read")
	}
	if n, err := l.Flush(context.Background(), &fakeReporter{}); n != 0 || err != nil {
		t.Fatal("without Redis nothing is flushed")
	}
}
