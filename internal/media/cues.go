package media

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"
)

// Local cues (owner, 2026-11-24, plan item 66 d): a short, true piece of writing that makes a scene
// feel local, such as a plain LIPA HAPA card on a counter. It comes only from the configured list
// (service config creative.local_cues, platform default with a tenant override), is drawn only on
// routes the platform says render text well (RoutePolicy.TextRoutes), and stays only when the
// self-review reads it as written; otherwise the scene is drawn without it. Every other still keeps
// the ban on writing.
//
// No third party's name or logo is ever asked of an image model: the configured trade marks
// (M-Pesa and the like) are put in neutral words before a generated scene is drawn. A tenant that
// wants the real sign supplies its own picture of it, which a matching scene uses as its frame.

// LocalCue is one configured cue: a scene whose visual has one of the Match words may carry Text on
// the Object.
type LocalCue struct {
	Match  []string `json:"match"`
	Object string   `json:"object"`
	Text   string   `json:"text"`
}

// CueRules are the local cue settings.
type CueRules struct {
	Enabled   bool       `json:"enabled"`
	MaxScenes int        `json:"max_scenes"`
	Cues      []LocalCue `json:"cues"`
	// Marks are trade marks and the neutral words a generated scene says instead.
	Marks map[string]string `json:"marks"`
	// Street is the business's country's road scene (owner, 2026-12-02): which side traffic drives
	// on, the local vehicles and the number plate style, always partly hidden so a drawn plate never
	// matches a real registration. Added to a generated scene whose words put vehicles in it.
	Street *StreetRules `json:"street,omitempty"`
	// Realism is the line every generated scene carries against the tells that give AI pictures
	// away (hands, faces, light, scale, plastic skin); "" adds nothing.
	Realism string `json:"realism,omitempty"`
	// SceneRules are lines a generated scene gets when its words match (owner, 2026-12-05): a hand
	// with five fingers, a phone in use with its lit screen facing the user the right way up,
	// vehicles that are recent models, a payment that is shown clearly in the business's own
	// setting. Drop words take a clause out of the scene's visual first (a payment scene loses
	// its matatu). The lines go with the prompts only, never into the scene's cache hash, so a
	// new rule never makes a finished ad's other scenes pay again.
	SceneRules []SceneRule `json:"scene_rules,omitempty"`
}

// SceneRule is one configured scene rule.
type SceneRule struct {
	Match []string `json:"match"`
	Line  string   `json:"line"`
	Drop  []string `json:"drop,omitempty"`
	// Shots limits the rule to scenes of these shots (b_roll); empty is any shot.
	Shots []string `json:"shots,omitempty"`
}

// maxSceneRules bounds the rules read, whatever the setting says.
const maxSceneRules = 8

// applySceneRules adds the lines of the rules the scene matches to its Extra and drops the
// clauses of its visual that a matching rule says do not belong.
func applySceneRules(sc ScriptScene, rules []SceneRule) ScriptScene {
	var add []string
	for i, r := range rules {
		if i >= maxSceneRules {
			break
		}
		line := strings.TrimSpace(r.Line)
		if line == "" || (len(r.Shots) > 0 && !slices.Contains(r.Shots, sc.Shot)) || !mentions(sc.Visual+" "+sc.Caption+" "+sc.Voiceover, r.Match) {
			continue
		}
		if len(r.Drop) > 0 {
			sc.Visual = dropClauses(sc.Visual, r.Drop)
		}
		line = clipLine(line, maxStreetLine)
		if !strings.Contains(sc.Extra, line) && !slices.Contains(add, line) {
			add = append(add, line)
		}
	}
	if len(add) > 0 {
		sc.Extra = strings.TrimSpace(strings.TrimSpace(sc.Extra) + " " + strings.Join(add, " "))
	}
	return sc
}

// dropClauses takes out the clauses of a visual that name one of the words; a visual that
// would be left empty is kept as it is.
func dropClauses(visual string, words []string) string {
	var kept []string
	for _, c := range clauseSplit.FindAllString(visual, -1) {
		if t := strings.TrimSpace(c); t != "" && !mentions(t, words) {
			kept = append(kept, t)
		}
	}
	out := strings.TrimRight(strings.TrimLeft(strings.TrimSpace(strings.Join(kept, " ")), ",; "), ",; ")
	if out == "" {
		return visual
	}
	return out
}

// StreetRules are one country's road scene rules (creative.local_cues streets, by country).
type StreetRules struct {
	Match []string `json:"match"`
	Line  string   `json:"line"`
}

// Bounds on the configured lines, whatever the setting says.
const (
	maxStreetLine  = 600
	maxRealismLine = 400
)

// realismFor adds the street line (when the scene has vehicles) and the realism line to a
// generated scene's setting, so every still, clip and presenter route gets them.
func realismFor(sc ScriptScene, rules *CueRules) ScriptScene {
	var add []string
	if st := rules.Street; st != nil && strings.TrimSpace(st.Line) != "" {
		words := strings.ToLower(sc.Visual + " " + sc.Setting)
		if slices.ContainsFunc(st.Match, func(m string) bool {
			m = strings.ToLower(strings.TrimSpace(m))
			return m != "" && regexp.MustCompile(`\b`+regexp.QuoteMeta(m)+`\b`).MatchString(words)
		}) {
			add = append(add, clipLine(st.Line, maxStreetLine))
		}
	}
	if r := strings.TrimSpace(rules.Realism); r != "" {
		add = append(add, clipLine(r, maxRealismLine))
	}
	if len(add) == 0 {
		return sc
	}
	extra := strings.Join(add, " ")
	if strings.Contains(sc.Setting, extra) {
		return sc
	}
	if s := strings.TrimRight(strings.TrimSpace(sc.Setting), ". "); s != "" {
		sc.Setting = s + ". " + extra
	} else {
		sc.Setting = extra
	}
	return sc
}

func clipLine(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// Limits on a cue, whatever the setting says: short writing only, with no digits, so a model never
// draws an invented till, phone or price number.
const (
	maxCueScenes = 2
	maxCueChars  = 20
)

var cueText = regexp.MustCompile(`^[\p{L}][\p{L} '&-]*$`)

func (c LocalCue) ok() bool {
	t := strings.TrimSpace(c.Text)
	return strings.TrimSpace(c.Object) != "" && len([]rune(t)) >= 2 && len([]rune(t)) <= maxCueChars && cueText.MatchString(t) && len(c.Match) > 0
}

// CapTextStill is a storyboard still with a few words in it.
const CapTextStill Capability = "text_still"

// TextStillRoutes can draw a still with words; which of them render text well enough to use is the
// platform's setting (RoutePolicy.TextRoutes).
var TextStillRoutes = []Route{
	{Key: "fal/nano-banana-pro", Provider: "fal", Capability: CapTextStill, PriceUSD: 0.15, Quality: 5, PAYG: true, Timeout: 90 * time.Second, MinTier: TierPremium},
	{Key: "fal/seedream-v5-lite", Provider: "fal", Capability: CapTextStill, PriceUSD: 0.035, Quality: 4, PAYG: true, Timeout: 60 * time.Second},
	{Key: "higgsfield/soul-v2", Provider: "higgsfield", Capability: CapTextStill, PriceUSD: 0.0031, Quality: 3.5, PAYG: true, Timeout: 90 * time.Second},
}

// textRoutes are the routes a cue may be drawn on now, for the storyboard's tier.
func (s *Storyboards) textRoutes(ctx context.Context, tier string) []Route {
	if tier != TierPremium {
		tier = TierStandard
	}
	allowed := Policy(ctx).TextRoutes
	return s.router.OrderPreferred(CapTextStill, tier, 0, func(rt Route) bool {
		return slices.Contains(allowed, rt.Key) && usable(ctx, s.keys, rt, rt.Cost(0))
	}, allowed)
}

// prepareCues plans which scenes carry a cue: generated b-roll scenes with no placement.
func (s *Storyboards) prepareCues(ctx context.Context, req *StoryboardRequest, bp *brandPlan, generated func(string) bool) {
	if req.Cues == nil || !req.Cues.Enabled || len(req.Cues.Cues) == 0 || len(s.textRoutes(ctx, req.Tier)) == 0 {
		return
	}
	bp.cues = planCues(req.Scenes, *req.Cues, func(id string) bool {
		_, placed := bp.placements[id]
		return generated(id) && !placed
	})
}

func planCues(scenes []ScriptScene, rules CueRules, free func(sceneID string) bool) map[string]LocalCue {
	limit := rules.MaxScenes
	if limit <= 0 || limit > maxCueScenes {
		limit = 1
	}
	out := map[string]LocalCue{}
	used := map[string]bool{}
	for _, sc := range scenes {
		if len(out) >= limit {
			break
		}
		if sc.Shot != ShotBRoll || !free(sc.ID) {
			continue
		}
		for _, c := range rules.Cues {
			if c.ok() && !used[c.Text] && mentions(sc.Visual, c.Match) {
				out[sc.ID], used[c.Text] = c, true
				break
			}
		}
	}
	return out
}

// mentions reports whether text has one of the words or phrases as whole words.
func mentions(text string, words []string) bool {
	for _, w := range words {
		if w = strings.TrimSpace(w); w != "" && regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(w)+`\b`).MatchString(text) {
			return true
		}
	}
	return false
}

// noWriting is the ban on writing a cue's prompt narrows to everything else.
var noWriting = regexp.MustCompile(`(?i)no text, no letters, no words,`)

// withCue asks for exactly the cue's words and no other writing.
func withCue(prompt string, c LocalCue) string {
	return noWriting.ReplaceAllString(prompt, "no other text, no other letters,") +
		fmt.Sprintf(" The only writing in the picture is %q, in plain print on %s, spelled exactly so.", strings.TrimSpace(c.Text), strings.TrimSpace(c.Object))
}

// cueExpect is what the reviewer checks a cue against.
func cueExpect(text string) string {
	return fmt.Sprintf("the exact words %q once, spelled correctly and natural in the scene; any other writing or a misspelling is a high text_artefact. ", text)
}

// sceneStill draws one planned still; a cue goes on a text route only, and when none works the scene
// is drawn without it.
func (s *Storyboards) sceneStill(ctx context.Context, req StoryboardRequest, name string, st *Still) (url, key, route string, cost float64, err error) {
	if st.Ref != "" {
		return s.refStill(ctx, req, name, st.Prompt, st.Ref)
	}
	if st.Cue != "" {
		prompt := st.Prompt
		url, key, route, cost, err = s.draw(ctx, req, name, s.textRoutes(ctx, req.Tier), func(ctx context.Context, rt Route) (string, error) {
			return s.generate(ctx, rt, req.Format, prompt)
		})
		if err == nil {
			return url, key, route, cost, nil
		}
		st.Cue, st.Prompt = "", st.plainPrompt
	}
	return s.still(ctx, req, name, st.Prompt)
}

// settleCues keeps a cue only when the review answered and found nothing wrong with its scene; any
// other is drawn again without it. A scene that cannot be drawn again fails the storyboard, as any
// still does.
func (s *Storyboards) settleCues(ctx context.Context, req StoryboardRequest, res *StoryboardResult, passed func(sceneID string) bool) error {
	for i := range res.Stills {
		st := &res.Stills[i]
		if st.Cue == "" || st.Reused || passed(st.SceneID) {
			continue
		}
		s.logger.Info("local cue not kept", zap.String("scene", st.SceneID))
		st.Cue, st.Prompt = "", st.plainPrompt
		url, key, route, cost, err := s.still(ctx, req, "sb-"+st.SceneID+"-nocue", st.Prompt)
		if err != nil {
			return fmt.Errorf("media: scene %s: %w", st.SceneID, err)
		}
		st.URL, st.Key, st.Route = url, key, route
		st.CostUSD += cost
		res.CostUSD += cost
	}
	return nil
}

// NeutralPrompt is NeutralScenes for a poster's scene prompt: the same trade marks in neutral
// words, the country's road rule when vehicles are in it and the realism line, so a poster is held
// to the rules a video scene is (item 20 audit, 2026-12-03). Nil rules leave the prompt as it is.
func NeutralPrompt(prompt string, rules *CueRules) string {
	if rules == nil || strings.TrimSpace(prompt) == "" {
		return prompt
	}
	sc := NeutralScenes([]ScriptScene{{ID: "poster", Visual: prompt}}, rules, nil, nil, nil)[0]
	if s := strings.TrimSpace(strings.TrimSpace(sc.Setting) + " " + sc.Extra); s != "" {
		return strings.TrimRight(strings.TrimSpace(sc.Visual), ". ") + ". " + s
	}
	return sc.Visual
}

// NeutralScenes puts the trade marks in a generated or presenter scene's visual and setting in
// neutral words. Scenes that start from the tenant's own photo or footage are left as written, so a
// scene naming a sign still matches the tenant's real picture of it. The spoken words never change.
func NeutralScenes(scenes []ScriptScene, rules *CueRules, photos, footage []string, info []PhotoInfo) []ScriptScene {
	if rules == nil || (len(rules.Marks) == 0 && rules.Street == nil && strings.TrimSpace(rules.Realism) == "" && len(rules.SceneRules) == 0) {
		return scenes
	}
	marks := make([]string, 0, len(rules.Marks))
	for m := range rules.Marks {
		if strings.TrimSpace(m) != "" {
			marks = append(marks, m)
		}
	}
	// The longest first, so "lipa na m-pesa" goes before "m-pesa".
	sort.Slice(marks, func(i, j int) bool {
		if len(marks[i]) != len(marks[j]) {
			return len(marks[i]) > len(marks[j])
		}
		return marks[i] < marks[j]
	})
	frames := newFrameChooser(photos, footage, info)
	out := slices.Clone(scenes)
	for i := range out {
		if src := frames.choose(out[i]).Source; src != FrameGenerated && src != FrameActor {
			continue
		}
		for _, m := range marks {
			re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(strings.TrimSpace(m)) + `\b`)
			out[i].Visual = re.ReplaceAllLiteralString(out[i].Visual, rules.Marks[m])
			out[i].Setting = re.ReplaceAllLiteralString(out[i].Setting, rules.Marks[m])
		}
		out[i] = realismFor(applySceneRules(out[i], rules.SceneRules), rules)
	}
	return out
}
