package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agenttools "github.com/bengobox/marketflow-ai/internal/agent/tools"
	"github.com/bengobox/marketflow-ai/internal/config"
	"github.com/bengobox/marketflow-ai/internal/providers"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// web_search was decided once at startup. After the node reboot of 27 December 2026 marketflow-api
// answered a few seconds later than this service, and research had no web search until a restart.
func TestWebSearchComesBackWithoutARestart(t *testing.T) {
	tavily := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"answer":"found","results":[]}`))
	}))
	defer tavily.Close()
	var down, saved atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case down.Load():
			w.WriteHeader(http.StatusBadGateway)
		case saved.Load() && r.URL.Query().Get("name") == "tavily":
			_, _ = w.Write([]byte(`{"settings":{"api_key":"k","base_url":"` + tavily.URL + `"}}`))
		default:
			_, _ = w.Write([]byte(`{"settings":{}}`))
		}
	}))
	defer api.Close()
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	cfg := &config.Config{}
	w := newWebSearch(providers.NewResolver(api.URL, "key", rdb, &cfg.AI, "test", zap.NewNop()), cfg, rdb, zap.NewNop())
	now := time.Now()
	w.live = providers.NewLive(func() time.Time { return now }, w.load)
	tool, site := w.Tool(), w.Website()
	search := func(s agenttools.LiveSearcher) error {
		out, err := s.Invoke(context.Background(), uuid.New(), `{"query":"x"}`)
		if err == nil && !strings.Contains(out, "found") {
			t.Fatalf("unexpected reply %s", out)
		}
		return err
	}

	down.Store(true)
	saved.Store(true)
	if err := search(tool); !errors.Is(err, agenttools.ErrNoWebSearch) {
		t.Fatalf("nothing is known yet, want ErrNoWebSearch, got %v", err)
	}
	down.Store(false)
	now = now.Add(providers.RetryFirst + time.Second)
	if err := search(tool); err != nil {
		t.Fatalf("web search must work once the settings can be read: %v", err)
	}
	if err := search(site); err != nil {
		t.Fatalf("website lookup must work too: %v", err)
	}

	// A later outage keeps the provider in use; the same settings keep the same searcher.
	inUse := w.live.Get(context.Background()).tool
	down.Store(true)
	now = now.Add(providers.RefreshEvery + time.Second)
	if err := search(tool); err != nil {
		t.Fatalf("a failed settings read switched web search off: %v", err)
	}
	down.Store(false)
	now = now.Add(providers.RefreshEvery + time.Second)
	if w.live.Get(context.Background()).tool != inUse {
		t.Fatal("unchanged settings must keep the searcher in use")
	}

	// A key the owner removes switches it off at the next good read.
	saved.Store(false)
	now = now.Add(providers.RefreshEvery + time.Second)
	if err := search(tool); !errors.Is(err, agenttools.ErrNoWebSearch) {
		t.Fatalf("a removed key must switch web search off, got %v", err)
	}
}
