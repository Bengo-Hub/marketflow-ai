package rag

import (
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/ai"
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

// A visitor whose question the knowledge base cannot answer hears that it will be confirmed for them,
// and is asked where to send it: by the form in the chat window, in words where none can open. The
// business's own dashboard chat keeps the plain answer.
func TestUnansweredQuestionIsHandedOff(t *testing.T) {
	public := kbFallback(ChatInput{PublicMode: true, BusinessType: "saas"}, nil)
	if !IsHandoff(public) || !strings.Contains(public, "form below") || strings.Contains(public, "team") {
		t.Errorf("public fallback: %q", public)
	}
	closed := kbFallback(ChatInput{PublicMode: true, BusinessType: "saas", NoForm: true}, nil)
	if !IsHandoff(closed) || strings.Contains(closed, "form below") || !strings.Contains(closed, "phone number or email") {
		t.Errorf("fallback after the form was closed: %q", closed)
	}
	if owner := kbFallback(ChatInput{BusinessType: "saas"}, nil); IsHandoff(owner) {
		t.Errorf("owner fallback must not hand off: %q", owner)
	}
	for _, line := range handoffLines {
		if !IsHandoff(line) {
			t.Errorf("a template handoff must be recognised: %q", line)
		}
	}
}

// A handoff in the model's own words is still recognised, so the business is alerted; an answer
// that only mentions the team is not one. The contact details are given once a conversation.
func TestHandoffInOwnWords(t *testing.T) {
	for _, s := range []string{
		"Good one! I've passed this on to the team and they'll get back to you. What's your number?",
		"I've flagged it with our team, someone will reach out shortly.",
		"Nimeshare swali lako... I've forwarded your question to the team.",
		"Yes, we do that. I'll confirm the exact price and send it to you.",
		"I\u2019ll quickly confirm the dates for you.",
		"Sawa, nitakuthibitishia bei ya leo.",
		"Of course. I'll arrange for you to speak with a person directly.",
	} {
		if !IsHandoff(s) {
			t.Errorf("not recognised: %q", s)
		}
	}
	for _, s := range []string{
		"Check the form below and tap Submit; our team follows up by email.",
		"Our team runs the CCNA class on Saturdays.",
		"The exact charge is confirmed before you pay.",
		"I'll send you the total with delivery once you fill in the form below.",
	} {
		if IsHandoff(s) {
			t.Errorf("recognised by mistake: %q", s)
		}
	}
	in := ChatInput{PublicMode: true, BusinessType: "codevertex"}
	first := handoffReply(in)
	if !strings.Contains(first, "info@codevertexafrica.com") {
		t.Fatalf("first handoff gives the contacts: %q", first)
	}
	in.History = []ai.Message{{Role: "assistant", Content: first}}
	second := handoffReply(in)
	if strings.Contains(second, "info@codevertexafrica.com") || second == first {
		t.Fatalf("second handoff repeats itself: %q", second)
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
		"applicant":    {PublicMode: true, applicant: "attachment"},
	} {
		if r := handoffRule(in); r != "" {
			t.Errorf("%s gets the handoff rule: %q", name, r)
		}
	}
}
