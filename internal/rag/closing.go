package rag

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/salesplay"
)

// Closing a conversation (owner, 31 December 2026). A visitor of a Forever page asked about delivery
// to Kisumu, a price that stands in the public shop, and how to join. Each time the answer was "I
// don't have that detail, I'll pass it to the team", with a question for a phone number and nothing
// to fill it into. Now a visitor's answer is written from the business's sales play (salesplay): the
// couriers of the town they name, today's price with the order link, and one next step per kind of
// question, which opens under the reply. It holds for every business type; the play differs.
//
// The persuasion stays honest: what the reply promises is what the business then does (the step's
// to-do goes to it with the lead), no urgency, stock or story is made up, and a "no" is taken.

// Next is what opens under a reply: the step's form, the video and the call.
type Next struct {
	Topic string     `json:"topic,omitempty"`
	Form  *NextForm  `json:"form,omitempty"`
	Video *NextVideo `json:"video,omitempty"`
	Call  *NextCall  `json:"call,omitempty"`
}

// NextForm is a short form: name, email, phone and one question.
type NextForm struct {
	Key     string          `json:"key"`
	Title   string          `json:"title"`
	Benefit string          `json:"benefit"`
	Button  string          `json:"button"`
	Done    string          `json:"done"`
	Ask     salesplay.Field `json:"ask"`
	// Value fills the question with what the visitor already said (the product, the town).
	Value   string `json:"value,omitempty"`
	Privacy string `json:"privacy,omitempty"`
}

// NextVideo is a video to play inside the chat.
type NextVideo struct {
	URL   string `json:"url"`
	Title string `json:"title"`
}

// NextCall is the "Book a call" button; without a booking page the chat window opens its call form.
type NextCall struct {
	Title string `json:"title,omitempty"`
	Label string `json:"label"`
	URL   string `json:"url,omitempty"`
}

const (
	// inheritWords bounds a follow-up that carries on the last question's topic ("Kisumu", "and the
	// lotion?").
	inheritWords = 6
	// healthWords is the same for an illness, which holds longer: "But does it help to manage it?" was
	// answered as a question about products in general (31 December 2026).
	healthWords = 20
)

var (
	// pointsBack is a question about what was just spoken of: "which one is good for it?".
	pointsBack = regexp.MustCompile(`(?i)\b(it|this|that|these|me|hii|hiyo|huo|yangu)\b`)
	troubleRe  = regexp.MustCompile(`(?i)\b(problem|issue|not working|does(n'?t| not) work|broken|damaged|refund|complain\w*|never (came|arrived|received)|not (yet )?(arrived|received|delivered)|wrong (item|order|product)|still waiting|haijafika|imeharibika|shida)\b`)
	placeAsk   = regexp.MustCompile(`(?i)\b(where (are|is|can)|located|location|based|mnapatikana|directions|what time|opening|closing time|(open|close) (on|today|at|now)|hours|contacts?|phone number|email address|mko wapi|iko wapi|mnafungua|mnafunga|saa ngapi)\b`)
)

// settleTopic works out what the visitor is after and looks up what this one answer needs: the
// couriers of their town and the price of the product they name. An account, a complaint, an
// application and a call have their own answers, so they get no topic.
func settleTopic(input *ChatInput, intent ai.Intent) {
	input.topic, input.place, input.items = "", nil, nil
	if !visitorFacing(*input) || input.applicant != "" || input.Owner != "" {
		return
	}
	q := input.Question
	switch intent {
	case ai.IntentApplicant, ai.IntentEscalate, ai.IntentBookCall, ai.IntentDataQuery, ai.IntentIntegrationInterest:
		return
	case ai.IntentSupportRequest:
		if heuristicHit(q) {
			return
		}
	case ai.IntentCourseInquiry:
		if promptPersona(input.BusinessType) == "codevertex" {
			return // the enrolment form
		}
	}
	if troubleRe.MatchString(q) || isGreeting(q) || isClosing(q) {
		return
	}
	flp := promptPersona(input.BusinessType) == "flp"
	sales := input.card.Sales
	topic := goesOn(carried(input.History, input.BusinessType), q, input.BusinessType)
	switch {
	case flp && topic != salesplay.TopicHealth && salesplay.AsksCode(q):
		topic = salesplay.TopicBuy // about the product they are looking at
	case flp && topic != salesplay.TopicHealth && (intent == ai.IntentBusinessOpp || intent == ai.IntentRecruitment || salesplay.AsksEarnings(q)) && !salesplay.AsksDelivery(q):
		topic = salesplay.TopicBusiness
	case (topic == "" || topic == salesplay.TopicAdvice) && len(strings.Fields(q)) <= inheritWords && !placeAsk.MatchString(q):
		// A town alone asks whether we come there.
		if _, ok := sales.PlaceIn(q); ok {
			topic = salesplay.TopicBuy
		}
	}
	if topic == "" && (intent == ai.IntentProductQA || intent == ai.IntentServiceInquiry) && !placeAsk.MatchString(q) {
		topic = salesplay.TopicAdvice
	}
	input.topic = topic

	switch topic {
	case salesplay.TopicBuy:
		input.items = sales.Matches(q, 3, false)
		if len(input.items) == 0 && !salesplay.AsksDelivery(q) {
			// "How much is it?" is about the product just spoken of.
			for i := len(input.History) - 1; i >= max(0, len(input.History)-2) && len(input.items) == 0; i-- {
				input.items = sales.Matches(input.History[i].Content, 2, true)
			}
		}
	case salesplay.TopicAdvice:
		input.items = sales.Matches(q, 3, true)
	default:
		return
	}
	if pl, ok := sales.PlaceIn(q); ok {
		input.place = &pl
		return
	}
	// The town they named earlier still holds.
	for i := len(input.History) - 1; i >= 0; i-- {
		if input.History[i].Role != "user" {
			continue
		}
		if pl, ok := sales.PlaceIn(input.History[i].Content); ok {
			input.place = &pl
			return
		}
	}
}

// carried is the topic the conversation was on before this message.
func carried(history []ai.Message, businessType string) string {
	topic := ""
	for _, m := range history {
		if m.Role == "user" {
			topic = goesOn(topic, m.Content, businessType)
		}
	}
	return topic
}

// goesOn is the topic of a message in a conversation that was on another one. A short follow-up
// stays on it. An illness stays until they turn to something else: which product is good "for it" is
// still about the illness, a price or a delivery is not.
func goesOn(was, q, businessType string) string {
	topic, n := salesplay.TopicOf(q, businessType), len(strings.Fields(q))
	switch {
	case topic == salesplay.TopicAdvice && was == salesplay.TopicHealth && pointsBack.MatchString(q):
		return was
	case topic != "" || placeAsk.MatchString(q):
		return topic
	case n <= inheritWords, was == salesplay.TopicHealth && n <= healthWords:
		return was
	}
	return ""
}

// ownFacts reports a turn answered with facts of today or of the visitor's town: such an answer is
// not kept for the next visitor.
func ownFacts(input ChatInput) bool { return input.place != nil || len(input.items) > 0 }

// modelOnly reports a question no stored text answers as it stands: an illness needs care with its
// words, the business is told by someone who invites, and the lines looked up above belong in it.
func modelOnly(input ChatInput) bool {
	return ownFacts(input) || (visitorFacing(input) && (input.topic == salesplay.TopicHealth || input.topic == salesplay.TopicBusiness))
}

// formOpens reports whether a form may open under this reply. One that was closed or sent is not
// offered again, and a visitor who gave a number is not asked for it twice.
func formOpens(input ChatInput) bool {
	return onWidget(input) && !input.NoForm && !phoneGiven(input)
}

// nextStep is what opens under the reply, nil for nothing.
func nextStep(input ChatInput) *Next {
	if !onWidget(input) || input.topic == "" {
		return nil
	}
	sales := input.card.Sales
	st, ok := sales.StepFor(input.topic)
	if input.topic == salesplay.TopicBusiness {
		n := &Next{Topic: input.topic, Call: &NextCall{Title: st.Title, Label: "Book a call", URL: input.card.Booking}}
		if sales.Video != "" {
			n.Video = &NextVideo{URL: sales.Video, Title: "See how it works"}
		}
		return n
	}
	// Someone who only looks around is helped first; the form comes with the second question.
	if !ok || st.Button == "" || !formOpens(input) || (input.topic == salesplay.TopicAdvice && len(input.History) == 0) {
		return nil
	}
	f := &NextForm{Key: st.Key, Title: st.Title, Benefit: st.Benefit, Button: st.Button, Done: st.Done, Ask: st.Ask, Privacy: sales.Privacy}
	if input.topic == salesplay.TopicBuy && len(st.Ask.Options) == 0 {
		var said []string
		if len(input.items) == 1 {
			said = append(said, input.items[0].Name)
		}
		if input.place != nil {
			said = append(said, input.place.Name)
		}
		f.Value = strings.Join(said, ", ")
	}
	return &Next{Topic: input.topic, Form: f}
}

// confirmNext is the form under a reply that takes a question on ("I'll confirm that for you"):
// without it the promise has nowhere to go.
func confirmNext(input ChatInput) *Next {
	if !formOpens(input) {
		return nil
	}
	return &Next{Form: &NextForm{
		Key: "confirm", Title: "Where should I send it?", Benefit: "I'll confirm this for you and send the exact answer straight to you.",
		Button: "Send it to me", Done: "Thank you! The answer comes to you on {phone}.",
		Ask:     salesplay.Field{Name: "wants", Label: "Anything to add?", Placeholder: "Optional"},
		Privacy: input.card.Sales.Privacy,
	}}
}

// NextFor is what opens under the finished answer: the step of the topic, or the form for a promise
// the answer made.
func (r *ChatResult) NextFor(answer string) *Next {
	if r == nil {
		return nil
	}
	if r.confirm == nil || (r.Next != nil && r.Next.Form != nil) || !IsHandoff(answer) {
		return r.Next
	}
	if r.Next == nil {
		return r.confirm
	}
	n := *r.Next
	n.Form = r.confirm.Form
	return &n
}

// withNext adds what opens under the reply to a result.
func withNext(r *ChatResult, input ChatInput) *ChatResult {
	if r != nil && r.Next == nil && r.Intent != "blocked" {
		r.Next, r.confirm = nextStep(input), confirmNext(input)
		if input.applicant != "" {
			r.Next, r.confirm = nil, nil
		}
	}
	return r
}

// closing is the end of a visitor's prompt: the facts looked up for this question, then how to bring
// the conversation to its next step.
func closing(input ChatInput) string {
	if !visitorFacing(input) || input.applicant != "" {
		return ""
	}
	return turnFacts(input) + closingRule(input)
}

// asksPrice reports a buyer's question whose product has no price of today. A town counts only when
// this message names it: on 1 January 2027 one named before hid the rule for what the shop does not list.
func asksPrice(input ChatInput) bool {
	if input.topic != salesplay.TopicBuy || len(input.items) > 0 || booking(input) || salesplay.AsksDelivery(input.Question) {
		return false
	}
	_, here := input.card.Sales.PlaceIn(input.Question)
	return !here
}

// turnFacts are the lines looked up for this one question.
func turnFacts(input ChatInput) string {
	var b strings.Builder
	line := func(s string) { b.WriteString("- " + s + "\n") }
	sales := input.card.Sales
	if pl := input.place; pl != nil {
		switch {
		case pl.Fee != "":
			line("Delivery to " + pl.Name + ": yes. Our fee there is " + pl.Fee + ".")
		case pl.Abroad:
			const noCharge = " The courier charges in BUSINESS FACTS are for Kenya and do not hold there: write no charge and no Kenyan courier, and say you will confirm the exact charge before they pay."
			if len(pl.Couriers) == 0 {
				line("Delivery to " + pl.Name + ", outside Kenya: say yes only if Delivery in BUSINESS FACTS reaches that country or the whole region, otherwise that you will confirm it for them." + noCharge)
				break
			}
			var ways []string
			for _, c := range pl.Couriers {
				ways = append(ways, strings.ToLower(c.Name))
			}
			line("Delivery to " + pl.Name + ", outside Kenya: yes, we deliver there, by " + strings.Join(ways, " or ") + "." + noCharge)
		case len(pl.Couriers) > 0:
			var ways []string
			for _, c := range pl.Couriers {
				w := c.Name
				if c.Price != "" {
					w += ", " + c.Price
				}
				if c.Note != "" {
					w += " (" + c.Note + ")"
				}
				ways = append(ways, w)
			}
			line("Delivery to " + pl.Name + ": yes, we deliver there. Ways and usual charges, the first ones first: " + strings.Join(ways, "; ") +
				". Name two or three of them with their charge, let the visitor choose, and say the exact charge is confirmed before they pay.")
		default:
			line("Delivery to " + pl.Name + ": yes, we deliver there. You will confirm the charge for them.")
		}
	} else if salesplay.AsksDelivery(input.Question) {
		switch {
		case len(sales.Areas) > 0:
			line("They ask about delivery: say where we deliver from the areas in BUSINESS FACTS, and ask for their area. An area that is not listed: say you will confirm it for them.")
		case sales.Play.Delivery != "":
			line("They ask about delivery: say yes in the first words, then how (Delivery in BUSINESS FACTS), and ask which town they are in so you can tell them the charge.")
		default:
			line("They ask about delivery and nothing is written about it: ask for their town and say you will confirm the delivery and the charge for them.")
		}
	}
	for _, it := range input.items {
		s := "In the shop today: " + it.Name
		if it.Price != "" {
			s += ", " + it.Price
		}
		if it.OutOfStock {
			line(s + ". It is sold out on the shop page at the moment: give the price, and say you will let them know when it is back or suggest the closest one we have.")
			continue
		}
		if it.Link != "" {
			s += ", [Order online](" + it.Link + ")"
		}
		line(s)
	}
	flp := promptPersona(input.BusinessType) == "flp"
	if flp && salesplay.AsksCode(input.Question) {
		line("They ask for a product code or CC. Say in one easy sentence that they need none, because the order link opens the product itself. Say nothing about records, internal details or what you may not share.")
	}
	books := booking(input)
	if books {
		line("They want to book. Nothing is booked in this chat: say warmly that you will check that time and confirm it with them. Never say or hint that it is booked, held, reserved, locked in, ready or free.")
	}
	if len(input.items) > 0 {
		line("Give the price of the one they mean, with its order link. Leave out one that is not what they asked for. Never add a price and a delivery charge together: the total comes to them with the next step.")
	} else if asksPrice(input) {
		s := "If they ask for a price that is not written above, do not say that you don't have it: say you will confirm today's price for them"
		if flp && len(sales.Items) > 0 {
			s = "If they name a product, the online shop does not list it today. Do not begin with \"Yes\" or \"we have\", do not promise that it is there and do not say that you don't have it: begin with its name and what people like about it, then say that you will confirm for them that it is ready to order, with today's price"
		}
		if input.card.Shop != "" && onWidget(input) {
			s += ", and that they can order here: [Order online](" + input.card.Shop + ")"
		}
		line(s + ".")
	}
	if input.topic == salesplay.TopicBusiness {
		money := salesplay.AsksEarnings(input.Question)
		for _, p := range sales.Play.Proof {
			// "How does it work?" was opened with how few earn a bonus (31 December 2026). The fact
			// about earnings answers the question about earnings; the story opens the other one.
			if salesplay.AsksEarnings(p.Text) != money {
				continue
			}
			s := "True and published: " + strings.TrimSpace(p.Text)
			if p.Source != "" {
				s += " (" + p.Source + ")"
			}
			line(s)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "\nFOR THIS QUESTION (true today, use it):\n" + b.String()
}

// closingRule is how the assistant brings a visitor in the chat window to the next step. A lead on
// WhatsApp has its own brief (sales.go).
func closingRule(input ChatInput) string {
	if !onWidget(input) {
		return ""
	}
	var b strings.Builder
	b.WriteString(`
HOW YOU SELL (this replaces anything above about passing a question on to a team):
- You run this conversation for the business and you decide the next step. Speak as "I" and "we", calm, warm and sure. Never mention "the team", "our staff", a department or a colleague, and never write "I don't know", "I'm not sure", "I don't have that" or "I can't say".
- The first sentence answers the question. Then one reason why it suits this person, picked from what they told you. Then one easy next step, said as an invitation.
- Use true reasons only: no invented hurry, stock, discount, review, customer count or story. A "no" or "not now" is fine: say so warmly and leave the door open.
`)
	next := nextStep(input)
	st, _ := input.card.Sales.StepFor(input.topic)
	switch {
	case next != nil && next.Form != nil:
		b.WriteString("- What you are working towards: " + st.Goal + ".\n")
		b.WriteString("- A short form opens under your reply by itself, with its own title and text (" + next.Form.Benefit + "). That text already stands there, so never write it again, whole or in part. End with one short sentence of your own that makes them want it and points to the form below. Do not ask for a name, a number or an email in your text.\n")
	case next != nil && next.Call != nil:
		b.WriteString("- What you are working towards: a short one-to-one call.\n- Under your reply opens ")
		if next.Video != nil {
			b.WriteString("a video that shows how it works, ready to play, and a \"Book a call\" button for a talk with one of us. They are two things: the video is there to watch now, the call is a conversation. End with one line that invites them to both, without writing a link to either.\n")
		} else {
			b.WriteString("a \"Book a call\" button. End with one line that invites them to it.\n")
		}
	case phoneGiven(input):
		b.WriteString("- They have given you their number. Say what they will get on it, and do not ask for contact details.\n")
	case input.NoForm:
		b.WriteString("- They have seen the form already. Do not mention it and do not ask for contact details; just help.\n")
	case input.topic != "" && st.Goal != "":
		b.WriteString("- What you are working towards: " + st.Goal + ". Ask one easy question that brings them closer to it, not for contact details.\n")
	}
	return b.String()
}

// ── What a customer never sees ───────────────────────────────────

// Product codes and case credits are the distributors' own bookkeeping (owner, 31 December 2026:
// never shown to a customer). The prompt leaves them out; this takes out what still slips through,
// from stored knowledge texts above all.
var (
	linkRe     = regexp.MustCompile(`\]\(https?://[^\s)]+\)|https?://[^\s<>)\]"]+`)
	bracketRe  = regexp.MustCompile(`(?i)[ \t]*[(\[](?:[^()\[\]\n]{0,30}?\b(?:product |item )?(?:code|sku|ref(?:erence)?|item no)\b[^()\[\]\n]{0,30}|#\s?\d{3}|0\d{2}|[^()\[\]\n]{0,20}\b\d+(?:\.\d+)?\s?cc\b[^()\[\]\n]{0,20}|cc[: ]\s?\d+(?:\.\d+)?)[)\]]`)
	codeRe     = regexp.MustCompile(`(?i)[ \t]*[,;\x{2013}-]?[ \t]*\b(?:product |item )?code(?: is| no\.?| number)?[ \t]*[:#]?[ \t]*#?\d{3}\b|[ \t]*#\d{3}\b`)
	creditsRe  = regexp.MustCompile(`(?i)[ \t]*[,;|\x{2013}-]?[ \t]*\b(?:(?:cc|case credits?)(?: value)?[ \t]*[:=]?[ \t]*\d+(?:\.\d+)?|\d+(?:\.\d+)?[ \t]?(?:cc|case credits?))\b`)
	labelledRe = regexp.MustCompile(`(?i)\b(order (?:it |yours )?(?:online|here|now)|shop (?:online|here|link)|(?:product |order )?link|join (?:here|us|online))[ \t]*[:\x{2013}-][ \t]*(https?://(?:shop|join)\.foreverliving\.com/[^\s<>)\]"]+)`)
	bareRe     = regexp.MustCompile(`(^|[^(\w/])(https?://(shop|join)\.foreverliving\.com/[^\s<>)\]"]+)`)
)

// forCustomer takes product codes and case credits out of a Forever reply and gives a bare shop
// link a name, since the link itself carries the code.
func forCustomer(text string, input ChatInput) string {
	if !visitorFacing(input) || promptPersona(input.BusinessType) != "flp" {
		return text
	}
	var b strings.Builder
	last := 0
	clean := func(s string) string {
		return creditsRe.ReplaceAllString(codeRe.ReplaceAllString(bracketRe.ReplaceAllString(s, ""), ""), "")
	}
	for _, m := range linkRe.FindAllStringIndex(text, -1) {
		b.WriteString(clean(text[last:m[0]]))
		b.WriteString(text[m[0]:m[1]])
		last = m[1]
	}
	b.WriteString(clean(text[last:]))
	out := b.String()
	if !onWidget(input) {
		return out // WhatsApp shows links as they are
	}
	out = labelledRe.ReplaceAllStringFunc(out, func(s string) string {
		m := labelledRe.FindStringSubmatch(s)
		return named(m[1], m[2])
	})
	return bareRe.ReplaceAllStringFunc(out, func(s string) string {
		m := bareRe.FindStringSubmatch(s)
		label := "Order online"
		if m[3] == "join" {
			label = "Join here"
		}
		return m[1] + named(label, m[2])
	})
}

// bookingTurns bounds how far back a wish to book still counts ("for six", "at seven then").
const bookingTurns = 3

// booking reports a visitor who wants a table, a room or a time, in this message or just before. A
// call has its own button, so it has no topic here.
func booking(input ChatInput) bool {
	if !visitorFacing(input) || input.topic == "" || input.topic == salesplay.TopicBusiness {
		return false
	}
	if salesplay.AsksToBook(input.Question) {
		return true
	}
	if input.topic != salesplay.TopicBuy {
		return false
	}
	for i, left := len(input.History)-1, bookingTurns; i >= 0 && left > 0; i-- {
		if input.History[i].Role != "user" {
			continue
		}
		if salesplay.AsksToBook(input.History[i].Content) {
			return true
		}
		left--
	}
	return false
}

const checksTime = "I'll check that time and confirm it with you."

var (
	// saysBooked is a booking told as done: "your table is reserved", "I'll lock it in for you", "a
	// table for 6 tonight will be ready for you" (a restaurant's chat, 1 January 2027).
	saysBooked = regexp.MustCompile(`(?i)\b(is|are|you're|it's|has been|have been|all) (now |all |already )?(booked|reserved|confirmed|secured|held|set aside|locked in|all set)\b|\b(i|we)('ve| have) (just |already )?(booked|reserved|secured|held|set aside|confirmed|locked)\b|\b(i|we|i'll|we'll|i can|we can|let me)( will)? (lock|hold|secure|reserve|set aside|book|save|keep) (it|that|this|you|your|a|the)\b|\bwill be (ready|waiting|held|reserved|free|set)\b|\b(we|i) have (a|your) (table|room|slot|seat|spot)s?\b`)
	// onCondition is a sentence that says what has to come first.
	onCondition = regexp.MustCompile(`(?i)\b(once|until|unless|before|after|when|if|as soon as|not|never)\b`)
	// lineParts are the sentences of a line; a full stop inside a number or a time ends none.
	lineParts = regexp.MustCompile(`.+?(?:[.!?]+(?:[ \t]+|$)|$)`)
)

// notBooked puts "I'll check that time" in the place of a booking told as done. Nobody has looked at
// the day yet, and a guest who comes to a table nobody kept is lost.
func notBooked(text string) string {
	told, cut := strings.Contains(strings.ToLower(text), "confirm it with you"), false
	lines := strings.Split(strings.ReplaceAll(text, "\u2019", "'"), "\n")
	var out []string
	for _, l := range lines {
		if strings.Contains(l, "://") {
			out = append(out, l)
			continue
		}
		var kept strings.Builder
		for _, s := range lineParts.FindAllString(l, -1) {
			if !saysBooked.MatchString(s) || onCondition.MatchString(s) {
				kept.WriteString(s)
				continue
			}
			if cut = true; !told {
				told = true
				kept.WriteString(checksTime + " ")
			}
		}
		if s := strings.TrimRight(kept.String(), " \t"); s != "" || strings.TrimSpace(l) == "" {
			out = append(out, s)
		}
	}
	if !cut {
		return text
	}
	if left := strings.TrimSpace(strings.Join(out, "\n")); left != "" {
		return left
	}
	return checksTime
}

var (
	saysInStock = regexp.MustCompile(`(?i)\bwe (do |still |also |always )?(have|stock|carry|sell)\b|\b(is|it's|are) (available|in stock)\b|\btuna(yo|zo)?\b|\b(ipo|iko|zipo|ziko)\b`)
	toConfirm   = regexp.MustCompile(`(?i)\bready to order\b|\btoday's price\b|\bbei ya leo\b|\btayari ku`)
	butThen     = regexp.MustCompile(`(?i),?\s+(?:but|though|lakini)\s+`)
)

// notPromised takes "Yes, we have it" out of an answer that goes on to say that it has to be confirmed.
// The shop does not list that product today, so nobody can order it there.
func notPromised(text string) string {
	end := sentence.FindStringIndex(text)
	if end == nil || end[0] != 0 {
		return text
	}
	first, rest := text[:end[1]], text[end[1]:]
	if strings.Contains(first, "](") || !saysInStock.MatchString(strings.ReplaceAll(first, "\u2019", "'")) ||
		!toConfirm.MatchString(strings.ReplaceAll(text, "\u2019", "'")) {
		return text
	}
	kept := strings.TrimSpace(rest)
	if at := butThen.FindStringIndex(first); at != nil && at[1] < len(first) {
		after := []rune(first[at[1]:])
		kept = string(unicode.ToUpper(after[0])) + string(after[1:]) + rest
	}
	if kept == "" {
		return text
	}
	return kept
}

var (
	dashRange = regexp.MustCompile(`(\d)[ \t]*[\x{2013}\x{2014}][ \t]*((?:KES|KSh|USD|\$)?[ \t]?\d)`)
	dashStart = regexp.MustCompile(`(?m)^([ \t]*)[\x{2013}\x{2014}][ \t]*`)
	dashInner = regexp.MustCompile(`[ \t]*\x{2014}[ \t]*|[ \t]+\x{2013}[ \t]+`)
)

// noLongDashes writes an answer the way a person types in a chat.
func noLongDashes(text string) string {
	if !strings.ContainsAny(text, "\u2013\u2014") {
		return text
	}
	text = dashStart.ReplaceAllString(dashRange.ReplaceAllString(text, "$1 to $2"), "$1- ")
	return dashInner.ReplaceAllString(text, ", ")
}

// tidy is everything code still sets right in an answer before the visitor reads it: codes and
// credits, long dashes, a booking nobody has confirmed, links that lead nowhere, and the form's own
// words.
func tidy(text string, input ChatInput) string {
	text = forCustomer(text, input)
	if visitorFacing(input) {
		text = noLongDashes(text)
	}
	if booking(input) {
		text = notBooked(text)
	}
	if len(input.card.Sales.Items) > 0 && visitorFacing(input) && asksPrice(input) {
		text = notPromised(text)
	}
	if !onWidget(input) {
		return text
	}
	text = goodLinks(text, input.card)
	if next := nextStep(input); next != nil && next.Form != nil {
		text = withoutForm(text, next.Form)
	}
	return text
}

var pathLink = regexp.MustCompile(`\[([^\]\n]+)\]\((/[^\s)]*)\)`)

// goodLinks completes a link that holds only the path of a page ("/reserve", from the text of the
// business's website): the chat opens on other pages too, where the path leads nowhere. A product
// the shop does not list today opens the shop's front page, so its link says and opens the shop.
func goodLinks(text string, card BusinessCard) string {
	text = pathLink.ReplaceAllStringFunc(text, func(s string) string {
		m := pathLink.FindStringSubmatch(s)
		site, err := url.Parse(card.Website)
		if err != nil || site.Host == "" || (site.Scheme != "https" && site.Scheme != "http") || strings.HasPrefix(m[2], "//") {
			return m[1]
		}
		return "[" + m[1] + "](" + site.Scheme + "://" + site.Host + m[2] + ")"
	})
	if card.Shop == "" {
		return text
	}
	return shopLink.ReplaceAllStringFunc(text, func(s string) string {
		m := shopLink.FindStringSubmatch(s)
		if card.Sales.Listed(m[2]) {
			return s
		}
		return "[" + m[1] + "](" + card.Shop + ")"
	})
}

var (
	shopLink = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://shop\.foreverliving\.com/[^\s)]+)\)`)
	sentence = regexp.MustCompile(`[^.!?]+(?:[.!?]+|$)\s*`)
	notWords = regexp.MustCompile(`[^\p{L}\p{N}]+`)
)

// withoutForm takes the form's title and text out of an answer. They stand on the form right under
// it, and small models like to write them once more. An answer that was nothing else stays.
func withoutForm(text string, f *NextForm) string {
	plain := func(s string) string { return strings.TrimSpace(notWords.ReplaceAllString(strings.ToLower(s), " ")) }
	theirs := map[string]bool{plain(f.Title): true}
	for _, s := range sentence.FindAllString(f.Benefit, -1) {
		if len(strings.Fields(s)) > 3 {
			theirs[plain(s)] = true
		}
	}
	var out []string
	cut := false
	for _, line := range strings.Split(text, "\n") {
		if theirs[plain(line)] {
			cut = true
			continue
		}
		if strings.Contains(line, "://") { // a full stop inside a link ends no sentence
			out = append(out, line)
			continue
		}
		left := line
		for _, s := range sentence.FindAllString(line, -1) {
			if theirs[plain(s)] {
				left = strings.Replace(left, s, "", 1)
			}
		}
		if left != line {
			if cut = true; strings.TrimSpace(left) == "" {
				continue
			}
			line = strings.TrimRight(left, " ")
		}
		out = append(out, line)
	}
	if left := strings.TrimSpace(strings.Join(out, "\n")); cut && left != "" {
		return left
	}
	return text
}

// named writes a link under a name; a full stop or comma after the address stays behind it.
func named(label, link string) string {
	trimmed := strings.TrimRight(link, ".,;:!?")
	return "[" + label + "](" + trimmed + ")" + link[len(trimmed):]
}
