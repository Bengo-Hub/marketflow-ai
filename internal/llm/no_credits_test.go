package llm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// A provider that refuses for lack of credits is reported by name and the next target answers; a
// plain rate limit is not reported (2026-12-16: OpenAI ran out of credits and nobody was told).
func TestNoCreditsIsReported(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"openai no credits": {&ai.StatusError{Provider: "openai", Code: 429, Body: `{"error":{"message":"You have no credits remaining."}}`}, true},
		"openai quota":      {&ai.StatusError{Provider: "openai", Code: 429, Body: `{"error":{"code":"insufficient_quota"}}`}, true},
		"anthropic":         {&ai.StatusError{Provider: "openai", Code: 400, Body: `Your credit balance is too low to access the API`}, true},
		"payment required":  {&ai.StatusError{Provider: "openai", Code: 402}, true},
		"rate limit":        {&ai.StatusError{Provider: "openai", Code: 429, Body: "Rate limit reached for gpt-6-luna"}, false},
		"server error":      {&ai.StatusError{Provider: "openai", Code: 500, Body: "insufficient_quota"}, false},
		"transport":         {errors.New("connection reset"), false},
	} {
		t.Run(name, func(t *testing.T) {
			r := NewRouter(Config{
				Providers: fakeSource{"openai": {Client: &fakeClient{err: c.err}}, "groq": {Client: &fakeClient{reply: "ok"}}},
				Defaults:  twoTargets("openai", "groq", 1),
			})
			got := make(chan string, 1)
			r.SetNoCredits(func(p string) { got <- p })
			if _, call, err := r.Complete(context.Background(), Standard, ai.ChatRequest{}); err != nil || call.Provider != "groq" {
				t.Fatalf("call = %+v %v", call, err)
			}
			if c.want {
				select {
				case p := <-got:
					if p != "openai" {
						t.Fatalf("reported %q", p)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("not reported")
				}
				return
			}
			select {
			case p := <-got:
				t.Fatalf("%s reported for %v", p, c.err)
			case <-time.After(50 * time.Millisecond):
			}
		})
	}
}
