package rag

import (
	"context"
	"regexp"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// A visitor's question about the business that Vera cannot answer is handed to the business, never
// brushed off (owner, 13 Dec 2026: a parent asking the Codevertex site how to see her child's
// results got a canned "I'm Vera, your business assistant" line, and nobody was told). The session is
// marked so marketflow-api alerts the business at once on WhatsApp and email.
//
// The visitor hears it as a promise from the one they are talking to, "I'll confirm that for you",
// and not that "the team" will look at it, which made them feel they were talking to a junior
// (owner, 31 December 2026). The promise is kept because the business is told the same minute, and
// the form under the reply takes the number to keep it on (confirmNext, closing.go).

// HandoffPhrase is the plainest handoff wording. A handoff reply says it in its own words, as
// long as handoffSaid recognises them (IsHandoff), so the finished answer is known without a
// marker the visitor would see.
const HandoffPhrase = "I'll confirm that for you"

// handoffSaid is how a handoff takes the question on: "I'll confirm", in English or Swahili, or the
// older wording that passes it to the team, which stands in earlier conversations.
var handoffSaid = regexp.MustCompile(`(?i)\bI(?:['’]ll| will|['’]m going to| am going to)(?: \w+){0,2} (?:confirm|arrange for)\b|\blet me confirm\b|\bnita(?:ku)?(?:thibitish|confirm)\w*|\b(passed|sent|forwarded|handed|flagged|shared|raised|escalated)\b[^.!?\n]{0,40}\b(to|with) (the|our) team\b`)

// handoffLines are the template handoffs (pick).
var handoffLines = []string{
	HandoffPhrase + " and send you the exact details.",
	"I want you to have the right answer, so I'll confirm it and come straight back to you.",
	"Good question. I'll confirm the details myself and send them to you.",
}

// handoffReply is the template handoff, with the business's contacts the first time only. In the
// chat window the form under the reply asks where to send the answer.
func handoffReply(input ChatInput) string {
	reply := pick(input, handoffLines...)
	switch {
	case formOpens(input):
		reply += " Tell me in the short form below where to send it."
	case !phoneGiven(input):
		reply += " What's the best phone number or email to reach you?"
	}
	if formOpens(input) && ownPage(input) && input.card.reach() == "" {
		return reply // the form is the way to reach them
	}
	if line := contactFor(input); !saidBefore(input.History)(line) {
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
	reach := "ask once for the best phone number or email to reach them"
	switch {
	case formOpens(input):
		reach = "leave it to the form that opens under your reply to ask where to send it"
	case phoneGiven(input):
		reach = "say it comes to the number they gave you"
	}
	return `

WHEN THE ANSWER IS NOT WRITTEN ABOVE, and they ask about this business (its products, services, their own account, order, booking, course, results, report or certificate): do not guess, and do not say it is outside what you can help with. Say what is certain, then take the rest on yourself with the words "I'll confirm", for example "` + HandoffPhrase + ` and send it to you" (in Swahili "nitakuthibitishia"), and ` + reach + `. The business hears of it the same minute, so use these words only when something is left to confirm. Never invent a department or a person. Give the business's contact details only if you have not given them already in this conversation. Only questions that clearly have nothing to do with this business may be declined.`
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
