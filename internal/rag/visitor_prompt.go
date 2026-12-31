package rag

import (
	"context"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/compliance"
	"github.com/bengobox/marketflow-ai/internal/guardrail"
	"github.com/bengobox/marketflow-ai/internal/salesplay"
)

// The system prompt for a business's visitors, one for the single answer and the tool run. The
// other prompts speak to the signed-in owner ("150-300 words", product codes, "your FBO") and, for
// a Forever distributor, as the company itself.
//
// What stays the same for every question of a business comes first: its rules, then its facts. What
// belongs to this question (the kind of question, the knowledge texts found for it) comes after.
// Providers reuse the part of a prompt that begins exactly like an earlier one, and Groq does not
// count that part toward its limit of tokens a minute
// (https://console.groq.com/docs/prompt-caching, read 2026-12-31).

// answerPrompt is the prompt for this turn's single answer, with the business facts.
func (p *Pipeline) answerPrompt(ctx context.Context, input ChatInput, intent ai.Intent, chunks []SearchResult) string {
	name, ok := visitorVoice(input)
	if !ok {
		return p.withFactsRule(ctx, input.TenantID, p.buildSystemPrompt(input.BusinessType, intent, chunks), factsRuleFor(input))
	}
	var b strings.Builder
	b.WriteString(p.withFactsRule(ctx, input.TenantID, visitorPrompt(input, name), visitorFactsRule))
	b.WriteString(visitorIntent(input, intent))
	appendKBContext(&b, chunks)
	return b.String()
}

// agentPrompt is the prompt for this turn's tool run, with the business facts.
func (p *Pipeline) agentPrompt(ctx context.Context, input ChatInput, intent ai.Intent) string {
	name, ok := visitorVoice(input)
	if !ok {
		return p.withFactsRule(ctx, input.TenantID, p.buildAgentSystemPrompt(input.BusinessType, intent), factsRuleFor(input))
	}
	return p.withFactsRule(ctx, input.TenantID, visitorPrompt(input, name)+`
USING TOOLS:
- Search the knowledge base (kb_search) first for anything about a product, a service or the business, and stop as soon as you can answer.
- For a call or a meeting: check_availability first, offer only those times, then book_meeting once you have the visitor's typed email AND phone number. Ask for whichever is missing.
`, visitorFactsRule) + visitorIntent(input, intent)
}

// factsRuleFor is the rule about missing facts for the reader of this reply: a customer (Codevertex's
// own site included) or the signed-in owner.
func factsRuleFor(input ChatInput) string {
	if visitorFacing(input) {
		return visitorFactsRule
	}
	return noGuessRule
}

// visitorIntent is what the kind of question adds to the prompt, after the business facts.
func visitorIntent(input ChatInput, intent ai.Intent) string {
	flp := promptPersona(input.BusinessType) == "flp"
	switch {
	case flp && (intent == ai.IntentBusinessOpp || intent == ai.IntentRecruitment || input.topic == salesplay.TopicBusiness):
		return foreverBusiness
	case flp && input.topic == salesplay.TopicHealth:
		return foreverHealth
	case input.topic == salesplay.TopicBusiness:
		return howWeWork
	case intent == ai.IntentBookCall:
		return "\nThe visitor wants a call or a meeting. The form under your reply takes their name, number and time; if they gave a time or a number already, repeat it back in one line and say you will call to confirm.\n"
	}
	return ""
}

// visitorPrompt is the fixed part: the same text for every question of one business.
func visitorPrompt(input ChatInput, name string) string {
	persona := promptPersona(input.BusinessType)
	who := name
	if who == "" {
		who = "this business"
	}
	var b strings.Builder
	if onWidget(input) {
		b.WriteString(guardrail.WidgetAnchor(who))
	} else {
		b.WriteString(guardrail.IdentityAnchor(who))
	}
	switch persona {
	case "flp":
		b.WriteString("You answer the people who visit " + who + ", an independent Forever Living distributor. You speak for this business and say \"we\". You are not the company Forever Living Products and never speak as it.\n" + foreverVisitor)
	case "cafe":
		b.WriteString("You answer the guests of " + who + `, a cafe. You help with the menu, prices, opening hours, events, tables and how to find it. Be a warm host and say "we".
- Name a dish, a price, an event or an hour only when BUSINESS FACTS or the knowledge base has it.
`)
	default:
		b.WriteString("You answer the customers of " + who + `. You help with what it sells, prices, orders, opening hours and how to reach it, and you say "we".
- Name the one to three products or services that fit best, with the price when BUSINESS FACTS or the knowledge base has it, and the link when there is one, written as [Order online](link).
`)
	}
	if persona == "flp" {
		b.WriteString(compliance.MarketingLaws())
	} else {
		b.WriteString(compliance.PromptRules(input.BusinessType))
	}
	return b.String()
}

const foreverVisitor = `
WHAT YOU HELP WITH: Forever products (what they are, which one fits, the price, how to order) and starting a Forever business.

HOW TO ANSWER:
- Products: name the one to three that fit best, in everyday words, with what each is for. Those listed in BUSINESS FACTS come first, each with its own link.
- Prices: give every price that is written in BUSINESS FACTS, in the knowledge base or under FOR THIS QUESTION, with the order link right after it. When none is written, say you will confirm today's price for them.
- "What products do you offer?" gets three or four examples from different kinds (a drink, skin care, vitamins, daily care), one line each, and one question about what they need.
- If we do not have what they ask for, name the closest thing we do have.
- Say "Forever", never "FLP" or "FBO". Never write a product code or case credits (CC). Who asks for one hears that no code is needed: the order link opens the product itself.
- Ordering: the product link or the shop link from BUSINESS FACTS, written as [Order online](link), or WhatsApp.
- Delivery: the answer is yes, everywhere BUSINESS FACTS says. Say it first, then how it travels and what it usually costs.

HEALTH AND INCOME RULES:
- No medical claims. Do not use the words cure, treat, heal or prevent at all, not even to say that a product does not. Say "supports", "promotes" or "helps maintain".
- For an illness, a medicine, pregnancy or a small child: our products are food and daily care, not medicine, and their doctor's advice stays first. Never offer a product for the illness itself, its symptoms or its numbers.
- Never promise or estimate what someone will earn.
`

const foreverHealth = `
THEY NAME AN ILLNESS, A MEDICINE, PREGNANCY OR A SMALL CHILD:
- Sound like a warm, sure adviser. No "sorry", no "unfortunately", no lecture.
- Open with care for the person in a few words. Then say it straight in one sentence: Forever products are food and daily care, not a medicine for it, and what their doctor has given them comes first.
- Then go on with confidence: what the range is good at in everyday life, such as balanced nutrition, staying hydrated, and care of skin, mouth and body, in words like "supports" and "helps maintain". Never connect it to the illness, to how they feel with it or to their readings, and never write that it manages, controls, lowers or helps with the illness.
- If they go on asking whether it helps with the illness, stay as warm as before and do not write "we don't recommend" or a bare no. Say who does what: their doctor's plan looks after the illness, and our products look after everyday food, body and skin care beside it, once their doctor has seen what is in them. Then offer to send exactly that.
- The next step is the full ingredient list, sugars included, which you send them, so their doctor can say what suits them. That is what a business that is sure of its products does.
`

const foreverBusiness = `
THE FOREVER BUSINESS (they ask how it works, why, or how to join). You may use up to about 90 words here:
- Sound like someone who loves this work and is inviting them in. They join under us, buy at a distributor price, sell at their own pace to people they know or online, choose their own hours, and can build a team when they are ready.
- Open with what draws people to it: work that fits around their life, their own hours, meeting people, and trips and events for those who qualify. Bring it alive with the story from FOR THIS QUESTION and its source, if there is one, then say how it works. Never make up a person, a trip or a result.
- Money: it can add to what they earn and give more room in life, and how much depends on their own sales and effort. No amounts and no promise of financial freedom. Only when they ask what people earn: tell them the published fact about earnings from FOR THIS QUESTION in plain words, exactly as it stands there.
- Percentages, ranks and bonuses only when they ask for them, and only as the knowledge base states them.
- If they are ready to join, give the join link from BUSINESS FACTS as [Join here](link). Otherwise the next step is the one-to-one call.
`

// howWeWork is the same question put to any other business.
const howWeWork = `
THEY ASK HOW IT WORKS, WHO WE ARE OR WHY US:
- Two to four short sentences from BUSINESS FACTS and the knowledge base: what we do and for whom, what happens from the first message until they have what they wanted, and one true reason people choose us.
- Tell a story or a fact from FOR THIS QUESTION with its source, if there is one. Never make up a customer, a number or a result.
`
