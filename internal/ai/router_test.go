package ai

import (
	"strings"
	"testing"
)

// The classifier is told the business and that its customers' questions are never off topic.
func TestBusinessScopeRule(t *testing.T) {
	if businessScopeRule("") != "" {
		t.Error("no business, no rule")
	}
	r := businessScopeRule("Codevertex Africa, with Digitika Academy")
	if !strings.Contains(r, "Digitika") || !strings.Contains(r, "NEVER off_topic") || !strings.Contains(r, "support_request") {
		t.Errorf("rule: %q", r)
	}
}
