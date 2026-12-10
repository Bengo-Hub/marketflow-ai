package rag

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOwnerBrief(t *testing.T) {
	if ownerBrief("  ") != "" {
		t.Fatal("no summary must add nothing to the prompt")
	}
	b := ownerBrief("Registry: Amina's wedding, published")
	if !strings.Contains(b, "VERIFIED ACCOUNT OWNER") || !strings.Contains(b, "Amina's wedding") {
		t.Fatalf("brief = %q", b)
	}
	long := ownerBrief(strings.Repeat("é", maxOwnerBrief))
	if !utf8.ValidString(long) || len(long) > maxOwnerBrief+1000 {
		t.Fatalf("long summary not clipped cleanly (len %d)", len(long))
	}
}
