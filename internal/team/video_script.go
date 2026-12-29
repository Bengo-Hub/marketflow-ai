package team

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/library"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

// The Creative Studio asks for a video ad script directly: the brief already
// names the offering and the owner already chose the video type, so there is
// no optimiser, plan or clarifying question. The step is the same specialist
// work as in Ask (the video-script playbook, contract validation with one
// repair, then the compliance review), so the rules are enforced once.

// VideoScriptRequest asks the Content Creator for one video ad script.
type VideoScriptRequest struct {
	TenantID uuid.UUID
	Offering string // the offering's name; the facts go in Facts
	Facts    string // price, description, promotion code and end, all true
	// Format is the ad's format ("1920x1080" and so on); "" is written as a vertical ad.
	Format    string
	Objective string
	Audience  string
	Language  string // en (default) or sw
	Seconds   int    // the target length, 15 to 60
	Photos    int    // how many product photos the owner gave
	Footage   int    // how many video clips the owner gave
	// FootageInfo describes the clips and the moments inside them, when known.
	FootageInfo []FootageInfo
	// Presenter allows presenter scenes: an AI presenter talking to camera (presenter ads).
	Presenter bool
	// BrandPhotos is how many of the Photos (the last ones) are the business's brand images.
	BrandPhotos int
	// ActorNameStyle and ActorNames limit the names given to on-screen people (owner,
	// 2026-11-12): only names from the list, or names in the style, never others.
	ActorNameStyle string
	ActorNames     []string
	// People is the brand market's people ("Black Kenyan"), resolved by marketflow-api from the
	// tenant's country and creative.cast_look; every person in a visual is written as one of them.
	People string
	// Delivery is the voice delivery the owner chose (ad, ugc, kids, story, info). A UGC ad is
	// written on the ugc-video playbook, the only one whose scripts may use two voices.
	Delivery string
	// Approach is the ad template the owner asked for (library ad_templates.yaml); "" lets the
	// objective, audience and offering choose it.
	Approach string
	// Reviews are real reviews already published on the business's public page (owner,
	// 2026-11-14), each as "quote | who said it". Only with them can the testimonial approach be
	// used; they are quoted, never invented or reworded into new claims.
	Reviews []string
	// PresenterSpeaker is the gender of the actor already saved on the brief ("male" or
	// "female"). The script follows the actor (owner, 2026-11-14): every presenter line goes to
	// that voice, so the voice always matches the face and no new actor is drawn.
	PresenterSpeaker string
	// Place is where the business is and how it looks (address, website pages, pictures), for the
	// setting brief that places every scene (setting_brief.go).
	Place PlaceFacts
	// ActorPrompt is the presenter the owner described; presenter visuals and the actor line follow it.
	ActorPrompt string
	// Series is this ad's place in a teaser series (owner, 2026-11-30); nil for a single ad.
	Series *SeriesPart
	// Tactics are the catalogue keys the owner chose for this ad (tactics.go); none lets the
	// playbook and template choose.
	Tactics []string
	// Remix is the structure and style of a working ad to follow (owner, 2026-12-02); nil for none.
	Remix *RemixStyle
	// OwnerScenes plans real scenes around the owner's photos and clips (owner, 2026-12-03):
	// camera moves on the product photos, the product placed in new settings, the best moments
	// of the clips, mixed with b-roll (ownerMediaTask; media/owner_media.go renders them).
	OwnerScenes bool
	// MusicOnly writes an ad with no narrator (owner, 2026-12-05: music only is the default): the
	// captions carry the message as short on-screen lines over background music, every voiceover
	// but a presenter's stays empty, and each scene's duration sets its length.
	MusicOnly bool
}

// SeriesPart is one ad of a teaser series: 3 to 5 short linked ads, the offer hidden until the
// reveal, each ending with a line that points to the next.
type SeriesPart struct {
	Index int    `json:"index"` // 1-based
	Total int    `json:"total"`
	Stage string `json:"stage"` // clue or reveal
	// Clue is what this ad shows, from the series plan (a covered object, a texture, a moment).
	Clue string `json:"clue"`
	// Next is the line that points to the next ad ("Clue 2 on Friday 5 December"), "" on the reveal.
	Next string `json:"next,omitempty"`
	// Launch, Tagline and CTA are the reveal's launch date, line under the name and next step.
	Launch  string `json:"launch,omitempty"`
	Tagline string `json:"tagline,omitempty"`
	CTA     string `json:"cta,omitempty"`
	// Teaser is a clue's end card line in place of the product name ("Something is coming").
	Teaser string `json:"teaser,omitempty"`
	// Kind is "" for a teaser series and SeriesKindStory for a story series (story_task.go); Story
	// is that series' bible.
	Kind  string      `json:"kind,omitempty"`
	Story *StoryBible `json:"story,omitempty"`
}

// Series stages.
const (
	StageClue   = "clue"
	StageReveal = "reveal"
)

// teaserSeconds bound a teaser series ad: short vertical ads of 6 to 15 seconds.
const (
	teaserMinSeconds = 6
	teaserMaxSeconds = 15
)

// seriesTask tells the writer where this ad sits in its series and what it may not say.
func seriesTask(s *SeriesPart, offering string) string {
	if s == nil {
		return ""
	}
	if s.Kind == SeriesKindStory {
		return storyTask(s, offering)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nThis is ad %d of %d in a teaser series. ", s.Index, s.Total)
	if s.Stage == StageReveal {
		b.WriteString("It is the reveal: answer the question the clues asked, show and name the offering, and tie back to the clues in one line.")
		if s.Tagline != "" {
			fmt.Fprintf(&b, " The line under the name: %s.", trimTo(s.Tagline, 120))
		}
		if s.Launch != "" {
			fmt.Fprintf(&b, " Launch date: %s.", trimTo(s.Launch, 60))
		}
		if s.CTA != "" {
			fmt.Fprintf(&b, " The one next step: %s.", trimTo(s.CTA, 120))
		}
		if s.Clue != "" {
			fmt.Fprintf(&b, " What this ad shows: %s.", trimTo(s.Clue, 300))
		}
		b.WriteString("\n")
		return b.String()
	}
	fmt.Fprintf(&b, "It is a clue, so the offering stays hidden: never say, show or spell %q, its brand name, its price or what it is; "+
		"the business's own name may appear. Show only this clue: %s. ", trimTo(offering, 120), trimTo(s.Clue, 300))
	if s.Next != "" {
		fmt.Fprintf(&b, "The last voiceover line and the CTA point to the next ad: %q. ", trimTo(s.Next, 120))
	}
	if s.Teaser != "" {
		fmt.Fprintf(&b, "The end card reads %q, so the last scene leads into that line. ", trimTo(s.Teaser, 80))
	}
	b.WriteString("Ask for no purchase and give no price; the end card shows a question, not the product.\n")
	return b.String()
}

// HideOffering takes the hidden offering's name out of a clue's hooks, voiceover, captions and
// CTA ("it" in its place) and reports whether it had to. A name under four characters is left
// alone, so a short common word never empties a line.
func HideOffering(s *SeriesPart, offering string, v *VideoScript) bool {
	if s == nil || s.Stage != StageClue || v == nil {
		return false
	}
	name := strings.TrimSpace(offering)
	if len([]rune(name)) < 4 {
		return false
	}
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(name))
	hit := false
	fix := func(t *string) {
		if re.MatchString(*t) {
			*t, hit = strings.TrimSpace(re.ReplaceAllString(*t, "it")), true
		}
	}
	fix(&v.CTA)
	for i := range v.Hooks {
		fix(&v.Hooks[i])
	}
	for i := range v.Scenes {
		fix(&v.Scenes[i].Voiceover)
		fix(&v.Scenes[i].Caption)
	}
	return hit
}

// audienceLine tells the writer who the ad is for. The Studio's "Who is it for?" takes several
// audiences, sent joined with "; " (owner, 2026-11-30): the ad then speaks to what they share,
// in words each group recognises, and never labels the viewer by group.
func audienceLine(aud string) string {
	aud = strings.TrimSpace(aud)
	if aud == "" {
		return ""
	}
	var list []string
	for _, a := range strings.Split(aud, ";") {
		if a = strings.TrimSpace(a); a != "" {
			list = append(list, a)
		}
	}
	if len(list) < 2 {
		return "Audience: " + aud + ".\n"
	}
	return "Audiences: " + strings.Join(list, "; ") + ". Speak to the need they share, with one moment or detail each group " +
		"recognises; never call the viewer by a group label.\n"
}

// seriesSeconds keeps a series ad between 6 and 15 seconds (10 when unset or out of range).
func seriesSeconds(n int) int {
	if n < teaserMinSeconds || n > teaserMaxSeconds {
		return 10
	}
	return n
}

// seriesApproach is the template a series ad follows.
func seriesApproach(s *SeriesPart) string {
	if s.Stage == StageReveal {
		return "teaser-reveal"
	}
	return "teaser-clue"
}

// DeliveryUGC is the creator-style delivery (media.DeliveryUGC; kept as a string here so the
// team package does not import media).
const DeliveryUGC = "ugc"

// adKind is the ad template kind of a script request.
func (in VideoScriptRequest) adKind() string {
	switch {
	case in.Delivery == DeliveryUGC:
		return library.AdKindUGC
	case in.Presenter:
		return library.AdKindPresenter
	}
	return library.AdKindTemplate
}

// founderWords hint that the brand context or the facts tell the founder's story.
var founderWords = []string{"founder", "founded", "started the business", "mwanzilishi", "alianzisha"}

// adFacts are the facts an ad template may need, as far as the request shows them.
func adFacts(in VideoScriptRequest, marketingContext string) map[string]bool {
	has := map[string]bool{library.NeedRealReviews: len(cleanReviews(in.Reviews)) > 0}
	text := strings.ToLower(marketingContext + "\n" + in.Facts)
	for _, w := range founderWords {
		if strings.Contains(text, w) {
			has[library.NeedFounderStory] = true
			break
		}
	}
	return has
}

// cleanReviews keeps at most five non-empty reviews of reasonable length.
func cleanReviews(list []string) []string {
	var out []string
	for _, r := range list {
		// 600 bytes fits marketflow-api's longest line: a 300-rune quote (whole sentences), the
		// attribution and the rating note. A longer line is dropped, never cut mid-quote.
		if r = strings.TrimSpace(r); r != "" && len(r) <= 600 {
			out = append(out, r)
		}
		if len(out) == 5 {
			break
		}
	}
	return out
}

// actorNameStyles are the naming styles a business can choose, as the writer reads them.
var actorNameStyles = map[string]string{
	"kikuyu": "Kikuyu", "luo": "Luo", "kalenjin": "Kalenjin", "kamba": "Kamba", "maasai": "Maasai",
	"swahili_coast": "Swahili coast", "neutral": "neutral, widely used Kenyan", "mixed": "a mix of Kenyan",
}

// actorNameRule tells the writer which names on-screen people may have. Names are cleaned to
// letters, spaces, apostrophes, hyphens and dots before they reach the prompt.
func actorNameRule(style string, names []string) string {
	var clean []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || len(n) > 40 || strings.ContainsFunc(n, func(r rune) bool {
			return !(unicode.IsLetter(r) || r == ' ' || r == '\'' || r == '-' || r == '.')
		}) {
			continue
		}
		clean = append(clean, n)
		if len(clean) == 20 {
			break
		}
	}
	if len(clean) > 0 {
		return fmt.Sprintf("If anyone on screen or in the voiceover is named, use only these names: %s. Never invent another name.\n",
			strings.Join(clean, ", "))
	}
	if s, ok := actorNameStyles[strings.ToLower(strings.TrimSpace(style))]; ok {
		return fmt.Sprintf("If anyone on screen or in the voiceover is named, give them %s names only.\n", s)
	}
	return ""
}

// VideoScriptResult is the reviewed script.
type VideoScriptResult struct {
	Script   *VideoScript `json:"script"`
	Findings []Finding    `json:"findings,omitempty"`
	CostUSD  float64      `json:"cost_usd"`
	Calls    []llm.Call   `json:"calls,omitempty"`
	// SettingBrief is where the scenes happen, as the Strategist wrote it (nil without place facts).
	SettingBrief *SettingBrief `json:"setting_brief,omitempty"`
	// HookScores rate each hook variant before render (hook_score.go); the chosen one opens the ad.
	HookScores []HookScore `json:"hook_scores,omitempty"`
}

// ErrScriptBlocked is a script the review blocked; its findings say why.
var ErrScriptBlocked = errors.New("team: the script was blocked by the review")

// scriptBudget sits under marketflow-api's 100 s wait for the script.
var scriptBudget = 90 * time.Second

// templateShots are the shots a template video ad can render.
var templateShots = map[string]bool{"product_clip": true, "product_scene": true, "b_roll": true, "owner_footage": true, "end_card": true}

// WriteVideoScript writes and reviews one template video ad script.
func (r *Runtime) WriteVideoScript(ctx context.Context, in VideoScriptRequest) (*VideoScriptResult, error) {
	if strings.TrimSpace(in.Offering) == "" {
		return nil, fmt.Errorf("team: the offering is required")
	}
	if in.Series != nil && in.Series.Kind == SeriesKindStory {
		normalizeStory(&in) // story_task.go
	} else if in.Series != nil {
		if in.Series.Stage != StageReveal {
			in.Series.Stage = StageClue
		}
		in.Seconds, in.Approach = seriesSeconds(in.Seconds), seriesApproach(in.Series)
	} else if in.Seconds < 15 || in.Seconds > 60 {
		in.Seconds = 30
	}
	if in.Photos < 1 && in.Footage < 1 {
		return nil, fmt.Errorf("team: a video ad needs at least one product photo or clip")
	}
	ctx, cancel := context.WithTimeout(ctx, scriptBudget)
	defer cancel()
	meter := llm.MeterFrom(ctx)
	if meter == nil {
		meter = &llm.Meter{}
		ctx = llm.WithMeter(ctx, meter)
	}
	tc := TenantContext{}
	if r.source != nil {
		if loaded, err := r.source.Load(ctx, in.TenantID); err == nil {
			tc = loaded
		} else {
			r.logger.Warn("tenant context unavailable", zap.Error(err))
		}
	}
	playbook := "video-script"
	if in.Delivery == DeliveryUGC {
		playbook = "ugc-video"
	}
	pb, ok := r.lib.Playbook(playbook)
	if !ok {
		return nil, fmt.Errorf("team: the %s playbook is missing", playbook)
	}
	m, ok := r.member("content_creator", tc)
	if !ok {
		m, _ = r.member("manager", tc)
	}
	tpl, note := r.lib.SelectAdTemplate(library.AdCriteria{Key: in.Approach, Kind: in.adKind(),
		Text: strings.Join([]string{in.Objective, in.Audience, in.Offering}, " "), Has: adFacts(in, tc.MarketingContext)})
	twoVoice := r.twoVoice[pb.Key] && tpl.TwoVoice
	task := scriptTask(in) + seriesTask(in.Series, in.Offering) + approachTask(r.lib, tpl, in.Reviews, twoVoice) +
		tacticsTask(in.Tactics) + remixTask(in.Remix) + ownerMediaTask(in)
	spec := &promptopt.TaskSpec{Playbook: pb.Key, Specialist: m.Key, OptimisedBrief: task, Original: task, Approach: tpl.Key,
		Entities: promptopt.Entities{Offering: in.Offering, Objective: in.Objective, Audience: in.Audience, Language: in.Language}}
	// The Strategist places the ad first; its brief reaches the writer as an earlier step.
	brief := r.settingBrief(ctx, in, tc)
	if brief != nil {
		task += settingRule
	}
	// Every ad: pictures follow the words beat by beat, a named place is visited, real clips land
	// on their beats (footage_pool.go).
	task += beatRule + footageTask(in.FootageInfo)
	step := r.runStepSafe(ctx, in.TenantID, plannedStep{member: m, playbook: pb, task: task}, spec, tc, brief.Text(), 0)
	// One more try when the writer's answer was unusable (owner 2026-12-03: a model under high
	// demand returned cut-off JSON and the owner's script failed twice): the router may land on a
	// healthier target the second time. Only once, and only with time left in the budget.
	// The second try goes without the setting brief (owner 2026-12-03): a shorter prompt, and the
	// scenes are placed from the brief afterwards by applySettings when it has one.
	if (step.Error != "" || step.Output == nil) && timeLeft(ctx) >= minStepTime {
		r.logger.Warn("video script unusable, writing it once more without the setting brief", zap.String("error", step.Error))
		retryTask := strings.TrimSuffix(task, settingRule)
		step = r.runStepSafe(ctx, in.TenantID, plannedStep{member: m, playbook: pb, task: retryTask}, spec, tc, "", 0)
	}
	out := &VideoScriptResult{}
	if note != "" {
		out.Findings = append(out.Findings, Finding{Quote: in.Approach, Severity: "low", Issue: note,
			Fix: fmt.Sprintf("The script follows %q instead.", tpl.Name)})
	}
	defer func() {
		out.Calls = meter.Calls()
		_, out.CostUSD = meter.Totals()
	}()
	if step.Error != "" || step.Output == nil {
		return out, fmt.Errorf("team: no usable script: %s", step.Error)
	}
	_, findings := r.review(ctx, &step, spec, tc, 0)
	out.Findings = append(out.Findings, findings...)
	if step.Error != "" || step.Output == nil {
		return out, ErrScriptBlocked
	}
	var v VideoScript
	if err := json.Unmarshal(step.Output, &v); err != nil {
		return out, fmt.Errorf("team: unreadable script: %w", err)
	}
	fitFootageStarts(&v, in.FootageInfo)
	fitTemplate(&v, in.Photos, in.Footage, in.Presenter)
	fitOwnerScenes(&v, in)
	// Offers and calls to action the brief does not back are taken out and reported for review.
	out.Findings = append(out.Findings, GuardOffers(&v, in.Offering+"\n"+in.Facts)...)
	if HideOffering(in.Series, in.Offering, &v) {
		out.Findings = append(out.Findings, Finding{Quote: in.Offering, Severity: "review",
			Issue: "A teaser clue named the product before the reveal.", Fix: "The name was replaced with \"it\"; read the lines before you render."})
	}
	if _, ok := r.lib.AdTemplate(v.Approach); !ok {
		v.Approach = tpl.Key
	}
	// fitTemplate may have turned presenter scenes into narration, so the speakers are made
	// consistent again for the shots as they now are.
	r.polishScript(&v, pb.Key, tpl.Key, NormalizeSpeaker(in.PresenterSpeaker))
	applySettings(&v, brief)
	out.SettingBrief = brief
	// The hooks are scored before render and the best one opens the ad when the writer's own pick
	// scores clearly lower; the quality checks below then read the opening as it now is.
	out.HookScores = r.scoreHooks(ctx, v.Hooks, in.Offering, lawFacts(tc, spec)+"\n"+in.Facts, r.lib.Quality.HookMaxChars)
	if in.MusicOnly {
		// No narrator: the opening caption is the hook, so no hook is spoken over it.
		clearNarration(&v, in.Presenter)
	} else if f := applyBestHook(&v, out.HookScores, r.hookCfg.Margin); f != nil {
		out.Findings = append(out.Findings, *f)
	}
	out.Findings = append(out.Findings, QualityFindings(v, r.lib.Quality)...)
	if f := ownerMediaNote(v, in); f != nil {
		out.Findings = append(out.Findings, *f)
	}
	out.Script = &v
	return out, nil
}

// finishVideoScript polishes a parsed video_script reply (runStep): delivery tags cleaned,
// an unknown approach cleared and the speakers made consistent for the playbook.
func (r *Runtime) finishVideoScript(raw json.RawMessage, playbook, approach string, m *MarketSignals) json.RawMessage {
	var v VideoScript
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	if v.Strategy != nil {
		if v.Strategy.Play = knownPlay(m, v.Strategy.Play); *v.Strategy == (Strategy{}) {
			v.Strategy = nil
		}
	}
	r.polishScript(&v, playbook, approach, "")
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return b
}

// polishScript cleans each line's delivery tags and assigns speakers. Two voices are kept only
// on a two-voice playbook (MF_AD_TWO_VOICE_PLAYBOOKS) and when the approach reads well as two
// people; approach is the one the task asked for, else the one the writer named.
func (r *Runtime) polishScript(v *VideoScript, playbook, approach, presenter string) {
	if r.lib == nil {
		return
	}
	if _, ok := r.lib.AdTemplate(v.Approach); !ok {
		v.Approach = ""
	}
	if approach == "" {
		approach = v.Approach
	}
	tpl, known := r.lib.AdTemplate(approach)
	for i := range v.Scenes {
		v.Scenes[i].Voiceover = CleanVoiceTags(v.Scenes[i].Voiceover, r.lib.AllowedVoiceTag)
	}
	AssignSpeakers(v, r.twoVoice[playbook] && (!known || tpl.TwoVoice), presenter)
}

// shapeOf names an ad format's shape for the writer: landscape, square, 4:5 or vertical.
func shapeOf(format string) string {
	switch format {
	case "1920x1080":
		return "landscape (16:9)"
	case "1080x1080":
		return "square"
	case "1080x1350":
		return "4:5 feed"
	}
	return "vertical"
}

// settingRule tells the writer to place every scene from the setting brief (an earlier step).
const settingRule = "\nPlace every scene in the SETTING BRIEF given above: set each scene's setting to the key of the setting it " +
	"happens in (home_base or another key), and write its visual as one action in that place, with the people and props " +
	"the brief names. The presenter, when there is one, is in the setting that fits a presenter, and the actor line " +
	"describes a person who belongs there. Never move a scene to a studio, another town or another country. " +
	"Vary the places: two scenes in a row share a setting only when the presenter carries on talking. When the brief names " +
	"landmarks or street life, the opening or another outdoor scene shows one of them in the background (a tower down the " +
	"street, matatus passing, the lake) so a local viewer knows the town at a glance; interiors stay inside the business's own kind of place. " +
	"A scene about paying (M-Pesa, mobile money, pay by phone) shows the payment itself: the buyer holding a phone with the payment open on its lit " +
	"screen, at the business's counter or at home with the offering, never a commute, bus or matatu. A phone in use is held the right way up " +
	"with its lit screen facing the person using it.\n"

// hookRule asks for hooks a buyer in this place would stop for (marketing laws: attention, relevance).
const hookRule = " Each of the three hooks uses something specific and true from the facts, the setting brief or the brand " +
	"context (the buyer's real moment, a real number, the place, the product doing its job), each for a different reason to " +
	"watch; never a stock opener such as \"Are you tired of\", \"Introducing\" or \"Look no further\". Use only the offers, prices " +
	"and terms in the facts: when a detail is missing (a price, a delivery time, a trial, a payment method), leave it out." +
	" Never write a phone number, web address or QR code in the voiceover, captions or CTA: the end card shows the business's real contacts. " +
	"No urgency or scarcity (spots fill fast, limited places, hurry) unless the facts state a real deadline or limit. " +
	"Visual lines never show writing, forms, signs, logos or QR codes."

// scriptTask tells the writer what this ad can show.
func scriptTask(in VideoScriptRequest) string {
	lang := languageName(in.Language)
	var b strings.Builder
	fmt.Fprintf(&b, "Write a %d-second %s video ad script in %s for: %s.\n", in.Seconds, shapeOf(in.Format), lang, in.Offering)
	if f := strings.TrimSpace(in.Facts); f != "" {
		fmt.Fprintf(&b, "Facts you may use (use no other prices or claims):\n%s\n", trimTo(f, 1500))
	}
	if in.Objective != "" {
		fmt.Fprintf(&b, "Objective: %s.\n", in.Objective)
	}
	b.WriteString(audienceLine(in.Audience))
	b.WriteString("Shots available, and only these: product_clip shows one of the offering's own photos; " +
		"b_roll shows the setting its visual line describes (a picture is made from that line, so describe a real scene with no writing in it); ")
	if in.Footage > 0 {
		fmt.Fprintf(&b, "owner_footage shows one of the owner's %d video clips (asset 1 to %d); ", in.Footage, in.Footage)
	}
	if in.Presenter {
		b.WriteString("presenter is one AI presenter talking to camera: its voiceover is what the presenter says, at most 200 characters per presenter scene. " +
			"Open with a presenter hook and use presenter for at most half of the scenes. The presenter explains and recommends; it never claims to have used the product or had a result itself. ")
		// Only presenter scenes are lip-synced: the presenter anywhere else is a silent face under a
		// voice-over (owner, 2026-11-24).
		b.WriteString("Only presenter scenes show the presenter. Every other visual shows other people at work, hands, the customer, the product or the place, " +
			"never the presenter and never anyone facing the camera or talking. " +
			"Write every voiceover to be spoken aloud: short sentences, one idea per scene, everyday words, no lists and no brochure phrases. Each scene follows from the one before it. ")
		b.WriteString("Give each scene a short visual line describing what is seen (for b_roll, the setting to film; never text on screen). ")
		b.WriteString("end_card is the last scene, with the call to action.\n")
		if d := strings.TrimSpace(in.ActorPrompt); d != "" {
			fmt.Fprintf(&b, "The presenter is this person, as the owner described them: %s. Every presenter visual and the actor line describe this same person.\n", trimTo(d, 300))
		}
	} else {
		// No presenter, but the scenes show real people (owner, 2026-12-04: "no person on screen"
		// fought the setting brief's people and left the ads as objects on tables).
		b.WriteString("end_card is the last scene, with the call to action. There is no presenter: nobody talks to the camera. " +
			"Every b_roll visual shows real local people in action in its setting (the buyer using the offering, hands at work, " +
			"the moment it is for), never an empty room or an object alone on a table.\n")
	}
	if in.Photos > 0 {
		fmt.Fprintf(&b, "The owner gave %d photos: set asset to 1 to %d to choose one per scene.\n", in.Photos, in.Photos)
		if bp := min(max(in.BrandPhotos, 0), in.Photos); bp > 0 {
			fmt.Fprintf(&b, "Photos %d to %d are pictures of the business itself (its place, people or look), not the product: "+
				"use them for b_roll and the opening, and the others for product scenes.\n", in.Photos-bp+1, in.Photos)
		}
	}
	b.WriteString(actorNameRule(in.ActorNameStyle, in.ActorNames))
	if p := strings.TrimRight(strings.TrimSpace(in.People), ". "); p != "" {
		// Pictures and clips are drawn from these visuals: a person written without a look is drawn
		// as the model's default, which was white people for a Kenyan brand (owner, 2026-12-05).
		fmt.Fprintf(&b, "The brand's market is %s people: every person in a visual or the actor is %s "+
			"(for example \"a %s cashier\"), never another background unless the owner asked for it.\n", p, p, p)
	}
	if in.MusicOnly {
		b.WriteString(musicOnlyTask(in.Seconds, in.Presenter))
	} else {
		fmt.Fprintf(&b, "The voiceover of each scene is what the narrator says during it. Keep all the voiceover together under %d characters "+
			"so the ad fits %d seconds. Each caption is at most 5 words: the scene's one idea, shown small near the bottom of the screen, "+
			"never a repeat of the voiceover.", in.Seconds*14, in.Seconds)
		// The opening (owner 2026-11-30, J7): the first second and a half shows the brand's name and the
		// first caption as the ad's theme, so the first scene must say at once what the ad is about.
		b.WriteString(" The first scene is the hook: its first sentence, about two seconds spoken, says what the ad is about in the buyer's terms, " +
			"and the brand or product is named naturally in the first or second sentence (the opening screen also shows the brand's name small). " +
			"The first scene's caption is the ad's theme in at most 5 words, such as the result or the offer, never the brand's name alone.")
	}
	b.WriteString(hookRule)
	b.WriteString(" Set mood to a few words on how the background music should feel. Give a scene an sfx cue " +
		"(at most 60 characters, a plain sound such as \"soft whoosh\") only where a sound lifts that moment; most scenes have none. " +
		"The first scene may open on one short brand sting (a soft whoosh, a riser or a single chime) under the hook, never over the first words.")
	return b.String()
}

// approachTask adds the chosen ad template, the delivery tags, the real reviews the script may
// quote and, for a two-voice UGC ad, how to give each line to a speaker.
func approachTask(lib *library.Library, tpl library.AdTemplate, reviews []string, twoVoice bool) string {
	if lib == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n")
	b.WriteString(lib.AdTemplateBrief(tpl))
	b.WriteString(lib.VoiceTagsText())
	if list := cleanReviews(reviews); len(list) > 0 {
		b.WriteString("Real customer reviews you may quote word for word, with the attribution given (never reword them into a stronger claim). " +
			"Mention stars only for a review marked \"rated N/5\", with that number; a review with no star rating given never gets stars:\n")
		for _, r := range list {
			b.WriteString("- ")
			b.WriteString(r)
			b.WriteString("\n")
		}
	}
	if twoVoice {
		b.WriteString("Two voices may read this ad, a man and a woman taking turns, when a back-and-forth helps it " +
			"(a question and its answer, a myth and the fact, one showing the other). Set each spoken scene's speaker to " +
			"\"male\" or \"female\" by who would naturally say that line, and alternate turns. Every presenter scene uses the on-screen " +
			"presenter's speaker. If one voice suits this ad better, leave every speaker empty.\n")
	} else {
		b.WriteString("One voice reads this whole ad: leave every speaker empty.\n")
	}
	return b.String()
}

// fitTemplate makes a script renderable as a template ad: a presenter scene
// becomes narration over a photo, and an asset beyond what the owner gave is
// left for the renderer to pick in order.
func fitTemplate(v *VideoScript, photos, footage int, presenter bool) {
	for i := range v.Scenes {
		s := &v.Scenes[i]
		if presenter && s.Shot == "presenter" {
			continue
		}
		if !templateShots[s.Shot] || (s.Shot == "owner_footage" && footage == 0) {
			s.Shot = "b_roll"
		}
		limit := photos
		if s.Shot == "owner_footage" {
			limit = footage
		}
		if s.Asset > limit {
			s.Asset = 0
		}
	}
	if photos == 0 {
		// Footage only: every scene but a presenter's shows a clip.
		for i := range v.Scenes {
			if !(presenter && v.Scenes[i].Shot == "presenter") {
				v.Scenes[i].Shot = "owner_footage"
			}
		}
	}
}
