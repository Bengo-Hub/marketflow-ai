package rag

import (
	"regexp"
	"strings"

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

// inheritWords bounds a follow-up that carries on the last question's topic ("Kisumu", "and the
// lotion?").
const inheritWords = 6

var (
	troubleRe = regexp.MustCompile(`(?i)\b(problem|issue|not working|does(n'?t| not) work|broken|damaged|refund|complain\w*|never (came|arrived|received)|not (yet )?(arrived|received|delivered)|wrong (item|order|product)|still waiting|haijafika|imeharibika|shida)\b`)
	placeAsk  = regexp.MustCompile(`(?i)\b(where (are|is|can)|located|location|directions|what time|opening|closing time|(open|close) (on|today|at|now)|hours|contacts?|phone number|email address|mko wapi|iko wapi|mnafungua|mnafunga|saa ngapi)\b`)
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
	topic := salesplay.TopicOf(q, input.BusinessType)
	if topic == "" && len(strings.Fields(q)) <= inheritWords {
		for i := len(input.History) - 1; i >= 0; i-- {
			if input.History[i].Role == "user" {
				topic = salesplay.TopicOf(input.History[i].Content, input.BusinessType)
				break
			}
		}
	}
	switch {
	case flp && topic != salesplay.TopicHealth && (intent == ai.IntentBusinessOpp || intent == ai.IntentRecruitment):
		topic = salesplay.TopicBusiness
	case topic == "" && (intent == ai.IntentProductQA || intent == ai.IntentServiceInquiry) && !placeAsk.MatchString(q):
		topic = salesplay.TopicAdvice
	}
	input.topic = topic

	sales := input.card.Sales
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

// turnFacts are the lines looked up for this one question.
func turnFacts(input ChatInput) string {
	var b strings.Builder
	line := func(s string) { b.WriteString("- " + s + "\n") }
	sales := input.card.Sales
	if pl := input.place; pl != nil {
		switch {
		case pl.Fee != "":
			line("Delivery to " + pl.Name + ": yes. Our fee there is " + pl.Fee + ".")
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
	if len(input.items) > 0 {
		line("Give the price of the one they mean, with its order link. Leave out one that is not what they asked for. Never add a price and a delivery charge together: the total comes to them with the next step.")
	} else if input.topic == salesplay.TopicBuy && !salesplay.AsksDelivery(input.Question) && input.place == nil {
		s := "If they ask for a price that is not written above, do not say that you don't have it: say you will confirm today's price for them"
		if input.card.Shop != "" && onWidget(input) {
			s += ", and that they can order here: [Order online](" + input.card.Shop + ")"
		}
		line(s + ".")
	}
	if input.topic == salesplay.TopicBusiness {
		for _, p := range sales.Play.Proof {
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
		b.WriteString("- A short form opens under your reply by itself. Its title is \"" + next.Form.Title + "\" and it says: \"" + next.Form.Benefit + "\" End with one short line that makes them want that, in your own words, and point to the form below. Do not ask for a name, a number or an email in your text.\n")
	case next != nil && next.Call != nil:
		b.WriteString("- What you are working towards: a short one-to-one call.\n- Under your reply opens ")
		if next.Video != nil {
			b.WriteString("a video that shows how it works, ready to play, and a \"Book a call\" button. End with one line that invites them to both.\n")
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

// named writes a link under a name; a full stop or comma after the address stays behind it.
func named(label, link string) string {
	trimmed := strings.TrimRight(link, ".,;:!?")
	return "[" + label + "](" + trimmed + ")" + link[len(trimmed):]
}
