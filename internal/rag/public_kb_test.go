package rag

import (
	"strings"
	"testing"
)

// The public search (widget, /p, /f, lead reply) leaves the market research entry out; the
// owner's own search keeps it.
func TestKBSearchSQLPublic(t *testing.T) {
	if pub := kbSearchSQL(true); !strings.Contains(pub, "'market_research'") {
		t.Fatalf("public search keeps market research:\n%s", pub)
	}
	if priv := kbSearchSQL(false); strings.Contains(priv, "market_research") {
		t.Fatalf("owner search drops market research:\n%s", priv)
	}
	if audienceOf(ChatInput{PublicMode: true}) == audienceOf(ChatInput{}) {
		t.Fatal("public and owner KB results share a cache audience")
	}
}

// The search is exact over the tenant's rows: an ORDER BY straight on the vector distance lets
// the ivfflat index scan one list before the tenant filter, which returned 0 of 5 rows for "Can I
// study part-time or on weekends at Digitika?" (24 December 2026).
func TestKBSearchSQLIsExact(t *testing.T) {
	q := kbSearchSQL(true)
	if !strings.Contains(q, "AS MATERIALIZED") || !strings.Contains(q, "ORDER BY distance") {
		t.Fatalf("not an exact search over the tenant's rows:\n%s", q)
	}
	if strings.Contains(q, "ORDER BY e.embedding") {
		t.Fatalf("the index can take the search again:\n%s", q)
	}
}
