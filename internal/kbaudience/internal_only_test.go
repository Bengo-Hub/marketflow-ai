package kbaudience

import (
	"context"
	"strings"
	"testing"
)

func TestPublicClause(t *testing.T) {
	if got := PublicClause("kb", "$2", false); got != "TRUE" {
		t.Fatalf("private clause = %q", got)
	}
	got := PublicClause("kb", "$2", true)
	if !strings.Contains(got, "kb.metadata->>'source'") || !strings.Contains(got, "'market_research'") || !strings.Contains(got, "NOT IN") {
		t.Fatalf("public clause = %q", got)
	}
	if got := PublicClause("", "$1", true); !strings.HasPrefix(got, "(COALESCE(metadata->>'source'") || !strings.Contains(got, "metadata->>'internal', '') <> 'true'") {
		t.Fatalf("no alias clause = %q", got)
	}
}

// Codevertex's own product texts reach its own visitors only (28 December 2026: a Forever
// distributor's visitor was told how the Treasury ledger works). The shared Forever sets stay.
func TestPublicClauseKeepsPlatformTextsHome(t *testing.T) {
	got := PublicClause("kb", "$2", true)
	for _, want := range []string{"kb.scope <> 'platform'", "kb.tenant_id = $2", "= 'flp_'"} {
		if !strings.Contains(got, want) {
			t.Errorf("public clause lacks %q:\n%s", want, got)
		}
	}
	if got := PublicClause("", "$1", true); !strings.Contains(got, "OR tenant_id = $1") {
		t.Errorf("no alias clause = %q", got)
	}
}

func TestPublicContext(t *testing.T) {
	if Public(context.Background()) {
		t.Fatal("plain context reads as public")
	}
	if !Public(WithPublic(context.Background())) {
		t.Fatal("WithPublic not read back")
	}
}
