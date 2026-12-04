package llm

import (
	"context"
	"testing"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/costledger"
	"github.com/google/uuid"
)

// A free turn asking for the premium class runs on standard (owner, 2026-12-04); a paid one keeps
// premium, and "off" lets a free turn use premium.
func TestFreeTurnUsesTheCheaperClass(t *testing.T) {
	groq := &fakeClient{reply: "cheap"}
	claude := &fakeClient{reply: "dear"}
	src := fakeSource{
		"groq":      {Client: groq, Models: Models{Main: "big", Fallback: "small"}},
		"anthropic": {Client: claude, Models: Models{Main: "x"}},
	}
	r := NewRouter(Config{Providers: src, Defaults: testPolicy()})

	_, call, err := r.Complete(WithFreeTurn(context.Background()), Premium, ai.ChatRequest{})
	if err != nil || call.Provider != "groq" {
		t.Fatalf("free turn ran on %+v (%v), want groq from the standard class", call, err)
	}
	ctx := costledger.WithScope(context.Background())
	costledger.SetKind(ctx, costledger.KindHelpFree)
	if _, call, _ = r.Complete(ctx, Premium, ai.ChatRequest{}); call.Provider != "groq" {
		t.Fatalf("a free kind on the cost scope must cap the class, ran on %s", call.Provider)
	}
	if _, call, _ = r.Complete(context.Background(), Premium, ai.ChatRequest{}); call.Provider != "anthropic" {
		t.Fatalf("a paid turn keeps premium, ran on %s", call.Provider)
	}
	off := testPolicy()
	off.FreeTurnClass = FreeTurnOff
	r2 := NewRouter(Config{Providers: src, Defaults: off})
	if _, call, _ = r2.Complete(WithFreeTurn(context.Background()), Premium, ai.ChatRequest{}); call.Provider != "anthropic" {
		t.Fatalf("with the cap off a free turn keeps premium, ran on %s", call.Provider)
	}
}

func TestParsePolicyKeepsFreeTurnClass(t *testing.T) {
	p, err := ParsePolicy(`{"free_turn_class":"nano"}`, testPolicy())
	if err != nil || p.FreeTurnClass != "nano" || p.freeTurnCap() != Nano {
		t.Fatalf("policy = %+v, %v", p.FreeTurnClass, err)
	}
	if p, _ = ParsePolicy(`{}`, testPolicy()); p.freeTurnCap() != Standard {
		t.Fatal("the default cap is standard")
	}
}

// Every finished call reaches OnCall with its context, streams with an estimate when they end.
func TestOnCallGetsCompleteAndStreamCosts(t *testing.T) {
	groq := &fakeClient{reply: "12345678", usage: ai.Usage{PromptTokens: 1_000_000, TotalTokens: 1_000_000}}
	got := make(chan Call, 2)
	tenant := uuid.New()
	r := NewRouter(Config{
		Providers: fakeSource{"groq": {Client: groq, Models: Models{Main: "big", Fallback: "small"}}},
		Defaults:  testPolicy(),
		OnCall: func(ctx context.Context, c Call) {
			if id, _ := costledger.Of(ctx); id != tenant {
				t.Errorf("OnCall lost the cost scope")
			}
			got <- c
		},
	})
	ctx := costledger.With(context.Background(), tenant, costledger.KindTeam)
	if _, _, err := r.Complete(ctx, Standard, ai.ChatRequest{}); err != nil {
		t.Fatal(err)
	}
	if c := <-got; c.CostUSD != 1 {
		t.Fatalf("complete cost = %v, want 1", c.CostUSD)
	}
	ch, _, err := r.Stream(ctx, Standard, ai.ChatRequest{Messages: []ai.Message{{Role: "user", Content: "abcdefgh"}}})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	select {
	case c := <-got:
		if c.Usage.PromptTokens != 2 || c.Usage.CompletionTokens != 2 || c.CostUSD <= 0 {
			t.Fatalf("stream estimate = %+v", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a finished stream must be costed")
	}
}
