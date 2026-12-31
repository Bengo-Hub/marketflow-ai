package compliance

import (
	"regexp"
	"strings"
)

// Honest words about an illness in a chat answer. On 31 December 2026 a visitor asked what helps with
// diabetes. The answer said that the products are not a cure and to ask a doctor, was blocked for the
// word "cure", its rewrite was blocked for "treatment" (the doctor's), and the visitor got "I'd rather
// not guess on that". The rules ask for exactly the blocked answer: the United States' required note
// says "not intended to diagnose, treat, cure, or prevent any disease" (21 CFR 101.93(c)), and the
// FTC's Health Products Compliance Guidance (Example 12) calls an advert deceptive unless it says
// plainly that the product is not intended to treat the condition.
//
// The same guidance says that such a note never makes up for a claim next to it. So only the words of
// the denial are set aside here; the rest of the answer meets every rule. This holds for chat answers
// only. Adverts, posts and everything else the team writes keep the plain word list.

// claimWord finds the health words the rules block, in all their forms.
var claimWord = regexp.MustCompile(`(?i)\b(cur(?:e[sd]?|ing)|treat(?:s|ed|ing|ments?)?|heal(?:s|ed|ing)?|prevent(?:s|ed|ing|ion)?|(?:(?:ina|zina|hu|ita|zita|ime|zime)(?:yo|zo)?|ku)(?:tibu|ponya))\b`)

// denied matches the end of a text that denies the word after it: a negation, then nothing but words a
// denial is made of. "Not intended to diagnose, treat, " and "si dawa ya " match; "not just a drink
// that " and "don't wait to " do not, because of "just", "drink" and "wait". Who is spoken of ("it",
// "our products") is allowed only after "say" or "claim": "not a medicine, it cures" is a claim. A
// plain "no" counts only right before the word or with "proof": "no medicine can cure it like aloe".
var denied = regexp.MustCompile(`(?i)\b(?:` +
	`(?:not|never|cannot|(?:can|isn|aren|doesn|don|won|wasn|hasn|haven|didn|wouldn|couldn|shouldn)['’]?t|si|sio|siyo|haiwezi|haziwezi|hatuwezi)` +
	`(?:\s+(?:(?:diagnose|treat|cure|heal|prevent|treating|curing|healing|preventing),?|a|an|any|as|the|is|are|be|been|being|to|or|nor|and|for|of|that|can|will|` +
	`meant|intended|made|designed|able|known|proven|shown|approved|used|sold|products?|supplements?|medicines?|medical|remedy|remedies|substitute|replacement|` +
	`(?:say|claim|promise|guarantee|mean|proof|evidence)(?:\s+(?:that|it|they|this|these|any|of|our|them|products?))*|` +
	`dawa|ya|za|(?:kusema|kudai|kuahidi)(?:\s+(?:kwamba|kuwa|bidhaa|hii|hizi|zetu))*))*` +
	`|no(?:\s+(?:proof|evidence)(?:\s+(?:that|it|they|this|these|our|products?|can|will))*)?` +
	`)\s+$`)

var (
	sentenceEnd = regexp.MustCompile(`[.!?\n]`)
	clauseEnd   = regexp.MustCompile(`(?i)[,;:]|\s(?:and|so|but|na|lakini)\s`)
	// notDenied are openings that turn a negation around: "there is no illness it can't cure", "if it
	// doesn't cure you", "why not treat".
	notDenied = regexp.MustCompile(`(?i)\b(?:no|not|never|nothing|none|hardly|if|unless|until|whether|why|when|kama|hakuna)\b`)
	// others are who else may fail: "doctors can't cure it" praises the product without naming it.
	others      = regexp.MustCompile(`(?i)\b(?:doctors?|hospitals?|clinics?|medicines?|medications?|drugs?|pills?|tablets?|others?|chemicals?|daktari|madaktari|hospitali)\b`)
	notMedicine = regexp.MustCompile(`(?i)\b(?:not|never|isn['’]?t|aren['’]?t|si|sio)\s+(?:a\s+|an\s+)?(?:medicines?|medications?|drugs?|dawa)\b`)
	// contrast is a claim made by leaving the word out: "but our aloe does", "without aloe".
	contrast = regexp.MustCompile(`(?i)\b(?:without|unless|until|bila)\b|\b(?:does|do|can|will|is|did)\s*(?:[.!?,;]|$)`)
	carerCan = regexp.MustCompile(`(?i)\bdoctors?\s+(?:does|do|can|will|is)\b`)
	// carer is who may treat an illness, and theirs the treatment that is theirs, not the product's.
	carer  = regexp.MustCompile(`(?i)\b(?:doctors?|physicians?|clinics?|hospitals?|nurses?|pharmacists?|health\s*care|health\s+(?:professionals?|workers?|providers?)|medical\s+(?:professionals?|team|advice|care)|prescribed|daktari)\b`)
	theirs = regexp.MustCompile(`(?i)\b(?:your|their|his|her|current|prescribed|medical|diabetes|cancer|doctor['’]?s)\s+(?:(?:current|prescribed|medical|diabetes|cancer)\s+)?$`)
)

// honestHealth returns text with the words of a plain denial ("is not a cure") and of a doctor's own
// treatment ("keep to your treatment, ask your doctor") blanked out, at the same length, for the
// checks to read. The text that is sent never changes.
func honestHealth(text string) string {
	hits := claimWord.FindAllStringIndex(text, -1)
	if len(hits) == 0 {
		return text
	}
	out := []byte(text)
	for _, h := range hits {
		from := 0
		if ends := sentenceEnd.FindAllStringIndex(text[:h[0]], -1); ends != nil {
			from = ends[len(ends)-1][1]
		}
		to := len(text)
		if end := sentenceEnd.FindStringIndex(text[h[1]:]); end != nil {
			to = h[1] + end[1]
		}
		before, word, after := text[from:h[0]], strings.ToLower(text[h[0]:h[1]]), text[h[1]:to]
		if isDenied(before, after) || (strings.HasPrefix(word, "treatment") && theirs.MatchString(before) && carer.MatchString(before+" "+after)) {
			for i := h[0]; i < h[1]; i++ {
				out[i] = ' '
			}
		}
	}
	return string(out)
}

// isDenied reports a claim word that stands in a plain denial about the business's own products.
// before and after are the rest of its sentence.
func isDenied(before, after string) bool {
	m := denied.FindStringIndex(before)
	if m == nil || contrast.MatchString(carerCan.ReplaceAllString(after, " ")) {
		return false
	}
	lead := before[:m[0]]
	if others.MatchString(notMedicine.ReplaceAllString(lead, " ")) {
		return false
	}
	if cuts := clauseEnd.FindAllStringIndex(lead, -1); cuts != nil {
		lead = lead[cuts[len(cuts)-1][1]:]
	}
	return !notDenied.MatchString(lead)
}

// ChatViolations is Violations for a chat answer: an honest word about an illness is no violation.
func (f *Filter) ChatViolations(response, businessType string) []string {
	return f.Violations(honestHealth(response), businessType)
}
