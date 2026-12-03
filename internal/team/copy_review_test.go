package team

import (
	"context"
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

func copyTC() TenantContext {
	return TenantContext{BusinessType: "generic",
		MarketingContext: `{"positioning":"Shea butter lotion made in Kisumu","banned_claims":["dermatologist approved"]}`}
}

// Poster words: a law the facts do not back fails when the model confirms it, with honest lines;
// a banned claim fails whatever the model says; clean words and a model that does not answer pass.
func TestReviewCopy(t *testing.T) {
	ctx := context.Background()
	calls := 0
	fail := `{"pass":false,"claim":"the best lotion in Kenya","reason":"Nothing in your facts shows it is the best.","headline":"Shea lotion made in Kisumu","subline":"","cta":"Order on WhatsApp"}`
	rt, _ := newRuntime(promptopt.TaskSpec{}, func(sys, user string) string {
		calls++
		if !strings.Contains(user, "POSTER WORDS") || !strings.Contains(user, "Shea butter lotion made in Kisumu") {
			t.Errorf("the model did not get the facts and the words: %s", user)
		}
		if strings.Contains(user, "best") {
			return fail
		}
		return `{"pass":true}`
	}, fitDecider{})

	v := rt.ReviewCopy(ctx, copyTC(), CopyLines{Headline: "The best lotion in Kenya", CTA: "Order on WhatsApp"})
	if v.OK || v.Honest.Headline != "Shea lotion made in Kisumu" || !strings.Contains(v.Message, "Try: Shea lotion made in Kisumu") ||
		!strings.Contains(v.Message, "Nothing was charged") {
		t.Fatalf("unbacked best: %+v", v)
	}

	if v := rt.ReviewCopy(ctx, copyTC(), CopyLines{Headline: "Soft skin, made in Kisumu", CTA: "Order on WhatsApp"}); !v.OK {
		t.Fatalf("clean words refused: %+v", v)
	}

	// A banned claim fails even when the model passes it.
	if v := rt.ReviewCopy(ctx, copyTC(), CopyLines{Headline: "Dermatologist approved lotion"}); v.OK || !strings.Contains(v.Message, "dermatologist approved") {
		t.Fatalf("banned claim: %+v", v)
	}

	// A video ad's on-screen captions go in the same one call; a failing caption says "video".
	before := calls
	v = rt.ReviewCopy(ctx, copyTC(), CopyLines{Headline: "Soft skin", Captions: []string{"Made in Kisumu", "The best lotion in Kenya"}, Kind: CopyVideo})
	if v.OK || calls != before+1 || !strings.HasPrefix(v.Message, "Before I make this video") {
		t.Fatalf("failing caption: %+v calls %d", v, calls-before)
	}

	// No words: no model call.
	before = calls
	if v := rt.ReviewCopy(ctx, copyTC(), CopyLines{});!v.OK || calls != before {
		t.Fatalf("empty words: %+v calls %d", v, calls-before)
	}

	// The model does not answer: a law finding alone is advice, so the words pass.
	quiet, _ := newRuntime(promptopt.TaskSpec{}, func(string, string) string { return "not json" }, fitDecider{})
	if v := quiet.ReviewCopy(ctx, copyTC(), CopyLines{Headline: "The best lotion in Kenya"}); !v.OK {
		t.Fatalf("unconfirmed law finding refused: %+v", v)
	}
}
