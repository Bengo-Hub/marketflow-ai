package rag

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/chatlead"
	"github.com/bengobox/marketflow-ai/internal/salesplay"
	"github.com/bengobox/marketflow-ai/internal/speaker"
)

// The visitor of a business's own page. A review of the Forever chats of 28 and 29 December 2026
// found that fixed texts did most of the harm: a misspelt "Vitimeti" (vitamins), "Make ups" and "I
// really need your help" were told they were "outside my expertise", "Book a call" was told to
// contact "your FBO" with no name or number, and the assistant spoke as Forever Living Products.
// The replies here name the business, give a way to reach it, and never turn a visitor away for
// typing fast. Codevertex's own site keeps its texts.

// BusinessCard is who the visitor is talking to: the name, the ways to reach the business and what
// it sells with (closing.go).
type BusinessCard struct {
	Name     string
	WhatsApp string
	Booking  string // the booking page
	Shop     string // the online shop, with the business's own link
	Website  string
	Sales    salesplay.Sales
	// Speaker is who the chat speaks as (marketflow-api assistant.For).
	Speaker speaker.Speaker
}

// spoken puts the business's own speaker into a finished reply: "I'm Herine from Health & Glow", not
// Vera. The chat window does the same to a streamed reply (marketflow-ui public/widget/chat.js). A
// customer who is called Vera keeps the name, so their reply is left as it is.
func spoken(r *ChatResult, input ChatInput) *ChatResult {
	if r == nil || (input.Sales != nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(input.Sales.LeadName)), "vera")) {
		return r
	}
	r.Response = input.card.Speaker.Say(r.Response, input.card.Name)
	return r
}

// cardWait bounds the wait for the card: without it a reply leaves the name out.
const cardWait = 1500 * time.Millisecond

// withCard reads the business card, once a turn, for a reply a visitor sees.
func (p *Pipeline) withCard(ctx context.Context, input ChatInput) ChatInput {
	if input.carded {
		return input
	}
	input.carded = true
	if p.card == nil || input.TenantID == uuid.Nil || !visitorFacing(input) {
		return input
	}
	cctx, cancel := context.WithTimeout(ctx, cardWait)
	defer cancel()
	card := p.card(cctx, input.TenantID)
	if promptPersona(input.BusinessType) == "codevertex" {
		// Its prompt and fixed replies have the name and the contacts already.
		card = BusinessCard{Booking: card.Booking, Sales: card.Sales}
	}
	input.card = card
	return input
}

// onWidget is a visitor in the chat window, where a form can open under the reply. A lead answered
// on WhatsApp (sales.go, OwnerReview) is not.
func onWidget(input ChatInput) bool {
	return input.PublicMode && input.Sales == nil && !input.OwnerReview
}

// ownPage is the chat window of a business other than Codevertex.
func ownPage(input ChatInput) bool {
	return onWidget(input) && promptPersona(input.BusinessType) != "codevertex"
}

// IntentUnclear marks the answer to a message nobody could read; the chat window opens no form
// under it.
const IntentUnclear = "unclear"

// unclear reports a message in the chat window that nobody could read.
func unclear(input ChatInput) bool {
	return onWidget(input) && !isClosing(input.Question) && !isGreeting(input.Question) &&
		unreadable(input.Question, len(input.History) > 0 || input.Continuing)
}

// personal reports a turn with the visitor's own number or address in it: its answer is written for
// that person and never kept for the next one.
func personal(input ChatInput) bool {
	return phoneGiven(input) || chatlead.Email(input.Question) != ""
}

// whatsAppLink opens a WhatsApp chat with the business; "" when the number has no country code, so
// no link is guessed.
func (c BusinessCard) whatsAppLink() string {
	digits := strings.TrimPrefix(strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, c.WhatsApp), "00")
	if len(digits) < 10 || strings.HasPrefix(digits, "0") {
		return ""
	}
	return "https://wa.me/" + digits
}

// reach is one sentence on how to reach a person now, or "" when the card has no way.
func (c BusinessCard) reach() string {
	if l := c.whatsAppLink(); l != "" {
		return "You can also message us on WhatsApp: " + l
	}
	if c.Booking != "" {
		return "You can also pick a time for a call here: " + c.Booking
	}
	return ""
}

// phoneGiven reports a visitor who already typed a phone number in this conversation.
func phoneGiven(input ChatInput) bool {
	if chatlead.Phone(input.Question) != "" {
		return true
	}
	for _, m := range input.History {
		if m.Role == "user" && chatlead.Phone(m.Content) != "" {
			return true
		}
	}
	return false
}

// visitorGreeting opens a conversation on the business's own page. sw is the answer to a Swahili
// greeting; the rest then stays in Swahili.
func visitorGreeting(input ChatInput, sw string) string {
	persona, name := promptPersona(input.BusinessType), input.card.Name
	// A distributor who trades under their own name is a person, not a place to be welcomed to.
	person := input.card.Speaker.Name != "" && input.card.Speaker.From == ""
	if sw != "" {
		welcome := "Karibu!"
		if person {
			welcome = "Mimi ni " + input.card.Speaker.Name + ", karibu!"
		} else if name != "" {
			welcome = "Karibu " + name + "."
		}
		ask := "Unatafuta nini leo: bidhaa, huduma au bei?"
		switch persona {
		case "flp":
			ask = "Unatafuta bidhaa, bei, au ungependa kujua jinsi biashara inavyofanya kazi?"
		case "cafe":
			ask = "Ungependa menyu, saa za kufungua au kuweka meza?"
		}
		return sw + " " + welcome + " " + ask
	}
	welcome := "Welcome!"
	if person {
		welcome = "I'm " + input.card.Speaker.Line + "."
	} else if name != "" {
		welcome = "Welcome to " + name + "."
	}
	ask := "What are you looking for today: a product or service, a price, or something else?"
	switch persona {
	case "flp":
		ask = "Are you looking for a product, a price, or how the business works?"
	case "cafe":
		ask = "Would you like the menu, our opening hours or a table?"
	}
	return "Hello! " + welcome + " " + ask
}

// The lines for a message nobody could read and for a request the business has nothing to do with,
// by persona. Each names what the visitor can get here, never what the assistant may not discuss.
var (
	unclearLines = map[string][]string{
		"flp": {
			"Sorry, I didn't catch that. Are you after a product, a price, or how the business works?",
			"That one came through a little jumbled. What can I help you find: aloe drinks, skin care or vitamins?",
			"I couldn't read that one. Try a few words in English or Swahili, for example \"price of aloe gel\".",
		},
		"cafe": {
			"Sorry, I didn't catch that. Would you like the menu, our opening hours or a table?",
			"That one came through a little jumbled. Is it about food, an event or a booking?",
			"I couldn't read that one. Try a few words in English or Swahili, for example \"what's for lunch\".",
		},
		"codevertex": {
			"Sorry, I didn't catch that. Is it about our software, a course, or help with your account?",
			"That one came through a little jumbled. Are you after a system for your business or a Digitika course?",
			"I couldn't read that one. Try a few words in English or Swahili, for example \"price of the POS\".",
		},
		"generic": {
			"Sorry, I didn't catch that. Are you after a product or service, a price, or help with an order?",
			"That one came through a little jumbled. What can I help you find today?",
			"I couldn't read that one. Try a few words in English or Swahili, for example \"what do you sell\".",
		},
	}
	declineLines = map[string][]string{
		"flp": {
			"We don't do that one here, sorry. We can help with Forever aloe drinks, skin care and vitamins, or with starting your own Forever business. Shall I tell you about one of them?",
			"That's not something we offer, sorry. Would a product or the Forever business be useful to you?",
		},
		"cafe": {
			"We can't help with that one, sorry. Would you like the menu, our opening hours or a table?",
			"That's not something we do here, sorry. Can I help with food, an event or a booking?",
		},
		"generic": {
			"We don't do that one here, sorry. Can I help with one of our products or services instead?",
			"That's not something we offer, sorry. Would you like to hear what we do have?",
		},
	}
)

// unclearReply asks again, in new words each time, with things to choose from.
func unclearReply(input ChatInput) string {
	return pick(input, unclearLines[promptPersona(input.BusinessType)]...)
}

// handoverLines say that a person takes over; the wording is what IsHandoff recognises, so the
// business is alerted at once.
var handoverLines = []string{
	"Of course. I'll arrange for you to speak with a person directly.",
	"Gladly. I'll arrange for a person to talk with you.",
}

// personReply answers a visitor who asks for a person. The chat window opens a form under it.
func personReply(input ChatInput) string {
	reply := pick(input, handoverLines...)
	switch {
	case formOpens(input):
		reply += " Leave your name and phone number in the short form below, and a time that suits you."
	case !phoneGiven(input):
		reply += " What's your name and the best phone number to reach you on?"
	}
	if r := input.card.reach(); r != "" && !saidBefore(input.History)(r) {
		reply += " " + r
	}
	return reply
}

// callLines answer a bare "Book a call"; the chat window opens the call form under them.
var (
	callLines = []string{
		"Happy to set that up. Leave your name, number and a good time in the form below and we'll call you.",
		"Sure, let's talk. Fill in the short form below with a time that suits you and we'll call.",
	}
	callSwahili = []string{
		"Sawa, tutakupigia! Weka jina, phone number na time inayokufaa kwa form hapa chini.",
	}
)

func callReply(input ChatInput) string {
	lines := callLines
	if swahiliCall.MatchString(input.Question) {
		lines = callSwahili
	}
	reply := pick(input, lines...)
	if input.card.Booking != "" {
		if swahiliCall.MatchString(input.Question) {
			return reply + " Au chagua saa mwenyewe hapa: " + input.card.Booking
		}
		reply += " Or pick a time yourself: " + input.card.Booking
	}
	return reply
}

var swahiliCall = regexp.MustCompile(`(?i)pigi`)

// contactFor is contactLine with the business's own number for a visitor of its page.
func contactFor(input ChatInput) string {
	if ownPage(input) {
		if r := input.card.reach(); r != "" {
			return r
		}
		return "You can also leave your number here and I'll have you called."
	}
	return contactLine(promptPersona(input.BusinessType))
}

// ── Messages nobody can read ─────────────────────────────────────

// shortWords are everyday words and abbreviations without a vowel.
var shortWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`brb btw bt bcz cctv ccna cld cm cn crm css cz dm dns dr fbo flp frm ft gb gps gm gn hbr hbri hm hmm hr hrs html hv hw jmbo jpg kb kcb kg kgs km
		ksh kshs ksm lpg ltd mb mch mg ml mm mmh mpsa mr mrs ms msa msg mtr nb nd nrb nt nxt pcs pdf php pls plz pm png pp ppl prc pst rn sh shld sm sms
		thnx ths thx tht tmrw tnx tv txt vps vpn wht whn whr wld wp wth www`) {
		m[w] = true
	}
	return m
}()

var (
	digraphs = strings.NewReplacer("ch", "C", "sh", "S", "th", "T", "ng", "G", "ph", "F", "gh", "H", "dh", "D", "kh", "K")
	numberRe = regexp.MustCompile(`\d(?:[ .:/\-]?\d){6,}`)
	laughRe  = regexp.MustCompile(`(?i)^(k{2,}|(ha|he|hi|ja|xa)+h?|lol+|lmao)[ .!]*$`)
)

// unreadable reports a message that is keyboard mash: most of its letters stand in words nobody
// writes. Half the messages after the ads of 28 December 2026 were ("Bcjxud", "Mhx..8=98..,"), and
// each one cost a model call and got a lecture on what the assistant may discuss. ongoing is a
// conversation under way, where "B", "2", a laugh or an emoji can be an answer.
func unreadable(q string, ongoing bool) bool {
	if strings.Contains(q, "@") || strings.Contains(q, "://") || numberRe.MatchString(q) {
		return false
	}
	var letters, readable, digits int
	for _, word := range strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' && r != '’' }) {
		for _, part := range strings.FieldsFunc(word, func(r rune) bool { return !unicode.IsLetter(r) }) {
			n := len([]rune(part))
			letters += n
			if wordLike(part) {
				readable += n
			}
		}
		for _, r := range word {
			if unicode.IsDigit(r) {
				digits++
			}
		}
	}
	if ongoing && (letters <= 2 || laughRe.MatchString(strings.TrimSpace(q))) {
		return false
	}
	if letters == 0 {
		return digits < 3 // "015" is a product code; a lone digit or full stop asks nothing
	}
	return readable*2 < letters
}

// wordLike reports letters someone could mean as a word in English, Swahili or Sheng: a vowel, no
// letter four times in a row (but "pleaseeee" is fine), and no pile of consonants. Any other
// script is taken as it is.
func wordLike(w string) bool {
	w = strings.ToLower(w)
	for _, r := range w {
		if r > unicode.MaxASCII {
			return true
		}
	}
	if shortWords[w] {
		return true
	}
	if len(w) < 2 || len(w) > 20 {
		return false
	}
	// A stretched ending is how people write: "hiiii", "sooo".
	for len(w) > 2 && w[len(w)-1] == w[len(w)-2] {
		w = w[:len(w)-1]
	}
	run := 1
	for i := 1; i < len(w); i++ {
		if w[i] != w[i-1] {
			run = 1
		} else if run++; run == 4 {
			return false
		}
	}
	vowels, pile, start := 0, 0, true
	for _, r := range digraphs.Replace(w) {
		if strings.ContainsRune("aeiouy", r) {
			vowels, pile, start = vowels+1, 0, false
			continue
		}
		if pile++; pile == 5 || (start && pile == 4) {
			return false
		}
	}
	return vowels > 0
}

// ── How to read and answer a visitor ─────────────────────────────

// readingRule tells the model how to read what visitors type and what to do when it is not clear.
// It replaces the fixed refusals, which met people who had only misspelt a word.
func readingRule(input ChatInput) string {
	if !onWidget(input) {
		return ""
	}
	var b strings.Builder
	b.WriteString(`

READING THE VISITOR:
- People type fast on a phone. Work out misspellings, missing letters, Swahili and Sheng before you answer ("vitimeti" is vitamins, "bei gani" asks the price) and answer what they most likely mean, without pointing out the spelling.
- One word is still a question: a product, a topic or a worry gets a short answer about it. When you truly cannot tell what they mean, say so in one friendly line and offer two or three things to choose from.
- "I need your help", "I'm new" or "why" asks for guidance: say in one line what the business can do for them, then ask one easy question.
- Never say that something is outside your expertise or your scope, and never list what you may discuss. When a request clearly has nothing to do with this business (a loan, football, homework), say kindly in one short line that the business does not do that and name one thing it does; use other words if they ask again.
- When they show interest (a price, an order, a visit, joining), answer first, then bring them to the next step under HOW YOU SELL.`)
	if !input.toolRun {
		b.WriteString("\n- You cannot take an order, a payment or a booking in this chat, so never say one is made. Point to the order link, the booking link or the number in BUSINESS FACTS, or say you will confirm it with them.")
	}
	if promptPersona(input.BusinessType) != "codevertex" {
		b.WriteString("\n- Talk only about this business. Never describe the software, ledger or payment system behind it.")
	}
	if phoneGiven(input) {
		b.WriteString("\n- The visitor has given a phone number and it is saved. Thank them if they just typed it, say you will reach them on it, and do not ask for a number again.")
	}
	return b.String()
}

// visitorVoice is who the assistant is on the business's page: the persona prompts of prompts.go
// and agent_prompts.go are written for the signed-in owner. ok is false for the owner's own chat
// and for Codevertex, whose prompt already speaks for its business.
func visitorVoice(input ChatInput) (name string, ok bool) {
	if !visitorFacing(input) || promptPersona(input.BusinessType) == "codevertex" {
		return "", false
	}
	return input.card.Name, true
}

// opensCall reports a turn whose answer is the call form.
func opensCall(input ChatInput, intent ai.Intent) bool {
	return intent == ai.IntentBookCall && onWidget(input) && ai.BareCallAsk(input.Question) && !phoneGiven(input)
}
