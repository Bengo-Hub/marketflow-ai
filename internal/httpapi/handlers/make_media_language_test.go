package handlers

import (
	"testing"

	"github.com/bengobox/marketflow-ai/internal/osrun"
)

// The optimiser's "mixed" reaches the Studio as its "mix" code; an unknown language is left out
// so the Studio's own default (the business's ad language) applies.
func TestBriefBodyLanguage(t *testing.T) {
	for lang, want := range map[string]any{"en": "en", "sw": "sw", "mixed": "mix", "fr": nil} {
		run := &osrun.Run{Text: "a poster"}
		run.Entities.Language = lang
		got, ok := briefBody(run, nil, nil)["language"]
		if want == nil {
			if ok {
				t.Errorf("%s: language = %v, want none", lang, got)
			}
			continue
		}
		if got != want {
			t.Errorf("%s: language = %v, want %v", lang, got, want)
		}
	}
}
