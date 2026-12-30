package rag

import (
	"strings"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// detectNiche infers businessType from question keywords when the client does not
// send an explicit business_type. Returns "flp", "codevertex", "cafe", or "generic".
// It never overrides a type the caller sent: the tenant's own business type always wins
// (Sprint 7 #34; the chat handler fills it from the tenant before this runs).
// This is a fast heuristic — no LLM call, runs in microseconds.
func detectNiche(question string) string {
	q := strings.ToLower(question)

	// FLP / Forever Living keywords
	flpKW := []string{
		"forever living", "forever aloe", "aloe vera gel", "flp", "fbo",
		"forever business", "foreverliving", "forever2drive", "clean 9", "c9 challenge",
		"forever lite", "forever kids", "supergreens", "bee pollen", "royal jelly",
		"aloe lips", "tooth gel", "toothgel", "aloe vera juice", "forever therm",
		"arctic sea", "omega-3", "gelly", "propolis", "aloe activator",
		"sonya", "avocado soap", "aloe body lotion", "deodorant stick",
		"distributor id", "distrib id", "flp store", "flp shop",
		"join forever", "flp business", "mlm aloe", "network marketing aloe",
		"forever rank", "supervisor", "assistant manager", "senior manager",
		"sapphire manager", "diamond manager", "eagle manager",
	}
	for _, kw := range flpKW {
		if strings.Contains(q, kw) {
			return "flp"
		}
	}

	// Codevertex / platform keywords
	cvKW := []string{
		"codevertex", "codevertex africa", "digitika", "power suite", "marketflow", "marktflow",
		"erp", "pos system", "isp billing", "truload", "logistics app",
		"ordering app", "superset analytics", "books treasury",
		"ccna", "icdl", "software engineering course", "web dev course",
		"mobile dev course", "devops course", "cybersecurity course",
		"ai fundamentals", "ml with python", "full-stack",
		"pioneer house", "oginga street", "kisumu", "codevertexitsolutions",
		"accounts.codevertex", "erp.codevertex", "pos.codevertex",
	}
	for _, kw := range cvKW {
		if strings.Contains(q, kw) {
			return "codevertex"
		}
	}

	// Cafe / restaurant keywords
	cafeKW := []string{
		"menu", "food", "drink", "coffee", "espresso", "latte", "cappuccino",
		"brunch", "lunch", "dinner", "breakfast", "table reservation", "reserve a table",
		"book a table", "dining", "restaurant", "cafe", "bistro", "bakery",
		"pastry", "dessert", "cocktail", "wine", "beer", "smoothie",
		"opening hours", "opening time", "what time do you open", "what time do you close",
		"urban loft", "urbanloft",
	}
	for _, kw := range cafeKW {
		if strings.Contains(q, kw) {
			return "cafe"
		}
	}

	// Default: generic — neutral marketing assistant for any other business
	return "generic"
}

// scopeGuard checks whether a question is clearly outside the tenant's
// business scope before burning any LLM, embedding, or cache calls.
// Returns true when the question should be blocked as off-topic.
//
// Three layers:
//  1. Universal patterns — off-scope for every business niche
//  2. Niche-specific patterns — additional blocks per businessType
func scopeGuard(businessType, question string) bool {
	q := strings.ToLower(question)

	// Universal: explicit programming code requests are off-topic for ALL
	// business widgets. Vera is a support/sales assistant, not a code generator.
	universalBlocks := []string{
		"python code", "python script", "javascript code", "java code",
		"c++ code", "c# code", "php code", "ruby code", "golang code",
		"rust code", "swift code", "kotlin code", "typescript code",
		"show me code", "show me a function", "show me a script",
		"write a program", "write me a program", "sample code",
		"code snippet", "can i see code", "give me code",
		"programming tutorial", "coding tutorial",
		"sorting algorithm", "fibonacci sequence",
		"binary search algorithm", "recursion example",
		"import os", "import sys", "console.log(",
		"def main(", "public static void", "int main()",
	}
	for _, p := range universalBlocks {
		if strings.Contains(q, p) {
			return true
		}
	}

	// The MarketFlow business types (retail, salon, pharmacy...) use the generic blocks.
	switch promptPersona(businessType) {
	case "flp":
		// FLP widgets are strictly health/wellness + FBO business assistants.
		// Block tech, general coding, academic homework, cooking, finance, etc.
		flpBlocks := []string{
			"programming", "write code", "coding", "software developer",
			"machine learning tutorial", "neural network tutorial",
			"html tutorial", "css tutorial", "react tutorial",
			"django tutorial", "flask tutorial", "api tutorial",
			"database design", "sql tutorial",
			"write my essay", "homework help", "exam prep help",
			"study guide for", "assignment help",
			"how to cook", "baking recipe", "ingredients for",
			"stock market tip", "forex signal", "crypto signal",
			"sports score", "movie review", "song lyrics",
		}
		for _, p := range flpBlocks {
			if strings.Contains(q, p) {
				return true
			}
		}

	case "cafe":
		cafeBlocks := []string{
			"write my essay", "do my homework", "homework help",
			"stock market tips", "crypto signals", "forex trading tips",
			"movie review", "celebrity gossip", "song lyrics",
			"programming", "write code", "coding tutorial",
		}
		for _, p := range cafeBlocks {
			if strings.Contains(q, p) {
				return true
			}
		}

	case "generic":
		genericBlocks := []string{
			"write my essay", "do my homework", "homework help",
			"stock market tips", "crypto signals", "forex trading tips",
			"movie review", "celebrity gossip", "song lyrics",
		}
		for _, p := range genericBlocks {
			if strings.Contains(q, p) {
				return true
			}
		}
	}

	return false
}

// offTopicMessage returns the niche-appropriate off-topic redirect message.
func offTopicMessage(businessType string) string {
	switch promptPersona(businessType) { // the persona, not the raw type: Codevertex is "saas"
	case "flp":
		return "I'm Vera, your Forever business assistant. I can help with products, wellness topics, or growing your business. What would you like to start with?"
	case "codevertex":
		return "I'm Vera from Codevertex Africa. I can help with our IT services, Power Suite products, Digitika Academy courses, or technical questions. What would you like to know?"
	case "cafe":
		return "I'm Vera, your cafe assistant. I can help with the menu, upcoming events, table reservations, or anything about your dining experience. What can I help you with today?"
	default:
		return "I'm Vera, your business assistant. I can help with products, services, and business questions related to this company. What would you like to know?"
	}
}

// trimTurn lowercases a short message and drops its trailing punctuation and emoji spacing.
func trimTurn(q string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(q)), " .!?,")
}

func isGreeting(q string) bool {
	switch trimTurn(q) {
	case "hi", "hello", "hey", "good morning", "good afternoon", "good evening",
		"sup", "yo", "howdy", "hi there", "hello there", "hey there":
		return true
	}
	return swahiliGreeting(q) != ""
}

// swahiliGreeting is the usual answer to a Swahili or Sheng greeting ("Mambo?" "Poa!"), or ""
// when the turn is not one. Kenyan visitors often open this way, and an English brochure line
// back sounds like a machine.
func swahiliGreeting(q string) string {
	switch trimTurn(q) {
	case "habari", "habari yako", "habari gani", "habari za asubuhi", "habari za mchana", "habari za jioni":
		return "Nzuri sana!"
	case "mambo", "mambo vipi", "niaje", "sasa", "vipi", "sema", "sasa vipi":
		return "Poa sana!"
	case "hujambo", "hamjambo":
		return "Sijambo!"
	}
	return ""
}

// isClosing reports a sign-off such as "thanks" or "bye". It is never answered with an
// introduction (8 December 2026: a lead who said "Bye" got "Hello! I'm Vera…").
func isClosing(q string) bool {
	switch trimTurn(q) {
	case "thanks", "thank you", "thank u", "thanks a lot", "ok thanks", "okay thanks", "ok thank you",
		"thanks so much", "thank you so much", "thank you very much", "many thanks",
		// 22 December 2026: "Appreciate" went to the model and got "Have a great day!" again.
		"appreciate", "appreciated", "appreciate it", "much appreciated", "i appreciate",
		"bye", "goodbye", "good bye", "bye bye", "ok bye", "okay bye", "see you", "later",
		"asante", "asante sana", "asante sana sana", "sawa asante", "shukran", "nashukuru",
		"kwaheri", "tutaonana", "baadaye":
		return true
	}
	return isAck(q)
}

// swahiliTurn reports a sign-off said in Swahili, answered in Swahili.
func swahiliTurn(t string) bool {
	for _, w := range []string{"asante", "shukran", "nashukuru", "kwaheri", "tutaonana", "baadaye", "sawa"} {
		if strings.Contains(t, w) {
			return true
		}
	}
	return false
}

// isAck reports a bare acknowledgement such as "ok". In a running conversation it usually means
// "go on", not goodbye (9 December 2026: a lead's "Ok" after the ad template got a sign-off and
// used up one of her three replies).
func isAck(q string) bool {
	switch trimTurn(q) {
	case "ok", "okay", "k", "alright", "noted", "cool", "great", "sawa", "fine", "sure":
		return true
	}
	return false
}

// closingReply is the one-line sign-off for isClosing: never a line Vera already said in this
// conversation, in Swahili when the visitor signed off in Swahili, and a playful one for a
// second thank-you (pick).
func closingReply(input ChatInput) string {
	t := trimTurn(input.Question)
	sw := swahiliTurn(t)
	bye := strings.Contains(t, "bye") || t == "see you" || t == "later" || t == "kwaheri" || t == "tutaonana" || t == "baadaye"
	thanks := strings.Contains(t, "thank") || strings.Contains(t, "apprecia") || strings.Contains(t, "asante") ||
		t == "shukran" || t == "nashukuru" || t == "many thanks"
	// A playful line only when the business left the humour on (voice.go).
	playful := !input.noJokes
	switch {
	case bye && sw:
		return pick(input, byeSwahili...)
	case bye:
		return pick(input, byeLines...)
	case thanks && playful && thankedBefore(input.History):
		if sw {
			return pick(input, thanksAgainSwahili...)
		}
		return pick(input, thanksAgainLines...)
	// 22 December 2026: "Ok" got "...Have a great day!", then "Appreciate" got "Enjoy the rest of
	// your day!". A thank-you after Vera already wished them well is answered with a smile instead.
	case thanks && playful && wishedBefore(input.History):
		if sw {
			return pick(input, thanksAfterWishSwahili...)
		}
		return pick(input, thanksAfterWishLines...)
	case thanks && sw:
		return pick(input, thanksSwahili...)
	case thanks:
		return pick(input, thanksLines...)
	case sw:
		return pick(input, ackSwahili...)
	default:
		return pick(input, ackLines...)
	}
}

// The sign-off lines closingReply picks from.
var (
	byeLines           = []string{"Bye for now! Pop back any time.", "Bye, take care! I'm here whenever you need me.", "Bye! Catch you later."}
	byeSwahili         = []string{"Kwaheri! Karibu tena wakati wowote.", "Sawa, tutaonana! Niko hapa ukihitaji kitu.", "Haya, kwaheri ya kuonana!"}
	thanksLines        = []string{"You're welcome! Shout if anything else comes up.", "You're welcome, anytime! I'm right here if you need me.", "My pleasure. Enjoy the rest of your day!"}
	thanksSwahili      = []string{"Karibu sana! Ukiwa na swali lingine, niko hapa.", "Hakuna shida! Ukihitaji kitu kingine, nishtue tu.", "Karibu! Siku njema."}
	thanksAgainLines   = []string{"Twice in one chat? You're spoiling me now 😄 Anytime!", "Haha, the thank-yous are piling up! Anytime, really.", "Okay, now I'm blushing 😄 Happy to help."}
	thanksAgainSwahili = []string{"Asante tena? Wewe ni mkarimu sana 😄 Karibu!", "Haha, shukrani zimezidi leo! Karibu sana."}
	// After Vera already wished them a good day: no second wish, a smile instead.
	thanksAfterWishLines   = []string{"Haha, this is the politest goodbye I've had all week 😄 Anytime!", "We could keep thanking each other all day 😄 Anytime, really.", "You're making it hard to say bye 😄 Anytime!"}
	thanksAfterWishSwahili = []string{"Haha, tunaagana mara mbili leo 😄 Karibu sana!", "Karibu sana! Bado niko hapa ukinihitaji 😄"}
	ackLines           = []string{"Great. Just message me if anything else comes up.", "Cool, I'm here if you need anything.", "Alright! Give me a shout any time."}
	ackSwahili         = []string{"Sawa! Ukihitaji kitu, niko hapa.", "Poa! Nishtue tu ukiwa na swali."}
	againLines         = []string{"Hi again! What else can I help you with?", "Hey again! What's next?", "Hello again! What else can I do for you?"}
)

// thankedBefore reports a visitor who already thanked Vera earlier in this conversation.
func thankedBefore(history []ai.Message) bool {
	for _, m := range history {
		if m.Role != "user" {
			continue
		}
		t := trimTurn(m.Content)
		if isClosing(t) && !isAck(t) && (strings.Contains(t, "thank") || strings.Contains(t, "apprecia") || strings.Contains(t, "asante")) {
			return true
		}
	}
	return false
}

// templateReply is the canned answer for a turn that needs no model, or false when the model
// answers. A conversation already under way never hears the introduction again: a greeting gets
// a short "hi again", and an off-topic guess goes to the model, which reads the history (the
// classifier sees one message alone and misfires on follow-ups like "is this you").
func templateReply(input ChatInput, intent ai.Intent) (string, bool) {
	ongoing := len(input.History) > 0 || input.Continuing
	q := strings.ToLower(strings.TrimSpace(input.Question))
	// A lead who replies to the business's own message is answered by the model with the
	// campaign brief: a greeting there is the start of a sale, and an "ok" means carry on.
	if input.Sales != nil && !isClosing(q) {
		return "", false
	}
	if isAck(q) && (ongoing || input.Sales != nil) {
		return "", false
	}
	if isClosing(q) {
		return closingReply(input), true
	}
	if opensCall(input, intent) {
		return callReply(input), true
	}
	switch intent {
	case ai.IntentOffTopic:
		// A visitor is turned away by a fixed line only for what the keyword rules know (the weather,
		// football). The classifier's guess is often a misspelt word ("Vitimeti"), so the model reads
		// it with the reading rule (visitor.go).
		if ongoing || (onWidget(input) && !heuristicHit(input.Question)) {
			return "", false
		}
		return outOfScopeMessage(input), true
	case ai.IntentEscalate:
		if ownPage(input) {
			return personReply(input), true
		}
		return escalateMessage(input.BusinessType), true
	case ai.IntentSimpleFAQ:
		if !isGreeting(q) {
			return "", false
		}
		sw := swahiliGreeting(q)
		if ongoing {
			if sw != "" {
				return pick(input, sw+" Niambie, nikusaidie na nini tena?", sw+" Uko na swali lingine?"), true
			}
			return pick(input, againLines...), true
		}
		if ownPage(input) {
			return visitorGreeting(input, sw), true
		}
		if sw != "" {
			// "Poa sana! I'm Vera from Codevertex Africa..." keeps the introduction after their greeting.
			return sw + " " + strings.TrimPrefix(greetingMessage(input.BusinessType), "Hello! "), true
		}
		return greetingMessage(input.BusinessType), true
	}
	return "", false
}

// greetingMessage opens a new conversation.
func greetingMessage(businessType string) string {
	switch promptPersona(businessType) { // the persona, not the raw type: Codevertex is "saas"
	case "flp":
		return "Hello! Welcome to Forever Living Products. I can help you with product info, the business opportunity, or anything else about Forever. What would you like to know?"
	case "codevertex":
		return "Hello! I'm Vera from Codevertex Africa. I can help with our IT services, Digitika Academy courses, or the Power Suite platform. What would you like to know?"
	case "cafe":
		return "Hello! Welcome! I'm Vera. I can help with our menu, upcoming events, table reservations, or anything about your visit. What can I help you with today?"
	default:
		return "Hello! I'm Vera, this business's assistant. Ask me anything about our products and services."
	}
}

// outOfScopeMessage answers the scope guard: the introduction only when the conversation is new.
func outOfScopeMessage(input ChatInput) string {
	if ownPage(input) {
		return pick(input, declineLines[promptPersona(input.BusinessType)]...)
	}
	if len(input.History) > 0 || input.Continuing {
		return "That's outside what I can help with here, sorry. Anything else about our products or services?"
	}
	return offTopicMessage(input.BusinessType)
}
