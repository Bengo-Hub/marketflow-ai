package ai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestRetryAfterReadsSecondsAndDates(t *testing.T) {
	now := time.Date(2026, 12, 31, 11, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"": 0, "7": 7 * time.Second, " 2 ": 2 * time.Second, "0.5": 500 * time.Millisecond, "0": 0, "-3": 0, "NaN": 0, "soon": 0,
		"9999999999": 24 * time.Hour,
		now.Add(90 * time.Second).Format(http.TimeFormat): 90 * time.Second,
		now.Add(-time.Minute).Format(http.TimeFormat):     0,
	} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}

// A refused call carries the provider's own wait and words, streamed or not.
func TestARefusedCallCarriesTheWait(t *testing.T) {
	body := `{"error":{"message":"Rate limit reached"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "6")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "k", zap.NewNop())
	ctx := WithFailFast(context.Background())
	_, err := c.Chat(ctx, ChatRequest{Model: "m"})
	if RetryAfter(err) != 6*time.Second || NoCredits(err) {
		t.Fatalf("chat: %v, wait %v", err, RetryAfter(err))
	}
	if _, err = c.ChatStream(ctx, ChatRequest{Model: "m"}); RetryAfter(err) != 6*time.Second {
		t.Fatalf("stream: %v, wait %v", err, RetryAfter(err))
	}
	// Without another target the client waits, but never past its caller's time.
	short, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started := time.Now()
	if _, err = c.Chat(short, ChatRequest{Model: "m"}); RetryAfter(err) != 6*time.Second || time.Since(started) > 2*time.Second {
		t.Fatalf("waited %v for a provider that comes back too late: %v", time.Since(started), err)
	}
	// An account without credits answers 429 as well, and the refusal says so.
	body = `{"error":{"code":"insufficient_quota"}}`
	if _, err = c.Chat(ctx, ChatRequest{Model: "m"}); !NoCredits(err) {
		t.Fatalf("no credits was read as a rate limit: %v", err)
	}
}

func TestLoadedReadsWhatIsInMemory(t *testing.T) {
	body, status := `{"models":[{"name":"nomic-embed-text:latest"},{"name":"llama3.1:8b"}]}`, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ps" {
			t.Errorf("asked %s", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	c := NewClient(srv.URL, "", zap.NewNop())
	ctx := context.Background()
	for model, want := range map[string]bool{"llama3.1:8b": true, "nomic-embed-text": true, "llama3.1": false, "": false} {
		if got := c.Loaded(ctx, model); got != want {
			t.Errorf("%q: %v", model, got)
		}
	}
	status = http.StatusInternalServerError
	if c.Loaded(ctx, "llama3.1:8b") {
		t.Error("an error counts as not loaded")
	}
	srv.Close()
	if c.Loaded(ctx, "llama3.1:8b") {
		t.Error("no answer counts as not loaded")
	}
}
