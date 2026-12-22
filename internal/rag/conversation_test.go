package rag

import (
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// A conversation under way never hears the introduction again (owner, 8 December 2026).
func TestTemplateReplyNeverReintroduces(t *testing.T) {
	history := []ai.Message{{Role: "user", Content: "Do you deliver?"}, {Role: "assistant", Content: "Yes, within Nairobi."}}
	cases := []struct {
		name    string
		in      ChatInput
		intent  ai.Intent
		want    string // substring; "" means the model answers
		noIntro bool
	}{
		{"bye is a sign-off", ChatInput{Question: "Bye", History: history}, ai.IntentSimpleFAQ, "Bye", true},
		{"thanks with no history", ChatInput{Question: "thanks!"}, ai.IntentSimpleFAQ, "!", true},
		{"hi again", ChatInput{Question: "hello", History: history}, ai.IntentSimpleFAQ, "again", true},
		{"first hello introduces", ChatInput{Question: "hello"}, ai.IntentSimpleFAQ, "I'm Vera", false},
		{"lead hello never introduces", ChatInput{Question: "hi", Continuing: true}, ai.IntentSimpleFAQ, "again", true},
		{"appreciate is a thank-you", ChatInput{Question: "Appreciate", History: history}, ai.IntentProductQA, "!", true},
		{"a Swahili greeting is answered in kind", ChatInput{Question: "Mambo"}, ai.IntentSimpleFAQ, "Poa sana! I'm Vera", false},
		{"off-topic follow-up goes to the model", ChatInput{Question: "share ur no is this you", History: history}, ai.IntentOffTopic, "", true},
		{"off-topic lead first reply goes to the model", ChatInput{Question: "is this you", Continuing: true}, ai.IntentOffTopic, "", true},
		{"a question goes to the model", ChatInput{Question: "how much is it?", History: history}, ai.IntentProductQA, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := templateReply(c.in, c.intent)
			if c.want == "" {
				if ok {
					t.Fatalf("want the model to answer, got template %q", got)
				}
				return
			}
			if !ok || !strings.Contains(got, c.want) {
				t.Fatalf("got %q (%v), want it to contain %q", got, ok, c.want)
			}
			if c.noIntro && strings.Contains(got, "I'm Vera") {
				t.Fatalf("reintroduced: %q", got)
			}
		})
	}
}

// The 22 December 2026 chat: "Ok" got "...Have a great day!", then "Appreciate" got "You're
// welcome! ...Have a great day!" again. A sign-off is never a line Vera already said, a second
// thank-you gets a playful line, and a Swahili one is answered in Swahili.
func TestSignOffsNeverRepeat(t *testing.T) {
	in := ChatInput{Question: "Thank you"}
	first, _ := templateReply(in, ai.IntentSimpleFAQ)
	if !contains(thanksLines, first) {
		t.Fatalf("first thanks: %q", first)
	}
	in.History = []ai.Message{{Role: "user", Content: "Thank you"}, {Role: "assistant", Content: first}}
	in.Question = "Appreciate"
	second, _ := templateReply(in, ai.IntentSimpleFAQ)
	if !contains(thanksAgainLines, second) {
		t.Fatalf("second thanks should be playful: %q", second)
	}
	// Every line of a pool said already: the next pick is still one of them, never empty.
	all := ChatInput{Question: "bye"}
	for _, l := range byeLines {
		all.History = append(all.History, ai.Message{Role: "assistant", Content: l})
	}
	if got := closingReply(all); !contains(byeLines, got) {
		t.Fatalf("exhausted pool: %q", got)
	}
	all.History = []ai.Message{{Role: "assistant", Content: byeLines[0]}, {Role: "assistant", Content: byeLines[1]}}
	if got := closingReply(all); got != byeLines[2] {
		t.Fatalf("an unsaid line comes first: %q", got)
	}
	if got := closingReply(ChatInput{Question: "Asante sana"}); !contains(thanksSwahili, got) {
		t.Fatalf("Swahili thanks: %q", got)
	}
}

func contains(lines []string, s string) bool {
	for _, l := range lines {
		if l == s {
			return true
		}
	}
	return false
}

func TestOutOfScopeMessageSkipsIntroMidConversation(t *testing.T) {
	in := ChatInput{Question: "python code", History: []ai.Message{{Role: "user", Content: "hi"}}}
	if strings.Contains(outOfScopeMessage(in), "I'm Vera") {
		t.Fatal("introduced again mid-conversation")
	}
	if !strings.Contains(outOfScopeMessage(ChatInput{Question: "python code"}), "Vera") {
		t.Fatal("a new conversation should hear who is answering")
	}
}
