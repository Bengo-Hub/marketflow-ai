package adintel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// fakeSerpApi answers every search with one ad and counts the outbound calls.
func fakeSerpApi(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"ad_creatives":[{"advertiser_id":"AR1","advertiser":"Rival","ad_creative_id":"CR1","format":"video","first_shown":1700000000,"last_shown":1700500000,"total_days_shown":30}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func testSearcher(t *testing.T, base string, cfg Settings) *Searcher {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	s := NewSearcher(func(context.Context) Settings { return cfg }, rdb, "test")
	s.Base = base
	return s
}

// The platform pool refuses the search past the cap without an outbound call.
func TestPoolCapRefusesWithoutCall(t *testing.T) {
	srv, calls := fakeSerpApi(t)
	s := testSearcher(t, srv.URL, Settings{Key: "k", PaidCap: 2, TenantShare: 10})
	ctx := context.Background()
	for i, q := range []string{"a.co.ke", "b.co.ke"} {
		if _, err := s.Search(ctx, "t1", q, "", 2); err != nil {
			t.Fatalf("search %d: %v", i, err)
		}
	}
	if _, err := s.Search(ctx, "t1", "c.co.ke", "", 2); !errors.Is(err, ErrQuota) {
		t.Fatalf("the search past the pool must be refused: %v", err)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("the refused search must not call SerpApi: %d calls", n)
	}
}

// Two tenants asking for the same advertiser in a week cause one outbound search.
func TestSharedCacheOneSearch(t *testing.T) {
	srv, calls := fakeSerpApi(t)
	s := testSearcher(t, srv.URL, Settings{Key: "k"})
	ctx := context.Background()
	for _, tenant := range []string{"t1", "t2"} {
		ads, err := s.Search(ctx, tenant, "Rival.co.ke", "", 2)
		if err != nil || len(ads) != 1 {
			t.Fatalf("%s: %v %v", tenant, ads, err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("one outbound search expected, got %d", n)
	}
}

// A tenant that used its share stops only itself, and its cached answers stay free.
func TestTenantShareStopsOnlyThatTenant(t *testing.T) {
	srv, calls := fakeSerpApi(t)
	s := testSearcher(t, srv.URL, Settings{Key: "k", TenantShare: 1})
	ctx := context.Background()
	if _, err := s.Search(ctx, "t1", "a.co.ke", "", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Search(ctx, "t1", "b.co.ke", "", 2); !errors.Is(err, ErrTenantShare) || errors.Is(err, ErrQuota) {
		t.Fatalf("the second search is the tenant's own limit, not the pool's: %v", err)
	}
	if _, err := s.Search(ctx, "t1", "a.co.ke", "", 2); err != nil {
		t.Fatalf("a cached answer is free even with the share used: %v", err)
	}
	if _, err := s.Search(ctx, "t2", "b.co.ke", "", 2); err != nil {
		t.Fatalf("another tenant still searches: %v", err)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("expected 2 outbound searches, got %d", n)
	}
}

// The month's share grows with the competitors a business follows, within its bounds; the amount
// the platform owner set always wins.
func TestShareGrowsWithCompetitors(t *testing.T) {
	for _, c := range []struct{ set, competitors, want int }{
		{0, 0, 5}, {0, 2, 5}, {0, 4, 8}, {0, 10, 20}, {0, 40, 20}, {7, 10, 7},
	} {
		if got := (Settings{TenantShare: c.set}).shareFor(c.competitors); got != c.want {
			t.Errorf("shareFor(%d) with %d set = %d, want %d", c.competitors, c.set, got, c.want)
		}
	}
	s := testSearcher(t, "http://unused.invalid", Settings{Key: "k"})
	if q := s.Quota(context.Background(), "t1", 10); q.Scan.TenantLimit != 20 || q.Scan.TenantLeft != 20 {
		t.Fatalf("the research page shows the same share: %+v", q.Scan)
	}
}

func TestRegionFor(t *testing.T) {
	for country, want := range map[string]string{"KE": "2404", "ke": "2404", "UG": "2800", "us": "2840", "AU": "2036", "": RegionKenya, "Kenya": RegionKenya, "zz": RegionKenya} {
		if got := RegionFor(country); got != want {
			t.Errorf("RegionFor(%q) = %q, want %q", country, got, want)
		}
	}
}

// The provider takes its key in the address and Go puts the address in a failed call's error. The
// scan's errors are stored for the business to read, so the key must never be in one.
func TestSearchErrorNeverHoldsTheKey(t *testing.T) {
	const secret = "example-key-do-not-use"
	srv, _ := fakeSerpApi(t)
	base := srv.URL
	srv.Close() // nobody answers
	s := testSearcher(t, base, Settings{Key: secret, Details: DefaultDetailSettings()})
	_, err := s.Search(context.Background(), "t1", "a.co.ke", "", 1)
	if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "api_key") {
		t.Fatalf("the error must not hold the address: %v", err)
	}
	if _, err := s.fetchDetails(context.Background(), secret, "AR1", "CR1", ""); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("nor the details call: %v", err)
	}
}
