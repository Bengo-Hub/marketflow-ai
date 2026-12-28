package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/decide"
)

// intentAdapter answers every question and keeps what it was asked.
type intentAdapter struct{ asked map[string]decide.Question }

func (a *intentAdapter) Name() string { return "test" }

func (a *intentAdapter) Decide(_ context.Context, _ string, qs map[string]decide.Question) (decide.Answers, decide.Usage, error) {
	a.asked = qs
	out := decide.Answers{}
	for id, q := range qs {
		switch q.Type {
		case decide.KindChoice:
			out[id] = decide.Answer{Type: q.Type, Choice: "other", Confidence: 0.8}
		default:
			out[id] = decide.Answer{Type: q.Type, Prob: map[string]float64{"injection": 0.1, "interest": 0.9}[id], Confidence: 0.8}
		}
	}
	return out, decide.Usage{Adapter: "test"}, nil
}

// Interest is judged only for a caller that asks, in the same decision as the intent, so a question
// about joining the business counts although it is no buying question.
func TestInboxIntentJudgesInterestWhenAsked(t *testing.T) {
	a := &intentAdapter{}
	h := NewInboxIntentHandler(decide.New(decide.Config{Fallback: a}), zap.NewNop())
	for _, ask := range []bool{false, true} {
		rec := post(h.Tag, map[string]any{"text": "How do I join your business?", "platform": "whatsapp", "kind": "dm", "interest": ask})
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		var got map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		_, asked := a.asked["interest"]
		_, answered := got["interest"]
		if asked != ask || answered != ask || got["intent"] != "other" || got["injection"] != 0.1 {
			t.Fatalf("ask %v: asked %v, answer %v", ask, asked, got)
		}
		if ask && got["interest"] != 0.9 {
			t.Fatalf("interest = %v", got["interest"])
		}
	}
}
