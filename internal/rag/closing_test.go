package rag

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/salesplay"
)

func step(key, topic, title string) salesplay.Step {
	return salesplay.Step{Key: key, Topics: []string{topic}, Goal: "goal of " + key, Title: title, Benefit: "benefit of " + key, Button: "Go", Done: "On {phone}.",
		Ask: salesplay.Field{Name: "wants", Label: "What?"}}
}

// foreverSales is a small play of the shape marketflow-api sends.
func foreverSales() BusinessCard {
	return BusinessCard{Name: "Amani Aloe", WhatsApp: "+254 700 000 001", Booking: "https://example.com/book/amani", Shop: "https://shop.foreverliving.com/retail/entry/Shop.do?distribID=1",
		Sales: salesplay.Sales{
			Video: "https://www.youtube.com/watch?v=abcdefghijk", Privacy: "https://example.com/privacy",
			Items: []salesplay.Item{
				{Name: "Toothgel", Price: "KES 1,372", Link: "https://shop.foreverliving.com/retail/entry/Shop.do?itemCode=028&distribID=1"},
				{Name: "Avocado Face & Body Soap", Price: "KES 1,086", OutOfStock: true},
			},
			Play: salesplay.Play{
				Delivery: "Yes, we deliver to every part of Kenya and across East Africa.",
				Couriers: []salesplay.Courier{
					{Name: "Easy Coach", Price: "about KES 300", Towns: []string{"Kisumu"}, Note: "collected at its office in the town"},
					{Name: "G4S", Price: "about KES 490"},
					{Name: "Cross-border courier", Towns: []string{"Uganda", "Kampala"}},
				},
				Proof: []salesplay.Proof{{Text: "A rally in Stockholm brought 15,000 people together.", Source: "ThisDay, 2019"}},
				Steps: []salesplay.Step{step("price", salesplay.TopicBuy, "Get the full price"), step("match", salesplay.TopicAdvice, "Let me pick"),
					step("ingredients", salesplay.TopicHealth, "Take the list to your doctor"),
					{Key: "call", Topics: []string{salesplay.TopicBusiness}, Goal: "a call", Title: "Talk to an owner"}},
			},
		}}
}

// ask runs one widget turn and gives the prompt the model got, the answer the visitor reads and what
// opens under it.
func ask(t *testing.T, card BusinessCard, in ChatInput, reply string) (prompt, answer string, next *Next) {
	t.Helper()
	m := &scriptedModel{replies: []string{reply, reply}}
	p := scriptedPipeline(m)
	p.card = foreverCard(card)
	ch, meta, err := p.ChatStream(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range collect(t, ch) {
		if d.Type == "replace" {
			answer = ""
		}
		answer += d.Content
	}
	if n := len(m.systems); n > 0 {
		prompt = m.systems[n-1]
	}
	return prompt, answer, meta.NextFor(answer)
}

func has(t *testing.T, name, text string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			t.Errorf("%s: lacks %q", name, w)
		}
	}
}

func hasNot(t *testing.T, name, text string, bad ...string) {
	t.Helper()
	for _, w := range bad {
		if strings.Contains(text, w) {
			t.Errorf("%s: has %q", name, w)
		}
	}
}

// The questions of 31 December 2026 and what each one is answered from now.
func TestForeverVisitorsAreAnsweredFromTheSalesPlay(t *testing.T) {
	card := foreverSales()

	p, _, next := ask(t, card, widgetTurn("Do you deliver to Kisumu?"), "Yes, we deliver to Kisumu.")
	has(t, "delivery to a town", p, "Delivery to Kisumu: yes", "Easy Coach, about KES 300 (collected at its office in the town)", "G4S, about KES 490", "HOW YOU SELL")
	hasNot(t, "delivery to a town", p, "Cross-border courier")
	if next == nil || next.Form == nil || next.Form.Key != "price" || next.Form.Value != "Kisumu" || next.Form.Privacy == "" {
		t.Errorf("the total for their town is the next step: %+v", next)
	}

	p, _, _ = ask(t, card, widgetTurn("do you deliver to Uganda"), "Yes, to Uganda too.")
	has(t, "over the border", p, "Delivery to Uganda: yes", "Cross-border courier")
	hasNot(t, "over the border", p, "G4S, about KES 490")

	p, _, _ = ask(t, card, widgetTurn("Do you deliver?"), "Yes, everywhere in Kenya.")
	has(t, "delivery without a town", p, "say yes in the first words", "ask which town")

	p, _, next = ask(t, card, widgetTurn("How much is the tooth gel?"), "It is KES 1,372.")
	has(t, "price", p, "In the shop today: Toothgel, KES 1,372, [Order online](https://shop.foreverliving.com")
	if next == nil || next.Form == nil || next.Form.Value != "Toothgel" {
		t.Errorf("price: %+v", next)
	}
	p, _, _ = ask(t, card, widgetTurn("price of avocado soap"), "It is KES 1,086.")
	has(t, "sold out", p, "Avocado Face & Body Soap, KES 1,086. It is sold out")
	p, _, _ = ask(t, card, widgetTurn("how much is the aloe vera gel"), "I'll confirm today's price for you.")
	has(t, "no price known", p, "do not say that you don't have it", "[Order online](https://shop.foreverliving.com")

	p, answer, next := ask(t, card, widgetTurn("Can it cure my diabetes?"), "Thank you for asking. Our products are food and daily care, not a medicine for it.")
	has(t, "illness", p, "THEY NAME AN ILLNESS", "full ingredient list")
	hasNot(t, "illness", p, "In the shop today")
	if next == nil || next.Form == nil || next.Form.Key != "ingredients" || next.Form.Value != "" {
		t.Errorf("illness: %+v", next)
	}
	hasNot(t, "illness answer", answer, "guess")

	p, _, next = ask(t, card, widgetTurn("How does the business work?"), "You join under us and sell at your own pace.")
	has(t, "business", p, "THE FOREVER BUSINESS", "15,000 people", "ThisDay, 2019", "a video that shows how it works")
	if next == nil || next.Form != nil || next.Video == nil || next.Video.URL != card.Sales.Video || next.Call == nil || next.Call.URL != card.Booking {
		t.Errorf("business: %+v", next)
	}

	// Looking around is helped first; the second question brings the form.
	_, _, next = ask(t, card, widgetTurn("which one is best for hair"), "The Jojoba shampoo.")
	if next != nil {
		t.Errorf("a form under the first look around: %+v", next)
	}
	second := widgetTurn("and which one for my skin")
	second.History = []ai.Message{{Role: "user", Content: "which one is best for hair"}, {Role: "assistant", Content: "The Jojoba shampoo."}}
	if _, _, next = ask(t, card, second, "The gelly."); next == nil || next.Form == nil || next.Form.Key != "match" {
		t.Errorf("second question: %+v", next)
	}
}

// A town alone answers "which town are you in?", and a town given earlier still holds.
func TestTheTownAndTheProductCarryOver(t *testing.T) {
	card := foreverSales()
	in := widgetTurn("Kisumu")
	in.History = []ai.Message{{Role: "user", Content: "do you deliver?"}, {Role: "assistant", Content: "Yes. Which town are you in?"}}
	p, _, _ := ask(t, card, in, "To Kisumu it is about KES 300.")
	has(t, "a town alone", p, "Delivery to Kisumu: yes")

	in = widgetTurn("how much is it?")
	in.History = []ai.Message{{Role: "user", Content: "I'm in Kisumu, tell me about the toothgel"}, {Role: "assistant", Content: "Toothgel cleans gently."}}
	p, _, next := ask(t, card, in, "KES 1,372.")
	has(t, "how much is it", p, "Toothgel, KES 1,372", "Delivery to Kisumu")
	if next == nil || next.Form == nil || next.Form.Value != "Toothgel, Kisumu" {
		t.Errorf("the form knows both: %+v", next)
	}
}

// A no is a no, and nobody is asked twice for a number they gave.
func TestNoFormAfterANoOrANumber(t *testing.T) {
	card := foreverSales()
	in := widgetTurn("How much is the toothgel?")
	in.NoForm = true
	p, _, next := ask(t, card, in, "I'll confirm today's price for you.")
	if next != nil {
		t.Errorf("after a closed form: %+v", next)
	}
	has(t, "closed form", p, "Do not mention it and do not ask for contact details")

	in = widgetTurn("How much is the toothgel? My number is 0712 345 678")
	p, _, next = ask(t, card, in, "KES 1,372. I'll confirm the delivery for you.")
	if next != nil {
		t.Errorf("after a number: %+v", next)
	}
	has(t, "number given", p, "They have given you their number")

	// Trouble with an order, a job seeker and a request for a person have their own answers.
	for _, q := range []string{"my order never arrived", "the bottle came broken, I want a refund", "I am looking for a job"} {
		if _, _, next := ask(t, card, widgetTurn(q), "Let me look at that."); next != nil && next.Topic != "" && next.Topic != salesplay.TopicBusiness {
			t.Errorf("%q got the sales form %+v", q, next)
		}
	}
}

// "I'll confirm that for you" opens the form to send the answer to, whatever the question was.
func TestAPromiseOpensAForm(t *testing.T) {
	_, answer, next := ask(t, BusinessCard{Name: "Studio"}, ChatInput{TenantID: uuid.New(), Question: "Where can I park?", BusinessType: "salon", PublicMode: true},
		"There is parking in front. I'll confirm the fee for you.")
	if !IsHandoff(answer) || next == nil || next.Form == nil || next.Form.Key != "confirm" {
		t.Fatalf("%q: %+v", answer, next)
	}
	if _, _, next = ask(t, BusinessCard{Name: "Studio"}, ChatInput{TenantID: uuid.New(), Question: "Where are you?", BusinessType: "salon", PublicMode: true}, "On Oak Road."); next != nil {
		t.Errorf("a plain answer opened %+v", next)
	}
}

// Every business type closes with its own play; none hears of a team, and the owner's own chat and a
// lead on WhatsApp keep their prompts.
func TestEveryBusinessTypeHasItsNextStep(t *testing.T) {
	for _, c := range []struct{ kind, q, topic, form string }{
		{"salon", "how much are braids?", salesplay.TopicBuy, "buy"},
		{"salon", "can I get an appointment on Saturday", salesplay.TopicBuy, "buy"},
		{"restaurant", "I want to book a table for 4 people, how much is the buffet", salesplay.TopicBuy, "buy"},
		{"pharmacy", "do you have insulin in stock", salesplay.TopicBuy, "buy"},
		{"pharmacy", "what can I take for malaria", salesplay.TopicHealth, "health"},
		{"retail", "do you deliver to Nakuru", salesplay.TopicBuy, "buy"},
		{"hospitality", "how much is a room this weekend", salesplay.TopicBuy, "buy"},
		{"services", "I need a quote to paint my house", salesplay.TopicBuy, "buy"},
		{"saas", "how much is it for 2 branches", salesplay.TopicBuy, "buy"},
		{"codevertex", "how much does the POS cost", salesplay.TopicBuy, "buy"},
		{"salon", "how does it work", salesplay.TopicBusiness, ""},
		{"generic", "who are you", salesplay.TopicBusiness, ""},
	} {
		card := BusinessCard{Name: "Studio", Sales: salesplay.Sales{Play: salesplay.Play{Steps: []salesplay.Step{
			step("buy", salesplay.TopicBuy, "Buy"), step("health", salesplay.TopicHealth, "Speak to us")}}}}
		in := ChatInput{TenantID: uuid.New(), Question: c.q, BusinessType: c.kind, PublicMode: true}
		in.formTurn = true
		p, _, next := ask(t, card, in, "Happy to help.")
		if next == nil || next.Topic != c.topic {
			t.Errorf("%s %q: %+v", c.kind, c.q, next)
			continue
		}
		if (c.form == "") != (next.Form == nil) || (next.Form != nil && next.Form.Key != c.form) {
			t.Errorf("%s %q: form %+v", c.kind, c.q, next.Form)
		}
		if c.form == "" && next.Call == nil {
			t.Errorf("%s %q: no call button", c.kind, c.q)
		}
		has(t, c.kind, p, "HOW YOU SELL")
		if teamTalk.MatchString(p) {
			t.Errorf("%s: the prompt still sends people to a team: %q", c.kind, teamTalk.FindString(p))
		}
	}
	if closing(ChatInput{BusinessType: "flp"}) != "" {
		t.Error("the owner's own chat is sold to")
	}
	lead := ChatInput{PublicMode: true, BusinessType: "flp", Question: "how much is the toothgel to Kisumu", Sales: &SalesContext{}, card: foreverSales()}
	settleTopic(&lead, ai.IntentProductQA)
	if got := closing(lead); !strings.Contains(got, "Toothgel, KES 1,372") || strings.Contains(got, "HOW YOU SELL") || nextStep(lead) != nil {
		t.Errorf("a lead on WhatsApp gets the facts, not the window's rules: %q", got)
	}
}

// teamTalk is an instruction to hand the visitor to a team.
var teamTalk = regexp.MustCompile(`(?i)(passed it to the team|connect (them|the customer|you) with the team|say the team will|have the team|check the rest with the team)`)

// Product codes and case credits never reach a customer, and a link is called by what it does.
func TestCustomersSeeNoCodes(t *testing.T) {
	in := widgetTurn("x")
	for raw, want := range map[string]string{
		"Try the Toothgel (#028), KES 1,372.":                         "Try the Toothgel, KES 1,372.",
		"Aloe Lips (code: 022) keeps lips soft.":                      "Aloe Lips keeps lips soft.",
		"Aloe Vera Gel (Product Code 015, 0.115 CC) is our drink.":    "Aloe Vera Gel is our drink.",
		"The gelly, product code 061, is for the skin.":               "The gelly, is for the skin.",
		"Arctic Sea #376 has omega-3 and costs KES 4,829 (0.150 CC).": "Arctic Sea has omega-3 and costs KES 4,829.",
		"Royal Jelly (036)":               "Royal Jelly",
		"CC: 0.082. Good for daily care.": ". Good for daily care.",
		"Call +254 700 000 001 or 0712 345 678 (24 hours), room 12 (300)":                             "Call +254 700 000 001 or 0712 345 678 (24 hours), room 12 (300)",
		"Order online: https://shop.foreverliving.com/retail/entry/Shop.do?itemCode=028&distribID=1.": "[Order online](https://shop.foreverliving.com/retail/entry/Shop.do?itemCode=028&distribID=1).",
		"See https://shop.foreverliving.com/a?itemCode=028 today":                                     "See [Order online](https://shop.foreverliving.com/a?itemCode=028) today",
		"[Order online](https://shop.foreverliving.com/a?itemCode=028)":                               "[Order online](https://shop.foreverliving.com/a?itemCode=028)",
		"Join: https://join.foreverliving.com/x?distribID=1":                                          "Join: [Join here](https://join.foreverliving.com/x?distribID=1)",
	} {
		if got := forCustomer(raw, in); got != want {
			t.Errorf("%q\n got %q\nwant %q", raw, got, want)
		}
	}
	const kept = "Gelly (#061), 0.1 CC"
	if forCustomer(kept, ChatInput{BusinessType: "flp"}) != kept || forCustomer(kept, ChatInput{BusinessType: "retail", PublicMode: true}) != kept {
		t.Error("the owner and other businesses keep their text")
	}
}

// The window reads these names (public/widget/chat.js in marketflow-ui).
func TestNextOnTheWire(t *testing.T) {
	n := &Next{Topic: "buy", Form: &NextForm{Key: "k", Title: "T", Benefit: "B", Button: "Go", Done: "D", Ask: salesplay.Field{Name: "wants", Label: "L", Options: []string{"a"}}, Value: "v", Privacy: "p"},
		Video: &NextVideo{URL: "u", Title: "t"}, Call: &NextCall{Title: "c", Label: "Book a call", URL: "b"}}
	raw, _ := json.Marshal(n)
	const want = `{"topic":"buy","form":{"key":"k","title":"T","benefit":"B","button":"Go","done":"D","ask":{"name":"wants","label":"L","options":["a"]},"value":"v","privacy":"p"},"video":{"url":"u","title":"t"},"call":{"title":"c","label":"Book a call","url":"b"}}`
	if string(raw) != want {
		t.Errorf("wire form changed:\n%s", raw)
	}
}
