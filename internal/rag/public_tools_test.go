package rag

import (
	"strings"
	"testing"
)

// A public run's prompt names only the tools it has, and rules out the owner's private ones.
func TestPublicToolRule(t *testing.T) {
	got := publicToolRule([]string{"book_meeting", "kb_search"})
	for _, want := range []string{"You can call only: book_meeting, kb_search.", "query_service_data", "does not exist in this chat", "kb_search"} {
		if !strings.Contains(got, want) {
			t.Errorf("rule lacks %q:\n%s", want, got)
		}
	}
	none := publicToolRule(nil)
	if !strings.Contains(none, "You can call only: none.") || strings.Contains(none, "(kb_search)") {
		t.Errorf("no tools:\n%s", none)
	}
}
