package ai

import "testing"

// An existing customer who cannot reach their account, registry or order gets support, never a
// lead form (7 December 2026).
func TestHeuristicClassifyAccountHelp(t *testing.T) {
	for _, q := range []string{
		"I can't access my gift registry",
		"I cannot log in to my account",
		"Forgot my password",
		"I can't find my registry",
	} {
		c, ok := HeuristicClassify(q)
		if !ok || c.Intent != IntentSupportRequest {
			t.Fatalf("%q: got %v %v, want support_request", q, c.Intent, ok)
		}
	}
}
