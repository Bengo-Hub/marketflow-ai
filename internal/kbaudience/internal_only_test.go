package kbaudience

import (
	"context"
	"strings"
	"testing"
)

func TestPublicClause(t *testing.T) {
	if got := PublicClause("kb", false); got != "TRUE" {
		t.Fatalf("private clause = %q", got)
	}
	got := PublicClause("kb", true)
	if !strings.Contains(got, "kb.metadata->>'source'") || !strings.Contains(got, "'market_research'") || !strings.Contains(got, "NOT IN") {
		t.Fatalf("public clause = %q", got)
	}
	if got := PublicClause("", true); !strings.HasPrefix(got, "(COALESCE(metadata->>'source'") || !strings.Contains(got, "metadata->>'internal', '') <> 'true'") {
		t.Fatalf("no alias clause = %q", got)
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
