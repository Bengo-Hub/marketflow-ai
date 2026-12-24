package rag

import (
	"strings"
	"testing"
)

// The agent gets the knowledge found for the visitor's own words: only close chunks, at most
// three, and nothing when none is close (24 December 2026, the part-time ask).
func TestQuestionKnowledge(t *testing.T) {
	chunks := []SearchResult{
		{Category: "digitika_courses", Title: "Part-time study", ChunkText: "AI for Business runs on 3 weekend sessions.", Similarity: 0.71},
		{Category: "digitika_courses", Title: "Code-Starter", ChunkText: "Hybrid with Zoom.", Similarity: 0.62},
		{Category: "faq", Title: "Fees", ChunkText: "Pay by M-Pesa.", Similarity: 0.55},
		{Category: "faq", Title: "Fourth", ChunkText: "Too many.", Similarity: 0.5},
		{Category: "faq", Title: "Far", ChunkText: "Unrelated.", Similarity: 0.2},
	}
	got := questionKnowledge(chunks)
	if !strings.Contains(got, "3 weekend sessions") || !strings.Contains(got, "KNOWLEDGE BASE CONTEXT") {
		t.Fatalf("the closest chunk is missing: %q", got)
	}
	if strings.Contains(got, "Too many") || strings.Contains(got, "Unrelated") {
		t.Fatalf("more than three chunks, or a far one, went in: %q", got)
	}
	if questionKnowledge(chunks[4:]) != "" || questionKnowledge(nil) != "" {
		t.Fatal("a far or empty search must add nothing")
	}
}
