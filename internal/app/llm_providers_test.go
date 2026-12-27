package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bengobox/marketflow-ai/internal/config"
	"github.com/bengobox/marketflow-ai/internal/providers"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// A provider the fixed set does not know resolves from its ai_llm row when it has a base URL and
// a key (an OpenAI-compatible free tier such as OpenRouter), and an unconfigured name is not
// looked up again on every call.
func TestCompatibleProvider(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Query().Get("name") {
		case "openrouter":
			_, _ = w.Write([]byte(`{"settings":{"base_url":"https://openrouter.ai/api/v1","api_key":"k","main_model":"m:free"}}`))
		default:
			_, _ = w.Write([]byte(`{"settings":{}}`))
		}
	}))
	defer srv.Close()
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}) // unreachable: the cache is skipped
	res := providers.NewResolver(srv.URL, "key", rdb, &config.AIConfig{}, "test", zap.NewNop())
	s := newLLMProviders(res, &config.AIConfig{}, zap.NewNop())
	ctx := context.Background()

	p, ok := s.compatible(ctx, "openrouter")
	if !ok || p.Models.Main != "m:free" || p.Client == nil {
		t.Fatalf("openrouter: ok=%v models=%+v", ok, p.Models)
	}
	if _, ok := s.compatible(ctx, "nothing"); ok {
		t.Fatal("an unconfigured name must not resolve")
	}
	before := calls.Load()
	if _, ok := s.compatible(ctx, "nothing"); ok || calls.Load() != before {
		t.Fatalf("a miss must be remembered (calls %d then %d)", before, calls.Load())
	}
}

// marketflow-api answers the provider settings. While it starts or is down nothing is known, so the
// providers already in use stay and the settings are read again within seconds. On 27 December 2026
// one failed read after a node reboot left only the local model for five minutes.
func TestProvidersSurviveAFailedSettingsRead(t *testing.T) {
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Query().Get("name") {
		case "groq", "openai", "anthropic", "openrouter":
			_, _ = w.Write([]byte(`{"settings":{"base_url":"https://llm.example/v1","api_key":"k","main_model":"m"}}`))
		default:
			_, _ = w.Write([]byte(`{"settings":{}}`))
		}
	}))
	defer srv.Close()
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	cfg := &config.AIConfig{OllamaURL: "http://ollama.example"}
	s := newLLMProviders(providers.NewResolver(srv.URL, "key", rdb, cfg, "test", zap.NewNop()), cfg, zap.NewNop())
	now := time.Now()
	s.nowFn = func() time.Time { return now }
	ctx := context.Background()
	has := func(name string) bool { _, ok := s.Provider(ctx, name); return ok }

	// Started before marketflow-api: only the keyless local model is known, for a few seconds.
	down.Store(true)
	if !has("ollama") || has("groq") || has("openrouter") {
		t.Fatal("with no settings read yet only the local model is known")
	}
	down.Store(false)
	now = now.Add(providers.RetryFirst + time.Second)
	for _, name := range []string{"groq", "openai", "anthropic", "openrouter"} {
		if !has(name) {
			t.Fatalf("%s must resolve once marketflow-api answers", name)
		}
	}

	// A later outage keeps what is in use, however long it lasts.
	down.Store(true)
	for range 6 {
		now = now.Add(providers.RefreshEvery + time.Second)
		for _, name := range []string{"groq", "openai", "anthropic", "openrouter", "ollama"} {
			if !has(name) {
				t.Fatalf("%s was dropped by a failed settings read", name)
			}
		}
	}
}

// A provider the owner removed is dropped at the next good read.
func TestRemovedProviderIsDropped(t *testing.T) {
	var removed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if removed.Load() || r.URL.Query().Get("name") != "groq" {
			_, _ = w.Write([]byte(`{"settings":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"settings":{"base_url":"https://llm.example/v1","api_key":"k","main_model":"m"}}`))
	}))
	defer srv.Close()
	cfg := &config.AIConfig{}
	s := newLLMProviders(providers.NewResolver(srv.URL, "key", redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}), cfg, "test", zap.NewNop()), cfg, zap.NewNop())
	now := time.Now()
	s.nowFn = func() time.Time { return now }
	if _, ok := s.Provider(context.Background(), "groq"); !ok {
		t.Fatal("groq must resolve")
	}
	removed.Store(true)
	now = now.Add(providers.RefreshEvery + time.Second)
	if _, ok := s.Provider(context.Background(), "groq"); ok {
		t.Fatal("a removed provider must be dropped")
	}
}
