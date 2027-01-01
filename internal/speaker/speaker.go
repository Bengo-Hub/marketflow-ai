// Package speaker is who a business's chat assistant speaks as. marketflow-api works it out
// (internal/platform/assistant): "Herine from Health & Glow", and "Vera from <business>" where the
// business names nobody. The prompts and fixed replies here are all written for Vera; Say puts the
// business's own speaker into the finished reply.
package speaker

import (
	"regexp"
	"strings"
)

// Default is the name the prompts are written for.
const Default = "Vera"

// Speaker mirrors marketflow-api assistant.Intro.
type Speaker struct {
	Name string `json:"name"`
	// From is the business without the person's name; empty when the business is the person.
	From string `json:"from,omitempty"`
	// Line follows "I'm".
	Line string `json:"line"`
}

// aloe vera is a plant, never the assistant.
var vera = regexp.MustCompile(`(?i:aloe[\s-]+)?\bVera\b`)

// Say is text with the speaker's name for Vera's, and the introduction said the right way: not
// "Herine from Herine Health & Glow". business is the full name the prompts used.
func (s Speaker) Say(text, business string) string {
	if s.Name == "" || text == "" {
		return text
	}
	// The business's own name is set aside, so a "Vera" inside it stays.
	const held = "\x00"
	business = strings.TrimSpace(business)
	if business != "" {
		text = strings.ReplaceAll(text, business, held)
	}
	if s.Name != Default {
		text = vera.ReplaceAllStringFunc(text, func(m string) string {
			if m == Default {
				return s.Name
			}
			return m
		})
	}
	if business == "" {
		return text
	}
	if s.Line != "" && s.Line != s.Name {
		for _, w := range []string{" from ", ", from ", " at ", " of "} {
			text = strings.ReplaceAll(text, s.Name+w+held, s.Line)
		}
	}
	return strings.ReplaceAll(text, held, business)
}
