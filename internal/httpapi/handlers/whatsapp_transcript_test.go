package handlers

import (
	"encoding/json"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/team"
	"github.com/google/uuid"
)

// An owner's conversation with the team is one session per user and channel, kept small by
// compaction and removed by the 30-day retention job after it goes quiet, so it continues
// after hours or days away.
func TestTeamSessionID(t *testing.T) {
	a := teamSessionID("t1", "u1", channelWhatsApp)
	if a != teamSessionID("t1", "u1", channelWhatsApp) {
		t.Fatal("same user and channel: one session")
	}
	if a == teamSessionID("t1", "u1", channelTeam) || a == teamSessionID("t1", "u2", channelWhatsApp) || a == teamSessionID("t2", "u1", channelWhatsApp) {
		t.Fatal("another channel, user or tenant has its own session")
	}
	if a == leadSessionID("t1", "u1") {
		t.Fatal("assistant and lead sessions never collide")
	}
	if teamSessionID("t1", "", channelTeam) != uuid.Nil {
		t.Fatal("no user: no shared session")
	}
}

// The conversation keeps Vera's answer, else the clarifying question, else the steps in short.
func TestTurnAnswer(t *testing.T) {
	if got := turnAnswer(askResponse{Answer: "Open 8 to 6.", Result: &team.Result{Question: "q"}}); got != "Open 8 to 6." {
		t.Fatalf("answer: %q", got)
	}
	if got := turnAnswer(askResponse{Result: &team.Result{Question: "Which product?"}}); got != "Which product?" {
		t.Fatalf("question: %q", got)
	}
	res := &team.Result{Steps: []team.Step{
		{Member: "content", Playbook: "copywriting", Output: json.RawMessage(`{"headline":"Soft skin"}`)},
		{Member: "seo", Playbook: "seo-audit", Error: "skipped"},
	}}
	if got := turnAnswer(askResponse{Result: res}); got != `content (copywriting): {"headline":"Soft skin"}` {
		t.Fatalf("steps: %q", got)
	}
	if turnAnswer(askResponse{}) != "" {
		t.Fatal("nothing to keep")
	}
}
