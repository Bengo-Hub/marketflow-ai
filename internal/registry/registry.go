// Package registry is the read side of the platform model and output registry
// and the credit cost engine. It prices every generated output in AI credits
// from its provider cost, so prices are computed, never hard-coded in callers:
//
//	credits = ceil(cost_usd * fx * (1 + fx_buffer) * (1 + retry_overhead) / credit_cost_basis_kes)
//
// The defaults reproduce the Ads Autopilot plan's price table (section 4.4.1).
// The platform owner overrides any value through the platform ProviderSetting
// ai_registry/outputs (key "registry", JSON merged over the defaults). Sprint 15
// adds the provider adapters to this same registry.
package registry

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

// Output is one priced thing the OS can produce.
type Output struct {
	Key     string  `json:"key"`
	Name    string  `json:"name"`
	Kind    string  `json:"kind"`     // text | media | fee
	CostUSD float64 `json:"cost_usd"` // provider cost per unit, upper estimate
	// Credits fixes the price instead of computing it (chat turn, launch fee).
	Credits int `json:"credits,omitempty"`
	// Feature is the plan feature that unlocks the output ("" for everyone).
	Feature string `json:"feature,omitempty"`
	// NeedsStoryboard adds the storyboard output before rendering.
	NeedsStoryboard bool `json:"needs_storyboard,omitempty"`
}

// Bundle is a purchasable AI credit pack.
type Bundle struct {
	Code     string  `json:"code"`
	Units    int     `json:"units"`
	PriceKES float64 `json:"price_kes"`
}

// Settings are the cost-engine inputs. FXRate here is only the fallback: the live KES per USD
// comes from treasury-api (internal/fxrate), the platform's one source of exchange rates.
type Settings struct {
	FXRate          float64 `json:"fx_rate"`            // KES per USD
	FXBuffer        float64 `json:"fx_buffer"`          // 0.05 = 5%
	RetryOverhead   float64 `json:"retry_overhead"`     // 0.15 = 15%
	CreditCostBasis float64 `json:"credit_cost_basis"`  // KES of real cost per credit
	FixedSurcharge  int     `json:"fixed_surcharge"`    // amortised vendor plans, credits per render
	ReserveCredits  int     `json:"reserve_credits"`    // kept back for chat turns and revisions
	NoPlanLaunchFee int     `json:"no_plan_launch_fee"` // credits per paid launch for clients without a plan
	MaxShortlist    int     `json:"max_shortlist"`
	MaxVariants     int     `json:"max_variants"`
	// MarginFloor is the lowest acceptable margin on AI credits (0.30 = 30%). The platform
	// cost report in marketflow-api flags any tenant or month whose margin falls below it.
	MarginFloor float64 `json:"margin_floor"`
	// CostFloor makes every paid path charge at least its real provider cost once the work is
	// made (Overrun): a storyboard drawn on the fallback route, a team turn on a premium model or
	// a render whose review redid a clip never costs the platform more than it charged (owner,
	// 2026-12-05). On by default; the platform owner can switch it off in the registry override.
	CostFloor bool `json:"cost_floor"`
	// MinDailyTestKES is the minimum daily spend per live ad for a platform to
	// learn, by platform. It bounds how many ads a budget can test.
	MinDailyTestKES map[string]float64 `json:"min_daily_test_kes"`
}

// Registry is the merged registry.
type Registry struct {
	Settings Settings          `json:"settings"`
	Outputs  map[string]Output `json:"outputs"`
	Bundles  []Bundle          `json:"bundles"`
}

// Output keys used by the OS.
const (
	ChatTurn      = "chat_turn"
	CopyBatch     = "copy_batch"
	Script        = "script"
	Storyboard    = "storyboard"
	Poster        = "poster"
	PosterPremium = "poster_premium"
	TemplateVideo = "template_video_30s"
	// Motion poster: a poster's clean scene animated, its exact words laid over
	// it. Priced per 5 s clip; other lengths scale (see CreditsFor).
	MotionPoster        = "motion_poster_5s"
	MotionPosterPremium = "motion_poster_premium_5s"
	Presenter           = "presenter_30s"
	PresenterPremium    = "presenter_premium_30s"
	CinematicLite       = "cinematic_lite_20s"
	CinematicFast       = "cinematic_fast_20s"
	CinematicStandard   = "cinematic_standard_20s"
	LaunchFee           = "launch_fee"
	AgentRun            = "agent_run"
	ComplaintReport     = "complaint_report"
	// DocumentRead is one statement photo or scanned PDF read for treasury (documents/extract).
	DocumentRead = "document_read"
	// Ticketing's Vera AI outputs, charged by ticketing-api through the credits forecast and spend
	// routes (ticketing Sprint 13). Text outputs, priced like the copy batch and script.
	TicketingClassify      = "ticketing_classify"
	TicketingAutoClassify  = "ticketing_auto_classify"
	TicketingSummary       = "ticketing_summary"
	TicketingReply         = "ticketing_reply"
	TicketingKBSuggestions = "ticketing_kb_suggestions"
	TicketingKBDraft       = "ticketing_kb_draft"
)

// Defaults returns the registry: the Ads Autopilot plan's outputs priced on the
// 2026-11-03 tier map. Bundle prices are the live subscriptions-api prices
// (100 credits for KES 1,000, 500 for KES 4,000).
func Defaults() Registry {
	return Registry{
		Settings: Settings{
			FXRate: 129, FXBuffer: 0.05, RetryOverhead: 0.15, CreditCostBasis: 5,
			FixedSurcharge: 0, ReserveCredits: 5, NoPlanLaunchFee: 10,
			MaxShortlist: 5, MaxVariants: 20,
			MarginFloor: 0.30,
			CostFloor:   true,
			MinDailyTestKES: map[string]float64{
				"facebook": 300, "instagram": 300, "whatsapp": 300,
				"tiktok": 2600, // TikTok's ad group minimum is about USD 20 a day
				"google": 300, "youtube": 300,
			},
		},
		Outputs: map[string]Output{
			ChatTurn:  {Key: ChatTurn, Name: "Conversation turn", Kind: "fee", Credits: 1},
			// An automatic custom-agent run and a fresh complaint report are priced like a turn;
			// they used to carry their own constants in the handlers.
			AgentRun:        {Key: AgentRun, Name: "Automatic agent run", Kind: "fee", Credits: 1},
			ComplaintReport: {Key: ComplaintReport, Name: "Complaint report", Kind: "fee", Credits: 1},
			// The least a document costs; a long one is topped up to its real model cost.
			DocumentRead: {Key: DocumentRead, Name: "Statement or receipt reading", Kind: "fee", Credits: 1},
			CopyBatch: {Key: CopyBatch, Name: "Copy batch (text variants)", Kind: "text", Credits: 1},
			Script:    {Key: Script, Name: "Script and 3 hooks", Kind: "text", Credits: 1},
			// Tier map of 2026-11-03 (marketflow/docs/integrations/ugc-provider-bakeoff.md). The
			// lowest tier of each output runs on the least costly routes; higher tiers buy quality
			// and features. Higgsfield bills per generation, measured through /models/usage and
			// /estimate; fal prices are its published docs prices. Every figure is an upper bound.
			// Storyboard: six Soul v2 frames at USD 0.004 each, with room for one retry.
			Storyboard: {Key: Storyboard, Name: "Storyboard (6 keyframes)", Kind: "media", CostUSD: 0.03},
			// Poster: fal Seedream v5 lite (USD 0.035), then Soul v2 (USD 0.004), plus our compositor.
			Poster: {Key: Poster, Name: "Poster or static image ad", Kind: "media", CostUSD: 0.05, Feature: "ai_static_ads"},
			// Premium poster: Nano Banana Pro USD 0.15 plus our compositor.
			PosterPremium: {Key: PosterPremium, Name: "Premium poster", Kind: "media", CostUSD: 0.15, Feature: "ai_static_ads"},
			// Template video: photos with a push-in, voice, music and local ffmpeg assembly.
			TemplateVideo: {Key: TemplateVideo, Name: "Template video ad, 30 s", Kind: "media", CostUSD: 0.38, Feature: "ai_video_template"},
			// Motion poster 5 s: fal Hailuo 2.3 Fast (USD 0.19 per 6 s clip; owner bake-off 2026-11-11),
			// then Higgsfield Hailuo 2.3 std (USD 0.28) and Kling 3.0 std, plus our ffmpeg text overlay.
			// Premium is Seedance 2.0 at 720p (about USD 0.30/s).
			MotionPoster:        {Key: MotionPoster, Name: "Motion poster, 5 s", Kind: "media", CostUSD: 0.20, Feature: "ai_video_template"},
			MotionPosterPremium: {Key: MotionPosterPremium, Name: "Premium motion poster, 5 s", Kind: "media", CostUSD: 1.51, Feature: "ai_video_template"},
			// Presenter 30 s: fal Creatify Boreal at USD 0.01/s with our ElevenLabs voice (owner bake-off
			// 2026-11-11), two Hailuo 2.3 Fast product clips and the voice: about USD 0.40 to 0.70.
			// Fabric (USD 0.15/s at 720p) and Seedance 2.5 at 480p are the fallbacks.
			Presenter: {Key: Presenter, Name: "AI presenter ad, 30 s", Kind: "media", CostUSD: 0.70, Feature: "ai_video_presenter", NeedsStoryboard: true},
			// Premium presenter 30 s: Seedance 2.5 at 720p (about USD 0.46/s), Kling 3.0 std B-roll, voice.
			PresenterPremium: {Key: PresenterPremium, Name: "Premium presenter ad, 30 s", Kind: "media", CostUSD: 6.10, Feature: "ai_video_presenter_premium", NeedsStoryboard: true},
			// Cinematic 20 s: Lite on Kling 3.0 std clips (about USD 1.90), Fast on Seedance 2.0 at
			// 720p (about USD 6.00), Standard on Seedance 2.5 at 720p (about USD 9.25), voice and music included.
			CinematicLite:     {Key: CinematicLite, Name: "Cinematic ad 20 s (Lite)", Kind: "media", CostUSD: 1.90, Feature: "ai_video_cinematic", NeedsStoryboard: true},
			CinematicFast:     {Key: CinematicFast, Name: "Cinematic ad 20 s (Fast)", Kind: "media", CostUSD: 6.00, Feature: "ai_video_cinematic", NeedsStoryboard: true},
			CinematicStandard: {Key: CinematicStandard, Name: "Cinematic ad 20 s (Standard)", Kind: "media", CostUSD: 9.25, Feature: "ai_video_cinematic_premium", NeedsStoryboard: true},
			LaunchFee:         {Key: LaunchFee, Name: "Paid launch (clients without a plan)", Kind: "fee", Credits: 10},
			// Ticketing (owner decision 2026-11-17: defaults here, overridable in ai_registry/outputs).
			// Every price is at least 1: ticketing treats 0 as invalid.
			TicketingClassify:      {Key: TicketingClassify, Name: "Ticket classification", Kind: "text", Credits: 1},
			TicketingAutoClassify:  {Key: TicketingAutoClassify, Name: "Automatic ticket classification", Kind: "text", Credits: 1},
			TicketingSummary:       {Key: TicketingSummary, Name: "Ticket thread summary", Kind: "text", Credits: 2},
			TicketingReply:         {Key: TicketingReply, Name: "Suggested ticket reply", Kind: "text", Credits: 2},
			TicketingKBSuggestions: {Key: TicketingKBSuggestions, Name: "Knowledge base suggestions", Kind: "text", Credits: 1},
			TicketingKBDraft:       {Key: TicketingKBDraft, Name: "Knowledge base article draft", Kind: "text", Credits: 3},
		},
		// The AI credit bundles subscriptions-api sells (billing/credit_services.go, 2026-11-11);
		// only used to suggest a bundle on a short balance. Checkout always prices from
		// subscriptions-api. Follow-up: read this list from its credits catalog instead.
		Bundles: []Bundle{
			{Code: "bundle_60", Units: 60, PriceKES: 750},
			{Code: "bundle_150", Units: 150, PriceKES: 1750},
			{Code: "bundle_400", Units: 400, PriceKES: 4400},
			{Code: "bundle_1000", Units: 1000, PriceKES: 10000},
		},
	}
}

// Merge applies a stored JSON override: settings fields that are set, outputs by
// key, and the bundle list when given.
func Merge(base Registry, raw string) (Registry, error) {
	if raw == "" {
		return base, nil
	}
	var over struct {
		Settings map[string]json.RawMessage `json:"settings"`
		Outputs  map[string]Output          `json:"outputs"`
		Bundles  []Bundle                   `json:"bundles"`
	}
	if err := json.Unmarshal([]byte(raw), &over); err != nil {
		return base, fmt.Errorf("registry: %w", err)
	}
	out := base
	out.Outputs = make(map[string]Output, len(base.Outputs))
	for k, v := range base.Outputs {
		out.Outputs[k] = v
	}
	if len(over.Settings) > 0 {
		cur, _ := json.Marshal(base.Settings)
		var m map[string]json.RawMessage
		_ = json.Unmarshal(cur, &m)
		for k, v := range over.Settings {
			m[k] = v
		}
		merged, _ := json.Marshal(m)
		var s Settings
		if err := json.Unmarshal(merged, &s); err != nil {
			return base, fmt.Errorf("registry settings: %w", err)
		}
		if s.CreditCostBasis <= 0 || s.FXRate <= 0 {
			return base, fmt.Errorf("registry: fx_rate and credit_cost_basis must be positive")
		}
		out.Settings = s
	}
	for k, o := range over.Outputs {
		o.Key = k
		if o.CostUSD < 0 || o.Credits < 0 {
			return base, fmt.Errorf("registry: output %s has a negative price", k)
		}
		out.Outputs[k] = o
	}
	if len(over.Bundles) > 0 {
		out.Bundles = over.Bundles
	}
	sort.Slice(out.Bundles, func(i, j int) bool { return out.Bundles[i].Units < out.Bundles[j].Units })
	return out, nil
}

// Credits prices one unit of an output.
// CreditsFor prices n seconds of an output priced per 5 s clip, rounding up.
func (r Registry) CreditsFor(key string, seconds int) (int, error) {
	per5, err := r.Credits(key)
	if err != nil || seconds <= 0 {
		return per5, err
	}
	return (per5*seconds + 4) / 5, nil
}

func (r Registry) Credits(key string) (int, error) {
	o, ok := r.Outputs[key]
	if !ok {
		return 0, fmt.Errorf("registry: unknown output %q", key)
	}
	if o.Credits > 0 || o.CostUSD == 0 {
		return o.Credits, nil
	}
	s := r.Settings
	costKES := o.CostUSD * s.FXRate * (1 + s.FXBuffer) * (1 + s.RetryOverhead)
	c := int(math.Ceil(costKES/s.CreditCostBasis - 1e-9))
	if o.Kind == "media" && o.Key != Storyboard {
		c += s.FixedSurcharge
	}
	return c, nil
}

// CreditsForUSD prices a media output from its provider cost with the same formula as a
// registry output (FX, FX buffer, retry overhead, credit cost basis, media surcharge): a
// video ad priced scene by scene from its live quotes. It is never below 1.
func (r Registry) CreditsForUSD(usd float64) int {
	s := r.Settings
	if usd <= 0 || s.CreditCostBasis <= 0 {
		return max(1, s.FixedSurcharge)
	}
	costKES := usd * s.FXRate * (1 + s.FXBuffer) * (1 + s.RetryOverhead)
	return max(1, int(math.Ceil(costKES/s.CreditCostBasis-1e-9))+s.FixedSurcharge)
}

// CostCredits prices a provider cost with the same formula as CreditsForUSD but without the
// per-render surcharge: for an add-on to a render already priced (its surcharge counted
// once). Zero cost is zero credits; any cost is at least 1.
func (r Registry) CostCredits(usd float64) int {
	s := r.Settings
	if usd <= 0 || s.CreditCostBasis <= 0 {
		return 0
	}
	costKES := usd * s.FXRate * (1 + s.FXBuffer) * (1 + s.RetryOverhead)
	return max(1, int(math.Ceil(costKES/s.CreditCostBasis-1e-9)))
}

// Overrun is what a finished piece of work still owes when its real provider cost, priced with
// CostCredits, came to more than the credits already charged for it. It is 0 when the cost
// floor is off, when nothing was charged (free or exempt work stays free) or when the charge
// covered the cost. Every paid path tops up through it, so one USD cost is one credit figure
// everywhere.
func (r Registry) Overrun(charged int, costUSD float64) int {
	if !r.Settings.CostFloor || charged <= 0 {
		return 0
	}
	return max(0, r.CostCredits(costUSD)-charged)
}

// Price is the fixed price of a fee or text output, with fallback when the output is missing
// from an override, so a bad override never makes paid work free.
func (r Registry) Price(key string, fallback int) int {
	c, err := r.Credits(key)
	if err != nil || c <= 0 {
		return fallback
	}
	return c
}

// SmallestBundle returns the cheapest bundle covering a shortfall, or the
// largest when none does on its own.
func (r Registry) SmallestBundle(shortfall int) (Bundle, bool) {
	if shortfall <= 0 || len(r.Bundles) == 0 {
		return Bundle{}, false
	}
	var best *Bundle
	for i := range r.Bundles {
		b := r.Bundles[i]
		if b.Units >= shortfall && (best == nil || b.PriceKES < best.PriceKES) {
			best = &b
		}
	}
	if best == nil {
		largest := r.Bundles[0]
		for _, b := range r.Bundles[1:] {
			if b.Units > largest.Units {
				largest = b
			}
		}
		return largest, true
	}
	return *best, true
}
