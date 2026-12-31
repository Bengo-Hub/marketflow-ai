package llm

import (
	"context"
	"testing"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

func localFirst() Policy {
	return Policy{Classes: map[Class][]Target{Nano: {
		{Provider: "groq", Model: "g", TimeoutSeconds: 5},
		{Provider: "ollama", Model: "l", TimeoutSeconds: 5},
		{Provider: "openai", Model: "o", TimeoutSeconds: 5},
	}}}
}

// Our own model is skipped while it would have to be loaded first, and still answers when nobody
// else does.
func TestAnUnloadedModelGoesLast(t *testing.T) {
	groq := &fakeClient{err: &ai.StatusError{Code: 503}}
	local, openAI := &fakeClient{reply: "local"}, &fakeClient{reply: "openai"}
	asked, warm := 0, false
	r := NewRouter(Config{Defaults: localFirst(), Providers: fakeSource{
		"groq": {Client: groq}, "openai": {Client: openAI},
		"ollama": {Client: local, Loaded: func(_ context.Context, model string) bool {
			if model != "l" {
				t.Errorf("asked for %q", model)
			}
			asked++
			return warm
		}},
	}})
	ctx := context.Background()

	_, call, err := r.Complete(ctx, Nano, ai.ChatRequest{})
	if err != nil || call.Provider != "openai" || local.calls() != 0 || asked != 1 {
		t.Fatalf("cold: %v %+v, local tried %d, asked %d", err, call, local.calls(), asked)
	}
	ch, call, err := r.Stream(ctx, Nano, ai.ChatRequest{})
	if err != nil || call.Provider != "openai" || local.calls() != 0 {
		t.Fatalf("cold stream: %v %+v", err, call)
	}
	for range ch {
	}

	openAI.err = &ai.StatusError{Code: 503}
	if _, call, err = r.Complete(ctx, Nano, ai.ChatRequest{}); err != nil || call.Provider != "ollama" {
		t.Fatalf("nobody else answers, so ours must: %v %+v", err, call)
	}

	openAI.err, warm = nil, true
	if _, call, err = r.Complete(ctx, Nano, ai.ChatRequest{}); err != nil || call.Provider != "ollama" {
		t.Fatalf("a loaded model keeps its place: %v %+v", err, call)
	}

	// While an earlier provider answers, nobody asks what is loaded.
	groq.err = nil
	r.br.Succeeded("groq|g")
	asked = 0
	if _, call, err = r.Complete(ctx, Nano, ai.ChatRequest{}); err != nil || call.Provider != "groq" || asked != 0 {
		t.Fatalf("%v %+v, asked %d", err, call, asked)
	}
}

func TestTwoUnloadedModelsKeepTheirOrder(t *testing.T) {
	cold := Provider{Loaded: func(context.Context, string) bool { return false }}
	ts := []resolvedTarget{{t: Target{Provider: "ollama"}, p: cold, model: "a"}, {t: Target{Provider: "ollama"}, p: cold, model: "b"}, {t: Target{Provider: "openai"}, model: "c"}}
	for i := 0; i < len(ts); i++ {
		ts = coldLast(context.Background(), ts, i)
	}
	if ts[0].model != "c" || ts[1].model != "a" || ts[2].model != "b" {
		t.Fatalf("%v %v %v", ts[0].model, ts[1].model, ts[2].model)
	}
}

// A provider that names its wait is left alone until then: the next visitor goes straight on.
func TestARateLimitIsNotAskedTwice(t *testing.T) {
	groq := &fakeClient{err: &ai.StatusError{Code: 429, Body: "Rate limit reached", RetryAfter: 8 * time.Second}}
	r := NewRouter(Config{Defaults: twoTargets("groq", "openai", 5), Providers: fakeSource{"groq": {Client: groq}, "openai": {Client: &fakeClient{reply: "ok"}}}})
	now := time.Unix(1_800_000_000, 0)
	r.nowFn = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if _, call, err := r.Complete(context.Background(), Standard, ai.ChatRequest{}); err != nil || call.Provider != "openai" {
			t.Fatalf("%v %+v", err, call)
		}
	}
	if groq.calls() != 1 {
		t.Fatalf("asked a limited provider %d times", groq.calls())
	}
	now = now.Add(9 * time.Second)
	groq.err = nil
	if _, call, err := r.Complete(context.Background(), Standard, ai.ChatRequest{}); err != nil || call.Provider != "groq" {
		t.Fatalf("not used again after its wait: %v %+v", err, call)
	}
}
