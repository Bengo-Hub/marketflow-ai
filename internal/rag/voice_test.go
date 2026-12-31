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
	for _, want := range []string{"HOW YOU TALK", "humour", "Swahili", "never reuse", "no tables", "60 words", "Never fill a gap in the knowledge with a guess"} {
		if !strings.Contains(def, want) {
			t.Errorf("default voice lacks %q", want)
		}
	}
	quiet := &Pipeline{voice: func(context.Context, uuid.UUID) Voice { return Voice{Humour: HumourOff} }}
	off := quiet.voiceRule(ctx, public)
	if !strings.Contains(off, "without jokes") || strings.Contains(off, "Reply in the visitor's language") {
		t.Errorf("humour off, no mixing: %s", off)
	}
	if (&Pipeline{}).voiceRule(ctx, ChatInput{}) != "" {
		t.Error("the dashboard chat gets a voice block")
	}
	if !strings.Contains((&Pipeline{}).voiceRule(ctx, ChatInput{Sales: &SalesContext{}}), "HOW YOU TALK") {
		t.Error("a lead's WhatsApp reply gets the voice block")
	}
}

// 31 December 2026: a Swahili question after five English turns was answered in English.
func TestSwahiliMessageIsAnsweredInSwahili(t *testing.T) {
	ctx := context.Background()
	for q, want := range map[string]bool{
		"Nataka kujiunga na biashara, inafanyaje kazi?": true,
		"Bei gani?":                       true,
		"Bei ya Aloe Vera Gel ni ngapi?":  true,
		"Mna delivery mpaka Kisumu?":      true,
		"Nahitaji kitu cha ngozi kavu":    true,
		"bei ya aloe gel ni how much?":    false, // a mix is mirrored by the model
		"How much is the Aloe Vera Gel?":  false,
		"Do you deliver to Kisumu?":       false,
		"Is it good for me and my baby?":  false,
		"I live in La Paz, si senor":      false,
		"":                                false,
		"Hi":                              false,
		"What do you have for dry skin?":  false,
		"Can I join the business tu sana": false,
	} {
		got := strings.Contains((&Pipeline{}).voiceRule(ctx, ChatInput{PublicMode: true, Question: q}), "Their last message is in Swahili")
		if got != want {
			t.Errorf("%q: %v, want %v", q, got, want)
		}
	}
	plain := &Pipeline{voice: func(context.Context, uuid.UUID) Voice { return Voice{} }}
	if strings.Contains(plain.voiceRule(ctx, ChatInput{PublicMode: true, Question: "Bei gani?"}), "last message is in Swahili") {
		t.Error("a business that switched mirroring off keeps its language")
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
	// A second good-day wish in other words goes too.
	if got := dropRepeated("The class meets on Saturdays. Have a lovely weekend!", history); got != "The class meets on Saturdays." {
		t.Errorf("second wish kept: %q", got)
	}
	// Content is never cut: a one-sentence reply, a new line, or no history stays as it is.
	for _, a := range []string{"Have a great day!", "The class meets on Saturdays. See you then!"} {
		if dropRepeated(a, history) != a {
			t.Errorf("changed %q", a)
		}
	}
	if a := "The class meets on Saturdays. Have a lovely weekend!"; dropRepeated(a, []ai.Message{{Role: "assistant", Content: "Hi!"}}) != a {
		t.Error("a first wish was dropped")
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

// 22 December 2026: "Ok" got "...Have a great day!", then "Appreciate" got "Enjoy the rest of
// your day!". After one wish the thank-you gets a smile, or a plain line with the humour off.
func TestThanksAfterAWish(t *testing.T) {
	history := []ai.Message{
		{Role: "user", Content: "Hi...we can enroll but for part time kindly advice"},
		{Role: "assistant", Content: "The CCNA class runs on Saturdays, so it fits part time."},
		{Role: "user", Content: "Ok"},
		{Role: "assistant", Content: "Sure. If anything else comes up, just let me know. Have a great day!"},
	}
	for range 20 {
		in := ChatInput{Question: "Appreciate", History: history, SessionID: uuid.New(), PublicMode: true}
		got := closingReply(in)
		if !contains(thanksAfterWishLines, got) {
			t.Fatalf("Appreciate after a wish: %q", got)
		}
		in.Question = "Asante sana"
		if got := closingReply(in); !contains(thanksAfterWishSwahili, got) {
			t.Fatalf("Asante sana after a wish: %q", got)
		}
		in.Question, in.noJokes = "Appreciate", true
		got = closingReply(in)
		if !contains(thanksLines, got) || farewellWish.MatchString(got) {
			t.Fatalf("humour off, after a wish: %q", got)
		}
	}
	// No wish yet: the ordinary thank-you lines.
	in := ChatInput{Question: "Appreciate", History: history[:2], SessionID: uuid.New()}
	if got := closingReply(in); !contains(thanksLines, got) {
		t.Fatalf("first thank-you: %q", got)
	}
}

func TestFarewellWish(t *testing.T) {
	for _, s := range []string{"Have a great day!", "Enjoy the rest of your day!", "Have a lovely weekend.", "Take care!", "Karibu! Siku njema."} {
		if !farewellWish.MatchString(s) {
			t.Errorf("%q is a wish", s)
		}
	}
	for _, s := range []string{"We could keep thanking each other all day 😄", "The class runs every day.", "Have you got a CV?", "Classes are on Saturday morning."} {
		if farewellWish.MatchString(s) {
			t.Errorf("%q is not a wish", s)
		}
	}
}

// A bare "ok" is not a thank-you: the model is told so.
func TestVoiceRuleForAnOk(t *testing.T) {
	ctx := context.Background()
	ok := (&Pipeline{}).voiceRule(ctx, ChatInput{PublicMode: true, Question: "Ok"})
	if !strings.Contains(ok, `only said "Ok"`) || !strings.Contains(ok, "you're welcome") {
		t.Fatalf("no ok rule: %s", ok)
	}
	if strings.Contains((&Pipeline{}).voiceRule(ctx, ChatInput{PublicMode: true, Question: "What does CCNA cost?"}), "only said") {
		t.Fatal("ok rule on a question")
	}
}

// 22 December 2026 on production: "Ok" still got "Sure thing! If you need anything else, just let
// me know. Have a great day!". A bare "ok" never ends with a goodbye wish.
func TestNoWishAfterAnOk(t *testing.T) {
	ctx := context.Background()
	p := &Pipeline{}
	in := ChatInput{PublicMode: true, Question: "Ok", History: []ai.Message{{Role: "assistant", Content: "The CCNA class runs on Saturdays."}}}
	got := p.filterAndCache(ctx, in, "Sure thing! If you need anything else, just let me know. Have a great day!", nil, false)
	if strings.Contains(got, "great day") || !strings.HasPrefix(got, "Sure thing!") {
		t.Fatalf("got %q", got)
	}
	// A question keeps its wish, and so does the owner's own chat.
	in.Question = "When does the next class start?"
	if a := "It starts on 10 January. Have a great day!"; p.filterAndCache(ctx, in, a, nil, false) != a {
		t.Error("wish dropped from an answer")
	}
	if a := "Sure thing! Have a great day!"; dropWish("Have a great day!") != "Have a great day!" || dropWish(a) != "Sure thing!" {
		t.Errorf("dropWish: %q", dropWish(a))
	}
}
