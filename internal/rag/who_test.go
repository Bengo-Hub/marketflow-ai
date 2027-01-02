package rag

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/speaker"
)

// Whoever asks who answers gets the person's name and the truth about the assistant, in their own
// language, without a model.
func TestWhoAnswers(t *testing.T) {
	const wa = "https://wa.me/254700000001"
	amani := BusinessCard{Name: "Amani Health & Glow", WhatsApp: "+254700000001", Speaker: speaker.Speaker{Name: "Amani", From: "Health & Glow", Line: "Amani from Health & Glow"}}
	joy := BusinessCard{Name: "Joy Otieno", Speaker: speaker.Speaker{Name: "Joy", Line: "Joy, your Forever Health & Wellness Coach"}}
	gifts := BusinessCard{Name: "Zawadi Gifts", Speaker: speaker.Speaker{Name: "Vera", From: "Zawadi Gifts", Line: "Vera from Zawadi Gifts"}}
	for _, c := range []struct {
		card    BusinessCard
		q, want string
	}{
		{amani, "Hi, who am I talking to?", "I'm Amani from Health & Glow, and this is my automated assistant, so you get an answer right away. Would you rather talk to a person? Just say so, or write on WhatsApp: " + wa},
		{joy, "Are you a real person?", "I'm Joy, your Forever Health & Wellness Coach, and this is my automated assistant, so you get an answer right away. Would you rather talk to a person? Just say so."},
		{gifts, "is this a bot", "I'm the automated assistant of Zawadi Gifts, so you get an answer right away. Would you rather talk to a person? Just say so."},
		{amani, "Habari, wewe ni nani?", "Mimi ni Amani kutoka Health & Glow, na huyu ni msaidizi wangu wa kiotomatiki, kwa hivyo unapata jibu mara moja. Ukitaka kuongea na mtu, tuma ujumbe WhatsApp: " + wa},
		{gifts, "wewe ni mtu wa kweli?", "Huyu ni msaidizi wa kiotomatiki wa Zawadi Gifts, kwa hivyo unapata jibu mara moja. Ukitaka kuongea na mtu, niambie tu."},
	} {
		m := &scriptedModel{}
		p := scriptedPipeline(m)
		p.card = foreverCard(c.card)
		got, err := p.Chat(context.Background(), widgetTurn(c.q))
		if err != nil || got.Response != c.want || got.Intent != IntentWho || !FreeAnswer(got) {
			t.Errorf("%q\n got %+v %v\nwant %q", c.q, got, err, c.want)
		}
		if m.calls() != 0 {
			t.Errorf("%q: %d model calls", c.q, m.calls())
		}
		if IsHandoff(c.want) {
			t.Errorf("%q would alert the business", c.q)
		}
		ch, meta, err := p.ChatStream(context.Background(), widgetTurn(c.q))
		if err != nil || meta.Intent != IntentWho {
			t.Fatalf("stream %q: %+v %v", c.q, meta, err)
		}
		if parts := collect(t, ch); len(parts) == 0 || parts[0].Content != c.want {
			t.Errorf("stream %q: %+v", c.q, parts)
		}
	}
}

// "Who are you?" is the first question of somebody who may want to talk: the call button comes with it.
func TestWhoOpensTheCall(t *testing.T) {
	_, answer, next := ask(t, BusinessCard{Name: "Zawadi Gifts"}, ChatInput{TenantID: uuid.New(), Question: "Who are you?", BusinessType: "retail", PublicMode: true}, "never used")
	if !strings.HasPrefix(answer, "I'm the automated assistant of Zawadi Gifts") || next == nil || next.Call == nil || next.Form != nil {
		t.Fatalf("%q: %+v", answer, next)
	}
}

func TestWhoIsAsked(t *testing.T) {
	for q, want := range map[string]bool{
		"Who are you?": true, "what's your name": true, "May I know who I am talking to?": true, "Hello there, who is this?": true,
		"are you human or a robot?": true, "Am I talking to a real person": true, "Are you AI?": true, "unaitwa nani": true, "Naongea na nani": true,
		"Who are you selling to?": false, "I want to talk to a real person": false, "Are you real about the price?": false,
		"who is this product for?": false, "are you a distributor in Kisumu?": false, "what is your name for the kids gel": false,
		"Is this real aloe?": false, "is it real?": false, "Is this real?": false, "ni nani anauza hii": false, "Can I talk to a human": false,
	} {
		if got := asksWho(widgetTurn(q)); got != want {
			t.Errorf("%q: %v", q, got)
		}
	}
	// Only in the chat window of a business's own page.
	wa := widgetTurn("Who are you?")
	wa.Sales = &SalesContext{}
	if asksWho(wa) || asksWho(ChatInput{Question: "Who are you?", BusinessType: "flp"}) {
		t.Error("a lead on WhatsApp and the owner's own chat go on as before")
	}
}
