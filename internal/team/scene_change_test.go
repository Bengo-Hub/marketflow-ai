package team

import (
	"context"
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

// The owner's change of one scene (2026-12-05): the model rewrites the visual with the change;
// a failed model leaves the owner's own words in charge, never the old scene alone.
func TestChangeVisualFollowsTheOwner(t *testing.T) {
	rt, _ := newRuntime(promptopt.TaskSpec{}, func(sys, user string) string {
		if strings.Contains(sys, "following the owner's change") && strings.Contains(user, "lit screen") {
			return `{"visual":"At the gift counter, a bride holds her phone the right way up, its lit screen showing the payment."}`
		}
		return "{}"
	}, nil)
	s := Scene{ID: "s4", Visual: "A couple rides in a matatu holding a phone.", Voiceover: "Pay with M-Pesa.", Setting: "hadia gift shop"}
	got := rt.ChangeVisual(context.Background(), s, "show the phone with a lit screen, at the gift counter")
	if !strings.Contains(got, "gift counter") || strings.Contains(got, "matatu") {
		t.Fatalf("visual = %q", got)
	}
	rt, _ = newRuntime(promptopt.TaskSpec{}, func(string, string) string { return failReply }, nil)
	if got := rt.ChangeVisual(context.Background(), s, "the bride pays at the gift counter at home"); got != "the bride pays at the gift counter at home" {
		t.Fatalf("a failed model keeps the owner's words: %q", got)
	}
	if got := rt.ChangeVisual(context.Background(), s, "brighter light"); !strings.Contains(got, "matatu") || !strings.HasSuffix(got, "brighter light") {
		t.Fatalf("a short change is added to the old visual: %q", got)
	}
	var none *Runtime
	if got := none.ChangeVisual(context.Background(), s, ""); got != s.Visual {
		t.Fatalf("no change keeps the visual: %q", got)
	}
}
