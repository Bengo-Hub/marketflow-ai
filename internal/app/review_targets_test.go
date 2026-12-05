package app

import "testing"

// Paid vision models come before free ones and each gets at most 20 s, so a busy or slow model never
// leaves the review with no time for a working one (every hadia review was skipped, 2026-12-05).
func TestReviewTargetsPaidFirstAndCapped(t *testing.T) {
	got := reviewTargets(`[{"provider":"gemini","model":"gemini-3.8-flash","timeout_seconds":30},{"provider":"openrouter","model":"nvidia/nemotron-3.5-super-vl:free"},{"provider":"openrouter","model":""},{"provider":"anthropic","model":"claude-haiku-4-5"}]`)
	seenFree := false
	for _, tg := range got {
		if tg.Model == "" {
			t.Fatal("a target with no model is kept")
		}
		if tg.TimeoutSeconds <= 0 || tg.TimeoutSeconds > reviewTargetSeconds {
			t.Fatalf("%s has %d s", tg.Model, tg.TimeoutSeconds)
		}
		free := len(tg.Model) > 5 && tg.Model[len(tg.Model)-5:] == ":free"
		if free {
			seenFree = true
		} else if seenFree {
			t.Fatalf("a paid model (%s) comes after a free one: %+v", tg.Model, got)
		}
	}
	if got[0].Model != "gemini-3.8-flash" {
		t.Fatalf("the configured order of paid models is kept: %+v", got)
	}
}
