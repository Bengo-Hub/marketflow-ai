package team

import (
	"strings"
	"testing"
)

func TestValidTacticsDropsUnknownAndCaps(t *testing.T) {
	got := ValidTactics([]string{"Strong_CTA", "nope", "strong_cta", "story", "demo", "identity", "contrast"})
	if strings.Join(got, ",") != "strong_cta,story,demo,identity" {
		t.Fatalf("got %v", got)
	}
}

func TestTacticsAndRemixTasks(t *testing.T) {
	if tacticsTask(nil) != "" || remixTask(nil) != "" || remixTask(&RemixStyle{}) != "" {
		t.Fatal("no tactics and no remix add nothing")
	}
	task := tacticsTask([]string{"educate_then_cta"})
	if !strings.Contains(task, "Teach, then recommend") || !strings.Contains(task, "no cure") {
		t.Fatalf("the tactic carries its move and its limit: %q", task)
	}
	r := remixTask(&RemixStyle{HookType: "question", ShotOrder: []string{"hook", "demo", "cta"}})
	if !strings.Contains(r, "never reuse its text") || !strings.Contains(r, "hook > demo > cta") {
		t.Fatalf("got %q", r)
	}
}
