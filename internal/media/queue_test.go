package media

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fastQueue shrinks every queue delay for one test.
func fastQueue(t *testing.T) {
	t.Helper()
	ps, sb, sbm := pollStart, submitBackoff, submitBackoffMx
	pollStart, submitBackoff, submitBackoffMx = 2*time.Millisecond, 2*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { pollStart, submitBackoff, submitBackoffMx = ps, sb, sbm })
}

func TestQueueSubmitRetryKeepsIdempotencyKey(t *testing.T) {
	fastQueue(t)
	var mu sync.Mutex
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "video": map[string]any{"url": "https://x/v.mp4"}})
			return
		}
		mu.Lock()
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		n := len(keys)
		mu.Unlock()
		if n < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"request_id": "h1", "status_url": "http://" + r.Host + "/r/h1/status"})
	}))
	defer srv.Close()
	useHiggsfield(t, srv)

	var out map[string]any
	if err := newQueueClient().run(context.Background(), higgsfieldJob("k", "/m"), map[string]any{"a": 1}, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(keys) != 3 || keys[0] == "" || keys[0] != keys[1] || keys[1] != keys[2] {
		t.Fatalf("want 3 submits with one key, got %q", keys)
	}
}

func TestQueueSubmitGivesUpAfterAttempts(t *testing.T) {
	fastQueue(t)
	var submits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&submits, 1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	useHiggsfield(t, srv)

	var out map[string]any
	if err := newQueueClient().run(context.Background(), higgsfieldJob("k", "/m"), map[string]any{}, &out); err == nil {
		t.Fatal("want an error")
	}
	if got := atomic.LoadInt32(&submits); int(got) != submitAttempts {
		t.Fatalf("want %d submits, got %d", submitAttempts, got)
	}
}

// fal ignores Idempotency-Key: an ambiguous 500 may have started a job, so it is never resent.
func TestQueueFalSubmitNotResentOnAmbiguous500(t *testing.T) {
	fastQueue(t)
	var submits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&submits, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	prev := falQueueBase
	falQueueBase = srv.URL
	t.Cleanup(func() { falQueueBase = prev })

	var out map[string]any
	if err := newQueueClient().run(context.Background(), falJob("k", "m"), map[string]any{}, &out); err == nil {
		t.Fatal("want an error")
	}
	if got := atomic.LoadInt32(&submits); got != 1 {
		t.Fatalf("want 1 submit, got %d", got)
	}
}

func TestQueuePollSurvivesBlips(t *testing.T) {
	fastQueue(t)
	pm := pollMax
	pollMax = 5 * time.Millisecond
	t.Cleanup(func() { pollMax = pm })
	var polls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			if atomic.AddInt32(&polls, 1) <= 2 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"request_id": "h1", "status_url": "http://" + r.Host + "/r/h1/status"})
	}))
	defer srv.Close()
	useHiggsfield(t, srv)

	var out map[string]any
	if err := newQueueClient().run(context.Background(), higgsfieldJob("k", "/m"), map[string]any{}, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
}

// After pollFailMax failures in a row the job is given up and canceled at the provider.
func TestQueuePollGivesUpAndCancels(t *testing.T) {
	fastQueue(t)
	pm := pollMax
	pollMax = 5 * time.Millisecond
	t.Cleanup(func() { pollMax = pm })
	var polls, cancels int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/cancel"):
			if r.Method != http.MethodPut {
				t.Errorf("cancel method %s", r.Method)
			}
			atomic.AddInt32(&cancels, 1)
		case strings.HasSuffix(r.URL.Path, "/status"):
			atomic.AddInt32(&polls, 1)
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"request_id": "f1",
				"status_url": "http://" + r.Host + "/r/f1/status", "cancel_url": "http://" + r.Host + "/r/f1/cancel"})
		}
	}))
	defer srv.Close()
	prev := falQueueBase
	falQueueBase = srv.URL
	t.Cleanup(func() { falQueueBase = prev })

	var out map[string]any
	err := newQueueClient().run(context.Background(), falJob("k", "m"), map[string]any{}, &out)
	if err == nil || !strings.Contains(err.Error(), "(canceled)") {
		t.Fatalf("want a give-up error noting the cancel, got %v", err)
	}
	if int(atomic.LoadInt32(&polls)) != pollFailMax || atomic.LoadInt32(&cancels) != 1 {
		t.Fatalf("polls=%d cancels=%d", polls, cancels)
	}
}

// A job still running at the caller's deadline is canceled at the provider.
func TestQueueDeadlineCancels(t *testing.T) {
	fastQueue(t)
	var cancels int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/cancel"):
			atomic.AddInt32(&cancels, 1)
		case strings.HasSuffix(r.URL.Path, "/status"):
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "IN_PROGRESS"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"request_id": "f1",
				"status_url": "http://" + r.Host + "/r/f1/status", "cancel_url": "http://" + r.Host + "/r/f1/cancel"})
		}
	}))
	defer srv.Close()
	prev := falQueueBase
	falQueueBase = srv.URL
	t.Cleanup(func() { falQueueBase = prev })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	var out map[string]any
	if err := newQueueClient().run(ctx, falJob("k", "m"), map[string]any{}, &out); err == nil {
		t.Fatal("want a deadline error")
	}
	if atomic.LoadInt32(&cancels) != 1 {
		t.Fatalf("want 1 cancel, got %d", cancels)
	}
}
