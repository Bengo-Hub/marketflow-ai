package rag

import (
	"strings"
	"testing"
)

func TestWithHelpLink(t *testing.T) {
	chunks := []SearchResult{
		{Title: "Pricing", Similarity: 0.5},
		{Title: "Release, give away or move a reserved gift", Similarity: 0.82, HelpURL: "https://hadiafrica.com/help/manage-reservations"},
	}
	got := withHelpLink("Open the gift log and tap Release.", chunks)
	if !strings.HasSuffix(got, "More help: [Release, give away or move a reserved gift](https://hadiafrica.com/help/manage-reservations)") {
		t.Fatalf("got %q", got)
	}
	if again := withHelpLink(got, chunks); again != got {
		t.Fatal("an answer that already links the article is left alone")
	}
	for name, c := range map[string][]SearchResult{
		"too far":    {{Title: "x", Similarity: 0.3, HelpURL: "https://hadiafrica.com/help/x"}},
		"not https":  {{Title: "x", Similarity: 0.9, HelpURL: "http://hadiafrica.com/help/x"}},
		"no article": {{Title: "x", Similarity: 0.9}},
		"none":       nil,
	} {
		if out := withHelpLink("Answer.", c); out != "Answer." {
			t.Errorf("%s: %q", name, out)
		}
	}
}
