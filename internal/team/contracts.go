package team

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/plain"
)

// Output contracts are the result shapes specialists return. Structured ones are
// JSON validated here; "answer" is plain markdown text.

// AdVariant is one ad copy variant.
type AdVariant struct {
	ID          string `json:"id"`
	Format      string `json:"format,omitempty"`
	Angle       string `json:"angle"`
	Hook        string `json:"hook"`
	Headline    string `json:"headline"`
	PrimaryText string `json:"primary_text"`
	CTA         string `json:"cta"`
	Hypothesis  string `json:"hypothesis"`
	Source      string `json:"source,omitempty"`
}

// AdCopyBatch is the ad_copy_batch contract.
type AdCopyBatch struct {
	Variants []AdVariant `json:"variants"`
}

// Scene is one video scene.
type Scene struct {
	ID        string  `json:"id"`
	DurationS float64 `json:"duration_s"`
	Shot      string  `json:"shot"` // presenter | product_clip | owner_footage | end_card | b_roll
	// Asset is the 1-based owner photo (product_clip, b_roll, end_card) or clip
	// (owner_footage) the scene shows; 0 lets the renderer pick in order.
	Asset     int    `json:"asset,omitempty"`
	Visual    string `json:"visual"`
	Voiceover string `json:"voiceover"`
	Caption   string `json:"caption"`
	// SFX is an optional short sound cue for the scene ("soft whoosh"), used only where it
	// helps; plans with sound effects render it (media audio ladder).
	SFX string `json:"sfx,omitempty"`
	// Setting is where the scene happens, from the setting brief (place, neighbourhood, vibe,
	// people, props): the still, the clip and the actor are drawn in it (setting_brief.go).
	Setting string `json:"setting,omitempty"`
	// Speaker is who reads the line in a two-voice UGC ad: "male" or "female", chosen by the
	// writer per line (speakers.go). Empty everywhere is a one-voice ad.
	Speaker string `json:"speaker,omitempty"`
	// Move is the camera move of a scene animated from the owner's photo (product_clip,
	// product_scene): "slow orbit", "push-in to the label" (owner_media.go).
	Move string `json:"move,omitempty"`
	// StartS is where an owner_footage scene starts inside its clip, in seconds, chosen from the
	// clip's known moments (FootageInfo); 0 lets the renderer pick the moment.
	StartS float64 `json:"start_s,omitempty"`
}

// FootageInfo is what is known of one owner clip (marketflow-api footage_info.go): Index is the
// 1-based clip number a scene's asset uses, Scenes the moments inside it with their time ranges.
type FootageInfo struct {
	Index       int            `json:"index"`
	Name        string         `json:"name,omitempty"`
	Description string         `json:"description,omitempty"`
	Seconds     float64        `json:"seconds,omitempty"`
	HasVoice    bool           `json:"has_voice,omitempty"`
	Scenes      []FootageScene `json:"scenes,omitempty"`
}

// FootageScene is one moment inside a clip.
type FootageScene struct {
	StartS float64  `json:"start_s"`
	EndS   float64  `json:"end_s"`
	Label  string   `json:"label"`
	Tags   []string `json:"tags,omitempty"`
	Says   string   `json:"says,omitempty"`
}

// maxSFX caps a sound cue; a longer one is dropped rather than failing the script.
const maxSFX = 60

// Script field caps; a longer approach key or actor line is model drift and is cleared.
const (
	maxApproach = 40
	maxActor    = 300
)

// Strategy records how a script used the market (Find, Flip, Fix): the winning pattern it follows,
// what it changed for this audience, the complaint it answers, and a hypothesis a test can prove
// wrong. All optional; empty when the tenant has no market signals yet.
type Strategy struct {
	Pattern    string `json:"pattern,omitempty"`
	Flip       string `json:"flip,omitempty"`
	Fix        string `json:"fix,omitempty"`
	Hypothesis string `json:"hypothesis,omitempty"`
	// Play is the id of the play the script follows (MarketSignals.Plays), "" for none.
	Play string `json:"play,omitempty"`
}

// VideoScript is the video_script contract.
type VideoScript struct {
	Format   string    `json:"format"`
	Hooks    []string  `json:"hooks"`
	Scenes   []Scene   `json:"scenes"`
	CTA      string    `json:"cta"`
	Strategy *Strategy `json:"strategy,omitempty"`
	// Mood is an optional few words on the music's feel ("warm, hopeful, builds to the offer").
	Mood string `json:"mood,omitempty"`
	// Approach is the ad template the script follows (library ad_templates.yaml).
	Approach string `json:"approach,omitempty"`
	// Actor describes the on-screen presenter in one line, for the storyboard's actor still
	// when the owner gave no description.
	Actor string `json:"actor,omitempty"`
}

// PosterBrief is the poster_brief contract.
type PosterBrief struct {
	Headline    string   `json:"headline"`
	Subline     string   `json:"subline"`
	CTA         string   `json:"cta"`
	Layout      string   `json:"layout"`
	// Points are the event, list or benefit rows (at most 5); AccentWord is one headline word drawn in
	// the brand colour (media/poster_layout.go).
	Points     []string `json:"points,omitempty"`
	AccentWord string   `json:"accent_word,omitempty"`
	ImagePrompt string   `json:"image_prompt"`
	Sizes       []string `json:"sizes"`
}

// SocialPost is one post.
type SocialPost struct {
	Platform string `json:"platform"`
	Hook     string `json:"hook"`
	Text     string `json:"text"`
	Visual   string `json:"visual"`
}

// SocialPosts is the social_posts contract.
type SocialPosts struct {
	Posts []SocialPost `json:"posts"`
}

// CalendarItem is one content calendar slot.
type CalendarItem struct {
	Day         string `json:"day"`
	Platform    string `json:"platform"`
	Pillar      string `json:"pillar"`
	Format      string `json:"format"`
	Hook        string `json:"hook"`
	CTA         string `json:"cta"`
	AdCandidate bool   `json:"ad_candidate"`
	// Offering names the catalogue item a promotional slot is about (Sprint 20 #84): an approved
	// calendar hands its ad candidates to an ad autopilot by this name. Empty for other slots.
	Offering string `json:"offering,omitempty"`
}

// ContentCalendar is the content_calendar contract.
type ContentCalendar struct {
	Pillars []string       `json:"pillars"`
	Items   []CalendarItem `json:"items"`
}

// BrandContext is the brand_context contract (stored by marketflow-api in
// Tenant.metadata.marketing_context).
type BrandContext struct {
	Positioning   string   `json:"positioning"`
	Audience      []string `json:"audience"`
	Offers        []string `json:"offers"`
	Proof         []string `json:"proof"`
	Voice         string   `json:"voice"`
	VoiceExamples []string `json:"voice_examples"`
	BannedClaims  []string `json:"banned_claims"`
	Learnings     []string `json:"learnings"`
}

// Finding is one review finding.
type Finding struct {
	Quote    string `json:"quote"`
	Issue    string `json:"issue"`
	Severity string `json:"severity"` // high | review | low
	Fix      string `json:"fix"`
}

// ReviewFindings is the review_findings contract.
type ReviewFindings struct {
	Findings []Finding `json:"findings"`
	Verdict  string    `json:"verdict"`
}

// contractShapes are the JSON shapes shown to the model.
var contractShapes = map[string]string{
	"ad_copy_batch":    `{"variants":[{"id":"v1","format":"","angle":"","hook":"","headline":"","primary_text":"","cta":"","hypothesis":"","source":""}]}`,
	"video_script":     `{"format":"","approach":"","hooks":["","",""],"scenes":[{"id":"s1","duration_s":3,"shot":"presenter|product_clip|product_scene|owner_footage|end_card|b_roll","asset":1,"move":"","visual":"","setting":"","voiceover":"","caption":"","sfx":"","speaker":"male|female|"}],"cta":"","mood":"","actor":"","strategy":{"pattern":"","flip":"","fix":"","hypothesis":"","play":""}}`,
	"poster_brief":     `{"headline":"","subline":"","cta":"","layout":"","points":[],"accent_word":"","image_prompt":"","sizes":["1080x1080","1080x1350","1080x1920"]}`,
	"social_posts":     `{"posts":[{"platform":"","hook":"","text":"","visual":""}]}`,
	"content_calendar": `{"pillars":[""],"items":[{"day":"","platform":"","pillar":"","format":"","hook":"","cta":"","ad_candidate":false,"offering":""}]}`,
	"brand_context":    `{"positioning":"","audience":[""],"offers":[""],"proof":[""],"voice":"","voice_examples":[""],"banned_claims":[""],"learnings":[]}`,
	"setting_brief":    `{"home_base":{"place":"","neighbourhood":"","vibe":"","people":"","props":""},"look":"","settings":[{"key":"","place":"","neighbourhood":"","vibe":"","people":"","props":"","fits":"presenter|product|b_roll|end_card"}]}`,
	"review_findings":  `{"findings":[{"quote":"","issue":"","severity":"high|review|low","fix":""}],"verdict":""}`,
}

// structured reports whether a contract is JSON.
func structured(contract string) bool {
	_, ok := contractShapes[contract]
	return ok
}

// Reply token limits. A video script (hooks, up to a dozen scenes with visual, setting, words
// and caption, plus the strategy) is the longest answer; thinking models spend part of the limit
// before they answer, so 3500 cut scripts off mid-JSON (2026-12-03).
const (
	defaultReplyTokens = 3500
	maxReplyTokens     = 12000
)

var contractReplyTokens = map[string]int{"video_script": 7000, "content_calendar": 6000, "ad_copy_batch": 5000}

// replyTokens is the first reply limit for a contract.
func replyTokens(contract string) int {
	if n, ok := contractReplyTokens[contract]; ok {
		return n
	}
	return defaultReplyTokens
}

// cutOff reports a reply that stopped at the token limit: the provider says so, or the JSON
// simply ends early.
func cutOff(finish string, err error) bool {
	f := strings.ToLower(finish)
	if f == "length" || f == "max_tokens" {
		return true
	}
	return err != nil && strings.Contains(err.Error(), "unexpected end of JSON input")
}

// maxField caps any single text field; longer values are model drift.
const maxField = 2200

// parseContract decodes and validates a specialist reply against its contract
// and returns the canonical JSON. n caps list sizes where the plan sets them.
func parseContract(contract, reply string, n int) (json.RawMessage, error) {
	body := extractJSON(reply)
	// A review quotes the text it found a fault in, word for word.
	if contract != "review_findings" {
		body = plain.JSON(body)
	}
	switch contract {
	case "ad_copy_batch":
		var v AdCopyBatch
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			return nil, fmt.Errorf("ad_copy_batch: %w", err)
		}
		out := v.Variants[:0]
		for i, a := range v.Variants {
			if strings.TrimSpace(a.Headline) == "" && strings.TrimSpace(a.PrimaryText) == "" {
				continue
			}
			// Every variant is a test (ad-creative playbook): one without a hypothesis that could
			// lose is dropped, the same as one without copy.
			if strings.TrimSpace(a.Hypothesis) == "" {
				continue
			}
			if tooLong(a.Hook, a.Headline, a.PrimaryText, a.CTA, a.Hypothesis) {
				return nil, fmt.Errorf("ad_copy_batch: variant %d has an oversized field", i+1)
			}
			if a.ID == "" {
				a.ID = fmt.Sprintf("v%d", len(out)+1)
			}
			out = append(out, a)
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("ad_copy_batch: no usable variants")
		}
		if n > 0 && len(out) > n {
			out = out[:n]
		}
		v.Variants = out
		return json.Marshal(v)
	case "video_script":
		var v VideoScript
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			return nil, fmt.Errorf("video_script: %w", err)
		}
		if len(v.Scenes) == 0 || len(v.Scenes) > 12 {
			return nil, fmt.Errorf("video_script: %d scenes", len(v.Scenes))
		}
		total := 0.0
		for i, s := range v.Scenes {
			if s.DurationS <= 0 || s.DurationS > 20 || s.Asset < 0 || tooLong(s.Visual, s.Voiceover, s.Caption) {
				return nil, fmt.Errorf("video_script: scene %d is invalid", i+1)
			}
			if s.ID == "" {
				v.Scenes[i].ID = fmt.Sprintf("s%d", i+1)
			}
			if cue := strings.TrimSpace(s.SFX); len(cue) > maxSFX {
				v.Scenes[i].SFX = ""
			} else {
				v.Scenes[i].SFX = cue
			}
			v.Scenes[i].Speaker = NormalizeSpeaker(s.Speaker)
			if set := strings.TrimSpace(s.Setting); len(set) > maxSetting {
				v.Scenes[i].Setting = ""
			} else {
				v.Scenes[i].Setting = set
			}
			total += s.DurationS
		}
		if total > 90 {
			return nil, fmt.Errorf("video_script: %.0f s is too long", total)
		}
		if v.Mood = strings.TrimSpace(v.Mood); len(v.Mood) > 120 {
			v.Mood = ""
		}
		if v.Approach = strings.ToLower(strings.TrimSpace(v.Approach)); len(v.Approach) > maxApproach {
			v.Approach = ""
		}
		if v.Actor = strings.TrimSpace(v.Actor); len(v.Actor) > maxActor {
			v.Actor = ""
		}
		if st := v.Strategy; st != nil {
			if tooLong(st.Pattern, st.Flip, st.Fix, st.Hypothesis, st.Play) {
				return nil, fmt.Errorf("video_script: oversized strategy")
			}
			if *st == (Strategy{}) {
				v.Strategy = nil
			}
		}
		return json.Marshal(v)
	case "poster_brief":
		var v PosterBrief
		if err := json.Unmarshal([]byte(body), &v); err != nil || v.Headline == "" {
			return nil, fmt.Errorf("poster_brief: invalid")
		}
		if tooLong(append([]string{v.Headline, v.Subline, v.CTA, v.ImagePrompt, v.Layout, v.AccentWord}, v.Points...)...) {
			return nil, fmt.Errorf("poster_brief: oversized field")
		}
		if len(v.Points) > 5 {
			v.Points = v.Points[:5]
		}
		return json.Marshal(v)
	case "social_posts":
		var v SocialPosts
		if err := json.Unmarshal([]byte(body), &v); err != nil || len(v.Posts) == 0 {
			return nil, fmt.Errorf("social_posts: invalid")
		}
		return json.Marshal(v)
	case "content_calendar":
		var v ContentCalendar
		if err := json.Unmarshal([]byte(body), &v); err != nil || len(v.Items) == 0 || len(v.Items) > 62 {
			return nil, fmt.Errorf("content_calendar: invalid")
		}
		return json.Marshal(v)
	case "brand_context":
		var v BrandContext
		if err := json.Unmarshal([]byte(body), &v); err != nil || v.Positioning == "" {
			return nil, fmt.Errorf("brand_context: invalid")
		}
		return json.Marshal(v)
	case "setting_brief":
		var v SettingBrief
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			return nil, fmt.Errorf("setting_brief: %w", err)
		}
		if err := v.clean(); err != nil {
			return nil, err
		}
		return json.Marshal(v)
	case "review_findings":
		var v ReviewFindings
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			return nil, fmt.Errorf("review_findings: %w", err)
		}
		return json.Marshal(v)
	}
	return nil, fmt.Errorf("unknown contract %q", contract)
}

func tooLong(fields ...string) bool {
	for _, f := range fields {
		if len(f) > maxField {
			return true
		}
	}
	return false
}

func extractJSON(s string) string {
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return s
	}
	return s[start : end+1]
}
