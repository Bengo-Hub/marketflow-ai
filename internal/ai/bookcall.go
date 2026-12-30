package ai

import (
	"regexp"
	"strings"
)

// IntentBookCall is a visitor who wants a call, a meeting or a demo. It used to be "escalate": on 28
// and 29 December 2026 three visitors of a Forever page tapped "Book a call", got a line without a
// name, a link or a time, and a help ticket form asking for an issue and a priority. None came back.
// The chat widget opens its "Book a Call" form for this intent.
const IntentBookCall Intent = "book_call"

// callAskRe reads the ask on lower-case words with the punctuation removed, in English and Swahili
// ("nipigie" is "call me").
var callAskRe = regexp.MustCompile(`\b(book|schedule|arrange|set up|request)( me| us)?( a| an| the| my| your| one)?( quick| free| short| phone| video| virtual| online| zoom| google meet)* (call|meeting|demo|consultation|callback)\b` +
	`|\b(want|need|like|have|get) (a|an)( quick| free| short| phone| video| virtual| online| zoom)* (call|meeting|demo|consultation|callback)\b` +
	`|\bcall me\b|\bgive me a call\b|\b(talk|speak) (on|over|by) (the )?phone\b` +
	`|\b(nipigie|nipigieni|mnipigie|nipigiwe|unipigie|nipigia|kupigiwa) ?(simu)?\b`)

// callAskWords is the longest message still read as a bare ask.
const callAskWords = 12

// CallAsk reports a message that asks for a call, a meeting or a demo.
func CallAsk(text string) bool {
	return callAskRe.MatchString(strings.TrimSpace(notWord.ReplaceAllString(strings.ToLower(text), " ")))
}

// BareCallAsk is a CallAsk without any detail to act on (no number, time or email address): the
// visitor needs the way to book, not a conversation about it. "Call me tomorrow at 10 on 0712..."
// carries details and goes to the booking tools.
func BareCallAsk(text string) bool {
	return CallAsk(text) && len(strings.Fields(text)) <= callAskWords && !strings.ContainsAny(text, "0123456789@")
}
