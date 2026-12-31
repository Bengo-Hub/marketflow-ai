package rag

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// The rules and the facts of a business open every prompt with the same words, whatever was asked, so
// a provider can reuse them. What belongs to one question stands after them.
func TestThePromptOfABusinessBeginsTheSame(t *testing.T) {
	p := scriptedPipeline(&scriptedModel{})
	p.card = foreverCard(BusinessCard{Name: "Amani Aloe"})
	p.facts = func(context.Context, uuid.UUID) string { return "- Address: Busia\n- Shop: https://example.com/shop\n" }
	in := widgetTurn("What helps dry skin?")
	join := in
	join.Question = "How do I join?"
	skin := []SearchResult{{Category: "product", Title: "Gelly", ChunkText: "Aloe gel for the skin"}}
	ctx := context.Background()

	for name, pair := range map[string][2]string{
		"answer": {p.answerPrompt(ctx, in, ai.IntentProductQA, skin), p.answerPrompt(ctx, join, ai.IntentBusinessOpp, nil)},
		"tools":  {p.agentPrompt(ctx, in, ai.IntentProductQA), p.agentPrompt(ctx, join, ai.IntentBookCall)},
	} {
		a, b := pair[0], pair[1]
		same := 0
		for same < len(a) && same < len(b) && a[same] == b[same] {
			same++
		}
		if facts := strings.Index(a, "https://example.com/shop"); facts < 0 || same <= facts {
			t.Errorf("%s: only the first %d characters are shared, the facts stand at %d", name, same, facts)
		}
	}
	answer := p.answerPrompt(ctx, in, ai.IntentProductQA, skin)
	if strings.Index(answer, "Aloe gel for the skin") < strings.Index(answer, "- Address: Busia") {
		t.Error("the texts found for the question stand before the facts")
	}
	if j := p.answerPrompt(ctx, join, ai.IntentBusinessOpp, nil); !strings.Contains(j, "THE FOREVER BUSINESS") {
		t.Error("the question about joining lost its rules")
	}
	if c := p.agentPrompt(ctx, join, ai.IntentBookCall); !strings.Contains(c, "wants a call or a meeting") || !strings.Contains(c, "USING TOOLS") {
		t.Error("the question about a call lost its rules")
	}
}

// 31 December 2026, "what helps with diabetes": the honest answer was replaced by "I'd rather not
// guess on that one".
func TestAnHonestAnswerAboutAnIllnessIsSent(t *testing.T) {
	m := &scriptedModel{}
	p := scriptedPipeline(m)
	in := widgetTurn("Do you have something for diabetes?")
	honest := "Our products are food supplements, not medicine, and they are not a cure for diabetes. Please keep to your treatment and ask your doctor first."
	if got := answerOf(p, in, honest); !strings.HasPrefix(got, honest) {
		t.Fatalf("the honest answer was changed: %q", got)
	}
	if m.calls() != 0 {
		t.Errorf("%d calls for a rewrite nobody needed", m.calls())
	}
	m.replies = []string{"Our aloe is not a cure. Please ask your doctor first."}
	if got := answerOf(p, in, "Our aloe cures diabetes."); !strings.HasPrefix(got, "Our aloe is not a cure") || m.calls() != 1 {
		t.Errorf("a claim gets one rewrite, and an honest one is sent: %q, %d calls", got, m.calls())
	}
	m.replies = []string{"It really heals."}
	if got := answerOf(p, in, "Our aloe cures diabetes."); !IsFallback(got) {
		t.Errorf("a claim reached the visitor: %q", got)
	}
}
