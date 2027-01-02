package team

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/guardrail"
)

// Offers in a script must come from the brief (2026-11-19 audit, finding 10): the writer once
// closed a POS ad on a "free demo session" the business never offered. GuardOffers finds offers
// and calls to action the brief's offering text does not back, takes them out of the script and
// reports each one, so the owner reviews the change before anything is rendered.

// offerRule is one kind of offer and the words in the brief that would back it.
type offerRule struct {
	re   *regexp.Regexp
	back []string
	name string
}

var offerRules = []offerRule{
	{regexp.MustCompile(`(?i)\bfree\s+(?:\w+\s+){0,2}?(?:demo|demos|trial|trials|consultation|delivery|shipping|session|sessions|class|classes|lesson|lessons|installation|setup|training|month|week|sample|samples|gift|quote|assessment|audit|test drive|account)\b`),
		[]string{"free"}, "a free offer"},
	{regexp.MustCompile(`(?i)\b\d{1,2}\s?%\s?(?:off|discount)\b|\bpercent off\b|\bdiscount(?:s|ed)?\b|\bhalf[- ]price\b|\bpunguzo\b`),
		[]string{"discount", "% off", "%off", "percent off", "half price", "half-price", "punguzo"}, "a discount"},
	{regexp.MustCompile(`(?i)\bbuy one,? get one\b|\bbogof?\b|\b2 for 1\b|\btwo for one\b`),
		[]string{"buy one", "bogo", "2 for 1", "two for one"}, "a bundle offer"},
	{regexp.MustCompile(`(?i)\bmoney[- ]back\b|\bfull refund\b|\bno questions asked\b`),
		[]string{"money back", "money-back", "refund"}, "a refund promise"},
	{regexp.MustCompile(`(?i)\b(?:special|limited|launch|exclusive)\s+offer\b|\blimited time\b|\bwhile stocks last\b`),
		[]string{"offer", "limited", "while stocks last"}, "a time-limited offer"},
	{regexp.MustCompile(`(?i)\bpromo(?:tion)?\s+code\b|\bcoupon\b|\bvoucher\b|\bcashback\b`),
		[]string{"promo", "promotion code", "coupon", "voucher", "cashback"}, "a promotion"},
	{regexp.MustCompile(`(?i)\bbure\b`), []string{"bure", "free"}, "a free offer"},
	// Scarcity the brief does not state is invented urgency (marketing laws: urgency only when true).
	{regexp.MustCompile(`(?i)\bspots?\s+(?:fill|are filling|go)\s+fast\b|\blimited\s+(?:spots|places|seats|slots)\b|\bonly\s+\d+\s+(?:spots|places|seats|slots)\s+left\b|\bselling\s+fast\b|\bhurry\b`),
		[]string{"limited", "spots left", "places left", "seats left"}, "scarcity"},
	// A phone number in the voice or captions is never the writer's to give: the end card draws the
	// business's real contacts (media/contacts.go), and a written number may be made up.
	{regexp.MustCompile(`(?:\+?254[\s-]?|\b0)[17]\d{2}[\s-]?\d{3}[\s-]?\d{3}\b`), []string{"\x00"}, "a phone number"},
	// An invitation to a class or course needs a brief that teaches something (inventedService below).
	{joinTeaching, []string{"course", "class", "lesson", "workshop", "webinar", "holiday camp", "bootcamp", "boot camp", "tuition", "training", "enrol", "learn", "teach",
		"student", "pupil", "skill", "school", "academy", "college", "coach", "tutor", "kozi", "mafunzo", "warsha", "darasa"}, "a class or course"},
}

// A product is never sold as a course or a class (2026-12-27: a multivitamin called Forever Kids
// was offered as a "Forever Kids Course" with a "course slot"). teachingNoun are the words for
// something taught; a business may use them only when its own facts do.
const teachingNoun = `(?:courses?|class(?:es)?|lessons?|workshops?|webinars?|master ?class(?:es)?|boot ?camps?|holiday camps?|tuition|trainings?|kozi|mafunzo|warsha|madarasa)`

var (
	// teaches finds a business that sells learning, in its own offerings or brand context.
	teaches = regexp.MustCompile(`(?i)\b(?:` + teachingNoun + `|academ(?:y|ies|ic)|college|institute|university|tutor(?:s|ing)?|curriculum|coaching|admissions?|education(?:al)?|enrol(?:l)?(?:ment|ments|ling|led|s)?)\b`)
	// notTeaching are common phrases that hold one of the words and teach nothing.
	notTeaching = regexp.MustCompile(`(?i)\bof course\b|\b(?:main|first|second|three|two|golf)[- ]courses?\b|\b(?:world|first|middle|working|business|economy)[- ]class\b`)
	// surelyTeaching is a word with no other everyday meaning in an ad; joinTeaching is an invitation
	// to a class, course or training.
	surelyTeaching = regexp.MustCompile(`(?i)\b(?:courses?|webinars?|master ?class(?:es)?|boot ?camps?|holiday camps?|tuition|enrol(?:l)?(?:ment|ments|ling|led|s)?|kozi|warsha)\b`)
	joinTeaching   = regexp.MustCompile(`(?i)\b(?:book|join|enrol(?:l)?|register|sign up|reserve|attend|jiunge|jisajili)\b[^.!?;]{0,40}?\b` + teachingNoun + `\b`)
)

// sellsLearning reports whether a business's own words name something it teaches.
func sellsLearning(own string) bool {
	return teaches.MatchString(notTeaching.ReplaceAllString(own, " "))
}

// inventedService names the words in s that turn one of the offerings into a class, course or
// training the business does not sell; "" when there are none. own is only what the business says
// of itself (offerings, descriptions, brand context), never the season, the market or a competitor.
func inventedService(s string, offerings []string, own string) string {
	if sellsLearning(own) {
		return ""
	}
	s = notTeaching.ReplaceAllString(s, " ")
	for _, re := range []*regexp.Regexp{surelyTeaching, joinTeaching} {
		if m := re.FindString(s); m != "" {
			return m
		}
	}
	// "Forever Kids workshops", "the Forever Kids training": the offering's name with the word after it.
	for _, o := range offerings {
		if o = strings.TrimSpace(o); o == "" {
			continue
		}
		re, err := regexp.Compile(`(?i)\b` + regexp.QuoteMeta(o) + `(?:'s)?\s+(?:\w+\s+)?` + teachingNoun + `\b`)
		if err != nil {
			continue
		}
		if m := re.FindString(s); m != "" {
			return m
		}
	}
	return ""
}

// productKinds are words that say what a product is, each with the words of its own description
// that make them true.
var productKinds = []struct {
	says *regexp.Regexp
	back []string
}{
	{regexp.MustCompile(`(?i)\b(?:drinks?|drinking|beverages?|juices?|smoothies?|sip|sips|sipping|kinywaji|vinywaji)\b`),
		[]string{"drink", "beverage", "juice", "smoothie", "nectar", "sip", "tea", "coffee", "water", "shake", "wine", "beer", "kinywaji"}},
	{regexp.MustCompile(`(?i)\b(?:hydrat\w+|electrolytes?)\b`), []string{"hydrat", "electrolyte", "moistur"}},
	{regexp.MustCompile(`(?i)\b(?:soaps?|body wash|shower gel|sabuni)\b`), []string{"soap", "wash", "shower", "sabuni"}},
	{regexp.MustCompile(`(?i)\b(?:lotions?|creams?|serums?|moisturi[sz]ers?)\b`), []string{"lotion", "cream", "serum", "moistur"}},
	{regexp.MustCompile(`(?i)\b(?:tooth ?paste|tooth ?gel|mouth ?wash)\b`), []string{"tooth", "mouth"}},
}

// wrongKind names the words in s that make a product something its own line does not say; "" when
// there are none. products is one "Name: description" a line. A text that names no product, or a
// second one the words are true for, passes.
func wrongKind(s, products string) string {
	low := strings.ToLower(s)
	var own strings.Builder
	for _, line := range strings.Split(products, "\n") {
		name, _, ok := strings.Cut(line, ": ")
		name = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "forever ")
		if ok && name != "" && strings.Contains(low, name) {
			own.WriteString(strings.ToLower(line) + "\n")
		}
	}
	if own.Len() == 0 {
		return ""
	}
	for _, k := range productKinds {
		if m := k.says.FindString(s); m != "" && !backed(own.String(), k.back) {
			return m
		}
	}
	return ""
}

// backed reports whether the brief's text holds any of the words.
func backed(facts string, words []string) bool {
	for _, w := range words {
		if strings.Contains(facts, w) {
			return true
		}
	}
	return false
}

const monthName = `(?:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*`

// deadlineDate is a closing date put on a purchase ("Order before Dec 15", "Register by 20 January").
var deadlineDate = regexp.MustCompile(`(?i)\b(?:order|buy|book|enrol|enroll|register|apply|pay|sign up|ends?|valid|offer)\b[^.!?]{0,30}?\b(?:before|by|until|till)\s+(` +
	monthName + `\s+\d{1,2}|\d{1,2}(?:st|nd|rd|th)?\s+` + monthName + `)\b`)

// inventedOffer names the first price, offer or deadline in s that the business's facts do not
// back; "" when there is none.
func inventedOffer(s, facts string) string {
	low := strings.ToLower(facts)
	if f := guardrail.UnsupportedFigures(s, guardrail.AllowedNumbers(facts)); len(f) > 0 {
		return f[0].Text
	}
	for _, r := range offerRules {
		if m := r.re.FindString(s); m != "" && !backed(low, r.back) {
			return m
		}
	}
	for _, m := range deadlineDate.FindAllStringSubmatch(s, -1) {
		if !strings.Contains(low, strings.ToLower(m[1])) {
			return m[0]
		}
	}
	return ""
}

// sentenceSplit cuts a line into sentences, keeping their end marks.
var sentenceSplit = regexp.MustCompile(`[^.!?]+[.!?]*`)

// dropOffer removes every sentence of s that makes the offer; it returns the rest and whether
// anything was removed.
func dropOffer(s string, re *regexp.Regexp) (string, bool) {
	if !re.MatchString(s) {
		return s, false
	}
	var kept []string
	for _, sent := range sentenceSplit.FindAllString(s, -1) {
		if t := strings.TrimSpace(sent); t != "" && !re.MatchString(t) {
			kept = append(kept, t)
		}
	}
	return strings.Join(kept, " "), true
}

// GuardOffers removes the offers the brief does not back from the script's voiceover, captions,
// hooks and CTA, and returns a finding for each. facts is the brief's offering text (name,
// description, price, promotion code and end date) and anything the owner wrote in the request.
func GuardOffers(v *VideoScript, facts string) []Finding {
	if v == nil {
		return nil
	}
	facts = strings.ToLower(facts)
	var out []Finding
	report := func(where, quote, name string) {
		out = append(out, Finding{Quote: quote, Severity: "review",
			Issue: fmt.Sprintf("The %s promised %s that the brief does not offer.", where, name),
			Fix:   "Removed. Add the offer to the brief first if the business really makes it."})
	}
	for _, r := range offerRules {
		if backed(facts, r.back) {
			continue
		}
		for i := range v.Scenes {
			sc := &v.Scenes[i]
			if m := r.re.FindString(sc.Voiceover); m != "" {
				sc.Voiceover, _ = dropOffer(sc.Voiceover, r.re)
				report(fmt.Sprintf("voiceover of scene %d", i+1), m, r.name)
			}
			if m := r.re.FindString(sc.Caption); m != "" {
				sc.Caption, _ = dropOffer(sc.Caption, r.re)
				report(fmt.Sprintf("caption of scene %d", i+1), m, r.name)
			}
		}
		hooks := v.Hooks[:0]
		for _, h := range v.Hooks {
			if m := r.re.FindString(h); m != "" {
				report("hook", m, r.name)
				if h, _ = dropOffer(h, r.re); strings.TrimSpace(h) == "" {
					continue
				}
			}
			hooks = append(hooks, h)
		}
		v.Hooks = hooks
		if m := r.re.FindString(v.CTA); m != "" {
			v.CTA, _ = dropOffer(v.CTA, r.re)
			report("call to action", m, r.name)
		}
	}
	return out
}
