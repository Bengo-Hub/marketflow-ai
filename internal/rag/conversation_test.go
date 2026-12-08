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
		{"bye is a sign-off", ChatInput{Question: "Bye", History: history}, ai.IntentSimpleFAQ, "Bye for now", true},
		{"thanks with no history", ChatInput{Question: "thanks!"}, ai.IntentSimpleFAQ, "welcome", true},
		{"hi again", ChatInput{Question: "hello", History: history}, ai.IntentSimpleFAQ, "Hi again", true},
		{"first hello introduces", ChatInput{Question: "hello"}, ai.IntentSimpleFAQ, "I'm Vera", false},
		{"lead hello never introduces", ChatInput{Question: "hi", Continuing: true}, ai.IntentSimpleFAQ, "Hi again", true},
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

func TestOutOfScopeMessageSkipsIntroMidConversation(t *testing.T) {
	in := ChatInput{Question: "python code", History: []ai.Message{{Role: "user", Content: "hi"}}}
	if strings.Contains(outOfScopeMessage(in), "I'm Vera") {
		t.Fatal("introduced again mid-conversation")
	}
	if !strings.Contains(outOfScopeMessage(ChatInput{Question: "python code"}), "Vera") {
		t.Fatal("a new conversation should hear who is answering")
	}
}
