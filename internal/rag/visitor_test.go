package rag

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/speaker"
)

// What visitors of a Forever distributor's page really typed on 28 and 29 December 2026.
func TestUnreadableTellsMashFromFastTyping(t *testing.T) {
	mash := []string{"B", "Kkkk", "Mzz my. B zbm", "Bcjxud", "Jnbb", "Mmmmnkkk rkknjk", "Gcz--7", "Mhx..8=98..,",
		".m ,.788889vm=b =bxm al=,.,  ..98.,9", "Qrtggahgshgdhhshhddhhdjwrt", "Qerryyyuugvhfuhjjjjg",
		".. No iiiiiioiji7iiiioiooo Olly h hi", "...", "7"}
	for _, q := range mash {
		if !unreadable(q, false) {
			t.Errorf("%q should be asked about again", q)
		}
	}
	words := []string{"Book a call", "What products do you offer?", "Make ups", "Vitimeti", "I really need your help", "Im new", "Why",
		"Gem", "pono", ". Mm. Been", "Num n num me tobb", "Dj chigondo", "Apply loan", "Loan", "How does the business work?",
		"How shall it be done through online and how shall be paid", "bei gani", "nataka dawa ya ngozi", "ksh ngapi", "hiiii", "pleaseeee help",
		"015", "0712 345 678", "jane@example.com", "https://example.com/x", "सहायता", "CCTV", "strengths", "Ng'ombe"}
	for _, q := range words {
		if unreadable(q, false) {
			t.Errorf("%q is something a person can mean", q)
		}
	}
	// In a conversation a letter, a number or a laugh can be an answer.
	for _, q := range []string{"B", "2", "Kkkk", "hahaha", "👍", "ok"} {
		if unreadable(q, true) {
			t.Errorf("%q can be an answer in a conversation", q)
		}
	}
	if !unreadable("Bcjxud", true) {
		t.Error("mash stays mash in a conversation")
	}
}

func widgetTurn(q string) ChatInput {
	return ChatInput{TenantID: uuid.New(), Question: q, BusinessType: "flp", PublicMode: true}
}

func foreverCard(c BusinessCard) func(context.Context, uuid.UUID) BusinessCard {
	return func(context.Context, uuid.UUID) BusinessCard { return c }
}

// Mash is answered with a friendly question, without a model, on both paths; never twice the same.
func TestMashIsAskedAboutWithoutAModel(t *testing.T) {
	m := &scriptedModel{}
	p := scriptedPipeline(m)
	in := widgetTurn("Bcjxud")
	res, err := p.Chat(context.Background(), in)
	if err != nil || res.Intent != IntentUnclear || !contains(unclearLines["flp"], res.Response) {
		t.Fatalf("chat: %+v %v", res, err)
	}
	if !FreeAnswer(res) {
		t.Error("a mash reply costs no credit")
	}
	ch, meta, err := p.ChatStream(context.Background(), in)
	if err != nil || meta.Intent != IntentUnclear {
		t.Fatalf("stream: %+v %v", meta, err)
	}
	if got := collect(t, ch); len(got) == 0 || got[0].Content == "" {
		t.Fatalf("the stream said nothing: %+v", got)
	}
	in.History = []ai.Message{{Role: "user", Content: "Jnbb"}, {Role: "assistant", Content: res.Response}}
	again, _ := p.Chat(context.Background(), in)
	if again.Response == res.Response {
		t.Errorf("the same line twice: %q", again.Response)
	}
	if m.calls() != 0 {
		t.Errorf("%d model calls for keyboard mash", m.calls())
	}
	// The owner's own chat and a lead on WhatsApp go on as before.
	if unclear(ChatInput{Question: "Bcjxud", BusinessType: "flp"}) || unclear(ChatInput{Question: "Bcjxud", PublicMode: true, OwnerReview: true}) {
		t.Error("only the chat window asks again by a fixed line")
	}
}

// A person speaks for the business (owner, 1 January 2027: "I'm Herine Health & Glow" makes no sense).
func TestSpeaker(t *testing.T) {
	say := func(card BusinessCard, sales *SalesContext, text string) string {
		return spoken(&ChatResult{Response: text}, ChatInput{PublicMode: true, Sales: sales, card: card}).Response
	}
	amani := BusinessCard{Name: "Amani Health & Glow", Speaker: speaker.Speaker{Name: "Amani", From: "Health & Glow", Line: "Amani from Health & Glow"}}
	if got := say(amani, &SalesContext{LeadName: "Joy"}, "Hi Joy, I'm Vera from Amani Health & Glow."); got != "Hi Joy, I'm Amani from Health & Glow." {
		t.Errorf("a WhatsApp reply: %q", got)
	}
	if got := say(amani, &SalesContext{LeadName: "Vera Atieno"}, "Hi Vera, the gel is in stock."); got != "Hi Vera, the gel is in stock." {
		t.Errorf("a customer called Vera: %q", got)
	}
	if spoken(nil, ChatInput{}) != nil {
		t.Error("no reply stays no reply")
	}
	// A distributor who trades under their own name is greeted as a person.
	in := widgetTurn("Hello")
	in.BusinessType, in.carded = "flp", true
	in.card = BusinessCard{Name: "Amani Otieno", Speaker: speaker.Speaker{Name: "Amani", Line: "Amani, your Forever Health & Wellness Coach"}}
	if got := visitorGreeting(in, ""); !strings.HasPrefix(got, "Hello! I'm Amani, your Forever Health & Wellness Coach. ") {
		t.Errorf("greeting: %q", got)
	}
	if got := visitorGreeting(in, "Poa sana!"); !strings.HasPrefix(got, "Poa sana! Mimi ni Amani, karibu! ") {
		t.Errorf("Swahili greeting: %q", got)
	}
	in.card = amani
	if got := visitorGreeting(in, ""); !strings.HasPrefix(got, "Hello! Welcome to Amani Health & Glow. ") {
		t.Errorf("a business is a place to be welcomed to: %q", got)
	}
}

// The fixed replies on a business's page name the business and give a way to reach it.
func TestVisitorTemplates(t *testing.T) {
	card := BusinessCard{Name: "Amani Aloe", WhatsApp: "+254 700 000 001", Booking: "https://example.com/book/amani"}
	turn := func(q string) ChatInput {
		in := widgetTurn(q)
		in.card, in.carded = card, true
		return in
	}
	banned := []string{"FBO", "FLP", "expertise", "Vera", "Forever Living Products"}
	check := func(name, got string, wants ...string) {
		t.Helper()
		for _, w := range wants {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", name, got, w)
			}
		}
		for _, b := range banned {
			if strings.Contains(got, b) {
				t.Errorf("%s: %q says %q", name, got, b)
			}
		}
	}

	got, ok := templateReply(turn("Hello"), ai.IntentSimpleFAQ)
	check("greeting", got, "Amani Aloe")
	if !ok {
		t.Error("a greeting needs no model")
	}
	got, _ = templateReply(turn("Mambo"), ai.IntentSimpleFAQ)
	check("Swahili greeting", got, "Poa sana!", "Karibu Amani Aloe")

	got, ok = templateReply(turn("Book a call"), ai.IntentBookCall)
	check("call", got, "form below", card.Booking)
	if !ok || IsHandoff(got) {
		t.Errorf("a call ask opens the form, it is no handover: %q", got)
	}
	// A time or a number in the message is for the model to act on.
	if got, ok := templateReply(turn("Call me at 10 on 0712 345 678"), ai.IntentBookCall); ok {
		t.Errorf("details need more than a fixed line: %q", got)
	}

	got, _ = templateReply(turn("I want to talk to a person"), ai.IntentEscalate)
	check("person", got, "phone number", "https://wa.me/254700000001")
	if !IsHandoff(got) {
		t.Errorf("the business is not alerted: %q", got)
	}
	in := turn("someone call me please")
	in.History = []ai.Message{{Role: "user", Content: "0712 345 678"}, {Role: "assistant", Content: "Thank you."}}
	if got, _ = templateReply(in, ai.IntentEscalate); strings.Contains(got, "phone number") {
		t.Errorf("asked again for a number the visitor gave: %q", got)
	}

	check("declined", outOfScopeMessage(turn("give me forex signals")), "sorry")
	check("no answer", contactFor(turn("x")), "https://wa.me/254700000001")

	// Nothing known about the business: still a whole sentence, no empty name.
	bare := widgetTurn("Hello")
	if got, _ := templateReply(bare, ai.IntentSimpleFAQ); strings.Contains(got, "  ") || strings.Contains(got, "to .") {
		t.Errorf("a gap where the name goes: %q", got)
	}
	// A local number gives no guessed link.
	if l := (BusinessCard{WhatsApp: "0712345678"}).whatsAppLink(); l != "" {
		t.Errorf("guessed the country: %q", l)
	}
}

// The classifier model called these off topic, and each visitor was told that they were "outside my
// expertise". Now the model reads them; the keyword rules still turn football away.
func TestAMisspeltWordIsNotTurnedAway(t *testing.T) {
	for _, q := range []string{"Vitimeti", "Make ups", "Gem", "I really need your help", "Why", "Loan"} {
		if got, ok := templateReply(widgetTurn(q), ai.IntentOffTopic); ok {
			t.Errorf("%q got the fixed line %q", q, got)
		}
	}
	const known = "what is the weather today"
	if c, ok := ai.HeuristicClassify(known); !ok || c.Intent != ai.IntentOffTopic {
		t.Skip("the keyword rules no longer hold the weather")
	}
	if got, ok := templateReply(widgetTurn(known), ai.IntentOffTopic); !ok || !contains(declineLines["flp"], got) {
		t.Errorf("weather: %q %v", got, ok)
	}
}

// The visitor prompt speaks for the business, not for the company and not to the owner.
func TestVisitorPrompt(t *testing.T) {
	m := &scriptedModel{replies: []string{"We have aloe drinks and skin care. What do you need?"}}
	p := scriptedPipeline(m)
	p.card = foreverCard(BusinessCard{Name: "Amani Aloe"})
	ch, _, err := p.ChatStream(context.Background(), func() ChatInput {
		in := widgetTurn("What products do you offer?")
		in.History = []ai.Message{{Role: "user", Content: "hi"}, {Role: "assistant", Content: "Hello!"}}
		return in
	}())
	if err != nil {
		t.Fatal(err)
	}
	collect(t, ch)
	sys := m.systems[len(m.systems)-1]
	for _, w := range []string{"Amani Aloe", "independent Forever Living distributor", "READING THE VISITOR", "You cannot take an order", "MARKETING LAWS."} {
		if !strings.Contains(sys, w) {
			t.Errorf("the prompt lacks %q", w)
		}
	}
	for _, bad := range []string{"your FBO", "Forever Living Products assistant"} {
		if strings.Contains(sys, bad) {
			t.Errorf("the prompt still says %q", bad)
		}
	}
	// The owner's own chat keeps its prompt, and Codevertex's site keeps its persona.
	owner := p.answerPrompt(context.Background(), ChatInput{BusinessType: "flp"}, ai.IntentProductQA, nil)
	if strings.Contains(owner, "You answer the people who visit") {
		t.Error("the signed-in owner got the visitor prompt")
	}
	if _, ok := visitorVoice(ChatInput{BusinessType: "codevertex", PublicMode: true}); ok {
		t.Error("Codevertex's own site changed its prompt")
	}
	// With tools the rule against promising a booking is gone, and a given number is not asked for again.
	in := widgetTurn("0712 345 678")
	in.toolRun = true
	if r := readingRule(in); strings.Contains(r, "You cannot take an order") || !strings.Contains(r, "do not ask for a number again") {
		t.Errorf("tool run rule: %s", r)
	}
	if readingRule(ChatInput{BusinessType: "flp"}) != "" {
		t.Error("the owner's chat has no visitor rule")
	}
}

// An answer to a message with the visitor's own number is never kept for the next visitor.
func TestAnswersToAPersonAreNotReused(t *testing.T) {
	for _, q := range []string{"My number is 0712 345 678, price of aloe gel?", "write to jane@example.com"} {
		if !personal(widgetTurn(q)) {
			t.Errorf("%q holds the visitor's own details", q)
		}
	}
	if personal(widgetTurn("price of aloe gel")) {
		t.Error("a plain question is nobody's own")
	}
}

// Forever's required notes stand under a claim, once in a conversation, and never under a refusal.
func TestNotesOnceInAConversation(t *testing.T) {
	p := scriptedPipeline(&scriptedModel{})
	in := widgetTurn("does it help digestion?")
	claim := "Our aloe drink supports digestive wellness."
	first := p.applyFilter(claim, in)
	if !strings.Contains(first, "Food and Drug Administration") {
		t.Fatalf("a claim without its note: %q", first)
	}
	in.History = []ai.Message{{Role: "user", Content: "hi"}, {Role: "assistant", Content: first}}
	if again := p.applyFilter(claim, in); strings.Contains(again, "Food and Drug Administration") {
		t.Errorf("the note came twice: %q", again)
	}
	if got := p.applyFilter("We don't do loans here, sorry. Would you like a product or the business?", widgetTurn("Loan")); strings.Contains(got, "Food and Drug") || strings.Contains(got, "income") {
		t.Errorf("a refusal carries a note: %q", got)
	}
}
