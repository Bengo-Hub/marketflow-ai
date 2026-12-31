package compliance

import (
	"regexp"
	"strings"
)

// Forever's required notes in a conversation. Check adds them to any text with a word such as
// "health" or "business" in it, which is right for a poster and wrong for a chat: on 28 and 29
// December 2026 a refusal ("that question is outside my expertise") carried both notes, and so did
// every following reply. In a chat the note stands under the sentence that needs it, a claim about
// health, skin, weight or earnings, and once in a conversation. The words stay Forever's own.

// claimKind is one required note and the claim that needs it: a sentence with a topic word, and an
// effect word when the kind has one.
type claimKind struct {
	topic, effect *regexp.Regexp
	note          func(*Filter) string
	// product marks the notes about what a product does. One reply carries one of them: an answer
	// about a drink and a cream ended with two notes that say nearly the same.
	product bool
}

// effectWords say that something does something for the body. "I can help with" is no effect.
var effectWords = regexp.MustCompile(`(?i)\b(supports?|supporting|promotes?|promoting|boosts?|boosting|improves?|improving|reduces?|reducing|relieves?|eases?|soothes?|soothing|nourish\w*|hydrat\w*|moistur\w*|strengthens?|protects?|restores?|balances?|cleanses?|detox\w*|contains?|rich in|packed with|full of|source of|(good|great|ideal|perfect) for|known for|benefits?` +
	`|help(s|ing)? (to )?(maintain|support|keep|boost|improve|reduce|relieve|ease|soothe|protect|restore|balance|nourish|hydrate|strengthen|cleanse|your|the body)` +
	`|(ina|hu|zina|ya|ku)(saidia|imarisha|boresha|linda|punguza|ongeza))\b`)

var claimKinds = []claimKind{
	{
		topic:  regexp.MustCompile(`(?i)\b(health\w*|nutri\w*|supplement\w*|vitamin\w*|mineral\w*|antioxidant\w*|omega\w*|immun\w*|digest\w*|gut|stomach|energy|wellness|well-being|joints?|bones?|heart|circulation|brain|gums?|teeth|body|aloe|afya|kinga|mwili|nguvu|tumbo)\b`),
		effect: effectWords,
		note:   func(f *Filter) string { return f.nutritionalDiscl }, product: true,
	},
	{
		topic:  regexp.MustCompile(`(?i)\b(skin|skincare|wrinkles?|anti-?ag(e)?ing|complexion|acne|scars?|lips|ngozi|uso)\b`),
		effect: effectWords,
		note:   func(f *Filter) string { return f.skinCareDiscl }, product: true,
	},
	{
		topic: regexp.MustCompile(`(?i)\b(earn\w*|incomes?|commissions?|bonus(es)?|profits?|salary|(make|making) money|kipato|mapato)\b`),
		note:  func(f *Filter) string { return f.incomeDiscl },
	},
	{
		topic: regexp.MustCompile(`(?i)\b(weight (loss|management|control)|(lose|losing|manage|managing|control|shed|kupunguza) (your )?(weight|fat|kilos?|uzito)|slim\w*|burns? fat|belly fat|detox\w*|cleanse program\w*)\b`),
		note:  func(f *Filter) string { return f.weightDiscl },
	},
}

// chatSentence ends a sentence of a reply; the mark stays with it, so a question can be told apart.
var chatSentence = regexp.MustCompile(`[^.!?\n]+[.!?]*`)

// claims reports a sentence, not a question, that makes the kind's claim.
func (k claimKind) claims(text string) bool {
	for _, s := range chatSentence.FindAllString(text, -1) {
		if strings.HasSuffix(strings.TrimSpace(s), "?") {
			continue
		}
		if k.topic.MatchString(s) && (k.effect == nil || k.effect.MatchString(s)) {
			return true
		}
	}
	return false
}

// CheckChat is CheckForTenant for one reply of a conversation: the same blocked claims, read past an
// honest denial (denial.go), with Forever's notes only under a claim and once per conversation.
// earlier are the assistant's previous replies; pass none for a text that is read on its own.
func (f *Filter) CheckChat(response, businessType string, earlier []string) (string, bool, string) {
	checked := honestHealth(response)
	if t := rules.lookup(businessType); t.Strict != TypeFLP {
		if reason, blocked := checkBlocks(t, checked); blocked {
			return "", true, reason
		}
		return response, false, ""
	}
	for _, re := range f.blockedPatterns {
		if re.MatchString(checked) {
			return "", true, "blocked pattern: " + re.String()
		}
	}
	// Check's word swaps ("cure" becomes "supports") are not used here: every word they know is
	// blocked above, unless it is denied, and "is not a supports" would turn the denial around.
	before := strings.Join(earlier, "\n")
	said := response
	noted := false
	for _, k := range claimKinds {
		note := strings.TrimSpace(k.note(f))
		if strings.Contains(said, note) {
			noted = noted || k.product
			continue
		}
		if !k.claims(said) || (k.product && noted) {
			continue
		}
		// The stored reply can be the text before the note was added, so the same claim earlier
		// means the note stood under it.
		if strings.Contains(before, note) || k.claims(before) {
			continue
		}
		response += k.note(f)
		noted = noted || k.product
	}
	return response, false, ""
}
