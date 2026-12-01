package agent

import (
	"testing"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"go.uber.org/zap"
)

// The proposal tools reach only a custom agent run that names them: the portal chat (no allowed
// tools of its own) never sees them, and a run names them on purpose.
func TestProposalToolsOnlyForRunsThatNameThem(t *testing.T) {
	kb := &fakeTool{name: "kb_search", response: "{}"}
	pause := &fakeTool{name: "pause_campaign", response: "{}"}
	loop := New(Config{Client: ai.NewClient("http://127.0.0.1:1", "k", zap.NewNop()), Model: "m",
		Tools: []Tool{kb, pause}, MaxIters: 1, Logger: zap.NewNop()})
	chat := loop.allowedFor(Input{})
	if !chat["kb_search"] || chat["pause_campaign"] {
		t.Fatalf("chat tools %v", chat)
	}
	run := loop.allowedFor(Input{AllowedTools: []string{"pause_campaign"}})
	if !run["pause_campaign"] || run["kb_search"] {
		t.Fatalf("run tools %v", run)
	}
	if !WritingTool("pause_campaign") || !WritingTool("generate_ad_brief") {
		t.Fatal("proposal tools must be withdrawn in a tainted turn")
	}
}
