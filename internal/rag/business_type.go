package rag

import (
	"strings"

	"github.com/bengobox/marketflow-ai/internal/compliance"
)

// promptPersona picks the chat persona for a business type. "flp", "cafe" (auto-detected or a
// cafe widget) and "generic" keep their own personas. The other MarketFlow business types
// (restaurant, retail, salon, pharmacy, hospitality and the rest, Sprint 7 #32) share the neutral
// business persona; their own rules come from compliance.PromptRules. "", "codevertex" and
// anything unknown keep the legacy Codevertex persona, as before.
func promptPersona(businessType string) string {
	switch businessType {
	case "flp", "cafe", "generic":
		return businessType
	}
	if compliance.Known(businessType) {
		if compliance.Normalize(businessType) == compliance.TypeFLP {
			return "flp"
		}
		return "generic"
	}
	return "codevertex"
}

// withTypeRules appends the business type's rules to a persona prompt built without knowledge
// base context, then the context, so the rules sit with the persona and the facts come last.
func withTypeRules(persona, businessType string, chunks []SearchResult) string {
	var b strings.Builder
	b.WriteString(persona)
	b.WriteString(compliance.PromptRules(businessType))
	appendKBContext(&b, chunks)
	return b.String()
}

// businessDescription is what the intent classifier is told the business does, so a customer's
// question about it is never taken for an unrelated one (ai.Router.ClassifyFor).
func businessDescription(businessType string) string {
	switch promptPersona(businessType) {
	case "codevertex":
		return "Codevertex Africa, a software and IT company: IT services, the Power Suite business platform (POS, ERP, inventory, ordering, MarketFlow, ISP billing, TruLoad) and Digitika Academy, a school and learning platform with student and parent portals, courses, results and certificates"
	case "flp":
		return "a Forever Living Products distributor: aloe vera health and wellness products, and the Forever business opportunity"
	case "cafe":
		return "a cafe or restaurant: menu, food and drinks, reservations, events and opening hours"
	}
	t := strings.TrimSpace(strings.ReplaceAll(businessType, "_", " "))
	if t == "" || t == "generic" {
		return "a business: its products, services, customers and their orders or accounts"
	}
	return "a " + t + " business: its products, services, customers and their orders, bookings or accounts"
}
