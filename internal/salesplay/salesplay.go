// Package salesplay is what the assistant closes a conversation with: how the business delivers and
// what couriers charge, today's prices, published proof and the next step for each kind of question.
// marketflow-api owns all of it (internal/platform/salesplay there, defaults per business type,
// changed in Settings) and sends it with the business facts; the field names are the same.
//
// The lookups here are plain code, so a visitor who names a town or a product gets that town's
// couriers and that product's price, and not the ones a small model reads one line too far down.
package salesplay

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// Topics a visitor's question can have; a Step names the ones it is for.
const (
	TopicBuy      = "buy"      // a price, an order, a delivery, a booking
	TopicAdvice   = "advice"   // which one fits me
	TopicHealth   = "health"   // an illness, a medicine, pregnancy
	TopicBusiness = "business" // how the business works, who you are, joining
)

// Play is the business's sales play.
type Play struct {
	Delivery string    `json:"delivery"`
	Couriers []Courier `json:"couriers"`
	Proof    []Proof   `json:"proof"`
	Steps    []Step    `json:"steps"`
}

// Courier is one way a parcel travels. No towns means the whole country, no price means it is
// confirmed for the town.
type Courier struct {
	Name  string   `json:"name"`
	Price string   `json:"price"`
	Towns []string `json:"towns"`
	Note  string   `json:"note"`
}

// Proof is a published story or fact, with where it can be read.
type Proof struct {
	Text   string `json:"text"`
	Source string `json:"source"`
	URL    string `json:"url"`
}

// Step is the short form offered for a topic.
type Step struct {
	Key     string   `json:"key"`
	Topics  []string `json:"topics"`
	Goal    string   `json:"goal"`
	Title   string   `json:"title"`
	Benefit string   `json:"benefit"`
	Button  string   `json:"button"`
	Done    string   `json:"done"`
	Ask     Field    `json:"ask"`
}

// Field is the one question of a step besides name, email and phone.
type Field struct {
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	Placeholder string   `json:"placeholder,omitempty"`
	Options     []string `json:"options,omitempty"`
}

// Item is a product in the public shop, with today's price.
type Item struct {
	Name       string `json:"name"`
	Price      string `json:"price"`
	Link       string `json:"link"`
	OutOfStock bool   `json:"out_of_stock"`
}

// Area is one of the business's own delivery areas, with the fee logistics-api holds for it.
type Area struct {
	Name    string   `json:"name"`
	Fee     string   `json:"fee"`
	Aliases []string `json:"aliases"`
}

// Sales is everything of one business the chat sells with.
type Sales struct {
	Play    Play
	Video   string // the video about how the business works
	Privacy string // the privacy page a form links to
	Items   []Item
	Areas   []Area
}

// StepFor is the step made for a topic.
func (s Sales) StepFor(topic string) (Step, bool) {
	for _, st := range s.Play.Steps {
		if topic != "" && slices.Contains(st.Topics, topic) {
			return st, true
		}
	}
	return Step{}, false
}

// ── Topics ───────────────────────────────────────────────────────

var (
	healthRe = regexp.MustCompile(`(?i)\b(diabet\w*|blood sugar|sugar levels?|kisukari|blood pressure|hypertens\w*|high pressure|pressure ya|presha|cancer|saratani|ulcers?|vidonda vya tumbo|asthma|arthritis|hiv|aids|ukimwi|malaria|typhoid|stroke|epilep\w*|hepatitis|fibroids?|tumou?rs?|kidneys?|infections?|pcos|infertil\w*|pregnan\w*|mjamzito|ujauzito|breast ?feed\w*|newborns?|illness|disease|sick|ugonjwa|mgonjwa|cures?|cured|treats?|treatment|heals?|tibu|inatibu|ponya|inaponya|prescri\w+|medication|insulin)\b`)
	buyRe    = regexp.MustCompile(`(?i)\b(price[sd]?|pricing|costs?|charges?|charged|how much|orders?|ordering|buy|buying|purchase|pay|payment|in stock|available|availability|discounts?|offers?|quote|quotation|book|booking|reserve|reservation|appointment|bei|gharama|inagharimu|pesa ngapi|ngapi|nunua|kununua|ninunue|lipa|kulipa|agiza|kuagiza|m-?pesa)\b`)
	// deliveryRe is the part of buying that is about getting it there. Kenyans put a Swahili beginning
	// on the English word: "mnadeliver", "mtadeliver", "kudeliver".
	deliveryRe = regexp.MustCompile(`(?i)\b(\w*deliver\w*|(mna|una|mta|ku)?shipp?(s|ing|ed|ment)?|couriers?|parcels?|bring (it|them|this)|send (it|them|this|me) (to|in|here)|reach me|sent to|g4s|wells ?fargo|fargo|easy ?coach|ena ?coach|guardian|(mna|mta|una|uta|ku)(tuma|leta|peleka|fikisha|safirisha)|(mna|mta|una|uta|ku|m|u)?ni(tumie|letee|pelekee)|(mta|uta|mna|una|ku)ni(tumia|letea|pelekea)|kuletewa|kutumiwa|mzigo|usafiri)\b`)
	// earnRe asks what the business pays. "Faida" is left out: it is also the word for a benefit.
	earnRe = regexp.MustCompile(`(?i)\b(earn(s|ed|ing|ings)?|income|salary|commissions?|bonus(es)?|get paid|make (good |more |some |extra )?money|how much (can|will|do|would|could) (i|you|we|one|people|they|someone) make|mapato|mshahara|nitapata (pesa )?ngapi|nitalipwa|pesa ngapi kwa mwezi)\b`)
	// codeRe asks for a product code or case credits, never for a discount code.
	codeRe     = regexp.MustCompile(`(?i)\b((product|item|stock|its|the|this) codes?|codes? (of|for|ya|za)|sku|cc|case credits?)\b`)
	businessRe = regexp.MustCompile(`(?i)\b(how (does|do|will|would|can) (it|this|the (business|company|opportunity|system|program(me)?)|your (business|company|service|services|system)|you(r business)?|forever|the forever business) work|how it works|(tell me|more|info\w*|details|explain) (more )?(about|on) (the|your|this) (business|company|opportunity)|about the opportunity|who are you( people)?|about (you|your company|your business)|why (should i )?(choose|trust|buy from|work with) you|business opportunity|(join|start|register for|sign up for) (the|this|your|a|my own|forever) (forever )?(business|opportunity|team)|become (a|an) (distributor|fbo|member|agent)|distributor|success (story|stories)|testimon\w*|(biashara|kazi) (hii |ya forever |yenu )?(inafanyaje|inafanya|inakuwaje)|inafanyaje kazi|inafanya kazi (aje|vipi)|kujiunga|najiunga|nijiunge)\b`)
	// bookRe asks for a table, a room or a time. "A book for kids" is a thing to buy.
	bookRe   = regexp.MustCompile(`(?i)\b(book (a|an|me|us|my|our|the|it|one|now|online|in)\b|bookings?\b|reserv(e|ing|ations?)\b|appointments?\b|(table|room|seats?) for\b|(hold|save|keep) (me |us )?(a|the) (table|seat|room|spot|place|slot)\b|(ku|ni|tu)?hifadhi(a|e|wa)?\b)`)
	adviceRe = regexp.MustCompile(`(?i)\b(which|recommend\w*|suggest\w*|best|what (products?|services?|do you (have|sell|offer|do))|what should i|good for|something for|help (me )?(with|choose|pick)|for (my|the) \w+|options?|catalogue?|menu|gani|nzuri|nisaidie|mna nini|mnauza nini)\b`)
)

// AsksDelivery reports a question about getting something to the visitor.
func AsksDelivery(text string) bool { return deliveryRe.MatchString(text) }

// AsksToBuy reports a question about a price, an order, a delivery or a booking.
func AsksToBuy(text string) bool {
	return buyRe.MatchString(text) || AsksDelivery(text) || AsksToBook(text)
}

// AsksEarnings reports a question about what one earns with the business. It is also how a published
// fact about money is told from a story.
func AsksEarnings(text string) bool { return earnRe.MatchString(text) }

// AsksToBook reports a wish for a table, a room or a time. A person confirms those.
func AsksToBook(text string) bool { return bookRe.MatchString(text) }

// AsksCode reports a question for a product code or case credits.
func AsksCode(text string) bool { return codeRe.MatchString(text) }

// TopicOf reads the topic from the visitor's own words, "" when they hold none. An illness comes
// first: nobody who names one is answered with a price alone. A pharmacy is asked for medicines all
// day, so there a price or stock question stays one.
func TopicOf(text, businessType string) string {
	health, buy := healthRe.MatchString(text), AsksToBuy(text)
	switch {
	case health && !(buy && businessType == "pharmacy"):
		return TopicHealth
	case businessRe.MatchString(text):
		return TopicBusiness
	case buy:
		return TopicBuy
	case adviceRe.MatchString(text):
		return TopicAdvice
	}
	return ""
}

// ── Towns ────────────────────────────────────────────────────────

// abroad are the places outside Kenya: a courier that names no town does not reach them.
var abroad = []string{"uganda", "kampala", "entebbe", "jinja", "mbale uganda", "mbarara", "gulu", "tanzania", "arusha", "moshi", "mwanza", "dar es salaam",
	"dodoma", "zanzibar", "rwanda", "kigali", "burundi", "bujumbura", "south sudan", "juba", "ethiopia", "addis ababa", "somalia", "mogadishu", "congo", "drc"}

func isAbroad(place string) bool { return slices.Contains(abroad, words(place)) }

// kenyaTowns are towns people ask about that no courier list names: every courier without a town
// list reaches them.
var kenyaTowns = []string{"Mombasa", "Malindi", "Kilifi", "Lamu", "Diani", "Ukunda", "Voi", "Taveta", "Machakos", "Kitui", "Mwingi", "Makueni", "Wote", "Emali", "Kibwezi",
	"Namanga", "Kajiado", "Loitoktok", "Nyeri", "Karatina", "Nanyuki", "Meru", "Maua", "Chuka", "Embu", "Kerugoya", "Mwea", "Murang'a", "Muranga", "Kenol", "Nyahururu", "Ol Kalou",
	"Gilgil", "Naivasha", "Nakuru", "Molo", "Njoro", "Narok", "Kilgoris", "Bomet", "Sotik", "Kericho", "Litein", "Kisumu", "Ahero", "Awasi", "Muhoroni", "Maseno", "Luanda",
	"Kisii", "Nyamira", "Keroka", "Ogembo", "Migori", "Rongo", "Awendo", "Isebania", "Homa Bay", "Oyugis", "Mbita", "Ndhiwa", "Siaya", "Bondo", "Ugunja", "Yala", "Usenge",
	"Busia", "Malaba", "Bungoma", "Webuye", "Kimilili", "Kakamega", "Mumias", "Butere", "Mbale", "Vihiga", "Eldoret", "Iten", "Kapsabet", "Nandi Hills", "Kabarnet",
	"Eldama Ravine", "Kitale", "Kapenguria", "Lodwar", "Lokichoggio", "Kakuma", "Maralal", "Marsabit", "Moyale", "Isiolo", "Garissa", "Wajir", "Mandera", "Hola", "Garsen"}

// Place is a town or area the visitor named.
type Place struct {
	Name string
	// Fee is set for the business's own delivery area.
	Fee      string
	Couriers []Courier
	// Abroad is a place outside Kenya: the usual charges of the couriers do not hold there.
	Abroad bool
}

// maxWays bounds the couriers named for one town.
const maxWays = 5

// PlaceIn finds the town or area a message names: the business's own delivery areas first, then its
// couriers' towns, then the rest of the country. The longest name wins ("Mbale Uganda" over "Mbale").
func (s Sales) PlaceIn(text string) (Place, bool) {
	t := " " + words(text) + " "
	var best Place
	longest := 0
	try := func(name string, p Place) {
		if n := len(words(name)); n > longest && strings.Contains(t, " "+words(name)+" ") {
			best, longest = p, n
		}
	}
	for _, a := range s.Areas {
		for _, n := range append([]string{a.Name}, a.Aliases...) {
			try(n, Place{Name: n, Fee: a.Fee})
		}
	}
	if longest > 0 {
		return best, true
	}
	if len(s.Play.Couriers) == 0 && s.Play.Delivery == "" {
		return Place{}, false // nothing is known about how this business delivers
	}
	for _, c := range s.Play.Couriers {
		for _, n := range c.Towns {
			try(n, Place{Name: n})
		}
	}
	for _, n := range kenyaTowns {
		try(n, Place{Name: n})
	}
	for _, n := range abroad {
		try(n, Place{Name: title(n)})
	}
	if longest == 0 {
		return Place{}, false
	}
	best.Couriers, best.Abroad = s.waysTo(best.Name), isAbroad(best.Name)
	return best, true
}

// title writes a place of the lowercase list as a name.
func title(name string) string {
	if name == "drc" {
		return "DRC"
	}
	parts := strings.Fields(name)
	for i, p := range parts {
		if p != "es" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

// waysTo is the couriers that go to a town: those that name it, then those that go everywhere in
// the country.
func (s Sales) waysTo(town string) []Courier {
	key := words(town)
	var named, everywhere []Courier
	for _, c := range s.Play.Couriers {
		if len(c.Towns) == 0 {
			if !isAbroad(town) {
				everywhere = append(everywhere, c)
			}
			continue
		}
		if slices.ContainsFunc(c.Towns, func(n string) bool { return words(n) == key }) {
			named = append(named, c)
		}
	}
	all := append(named, everywhere...)
	return all[:min(len(all), maxWays)]
}

// ── Products ─────────────────────────────────────────────────────

// itemLink is a product page of the Forever shop; every distributor's link differs, the code does not.
var itemLink = regexp.MustCompile(`(?i)[?&]itemCode=(\w+)`)

// Listed reports whether the product page a link opens is in today's shop. The shop answers the
// address of a product it does not list with its front page, so such a link shows no product. Without
// a list, or for any other link, nothing is known and it counts as listed.
func (s Sales) Listed(link string) bool {
	m := itemLink.FindStringSubmatch(link)
	if m == nil || len(s.Items) == 0 {
		return true
	}
	known := false
	for _, it := range s.Items {
		if n := itemLink.FindStringSubmatch(it.Link); n != nil {
			if known = true; strings.EqualFold(n[1], m[1]) {
				return true
			}
		}
	}
	return !known
}

// weakWords stand in half the product names or in every question, so they find nothing alone.
var weakWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`forever aloe vera the a an of with and or for to in on is are it its this that my me i you your do does have has can
		how much many what which where when price prices cost costs charge buy order want need get send deliver delivery please hi hello kindly ask about more info
		one two set new plus x product products item items shop online today now sell there any some gel stick pack packs pak kit
		bei ya ni ngapi gani nataka naomba nahitaji mna mnauza iko kwa na la za wa hii hiyo kununua gharama tafadhali`) {
		m[w] = true
	}
	return m
}()

// Matches are the shop's products a message names, the closest first, at most n. The spelling may
// be off by a letter, and "tooth gel" is "Toothgel". whole takes only a product whose name is there
// in full: "for my skin" is no question about the skin care kit.
func (s Sales) Matches(text string, n int, whole bool) []Item {
	q := nameWords(text)
	if len(q) == 0 {
		return nil
	}
	// Two of the visitor's words can be one of a name's: "tooth gel".
	raw := strings.Fields(words(text))
	for i := 1; i < len(raw); i++ {
		q = append(q, raw[i-1]+raw[i])
	}
	type hit struct {
		item  Item
		found int
		share float64
	}
	var hits []hit
	for _, it := range s.Items {
		name := nameWords(it.Name)
		found := 0
		for i, w := range name {
			if hasWord(q, w) || (i+1 < len(name) && slices.Contains(q, w+name[i+1])) {
				found++
			}
		}
		if found > 0 && (!whole || found == len(name)) {
			hits = append(hits, hit{it, found, float64(found) / float64(len(name))})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].found != hits[j].found {
			return hits[i].found > hits[j].found
		}
		return hits[i].share > hits[j].share
	})
	var out []Item
	for _, h := range hits {
		// Two words of one name beat one word of many others.
		if len(out) == n || h.found < hits[0].found {
			break
		}
		out = append(out, h.item)
	}
	return out
}

func hasWord(q []string, w string) bool {
	return slices.ContainsFunc(q, func(x string) bool { return near(x, w) })
}

// near is the same word, one letter off in a word long enough to tell, or the same long beginning
// ("moisturizer" and "moisturizing").
func near(a, b string) bool {
	if a == b || (len(a) > 7 && len(b) > 7 && a[:7] == b[:7]) {
		return true
	}
	if len(a) < 5 || len(b) < 5 || a[0] != b[0] {
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 {
		return false
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if len(a) == len(b) {
		return a[i+1:] == b[i+1:] || (i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:])
	}
	return a[i:] == b[i+1:]
}

// nameWords is the words of a text that can name a product, without a plural s.
func nameWords(text string) []string {
	var out []string
	for _, w := range strings.Fields(words(text)) {
		if weakWords[w] {
			continue
		}
		if len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
			w = w[:len(w)-1]
		}
		if w == "c9" {
			out = append(out, "clean", "9")
			continue
		}
		out = append(out, w)
	}
	return out
}

// words lowercases a text and keeps its letters and digits, one space between words.
func words(text string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}
