package ai

import (
	"strings"
	"testing"
)

func TestConversationKeepsTheLastTurnsAndFoldsTheSummaryIntoTheSystem(t *testing.T) {
	hist := []Message{{Role: SummaryRole, Content: "The owner sells shea butter in Kisumu."}}
	for i := 0; i < 10; i++ {
		hist = append(hist, Message{Role: "user", Content: "q"}, Message{Role: "assistant", Content: "a"})
	}
	got := Conversation("You are Vera.", hist, 6, "And the price?")
	if len(got) != 1+6+1 {
		t.Fatalf("len = %d", len(got))
	}
	if got[0].Role != "system" || !strings.HasPrefix(got[0].Content, "You are Vera.") || !strings.Contains(got[0].Content, "shea butter in Kisumu") {
		t.Fatalf("system = %+v", got[0])
	}
	for _, m := range got[1:7] {
		if m.Role == SummaryRole || m.Role == "system" {
			t.Fatalf("summary leaked into the turns: %+v", got)
		}
	}
	if last := got[len(got)-1]; last.Role != "user" || last.Content != "And the price?" {
		t.Fatalf("question = %+v", last)
	}
}

func TestRecapIsBoundedAndKeepsTheNewest(t *testing.T) {
	if Recap(nil, 4, 100, 500) != "" {
		t.Fatal("no history must give no recap")
	}
	hist := []Message{{Role: SummaryRole, Content: "Sells shea butter."}, {Role: "user", Content: "old"}, {Role: "assistant", Content: "older answer"},
		{Role: "user", Content: "Make a poster " + strings.Repeat("long ", 50)}, {Role: "assistant", Content: "Done."}}
	got := Recap(hist, 2, 20, 500)
	if !strings.HasPrefix(got, "Summary: Sells shea butter.") || strings.Contains(got, "old\n") || !strings.Contains(got, "Owner: Make a poster long l…") || !strings.HasSuffix(got, "Assistant: Done.") {
		t.Fatalf("recap = %q", got)
	}
	if got := Recap(hist, 4, 0, 30); len([]rune(got)) != 31 || !strings.HasSuffix(got, "Done.") {
		t.Fatalf("max not kept: %q", got)
	}
}

func TestConversationWithoutSystemOrSummary(t *testing.T) {
	got := Conversation("", []Message{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "hello"}}, 6, "ok")
	if len(got) != 3 || got[0].Role != "user" {
		t.Fatalf("got %+v", got)
	}
	// A summary alone still gives the model the earlier context.
	got = Conversation("", []Message{{Role: SummaryRole, Content: "earlier"}}, 6, "ok")
	if len(got) != 2 || got[0].Role != "system" || !strings.Contains(got[0].Content, "earlier") {
		t.Fatalf("got %+v", got)
	}
}
