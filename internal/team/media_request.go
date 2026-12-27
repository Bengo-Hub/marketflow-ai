package team

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// A request for a video or a poster says exactly what to make (owner, 2026-12-27: "a short
// vertical video ad" with one loose line about the scene gave a weak ad). The model fills in the
// named parts of the ad and requestText writes the sentences, so no request can leave out the
// length, the shape, the opening shot, the first line, the shots or the next step.

// MediaPlan is the essentials of one video or poster, one named part each.
type MediaPlan struct {
	// Seconds is the video's exact length, one of videoLengths; Shape is vertical, square or landscape.
	Seconds wholeNumber `json:"seconds,omitempty"`
	Shape   string      `json:"shape,omitempty"`
	// Opening is what the camera sees first, Hook the first line, Shots what follows in order and
	// OnScreen the few words drawn on the picture.
	Opening  string   `json:"opening,omitempty"`
	Hook     string   `json:"hook,omitempty"`
	Shots    textList `json:"shots,omitempty"`
	OnScreen string   `json:"on_screen,omitempty"`
	// Picture, Headline and Line are a poster's picture, its big words and the one line under them.
	Picture  string `json:"picture,omitempty"`
	Headline string `json:"headline,omitempty"`
	Line     string `json:"line,omitempty"`
	CTA      string `json:"cta,omitempty"`
}

// wholeNumber reads 30, "30" and "30 seconds"; anything else is 0. A model that writes a length as
// text must not cost the whole idea.
type wholeNumber int

func (n *wholeNumber) UnmarshalJSON(b []byte) error {
	*n = 0
	if m := digits.Find(b); m != nil {
		if v, err := strconv.Atoi(string(m)); err == nil {
			*n = wholeNumber(v)
		}
	}
	return nil
}

var digits = regexp.MustCompile(`\d{1,4}`)

// textList reads a list of lines, or one text with a line per shot; anything else is empty.
type textList []string

func (l *textList) UnmarshalJSON(b []byte) error {
	*l = nil
	var many []string
	if json.Unmarshal(b, &many) == nil {
		*l = many
		return nil
	}
	var one string
	if json.Unmarshal(b, &one) == nil {
		*l = strings.FieldsFunc(one, func(r rune) bool { return r == ';' || r == '\n' })
	}
	return nil
}

// videoLengths are the lengths the Studio makes, shortest first.
var videoLengths = []int{15, 30, 45, 60}

const defaultVideoSeconds = 30

// mediaPartsRule tells the writer what each part holds. It is shared by every prompt that asks
// for a video or poster request.
const mediaPartsRule = `PARTS OF A VIDEO (fill every one; two camera crews reading them must film the same ad):
- seconds: the exact length, 15, 30, 45 or 60. 15 for one product moment, 30 for a routine, a how-to or a problem and its answer, 45 or 60 only to explain a service.
- shape: vertical for TikTok, Reels, Shorts and WhatsApp Status (the usual choice), square for a feed post, landscape for YouTube and websites.
- opening: what the camera sees in the first two seconds, at most 85 characters: who (age and role), where, and the one thing they are doing.
- hook: the first line the viewer hears or reads, at most 9 words, in the buyer's own words.
- shots: 2 or 3 more shots in order, at most 60 characters each, one action the camera can film in each; at least one shows the offering itself in use or its label close up.
- on_screen: at most 5 words drawn on the picture.
- cta: the one next step, at most 60 characters, naming the action and where to do it.
PARTS OF A POSTER (fill every one):
- shape: vertical, square or landscape.
- picture: the one scene in the photo, at most 180 characters: the offering, where it is, who is with it, the light.
- headline: at most 8 words. line: one true supporting fact, at most 90 characters. cta: as for a video.
Write things a camera can see and a person can say. Never write "short", "quick", "engaging", "eye-catching", "stunning", "various", "snippets", "etc" or any other word that leaves the choice to someone else, and never put a length in brackets.`

// loosePart finds words that leave a part for someone else to decide.
var loosePart = regexp.MustCompile(`(?i)\b(?:snippets?|various|engaging|eye[- ]catching|stunning|visually appealing|attention[- ]grabbing|high[- ]quality (?:visuals?|images?|footage)|some (?:shots?|scenes?|visuals?|clips?)|and so on|etc)\b`)

// part tidies one part: no dashes, no quote marks round it, no full stop at its end.
func part(s string) string {
	s = strings.Join(strings.Fields(noDash(s)), " ")
	s = strings.Trim(strings.TrimRight(s, " .;,"), "\"'\u201c\u201d\u2018\u2019")
	s = strings.NewReplacer("\"", "'", "\u201c", "'", "\u201d", "'").Replace(s) // the request puts its own quotes round a line
	return strings.TrimRight(strings.TrimSpace(s), " .;,")
}

// exact returns the tidied part, or "" when it is under minWords words or leaves the choice open.
func exact(s string, minWords int) string {
	s = part(s)
	if len(strings.Fields(s)) < minWords || loosePart.MatchString(s) {
		return ""
	}
	return s
}

// nearestLength is the Studio length closest to n; an unset length is 30 seconds.
func nearestLength(n int) int {
	if n <= 0 {
		return defaultVideoSeconds
	}
	best := videoLengths[0]
	for _, l := range videoLengths {
		if abs(l-n) < abs(best-n) {
			best = l
		}
	}
	return best
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// mediaShape is vertical unless the plan names square or landscape.
func mediaShape(s string) string {
	switch s = strings.ToLower(s); {
	case strings.Contains(s, "square"), strings.Contains(s, "1:1"):
		return "square"
	case strings.Contains(s, "landscape"), strings.Contains(s, "horizontal"), strings.Contains(s, "16:9"):
		return "landscape"
	}
	return "vertical"
}

// requestWords are the fixed words round the parts, in the language the idea is written in.
type requestWords struct {
	video, poster, from, forWhom, opening, hook, then, onScreen, picture, headline, line, end string
	shapes                                                                                    map[string]string
}

var requestLanguages = map[string]requestWords{
	"en": {video: "Make a %d second %s video ad for %s", poster: "Make a %s poster for %s", from: " from %s", forWhom: ", for %s.",
		opening: " Open on %s.", hook: ` First line: "%s".`, then: " Then show: %s.", onScreen: ` Words on screen: "%s".`,
		picture: " The picture: %s.", headline: ` Headline: "%s".`, line: ` Line under it: "%s".`, end: ` End with: "%s".`,
		shapes: map[string]string{"vertical": "vertical", "square": "square", "landscape": "landscape"}},
	"sw": {video: "Tengeneza tangazo la video la sekunde %d, %s, la %s", poster: "Tengeneza bango %s la %s", from: " kutoka %s", forWhom: ", kwa %s.",
		opening: " Anza na %s.", hook: ` Sentensi ya kwanza: "%s".`, then: " Kisha onyesha: %s.", onScreen: ` Maneno kwenye skrini: "%s".`,
		picture: " Picha: %s.", headline: ` Kichwa: "%s".`, line: ` Mstari chini yake: "%s".`, end: ` Malizia na: "%s".`,
		shapes: map[string]string{"vertical": "wima", "square": "mraba", "landscape": "mlalo"}},
}

// requestText writes the request from p's parts, within max characters; ok is false when an
// essential part is missing or loose. from is the seller's name to write in, "" for none. When
// the text runs over, the words on screen go first, then the third shot; it is never cut mid-line.
func requestText(p MediaPlan, format, offering, audience, from, language string, max int) (text string, done MediaPlan, ok bool) {
	w, known := requestLanguages[language]
	if !known {
		w = requestLanguages["en"]
	}
	p.Shape = mediaShape(p.Shape)
	p.CTA, audience = exact(p.CTA, 2), part(audience)
	if p.CTA == "" || audience == "" || strings.TrimSpace(offering) == "" {
		return "", p, false
	}
	seller := ""
	if from != "" {
		seller = fmt.Sprintf(w.from, from)
	}
	quoted := func(format, s string) string {
		if s == "" {
			return ""
		}
		return fmt.Sprintf(format, s)
	}
	if format == "poster" {
		p.Seconds = 0
		p.Picture, p.Headline, p.Line = exact(p.Picture, 5), exact(p.Headline, 2), exact(p.Line, 2)
		if p.Picture == "" || p.Headline == "" {
			return "", p, false
		}
		build := func() string {
			return fmt.Sprintf(w.poster, w.shapes[p.Shape], offering) + seller + fmt.Sprintf(w.forWhom, audience) +
				fmt.Sprintf(w.picture, p.Picture) + fmt.Sprintf(w.headline, p.Headline) + quoted(w.line, p.Line) + fmt.Sprintf(w.end, p.CTA)
		}
		text = build()
		if len([]rune(text)) > max && p.Line != "" {
			p.Line = ""
			text = build()
		}
		return text, p, len([]rune(text)) <= max
	}

	p.Seconds = wholeNumber(nearestLength(int(p.Seconds)))
	p.Opening, p.Hook, p.OnScreen = exact(p.Opening, 4), exact(p.Hook, 2), exact(p.OnScreen, 1)
	shots := make([]string, 0, 3)
	for _, s := range p.Shots {
		if s = exact(s, 3); s != "" && len(shots) < 3 {
			shots = append(shots, s)
		}
	}
	p.Shots = shots
	if p.Opening == "" || p.Hook == "" || len(p.Shots) < 2 {
		return "", p, false
	}
	build := func() string {
		return fmt.Sprintf(w.video, p.Seconds, w.shapes[p.Shape], offering) + seller + fmt.Sprintf(w.forWhom, audience) +
			fmt.Sprintf(w.opening, lowerFirst(p.Opening)) + fmt.Sprintf(w.hook, p.Hook) +
			fmt.Sprintf(w.then, strings.Join(p.Shots, "; ")) + quoted(w.onScreen, p.OnScreen) + fmt.Sprintf(w.end, p.CTA)
	}
	text = build()
	if len([]rune(text)) > max && p.OnScreen != "" {
		p.OnScreen = ""
		text = build()
	}
	if len([]rune(text)) > max && len(p.Shots) == 3 {
		p.Shots = p.Shots[:2]
		text = build()
	}
	return text, p, len([]rune(text)) <= max
}

// lowerFirst writes "A mother..." as "a mother..." after "Open on"; a name keeps its capital.
func lowerFirst(s string) string {
	for _, a := range []string{"A ", "An ", "The ", "Two ", "Three "} {
		if strings.HasPrefix(s, a) {
			return strings.ToLower(a) + s[len(a):]
		}
	}
	return s
}

var (
	// bracketLength is a length put in brackets: "(30s)", "(about 30 seconds)".
	bracketLength = regexp.MustCompile(`(?i)\s*[(\[]\s*(?:about|around|approx\.?|approximately|max\.?|up to)?\s*(\d{1,3})\s*-?\s*(?:s|secs?|seconds?)\s*[)\]]`)
	// looseVideo is a video called short or quick, with the words between: "a short vertical video ad".
	looseVideo = regexp.MustCompile(`(?i)\b(?:a |an )?(?:short|quick|brief|snappy)(?:,|\s+and\s+\w+)?\s+((?:[a-z-]+\s+){0,3}?)(videos?|clips?|reels?)\b`)
	// statedLength is a length written as it should be.
	statedLength = regexp.MustCompile(`(?i)\b(\d{1,3})\s*-?\s*(?:s|secs?|seconds?)\b|\bsekunde\s+(\d{1,3})\b`)
	// anyVideo is the first mention of a video.
	anyVideo = regexp.MustCompile(`(?i)\b(?:a |an )?((?:(?:vertical|square|landscape|presenter|ugc|ugc-style|template|promo)\s+)*)(video|clip|reel)\b`)
)

// ExactLength writes a video's length in plain words: a length in brackets comes out of them, and
// "a short video" becomes "a 30 second video". seconds is the length when the text gives none (0
// is 30). A text that names no video is returned as it is.
func ExactLength(s string, seconds int) string {
	if m := bracketLength.FindStringSubmatch(s); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			seconds = n
		}
		s = bracketLength.ReplaceAllString(s, "")
	}
	if seconds <= 0 {
		seconds = defaultVideoSeconds
	}
	stated := false
	for _, m := range statedLength.FindAllStringSubmatch(s, -1) {
		// A few seconds is one shot ("hold the label for 3 seconds"), not the video.
		if n, err := strconv.Atoi(m[1] + m[2]); err == nil && n >= teaserMinSeconds {
			stated = true
		}
	}
	sized := func(words, noun string) string {
		if stated || strings.HasSuffix(strings.ToLower(noun), "s") {
			return words + noun // the length is given elsewhere, or several videos are meant
		}
		stated = true
		return fmt.Sprintf("%d second %s%s", seconds, words, noun)
	}
	replace := func(re *regexp.Regexp, text string, first bool) string {
		return re.ReplaceAllStringFunc(text, func(m string) string {
			if first && stated {
				return m
			}
			g := re.FindStringSubmatch(m)
			out := sized(g[1], g[2])
			if low := strings.ToLower(m); strings.HasPrefix(low, "a ") || strings.HasPrefix(low, "an ") {
				out = m[:1] + " " + out
			}
			return out
		})
	}
	s = replace(looseVideo, s, false)
	return replace(anyVideo, s, true)
}
