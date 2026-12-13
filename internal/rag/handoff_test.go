package rag

import (
	"strings"
	"testing"
)

// The Codevertex persona's canned lines and the classifier's description of it name Codevertex
// and Digitika (11 Dec 2026: a parent got the generic line). The platform tenant is mapped to
// this persona in the chat handler, whatever its MarketFlow type ("saas").
func TestCodevertexPersonaNamesDigitika(t *testing.T) {
	if got := offTopicMessage("codevertex"); !strings.Contains(got, "Codevertex") {
		t.Errorf("off-topic line: %q", got)
	}
	if got := greetingMessage("codevertex"); !strings.Contains(got, "Codevertex") {
		t.Errorf("greeting: %q", got)
	}
	if got := businessDescription("codevertex"); !strings.Contains(got, "Digitika") || !strings.Contains(got, "parent") {
		t.Errorf("classifier description: %q", got)
	}
	if got := businessDescription("saas"); !strings.Contains(got, "saas") {
		t.Errorf("description for another saas tenant: %q", got)
	}
	if got := businessDescription("salon"); !strings.Contains(got, "salon") {
		t.Errorf("description for a MarketFlow type: %q", got)
	}
}

// A visitor whose question the knowledge base cannot answer is told the team will follow up and
// asked how to reach them; the business's own dashboard chat keeps the plain answer.
func TestUnansweredQuestionIsHandedOff(t *testing.T) {
	public := kbFallback(ChatInput{PublicMode: true, BusinessType: "saas"}, nil)
	if !IsHandoff(public) || !strings.Contains(public, "phone number or email") {
		t.Errorf("public fallback: %q", public)
	}
	if owner := kbFallback(ChatInput{BusinessType: "saas"}, nil); IsHandoff(owner) {
		t.Errorf("owner fallback must not hand off: %q", owner)
	}
	if !IsHandoff(handoffReply("flp")) {
		t.Error("the template handoff must be recognised")
	}
}

// The model is told to hand over unanswerable business questions only on public chats that are
// not a campaign's sales reply or the owner's review.
func TestHandoffRuleOnlyForVisitors(t *testing.T) {
	if r := handoffRule(ChatInput{PublicMode: true}); !strings.Contains(r, HandoffPhrase) {
		t.Errorf("public rule: %q", r)
	}
	for name, in := range map[string]ChatInput{
		"dashboard":    {},
		"owner review": {PublicMode: true, OwnerReview: true},
		"sales reply":  {PublicMode: true, Sales: &SalesContext{}},
	} {
		if r := handoffRule(in); r != "" {
			t.Errorf("%s gets the handoff rule: %q", name, r)
		}
	}
}
