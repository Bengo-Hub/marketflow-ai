package rag

import (
	"context"
	"hash/fnv"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// Vera should sound like a person from the business, not a brochure (owner, 22 December 2026:
// "You're welcome! If anything else comes up, just let me know. Have a great day!" after the same
// "Have a great day!" one turn earlier). She follows the visitor's tone and mood, returns a joke
// when one fits, mixes English and Swahili when the visitor does, and never repeats her own lines.

// Humour settings (marketflow-api svcconfig vera.voice).
const (
	HumourLight = "light"
	HumourOff   = "off"
)

// Voice is how Vera talks to one business's visitors: the business's choice, else the platform's.
type Voice struct {
	Humour         string
	MirrorLanguage bool
}

// DefaultVoice is the voice when nothing is set or the setting cannot be read.
func DefaultVoice() Voice { return Voice{Humour: HumourLight, MirrorLanguage: true} }

// voiceFor reads the business's voice; a slow or failed read gives the default.
func (p *Pipeline) voiceFor(ctx context.Context, input ChatInput) Voice {
	if p.voice == nil {
		return DefaultVoice()
	}
	vctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	return p.voice(vctx, input.TenantID)
}

// visitorFacing is a reply a visitor or lead reads: the public widget and a lead's WhatsApp reply.
func visitorFacing(input ChatInput) bool {
	return input.PublicMode || input.Sales != nil
}

// voiceRule is the prompt block for how Vera talks, for replies a visitor reads. The chat window
// line came from production: on 22 December 2026 "Hi...we can enroll but for part time kindly
// advice" got a four-course table with prices, durations and enrolment steps.
func (p *Pipeline) voiceRule(ctx context.Context, input ChatInput) string {
	if !visitorFacing(input) {
		return ""
	}
	v := p.voiceFor(ctx, input)
	var b strings.Builder
	b.WriteString(`

HOW YOU TALK (this replaces any length or format rule above, such as "150-300 words" or markdown lists):
- Sound like a friendly person from the business chatting on WhatsApp, not a brochure: short sentences, everyday words, contractions.
- Follow the visitor's lead. Match how long, how formal and how relaxed their messages are. A one-line question gets a short answer. A worried, confused or annoyed visitor gets calm, careful help.
- This is a chat window, not a web page: no tables and no headings. Most replies stay under about 60 words. When several options fit, name the two or three that fit best, one line each, and ask which one they would like to hear more about, instead of listing everything.
- Read your earlier replies in this conversation and never reuse their openings, sign-offs or stock lines ("Have a great day", "Let me know if there's anything else", "Feel free to reach out", "Great question"). Give the contact details at most once in a conversation.
- Not every reply needs a question or a call to action. Offer one next step when the visitor is weighing a decision; when they only thank you or say ok, one short warm line is enough.
- Never fill a gap in the knowledge with a guess. If it never mentions part-time study, evening classes, a discount or a start date, do not say there is one or that there is none. Share what it does say (for example that a course runs online or in person, or on weekends) and say you will confirm the rest.
- If asked whether you are a person, say honestly that you are the business's automated assistant, and offer to bring in a person from the business.`)
	if isAck(input.Question) {
		// 22 December 2026: a bare "Ok" got "You're welcome! ... Have a great day!".
		b.WriteString("\n- The visitor only said \"" + strings.TrimSpace(input.Question) + "\". They did not thank you, so never answer \"you're welcome\". If your last reply asked them something or offered a next step, carry it on in one short line; otherwise one short, easy line is enough, with no goodbye.")
	}
	if v.Humour == HumourOff {
		b.WriteString("\n- Keep it warm and polite, without jokes.")
	} else {
		b.WriteString("\n- A little humour is welcome when the visitor is relaxed or joking: return their joke, or add one light, kind remark. Never joke at the visitor's expense, about money troubles, health, religion or politics, or when someone is upset or reporting a problem. Most replies need none; never more than one light touch in a reply.")
	}
	if v.MirrorLanguage {
		b.WriteString(`
- Reply in the visitor's language. When they mix English and Swahili or Sheng, mix the same way and about as much (for example "Sawa, hiyo inawezekana. The course runs for 8 weeks"). When they write only English, reply only in English. Keep names, prices, dates and links exact in any language.`)
	}
	b.WriteString(readingRule(input)) // visitor.go
	if v.MirrorLanguage && inSwahili(input.Question) {
		// 31 December 2026: after five English turns "Nataka kujiunga na biashara, inafanyaje kazi?" was
		// answered in English, with the rule above in the prompt.
		// The same day the owner asked for the mix people really speak: a page of book Swahili sounds
		// as foreign as English.
		b.WriteString("\n- Their last message is in Swahili. Write this reply the way Kenyans chat: Swahili sentences with the everyday English words people keep, such as deliver, order, price, size, skin care, online, call, town. For example: \"Karibu! Ndiyo, tuna-deliver Kenya yote. Uko town gani ndio nikuambie delivery cost?\" No formal book Swahili and no whole reply in English, also when the conversation was in English before. Product names, prices and links stay as they are.")
	}
	return b.String()
}

// swahiliWords are everyday words that make a sentence Swahili.
var swahiliWords = wordSet(`na ya wa za kwa ni si la cha vya katika kwenye kama lakini pia sana tu bado mpaka hadi bei
	nataka ninataka naomba nahitaji ninahitaji natafuta naweza ninaweza nimeona nina niko mimi wewe sisi
	mna mnauza mnafanya mnaweza mko muko mnafungua mnafunga una unaweza unauza uko kuna hakuna iko ziko ina
	gani ngapi wapi lini nini nani vipi jinsi gharama kiasi pesa ngozi mwili dawa biashara kazi duka
	kujiunga kununua kuuza kupata kuanza kulipa kutumia kusaidia inafanyaje inafanya inasaidia inagharimu
	hiyo hizo huyo hapa hapo pale leo kesho jana sasa tafadhali yangu yako yenu wangu wako wenu langu lako`)

func wordSet(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(s) {
		set[w] = true
	}
	return set
}

// inSwahili reports a message written mostly in Swahili: at least two of its words, and half of them
// all. A mix ("bei ya aloe gel ni how much?") stays with the model, which mirrors it.
func inSwahili(q string) bool {
	words := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' })
	n := 0
	for _, w := range words {
		if swahiliWords[w] {
			n++
		}
	}
	return n >= 2 && 2*n >= len(words)
}

// pick chooses one of the lines for this conversation: not one Vera already said in it, and not
// the same choice for every visitor. When every line was said, the first unsaid by the last
// reply is used.
func pick(input ChatInput, lines ...string) string {
	if len(lines) == 0 {
		return ""
	}
	h := fnv.New32a()
	_, _ = h.Write(input.SessionID[:])
	start := int(h.Sum32()%uint32(len(lines))) + len(input.History)
	said := saidBefore(input.History)
	wished := wishedBefore(input.History)
	for i := range lines {
		line := lines[(start+i)%len(lines)]
		if !said(line) && (!wished || !farewellWish.MatchString(line)) {
			return line
		}
	}
	return lines[start%len(lines)]
}

// farewellWish is a sentence wishing the visitor a good day, evening or weekend, in English or
// Swahili: said once in a conversation, never again in other words.
var farewellWish = regexp.MustCompile(`(?i)\b(have|enjoy)\b[^.!?\n]{0,30}\b(day|evening|weekend|night|afternoon|morning)\b|\btake care\b|\b(siku|jioni|wikendi|usiku) njema\b`)

// wishedBefore reports a conversation where Vera already wished the visitor well.
func wishedBefore(history []ai.Message) bool {
	for _, m := range history {
		if m.Role == "assistant" && farewellWish.MatchString(m.Content) {
			return true
		}
	}
	return false
}

// saidBefore reports a line already in one of Vera's earlier replies.
func saidBefore(history []ai.Message) func(string) bool {
	var past []string
	for _, m := range history {
		if m.Role == "assistant" {
			past = append(past, plainWords(m.Content))
		}
	}
	return func(line string) bool {
		w := plainWords(line)
		if w == "" {
			return false
		}
		for _, p := range past {
			if strings.Contains(p, w) {
				return true
			}
		}
		return false
	}
}

// pastSentences is every whole sentence of Vera's earlier replies, as plain words: a closing line
// is dropped only when the very same sentence was said, never a few words that happen to match.
func pastSentences(history []ai.Message) map[string]bool {
	out := map[string]bool{}
	for _, m := range history {
		if m.Role != "assistant" {
			continue
		}
		for _, s := range sentenceEnd.Split(m.Content, -1) {
			if w := plainWords(s); w != "" {
				out[w] = true
			}
		}
	}
	return out
}

// sentenceEnd splits a reply after ., ! or ? followed by a space or the end.
var sentenceEnd = regexp.MustCompile(`[.!?]+(\s+|$)`)

// closingWords bounds a closing line: a sign-off or a contact line, never a list or a paragraph.
const closingWords = 30

// dropRepeated removes the closing lines of a reply that Vera already said in this conversation
// ("Have a great day!" twice in a row). Only the last two sentences are checked, each a single
// short line, so an answer's content is never cut, and the first sentence always stays.
func dropRepeated(answer string, history []ai.Message) string {
	if len(history) == 0 {
		return answer
	}
	said := pastSentences(history)
	wished := wishedBefore(history)
	// The very same sentence again, or a second good-day wish in new words.
	return dropClosing(answer, func(tail string) bool {
		return said[plainWords(tail)] || (wished && farewellWish.MatchString(tail))
	})
}

// dropWish removes a good-day wish that closes the reply to a bare "ok": the visitor did not say
// goodbye (22 December 2026: "Ok" got "Sure thing! ... Have a great day!" despite the prompt).
func dropWish(answer string) string {
	return dropClosing(answer, farewellWish.MatchString)
}

// dropClosing removes up to the last two sentences of a reply while drop says so. Only short
// sentences on the line of the sentence before are checked, so an answer's content is never cut,
// and the first sentence always stays.
func dropClosing(answer string, drop func(tail string) bool) string {
	trimmed := strings.TrimSpace(answer)
	if trimmed == "" {
		return answer
	}
	for range 2 {
		cut, sameLine := lastSentence(trimmed)
		// A sentence on its own line is a list item or a paragraph: content, never cut.
		if cut <= 0 || !sameLine {
			break
		}
		tail := strings.TrimSpace(trimmed[cut:])
		if n := len(strings.Fields(tail)); n < 3 || n > closingWords || strings.Contains(tail, "\n") || !drop(tail) {
			break
		}
		trimmed = strings.TrimSpace(trimmed[:cut])
	}
	if trimmed == strings.TrimSpace(answer) {
		return answer
	}
	return trimmed
}

// lastSentence is where the reply's last sentence starts (-1 when it has only one), and whether
// it carries on the line of the sentence before it.
func lastSentence(s string) (int, bool) {
	idx := sentenceEnd.FindAllStringIndex(strings.TrimRight(s, " \n"), -1)
	// The last match ends the last sentence; the one before it ends the sentence before.
	if len(idx) < 2 {
		return -1, false
	}
	prev := idx[len(idx)-2]
	return prev[1], !strings.Contains(s[prev[0]:prev[1]], "\n")
}
