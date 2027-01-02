package rag

import "regexp"

// IntentWho marks the answer to "who am I talking to?".
const IntentWho = "identity"

// A message that only asks who is on the other side. On 2027-01-02 one visitor's "who am I talking to?"
// got "I can only help with questions about ...", and "are you a real person?" a hand-over without an answer.
const hello = `(?:(?:hi|hey|hello|habari(?: yako)?|hujambo|jambo|mambo|sasa|niaje|good (?:morning|afternoon|evening))(?: there)?[\s,.!]+)*(?:(?:and|so|but|ok|okay|sorry|please|kwani|samahani)[\s,]+)*`

var (
	asksName  = regexp.MustCompile(`(?i)^\s*` + hello + `(?:who (?:am i|is this i am|i am) (?:talking|speaking|chatting|texting) (?:to|with)|who (?:are you|r u|is this|is there|is that)|who's (?:this|there|that)|what(?:'s| is) your name|(?:may|can|could) i know (?:your name|who you are|who this is|who i(?:'m| am) (?:talking|speaking|chatting) (?:to|with))|(?:wewe )?ni nani(?: wewe)?|wewe nani|(?:na|nina)(?:ongea|zungumza|chat) na nani|unaitwa (?:nani|aje)|jina lako(?: ni)? (?:nani|gani))(?: please| tafadhali| kwani)?[\s?.!]*$`)
	asksHuman = regexp.MustCompile(`(?i)^\s*` + hello + `(?:(?:are|r) (?:you|u) (?:really |actually |even |just )?(?:an? )?(?:real|actual|live|human|person|bot|robot|chatbot|machine|computer|ai|automated)|is this (?:really |actually |just )?(?:an? )?(?:(?:real|actual|live) )?(?:human|person|bot|robot|chatbot|machine|computer|ai|automated)|am i (?:really |actually )?(?:talking|speaking|chatting|texting) (?:to|with) (?:an? )?(?:real|actual|live|human|person|bot|robot|chatbot|machine|computer|ai)|(?:je,? )?(?:wewe )?(?:ni|u) (?:mtu|roboti|robot|bot|mashine))(?: (?:person|human|being|bot|robot|assistant|or|an?|real|machine|computer|ai|wa|kweli|halisi|ama|au|mtu|roboti|mashine))*[\s?.!]*$`)
)

// asksWho reports a visitor of the business's page who asks who answers them, once the card says so.
func asksWho(input ChatInput) bool {
	return ownPage(input) && (asksName.MatchString(input.Question) || asksHuman.MatchString(input.Question))
}

// whoReply says both: the person who speaks for the business, and that the assistant types. Whoever
// asks for a person gets the way to one.
func whoReply(input ChatInput) string {
	s := input.card.Speaker
	own := s.Name != "" && s.Name != "Vera" // a person of the business, who can also write themselves
	business := input.card.Name
	if inSwahili(input.Question) || swahiliWho.MatchString(input.Question) {
		who := "Huyu ni msaidizi wa kiotomatiki wa " + business
		switch {
		case own && s.From != "":
			who = "Mimi ni " + s.Name + " kutoka " + s.From + ", na huyu ni msaidizi wangu wa kiotomatiki"
		case own:
			who = "Mimi ni " + s.Name + ", na huyu ni msaidizi wangu wa kiotomatiki"
		}
		return who + ", kwa hivyo unapata jibu mara moja. " + toPerson(input, "Ukitaka kuongea na mtu, niambie tu.", "Ukitaka kuongea na mtu, tuma ujumbe WhatsApp: ")
	}
	who := "I'm the automated assistant of " + business
	if own {
		who = "I'm " + s.Line + ", and this is my automated assistant"
	}
	return who + ", so you get an answer right away. " + toPerson(input, "Would you rather talk to a person? Just say so.", "Would you rather talk to a person? Just say so, or write on WhatsApp: ")
}

var swahiliWho = regexp.MustCompile(`(?i)\b(?:nani|mtu|roboti|mashine|lako)\b`)

func toPerson(input ChatInput, ask, link string) string {
	if l := input.card.whatsAppLink(); l != "" {
		return link + l
	}
	return ask
}
