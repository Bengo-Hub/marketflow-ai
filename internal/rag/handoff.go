package rag

import (
	"context"
	"regexp"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// A visitor's question about the business that Vera cannot answer is handed to the business, never
// brushed off (owner, 13 Dec 2026: a parent asking the Codevertex site how to see her child's
// results got a canned "I'm Vera, your business assistant" line, and nobody was told). Vera says
// the team will get back to them, asks how to reach them, and the session is marked so
// marketflow-api alerts the business at once on WhatsApp and email.

// HandoffPhrase is the plainest handoff wording. A handoff reply says it in its own words, as
// long as handoffSaid recognises them (IsHandoff), so the finished answer is known without a
// marker the visitor would see. One fixed sentence in every handoff sounded like a machine, and
// the model padded it with teams the business does not have ("our recruitment team", 22 Dec 2026).
const HandoffPhrase = "I've passed your question to the team"

// handoffSaid is how a handoff says it passed the question on: a passing verb, then "to the team"
// or "with our team" in the same sentence.
var handoffSaid = regexp.MustCompile(`(?i)\b(passed|sent|forwarded|handed|flagged|shared|raised|escalated)\b[^.!?\n]{0,40}\b(to|with) (the|our) team\b`)

// handoffLines are the template handoffs (pick): each says the team will follow up and asks how
// to reach the visitor.
var handoffLines = []string{
	HandoffPhrase + " and someone will get back to you with the details shortly. What's the best phone number or email to reach you?",
	"I'd rather not guess on that one, so I've passed it on to the team. Someone will come back to you with the details soon. Which phone number or email works best for you?",
	"Let me get you the right answer: I've flagged this with our team and someone will follow up shortly. What's a good phone number or email to reach you on?",
}

// handoffReply is the template handoff, with the business's contacts the first time only.
func handoffReply(input ChatInput) string {
	reply := pick(input, handoffLines...)
	if line := contactLine(promptPersona(input.BusinessType)); !saidBefore(input.History)(line) {
		reply += " " + line
	}
	return reply
}

// IsHandoff reports an answer that hands the question to the business.
func IsHandoff(answer string) bool {
	return handoffSaid.MatchString(answer)
}

// handoffRule tells the model, on a public chat, what to do with a question about the business
// that the knowledge base does not answer: never guess and never deflect, hand it over. An
// applicant is never handed over: their answer is the careers page (applicant.go).
func handoffRule(input ChatInput) string {
	if !input.PublicMode || input.OwnerReview || input.Sales != nil || input.applicant != "" {
		return ""
	}
	return `

When the visitor asks about this business (its products, services, their own account, order, booking, course, results, report or certificate) and the information above does not answer it, do not guess and do not say it is outside what you can help with. Say in your own words that you have passed it to the team (use "passed" or "flagged" with "to the team" or "with our team", for example "` + HandoffPhrase + `"), that someone will get back to them shortly, and ask for the best phone number or email to reach them. Name only teams and people the information above names; never invent a department. Give the business's contact details only if you have not given them already in this conversation. Only questions that clearly have nothing to do with this business may be declined.`
}

// offTopicCovered reports a question the classifier model called off topic that the business's
// own knowledge base nevertheless covers: such a question is answered, not declined. Keyword
// rules (ai.HeuristicClassify) are not second-guessed: they catch code requests and chit-chat.
func (p *Pipeline) offTopicCovered(ctx context.Context, input ChatInput, intent ai.Intent) bool {
	if intent != ai.IntentOffTopic || !input.PublicMode {
		return false
	}
	if _, ok := ai.HeuristicClassify(input.Question); ok {
		return false
	}
	emb := p.cachedEmbed(ctx, input.Question)
	if emb == nil {
		return false
	}
	chunks, err := p.cachedKBSearch(ctx, input, emb, 3)
	if err != nil || len(chunks) == 0 {
		return false
	}
	return chunks[0].Similarity >= fallbackSim
}
