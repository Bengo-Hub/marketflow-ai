package app

import (
	"strings"
	"testing"
)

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
	if got[0].Provider != "anthropic" {
		t.Fatalf("Claude is tried first: %+v", got)
	}
}

// A bank statement never goes to a free model, a scanned PDF only to the provider that takes PDFs,
// and a model gets long enough to write out a full page of rows.
func TestDocumentTargets(t *testing.T) {
	raw := `[{"provider":"anthropic","model":"claude-haiku-4-5"},{"provider":"openrouter","model":"x:free"}]`
	photo, pdf := documentTargets(raw, false), documentTargets(raw, true)
	if len(photo) <= len(pdf) || len(pdf) == 0 {
		t.Fatalf("photo %+v pdf %+v", photo, pdf)
	}
	for _, tg := range photo {
		if strings.HasSuffix(tg.Model, ":free") || tg.TimeoutSeconds != documentTargetSeconds {
			t.Errorf("photo target %+v", tg)
		}
	}
	for _, tg := range pdf {
		if tg.Provider != "anthropic" {
			t.Errorf("a PDF goes to %+v", tg)
		}
	}
}
