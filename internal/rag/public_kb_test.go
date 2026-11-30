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
