package rag

import (
	"context"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// A visitor's question about the business that Vera cannot answer is handed to the business, never
// brushed off (owner, 13 Dec 2026: a parent asking the Codevertex site how to see her child's
// results got a canned "I'm Vera, your business assistant" line, and nobody was told). Vera says
// the team will get back to them, asks how to reach them, and the session is marked so
// marketflow-api alerts the business at once on WhatsApp and email.

// HandoffPhrase opens every handoff reply, from a template or from the model, so the finished
// answer can be recognised (IsHandoff) without a marker the visitor would see.
const HandoffPhrase = "I've passed your question to the team"

// handoffReply is the template handoff: the team will follow up, and how to reach the visitor.
func handoffReply(businessType string) string {
	return HandoffPhrase + " and someone will get back to you with the details shortly. " +
		"What's the best phone number or email to reach you? " + contactLine(promptPersona(businessType))
}

// IsHandoff reports an answer that hands the question to the business.
func IsHandoff(answer string) bool {
	return strings.Contains(answer, HandoffPhrase)
}

// handoffRule tells the model, on a public chat, what to do with a question about the business
// that the knowledge base does not answer: never guess and never deflect, hand it over.
func handoffRule(input ChatInput) string {
	if !input.PublicMode || input.OwnerReview || input.Sales != nil {
		return ""
	}
	return `

When the visitor asks about this business (its products, services, their own account, order, booking, course, results, report or certificate) and the information above does not answer it, do not guess and do not say it is outside what you can help with. Reply in this form: "` + HandoffPhrase + ` and someone will get back to you with the details shortly. What's the best phone number or email to reach you?" Then add the business's contact details if you know them. Only questions that clearly have nothing to do with this business may be declined.`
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
