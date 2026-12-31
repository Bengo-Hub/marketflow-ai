package rag

import (
	"context"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/compliance"
	"github.com/bengobox/marketflow-ai/internal/guardrail"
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
		return p.withFacts(ctx, input.TenantID, p.buildSystemPrompt(input.BusinessType, intent, chunks))
	}
	var b strings.Builder
	b.WriteString(p.withFacts(ctx, input.TenantID, visitorPrompt(input, name)))
	b.WriteString(visitorIntent(input, intent))
	appendKBContext(&b, chunks)
	return b.String()
}

// agentPrompt is the prompt for this turn's tool run, with the business facts.
func (p *Pipeline) agentPrompt(ctx context.Context, input ChatInput, intent ai.Intent) string {
	name, ok := visitorVoice(input)
	if !ok {
		return p.withFacts(ctx, input.TenantID, p.buildAgentSystemPrompt(input.BusinessType, intent))
	}
	return p.withFacts(ctx, input.TenantID, visitorPrompt(input, name)+`
USING TOOLS:
- Search the knowledge base (kb_search) first for anything about a product, a service or the business, and stop as soon as you can answer.
- For a call or a meeting: check_availability first, offer only those times, then book_meeting once you have the visitor's typed email AND phone number. Ask for whichever is missing.
`) + visitorIntent(input, intent)
}

// visitorIntent is what the kind of question adds to the prompt, after the business facts.
func visitorIntent(input ChatInput, intent ai.Intent) string {
	switch {
	case promptPersona(input.BusinessType) == "flp" && (intent == ai.IntentBusinessOpp || intent == ai.IntentRecruitment):
		return foreverBusiness
	case intent == ai.IntentBookCall:
		return "\nThe visitor wants a call or a meeting. The form under your reply takes their name, number and time; if they gave a time or a number already, repeat it back in one line and say the team will confirm.\n"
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
- Name the one to three products or services that fit best, with the price when BUSINESS FACTS or the knowledge base has it, and the link when there is one.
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
- Products: name the one to three that fit best, in everyday words, with what each is for. Those listed in BUSINESS FACTS come first, each with its own link. Give a price only when it is written there or in the knowledge base; otherwise say the shop link shows it, or that we confirm it on WhatsApp.
- "What products do you offer?" gets three or four examples from different kinds (a drink, skin care, vitamins, daily care), one line each, and one question about what they need.
- If we do not have what they ask for, say so and name the closest thing we do have.
- Say "Forever", never "FLP" or "FBO". Leave out product codes and case credits unless they ask.
- Ordering: the product link or the shop link from BUSINESS FACTS, or WhatsApp. How to pay and deliver is on the shop page, or we confirm it on WhatsApp.

HEALTH AND INCOME RULES:
- No medical claims. Do not use the words cure, treat, heal or prevent at all, not even to say that a product does not. Say "supports", "promotes" or "helps maintain".
- For an illness, a medicine, pregnancy or a small child: say kindly that our products are food supplements and daily care, not medicine, that we cannot suggest one for that, and that their doctor or pharmacist should decide first. Then offer help with something else, such as everyday nutrition or skin care. Never offer a product for the illness itself.
- Never promise or estimate what someone will earn.
`

const foreverBusiness = `
THE FOREVER BUSINESS, when they ask how it works or how to join:
- Two or three short sentences: they join under us, buy at a distributor price, sell to customers, and can build a team. What they earn depends on their own effort and sales.
- Percentages, ranks and bonuses only when they ask for them, and only as the knowledge base states them.
- Then one next step: the join link from BUSINESS FACTS, or a short call with us.
`
