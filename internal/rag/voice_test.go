package rag

import (
	"context"
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/google/uuid"
)

// Visitors get the voice block, with humour and language mixing as the business set them; the
// owner's dashboard chat gets none.
func TestVoiceRule(t *testing.T) {
	ctx := context.Background()
	public := ChatInput{PublicMode: true, TenantID: uuid.New()}
	def := (&Pipeline{}).voiceRule(ctx, public)
	for _, want := range []string{"HOW YOU TALK", "humour", "Swahili", "never reuse"} {
		if !strings.Contains(def, want) {
			t.Errorf("default voice lacks %q", want)
		}
	}
	quiet := &Pipeline{voice: func(context.Context, uuid.UUID) Voice { return Voice{Humour: HumourOff} }}
	off := quiet.voiceRule(ctx, public)
	if !strings.Contains(off, "without jokes") || strings.Contains(off, "Swahili") {
		t.Errorf("humour off, no mixing: %s", off)
	}
	if (&Pipeline{}).voiceRule(ctx, ChatInput{}) != "" {
		t.Error("the dashboard chat gets a voice block")
	}
	if !strings.Contains((&Pipeline{}).voiceRule(ctx, ChatInput{Sales: &SalesContext{}}), "HOW YOU TALK") {
		t.Error("a lead's WhatsApp reply gets the voice block")
	}
}

// The 22 December 2026 chat ended two replies in a row with "Have a great day!".
func TestDropRepeatedClosing(t *testing.T) {
	history := []ai.Message{
		{Role: "user", Content: "Ok"},
		{Role: "assistant", Content: "Sure thing. If anything else comes up, just let me know. Have a great day!"},
	}
	got := dropRepeated("You're welcome! The part-time class meets on Saturdays. If anything else comes up, just let me know. Have a great day!", history)
	if got != "You're welcome! The part-time class meets on Saturdays." {
		t.Fatalf("got %q", got)
	}
	// Content is never cut: a one-sentence reply, a new line, or no history stays as it is.
	for _, a := range []string{"Have a great day!", "The class meets on Saturdays. Have a lovely weekend!"} {
		if dropRepeated(a, history) != a {
			t.Errorf("changed %q", a)
		}
	}
	if a := "Hi. Have a great day!"; dropRepeated(a, nil) != a {
		t.Error("no history, nothing dropped")
	}
	// A list item said before is content the visitor asked for again, never a sign-off.
	listed := []ai.Message{{Role: "assistant", Content: "We run:\n- ICDL on Fridays.\n- CCNA on Saturdays."}}
	list := "Sure, again:\n- ICDL on Fridays.\n- CCNA on Saturdays."
	if dropRepeated(list, listed) != list {
		t.Errorf("a list item was cut: %q", dropRepeated(list, listed))
	}
}
