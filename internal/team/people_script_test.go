package team

import (
	"strings"
	"testing"
)

// The writer is told the market's people, so visuals describe them (owner, 2026-12-05).
func TestScriptTaskNamesTheMarketsPeople(t *testing.T) {
	task := scriptTask(VideoScriptRequest{Offering: "POS System", Seconds: 30, People: "Black Kenyan"})
	if !strings.Contains(task, "The brand's market is Black Kenyan people") || !strings.Contains(task, "a Black Kenyan cashier") {
		t.Fatalf("task lacks the people line:\n%s", task)
	}
	if strings.Contains(scriptTask(VideoScriptRequest{Offering: "POS System", Seconds: 30}), "The brand's market is") {
		t.Fatal("people line written with no people given")
	}
}
