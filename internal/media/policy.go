package media

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

// The routing policy (owner, 2026-11-20). Two rules, both platform config (ProviderSetting
// platform / media / routing), with the code defaults below only as the fallback:
//
//  1. Each scenario starts on the route the paid bake-offs proved the best quality for its cost
//     (.claude/plans/marketflow-ugc-bakeoff-and-sprints-2026-11-03.md and
//     marketflow-media-provider-review-2026-11-11.md). The router's score still orders the rest,
//     and a route without a key, with a low balance or an open breaker is passed over.
//  2. The platform owner's tenant (the exempt tenant) gets premium routes for every feature. A
//     video ad falls back to standard scene by scene only when its all-premium quote is over the
//     budget, or when no premium route can take a scene (provider offline, unpaid or low).
//
// Voice is not routed here: ElevenLabs stays the voice default (voice.go).

// Scenarios a preference names.
const (
	ScenarioPresenter = "presenter" // presenter scenes of a video ad
	ScenarioAdClip    = "ad_clip"   // product and b-roll clips of a video ad
	ScenarioMotion    = "motion"    // motion posters
	ScenarioStill     = "still"     // storyboard stills and the actor
	ScenarioPoster    = "poster"    // poster scenes
)

// RoutePolicy is the routing policy in force.
type RoutePolicy struct {
	// Prefer maps "scenario/tier" to the routes tried first, in order.
	Prefer map[string][]string `json:"prefer"`
	// PremiumForExempt gives the exempt tenant premium routes by default.
	PremiumForExempt bool `json:"premium_for_exempt"`
	// PremiumBudgetUSD is the most an exempt tenant's video ad may cost at provider prices before
	// its dearest scenes fall back to standard; never above MaxVideoUSD (0 reads as MaxVideoUSD).
	PremiumBudgetUSD float64 `json:"premium_budget_usd"`
	// MaxVideoUSD is the ceiling on one video ad's provider cost for every tenant and tier
	// (setting "max_video_budget_usd"; owner 2026-11-20: configurable, USD 2 by default).
	MaxVideoUSD float64 `json:"max_video_budget_usd"`
	// MaxRaisedBudgetUSD is the most one video may cost once the business owner raises its budget,
	// and the hard bound on every tenant video (setting "max_raised_budget_usd", up to
	// MaxRaisedBudgetLimitUSD, never under MaxVideoUSD; owner 2026-12-24: the owner confirms a raise
	// for one video, up to a platform maximum set here).
	MaxRaisedBudgetUSD float64 `json:"max_raised_budget_usd"`
	// ReviewRedoShare caps what the self-review may spend remaking clips, as a share of the ad's
	// planned provider cost (setting "review_redo_share", 0 to 2, default 0.5; 0 turns clip redos
	// off). Every redo is still costed into the charge; this bounds the surprise (2026-12-07:
	// 749a0f79's review redid four clips for USD 1.75 on a USD 2.95 plan).
	ReviewRedoShare float64 `json:"review_redo_share"`
	// StillTimeoutSeconds is how long one storyboard still may take on a route, queue included,
	// before the next route is tried (setting "still_timeout_seconds", 30 to 600; owner 2026-11-24:
	// fal queues ran past 60 s and failed whole storyboards).
	StillTimeoutSeconds int `json:"still_timeout_seconds"`
	// IdentityRoutes are the routes that may draw an actor from a consented person's picture, in
	// order (setting "identity_routes", a JSON list; [] turns brand faces' route off; faces.go).
	IdentityRoutes []string `json:"identity_routes"`
	// TextRoutes are the routes that render a few words well enough for a local cue (setting
	// "text_routes", a JSON list; [] draws no cues; cues.go).
	TextRoutes []string `json:"text_routes"`
	// EditRoutes are the routes that place the owner's real product, from its photo, into a
	// product scene's still, in order (setting "edit_routes", a JSON list; [] shows the photo as
	// it is; owner_media.go). They were read from TextRoutes until 2026-12-05, whose only default
	// is premium, so every standard-tier product scene fell back to the bare photo.
	EditRoutes []string `json:"edit_routes"`
}

// DefaultStillTimeoutSeconds is only the fallback while the platform sets none.
const DefaultStillTimeoutSeconds = 180

// DefaultMaxVideoBudgetUSD is only the fallback when the platform has not set
// max_video_budget_usd (owner 2026-11-20); change the setting, not this.
const DefaultMaxVideoBudgetUSD = 2.0

// DefaultMaxRaisedBudgetUSD is only the fallback when the platform has not set
// max_raised_budget_usd; MaxRaisedBudgetLimitUSD is the most the setting may be. marketflow-api
// refuses a video budget above the limit, so the two stay in step.
const (
	DefaultMaxRaisedBudgetUSD = 25.0
	MaxRaisedBudgetLimitUSD   = 100.0
)

// DefaultRoutePolicy is the bake-off evidence as code defaults:
//   - presenter: VEED Fabric; premium Seedance 2.5 at 720p (2026-11-03 tier map);
//   - ad clips: fal Hailuo 2.3 Fast (owner's pick, USD 0.19 per 6 s), then MiniMax H3 Max Turbo;
//     premium Kling 3.0 std, the premium presenter's b-roll in the 2026-11-03 tier map, then H3;
//   - motion posters: Hailuo 2.3 Fast, then H3 Max Turbo; premium Seedance 2.5 Flash on fal, then
//     Seedance 2.0 (2026-12-11 side by side), then H3;
//   - storyboard stills: Soul v2 (USD 0.003); premium Seedream;
//   - posters: Seedream with our compositor; premium Nano Banana Pro.
//
// The route key fal/seedream-v5-lite is kept from its first model: it now draws from words with
// v5.5 and edits photos with v5 lite (DefaultImageEndpoints).
func DefaultRoutePolicy() RoutePolicy {
	return RoutePolicy{
		Prefer: map[string][]string{
			ScenarioPresenter + "/" + TierStandard: {"fal/veed-fabric"}, // Boreal is gone from fal (404, 2026-12-05)
			ScenarioPresenter + "/" + TierPremium:  {"higgsfield/seedance-2.5-720p"},
			ScenarioAdClip + "/" + TierStandard:    {"fal/hailuo-2.3-fast", "fal/minimax-h3-max-turbo"},
			ScenarioAdClip + "/" + TierPremium:     {"higgsfield/kling-v3-std", "fal/minimax-h3"},
			ScenarioMotion + "/" + TierStandard:    {"fal/hailuo-2.3-fast", "fal/minimax-h3-max-turbo"},
			ScenarioMotion + "/" + TierPremium:     {"fal/seedance-2.5-flash", "higgsfield/seedance-2.0", "fal/minimax-h3"},
			ScenarioStill + "/" + TierStandard:     {"higgsfield/soul-v2"},
			ScenarioStill + "/" + TierPremium:      {"fal/seedream-v5-lite"},
			ScenarioPoster + "/" + TierStandard:    {"fal/seedream-v5-lite"},
			ScenarioPoster + "/" + TierPremium:     {"fal/nano-banana-pro"},
		},
		PremiumForExempt:    true,
		PremiumBudgetUSD:    DefaultMaxVideoBudgetUSD,
		MaxVideoUSD:         DefaultMaxVideoBudgetUSD,
		MaxRaisedBudgetUSD:  DefaultMaxRaisedBudgetUSD,
		StillTimeoutSeconds: DefaultStillTimeoutSeconds,
		ReviewRedoShare:     DefaultReviewRedoShare,
		// fal's page for this edit route says it keeps "resemblance and consistency for up to 5
		// people across edits" (read 2026-11-25).
		IdentityRoutes: []string{"fal/nano-banana-pro"},
		// The same page names "enhanced text rendering"; the pages of the cheaper still routes claim
		// none, so they are not on the list until a test shows otherwise.
		TextRoutes: []string{"fal/nano-banana-pro"},
		EditRoutes: []string{"fal/seedream-v5-lite", "fal/nano-banana-pro"},
	}
}

// DefaultReviewRedoShare lets the self-review spend up to half the planned cost on clip redos.
const DefaultReviewRedoShare = 0.5

// PolicySource returns the policy in force; nil means the defaults.
type PolicySource func(ctx context.Context) RoutePolicy

// policyOf reads a source, falling back to the defaults.
func policyOf(ctx context.Context, src PolicySource) RoutePolicy {
	if src == nil {
		return DefaultRoutePolicy()
	}
	return src(ctx)
}

// PolicyFromSettings reads the platform's routing settings (ProviderSetting platform / media /
// routing): "prefer" is JSON {"scenario/tier": ["route", ...]} and replaces the defaults it names,
// "premium_for_exempt" is true or false, "premium_budget_usd", "max_video_budget_usd" and
// "max_raised_budget_usd" numbers. Anything unreadable keeps the default.
func PolicyFromSettings(s map[string]string) RoutePolicy {
	p := DefaultRoutePolicy()
	if raw := strings.TrimSpace(s["prefer"]); raw != "" {
		var m map[string][]string
		if json.Unmarshal([]byte(raw), &m) == nil {
			for k, v := range m {
				p.Prefer[k] = v
			}
		}
	}
	if v, err := strconv.ParseBool(strings.TrimSpace(s["premium_for_exempt"])); err == nil {
		p.PremiumForExempt = v
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(s["premium_budget_usd"]), 64); err == nil && v > 0 {
		p.PremiumBudgetUSD = v
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(s["max_video_budget_usd"]), 64); err == nil && v > 0 {
		p.MaxVideoUSD = v
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(s["max_raised_budget_usd"]), 64); err == nil && v > 0 && v <= MaxRaisedBudgetLimitUSD {
		p.MaxRaisedBudgetUSD = v
	}
	if p.MaxRaisedBudgetUSD < p.MaxVideoUSD {
		p.MaxRaisedBudgetUSD = min(p.MaxVideoUSD, MaxRaisedBudgetLimitUSD)
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(s["review_redo_share"]), 64); err == nil && v >= 0 && v <= 2 {
		p.ReviewRedoShare = v
	}
	if v, err := strconv.Atoi(strings.TrimSpace(s["still_timeout_seconds"])); err == nil && v >= 30 && v <= 600 {
		p.StillTimeoutSeconds = v
	}
	routeList(s["identity_routes"], &p.IdentityRoutes)
	routeList(s["text_routes"], &p.TextRoutes)
	routeList(s["edit_routes"], &p.EditRoutes)
	if p.PremiumBudgetUSD <= 0 || p.PremiumBudgetUSD > p.MaxVideoUSD {
		p.PremiumBudgetUSD = p.MaxVideoUSD
	}
	return p
}

// routeList reads a JSON list of route keys over dst; an empty list is kept, an unset or unreadable
// value keeps the default.
func routeList(raw string, dst *[]string) {
	var list []string
	if raw = strings.TrimSpace(raw); raw != "" && json.Unmarshal([]byte(raw), &list) == nil && list != nil {
		*dst = list
	}
}

// preferredKeys is the routes a scenario and tier try first.
func preferredKeys(ctx context.Context, src PolicySource, scenario, tier string) []string {
	if tier == "" {
		tier = TierStandard
	}
	return policyOf(ctx, src).Prefer[scenario+"/"+tier]
}

// routingPolicy is the policy source every pipeline reads; app wiring sets it once at start.
var routingPolicy PolicySource

// SetPolicySource sets the platform's routing policy source (nil: the defaults).
func SetPolicySource(src PolicySource) { routingPolicy = src }

// Policy is the routing policy in force now.
func Policy(ctx context.Context) RoutePolicy { return policyOf(ctx, routingPolicy) }

// prefer is the preferred routes of a scenario and tier under the policy in force.
func prefer(ctx context.Context, scenario, tier string) []string {
	return preferredKeys(ctx, routingPolicy, scenario, tier)
}
