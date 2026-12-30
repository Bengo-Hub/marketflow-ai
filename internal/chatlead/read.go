// Package chatlead turns a visitor who types a phone number into the chat into a lead. In the sixty
// days to 30 December 2026 the public chats of all businesses together held not one lead: a number
// typed in the conversation stayed in the conversation, and the business never called back.
package chatlead

import (
	"regexp"
	"strings"
	"unicode"
)

var (
	phoneRe = regexp.MustCompile(`(?:\+|\b)\d(?:[ .()\-]{0,2}\d){8,14}\b`)
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	// Kenyan mobile numbers start with 07 or 01; Uganda, Tanzania and Rwanda share 07.
	localRe = regexp.MustCompile(`^0[17]\d{8}$`)
	kenyaRe = regexp.MustCompile(`^254[17]\d{8}$`)
)

// Phone is the first phone number in a message, digits only with a leading + when it has a country
// code, or "" when there is none. Dates, prices and order numbers are no phone numbers: without a
// plus only a local mobile number or a full Kenyan one counts.
func Phone(text string) string {
	for _, m := range phoneRe.FindAllString(text, -1) {
		digits := digitsOf(m)
		switch {
		case strings.HasPrefix(m, "+") && len(digits) >= 9 && len(digits) <= 15:
			return "+" + digits
		case kenyaRe.MatchString(digits):
			return "+" + digits
		case localRe.MatchString(digits):
			return digits
		}
	}
	return ""
}

// samePhone compares two numbers by their last nine digits, as marketflow-api matches people.
func samePhone(a, b string) bool {
	a, b = digitsOf(a), digitsOf(b)
	return len(a) >= 9 && len(b) >= 9 && a[len(a)-9:] == b[len(b)-9:]
}

func digitsOf(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// introRe is how people give their name in English and Swahili.
var introRe = regexp.MustCompile(`(?i)\b(?:my name is|my names are|name is|name:|i am called|naitwa|jina langu ni|jina ni|mimi ni)\s+(.+)`)

// notAName are words that stand beside a number and are no part of a name.
var notAName = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a about after again am an and any are ask asap at back be best book business but buy by call can contact
		could day do email for from get give good hallo have hello help here hey hi hii how i if im in info information interested is it its join
		just know later let like line me mine morning my need no not now number of ok okay on one or order phone please pls price product products reach
		sasa see send sms so some talk tell text thank thanks that the then there this to today tomorrow try up urgent use want we whatsapp what when
		will with work would yes you your
		asante bei habari hapa hii hiyo jina kwa langu leo mambo mimi naomba nambari namba nataka ndio ni nipigie nisaidie nitumie niko sawa simu tafadhali wangu yangu`) {
		m[w] = true
	}
	return m
}()

// Name is the name in a message: after "my name is" or "naitwa", else the one to three words that
// stand alone beside the number ("Jane Wanjiku 0712 345 678"). "" when there is none to be sure of.
func Name(text string) string {
	if m := introRe.FindStringSubmatch(text); m != nil {
		return nameWords(strings.Fields(clean(m[1])), true)
	}
	return nameWords(strings.Fields(clean(text)), false)
}

// clean leaves only the words: numbers, addresses and punctuation are taken out.
func clean(text string) string {
	text = phoneRe.ReplaceAllString(emailRe.ReplaceAllString(text, " , "), " , ")
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || r == '\'' || r == '-' {
			return r
		}
		return ' '
	}, text)
}

// nameWords joins up to three words of a name. cut stops at the first other word ("Jane and my
// number is"); without it any other word means the message is a sentence, not a name.
func nameWords(words []string, cut bool) string {
	var out []string
	for _, w := range words {
		w = strings.Trim(w, "'-")
		if len([]rune(w)) < 2 || notAName[strings.ToLower(w)] {
			if cut {
				break
			}
			return ""
		}
		if len(out) == 3 {
			if cut {
				break
			}
			return ""
		}
		r := []rune(strings.ToLower(w))
		r[0] = unicode.ToUpper(r[0])
		out = append(out, string(r))
	}
	return strings.Join(out, " ")
}

// Email is the first email address in a message, or "".
func Email(text string) string { return emailRe.FindString(text) }
