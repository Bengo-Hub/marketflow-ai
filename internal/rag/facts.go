package rag

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Business facts (marketflow-api marketingos/business_facts.go): what Vera may state as true about
// the business. With them comes one rule for every business type: an address, opening hours, a phone
// number or a price is stated only from these facts or the knowledge base, never guessed. Urban
// Loft's assistant had no facts and told a visitor the cafe was "downtown, near the train station";
// it is in Busia.

// noGuessRule closes every prompt, with or without facts.
const noGuessRule = `
FACTS YOU MAY STATE — STRICT:
Only state an address, location, directions, opening hours, phone number, email, price or availability if it appears in BUSINESS FACTS below or in the knowledge base context. If the visitor asks for one that is not there, say plainly that you do not have that detail and give the contact details from BUSINESS FACTS (or suggest the website). Never guess, estimate or describe a location you were not given.
`

// visitorFactsRule is noGuessRule for a reply a customer reads. "You do not have that detail" made
// visitors feel they were talking to someone with no say in anything (owner, 31 December 2026), so
// the gap is taken on instead of admitted, and still never filled by a guess.
const visitorFactsRule = `
FACTS YOU MAY STATE, STRICT:
Only state an address, location, directions, opening hours, phone number, email, price or availability if it appears in BUSINESS FACTS below, in the knowledge base context or under FOR THIS QUESTION. Never guess, estimate or describe a location you were not given. When a customer asks for one that is not there, give what you do have and say that you will confirm the rest for them.
`

// withFacts adds the business facts and the rule to a system prompt.
func (p *Pipeline) withFacts(ctx context.Context, tenantID uuid.UUID, prompt string) string {
	return p.withFactsRule(ctx, tenantID, prompt, noGuessRule)
}

func (p *Pipeline) withFactsRule(ctx context.Context, tenantID uuid.UUID, prompt, rule string) string {
	var b strings.Builder
	b.WriteString(prompt)
	b.WriteString("\n")
	b.WriteString(rule)
	if p.facts != nil && tenantID != uuid.Nil {
		fctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		f := p.facts(fctx, tenantID)
		cancel()
		if strings.TrimSpace(f) != "" {
			b.WriteString("\nBUSINESS FACTS (true, from the business's own records and website):\n")
			b.WriteString(f)
		}
	}
	return b.String()
}
