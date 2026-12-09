package rag

import (
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// The 9 December 2026 case: a lead from a kids' courses ad said "Ok" after the ad template and got
// a sign-off; "Just wanted to know more" got a generic question; "Coding" got adult CCNA prices
// in markdown. With the campaign brief, every one of those turns goes to the model.
func TestSalesTurnsGoToTheModel(t *testing.T) {
	sales := &SalesContext{Channel: "whatsapp", LeadName: "Mary", CampaignName: "Digitika Kids & Teens 6-10", Reply: 1, Cap: 3}
	for _, q := range []string{"Ok", "okay", "hi", "Just wanted to know more", "Coding", "For kids"} {
		if got, ok := templateReply(ChatInput{Question: q, Continuing: true, Sales: sales}, ai.IntentSimpleFAQ); ok {
			t.Fatalf("%q: want the model, got template %q", q, got)
		}
	}
	// A real sign-off still gets the short template.
	if got, ok := templateReply(ChatInput{Question: "Bye", Continuing: true, Sales: sales}, ai.IntentSimpleFAQ); !ok || !strings.Contains(got, "Bye") {
		t.Fatalf("bye: got %q (%v)", got, ok)
	}
}

func TestAckMidConversationGoesToTheModel(t *testing.T) {
	if got, ok := templateReply(ChatInput{Question: "Ok", Continuing: true}, ai.IntentSimpleFAQ); ok {
		t.Fatalf("ok in a running conversation: got template %q", got)
	}
	// A bare "ok" opening a widget chat still gets the short reply.
	if _, ok := templateReply(ChatInput{Question: "ok"}, ai.IntentSimpleFAQ); !ok {
		t.Fatal("a first-turn ok should keep the template")
	}
}

func TestSalesBrief(t *testing.T) {
	if salesBrief(nil) != "" {
		t.Fatal("no sales context, no brief")
	}
	b := salesBrief(&SalesContext{
		Channel: "whatsapp", LeadName: "Mary", Source: "a Facebook lead form",
		CampaignName: "Digitika Kids & Teens 6-10", AdText: "Tech Explorers for ages 6 to 10",
		OfferLink: "https://codevertexafrica.com/digitika?category=kids#courses",
		Reply: 1, Cap: 3, SentLinks: []string{"https://example.com/sent"},
	})
	for _, want := range []string{"Mary", "Digitika Kids", "Tech Explorers", "category=kids", "reply 1 of at most 3", "First reply", "no markdown", "https://example.com/sent"} {
		if !strings.Contains(b, want) {
			t.Fatalf("brief lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(b, "This is your last reply") {
		t.Fatal("not the closing turn")
	}
	if c := salesBrief(&SalesContext{Reply: 3, Cap: 3, Closing: true}); !strings.Contains(c, "This is your last reply") || strings.Contains(c, "First reply") {
		t.Fatalf("closing brief wrong:\n%s", c)
	}
}

func TestPlainChat(t *testing.T) {
	in := "## Courses\n**Tech Explorers** costs __KES 8,000__.\n- 8 weeks\n- Kisumu\n\n\n\nSee [the page](https://codevertexafrica.com/digitika)."
	got := PlainChat(in)
	for _, bad := range []string{"**", "__", "##", "- 8", "\n\n\n"} {
		if strings.Contains(got, bad) {
			t.Fatalf("still has %q: %q", bad, got)
		}
	}
	for _, want := range []string{"Tech Explorers costs KES 8,000.", "8 weeks", "the page: https://codevertexafrica.com/digitika"} {
		if !strings.Contains(got, want) {
			t.Fatalf("lost %q: %q", want, got)
		}
	}
}

func TestIsChatChannel(t *testing.T) {
	for _, c := range []string{"", "whatsapp", "instagram_dm", "facebook_comment", "messenger"} {
		if !IsChatChannel(c) {
			t.Fatalf("%q should be chat", c)
		}
	}
	if IsChatChannel("email") {
		t.Fatal("email is not chat")
	}
}
