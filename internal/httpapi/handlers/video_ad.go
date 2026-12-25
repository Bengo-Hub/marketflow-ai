package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/compliance"
	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/registry"
	"github.com/bengobox/marketflow-ai/internal/team"
)

// Video ads for marketflow-api's creative module: the storyboard, the quote, the render
// and the refund of a job lost with its pod.

// adInput reads and checks an ad request, shared by the render and its quote. The render
// rules and the compliance filter run first, so a script that cannot be made costs nothing.
func (h *OSHandler) adInput(w http.ResponseWriter, r *http.Request) (adRequest, media.AdRequest, uuid.UUID, bool) {
	var req adRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return req, media.AdRequest{}, uuid.Nil, false
	}
	tenantID, ok := jobIDs(w, req.TenantID, req.VersionID)
	if !ok {
		return req, media.AdRequest{}, uuid.Nil, false
	}
	accent, err := parseHexColor(req.Accent)
	if err != nil {
		writeError(w, http.StatusBadRequest, "accent must be a #rrggbb colour")
		return req, media.AdRequest{}, uuid.Nil, false
	}
	if req.Tier != media.TierPremium {
		req.Tier = media.TierStandard
	}
	if req.Kind == "" {
		req.Kind = media.AdTemplate
	}
	cache := make(map[string]media.SceneCache, len(req.SceneCache))
	for _, c := range req.SceneCache {
		if c.Hash != "" {
			cache[c.Hash] = c
		}
	}
	req.Scenes = media.NeutralScenes(media.FitShots(media.StripNotes(req.Scenes), req.PhotoURLs, append([]string{}, req.FootageURLs...), req.PhotoInfo), req.Cues, req.PhotoURLs, req.FootageURLs, req.PhotoInfo)
	areq := media.AdRequest{TenantID: tenantID, VersionID: req.VersionID, Format: req.Format, Kind: req.Kind, Tier: req.Tier,
		Voice: req.Voice, Delivery: req.Delivery, Prefs: media.VoicePrefs{Gender: req.VoiceGender, Accent: req.VoiceAccent},
		Language: req.Language, Scenes: req.Scenes, Photos: req.PhotoURLs, PhotoInfo: req.PhotoInfo, Footage: req.FootageURLs,
		ActorURL: req.ActorURL, Seed: req.Seed, Stills: req.Stills, PlainStills: req.PlainStills, StaticScenes: req.StaticScenes, CueWords: req.CueWords, Cache: cache, Music: req.MusicCache, LogoURL: req.LogoURL, MusicURL: req.MusicURL,
		Audio: h.audioLevel(r.Context(), tenantID), Mood: req.Mood, NoTransitionSounds: strings.EqualFold(strings.TrimSpace(req.TransitionSounds), "off"), NoFoley: strings.EqualFold(strings.TrimSpace(req.Foley), "off"), NoAILabel: req.noAILabel(), Palette: [][3]int(req.Palette), Audience: req.Audience, People: req.People,
		EndCard: media.Overlay{Headline: req.Headline, Subline: req.Subline, Price: req.Price, CTA: req.CTA, Contacts: req.Contacts, Accent: accent, Plate: req.LogoPlate}}
	areq.AutoPremium, areq.PremiumBudgetUSD = h.premiumDefault(r.Context(), tenantID)
	// The platform's per-video cap no longer blocks a tenant's ad (owner, 2026-12-05): the ad keeps full
	// quality and is charged in credits from its real provider cost; only a balance that does not
	// cover it stops the render. The platform's maximum (max_raised_budget_usd) and a story episode's
	// own cap still apply, and the owner can raise one video's budget past an episode cap.
	most := media.Policy(r.Context()).MaxRaisedBudgetUSD
	areq.MaxVideoUSD = withBudget(capUSD(most, req.EpisodeCapUSD), req.BudgetUSD, most)
	areq.Brand, areq.Place, areq.BrandSay = req.Brand, req.Place, req.BrandSay
	areq.LogoEveryScene = req.LogoEveryScene == nil || *req.LogoEveryScene
	areq.NoIntro = req.VideoIntro != nil && !*req.VideoIntro
	areq.Encode = req.Encode
	areq.SafeZone = req.SafeZone
	areq.Enhance = req.Enhance
	areq.AudioMode, areq.LogoFallbacks = media.AudioModeOf(req.AudioMode), req.LogoURLs
	// A music-only ad has no narrator: its scenes are shaped once here, so the plan, the words
	// checks and the render all see the same script.
	areq = media.WithAudioMode(areq)
	req.Scenes = areq.Scenes
	if err := h.ads.Validate(areq); err != nil {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), "media: "))
		return req, areq, tenantID, false
	}
	var words strings.Builder
	for _, s := range req.Scenes {
		words.WriteString(s.Voiceover)
		words.WriteString("\n")
		words.WriteString(s.Caption)
		words.WriteString("\n")
	}
	words.WriteString(strings.Join([]string{req.Headline, req.Subline, req.Price, req.CTA}, "\n"))
	if _, blocked, reason := compliance.NewFilter().CheckForTenant(words.String(), h.businessType(r.Context(), tenantID)); blocked {
		writeError(w, http.StatusUnprocessableEntity, "the script did not pass the compliance check: "+reason)
		return req, areq, tenantID, false
	}
	// The business's own banned claims (brand context), enforced before anything is made.
	if claim := team.MatchBanned(words.String(), h.bannedClaims(r.Context(), tenantID)); claim != "" {
		writeError(w, http.StatusUnprocessableEntity, "the script makes a claim your brand context bans: \""+claim+"\". Edit the script and try again.")
		return req, areq, tenantID, false
	}
	return req, areq, tenantID, true
}

// premiumDefault reports whether the tenant gets premium routes by default (the routing policy's
// rule for the platform owner's exempt tenant) and the budget an all-premium video ad may cost.
// When the tenant cannot be read the request's own tier holds.
func (h *OSHandler) premiumDefault(ctx context.Context, tenantID uuid.UUID) (bool, float64) {
	p := media.Policy(ctx)
	if !p.PremiumForExempt || h.source == nil {
		return false, 0
	}
	tc, err := h.source.Load(ctx, tenantID)
	if err != nil || !tc.Exempt {
		return false, 0
	}
	return true, p.PremiumBudgetUSD
}

// premiumTier is the tier a poster, motion poster or storyboard is made on: premium for the
// platform owner's tenant under the routing policy, else the asked one.
func (h *OSHandler) premiumTier(ctx context.Context, tenantID uuid.UUID, asked string) string {
	if on, _ := h.premiumDefault(ctx, tenantID); on {
		return media.TierPremium
	}
	return asked
}

// audioLevel is the soundtrack level the tenant's plan features grant. When the plan cannot
// be read the ad gets the voice-only level, the cheapest, so nobody is overcharged.
func (h *OSHandler) audioLevel(ctx context.Context, tenantID uuid.UUID) string {
	if h.ads == nil || h.source == nil {
		return media.AudioVoice
	}
	tc, err := h.source.Load(ctx, tenantID)
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("tenant plan not loaded; the ad gets the voice-only soundtrack", zap.String("tenant_id", tenantID.String()), zap.Error(err))
		}
		return media.AudioVoice
	}
	if tc.Exempt {
		// The platform owner's own tenant (never a demo tenant) gets the top level.
		return media.AudioScore
	}
	return h.ads.AudioLevel(tc.Features)
}

// adCredits prices an ad from its plan. A template ad is the registry's template price per
// 30 s block of words still to voice (at least one block), plus its sound cues and music
// priced from their provider cost. A presenter ad is priced from the provider cost of
// everything still to make (presenter and clip quotes, the voice, cues and music) with the
// registry's credit formula, so an unchanged scene is never paid for twice.
func adCredits(reg registry.Registry, plan media.AdPlan) (int, error) {
	if plan.Kind == media.AdTemplate {
		c, err := reg.Credits(registry.TemplateVideo)
		blocks := max(1, (plan.VoiceChars+adBlockChars-1)/adBlockChars)
		if plan.AudioMode == media.AudioModeMusic && plan.VoiceChars == 0 {
			// A music-only ad voices nothing (owner, 2026-12-05): the render is priced per 30 s
			// block of the ad's length, each block without the voice-over the template price holds.
			blocks = max(1, int(math.Ceil(plan.Seconds()/30-1e-9)))
			c = max(1, c-reg.CostCredits(media.VoiceUSD(adBlockChars)))
		}
		credits := c * blocks
		// The template price already holds the render's surcharge; the extras and the scenes made
		// from the owner's photos (owner_media.go) add their cost only.
		credits += reg.CostCredits(plan.AudioExtrasUSD())
		credits += reg.CostCredits(plan.ClipUSD)
		return credits, err
	}
	return reg.CreditsForUSD(plan.CostUSD), nil
}

// audioExtraCredits is the part of an ad's quoted price that pays for its sound cues and
// music. It is charged only after the render, for what was actually made.
func audioExtraCredits(reg registry.Registry, plan media.AdPlan) int {
	full, err1 := adCredits(reg, plan)
	base, err2 := adCredits(reg, plan.WithoutAudioExtras())
	if err1 != nil || err2 != nil {
		return 0
	}
	return max(0, full-base)
}

// madeExtraCredits scales the quoted extras to the cost of the cues and music that were
// made: nothing made, nothing charged, and never more than quoted.
func madeExtraCredits(quoted int, quotedUSD, madeUSD float64) int {
	if quoted <= 0 || quotedUSD <= 0 || madeUSD <= 0 {
		return 0
	}
	return min(quoted, int(math.Ceil(float64(quoted)*madeUSD/quotedUSD-1e-9)))
}

// chargeAudioExtras charges the cues and music a finished ad holds and returns the credits
// taken. The key is the render's own charge key plus ":audio", so a retry of the same charge
// never pays twice, and a lost job's refund returns it with the render (media.AudioChargeKey).
// The balance was checked for them before they were made (Ad), so a refusal here is rare; it
// is logged and the ad is kept.
func (h *OSHandler) chargeAudioExtras(tenantID uuid.UUID, versionID, renderKey string, units int) int {
	return h.chargeExtras(tenantID, versionID, renderKey, "Video ad sound and music", units)
}

// chargeExtras charges what a job made on top of its own price, under the job's second charge key.
func (h *OSHandler) chargeExtras(tenantID uuid.UUID, versionID, renderKey, label string, units int) int {
	if units <= 0 || h.credits == nil || renderKey == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dec, err := h.spend(WithBoughtFirst(ctx), tenantID, int64(units), media.AudioChargeKey(renderKey), label)
	if err != nil || !dec.Allowed {
		h.logger.Warn("extras not charged", zap.String("label", label), zap.String("version_id", versionID), zap.Int("credits", units), zap.Error(err))
		return 0
	}
	if dec.Exempt {
		return 0
	}
	return units
}

// affordableAudio lowers the soundtrack to a level without paid parts when the balance cannot
// cover the full quote (render plus cues and music), so paid audio is never made unpaid. An
// unknown or unlimited balance keeps the level; the render charge still guards the rest.
func (h *OSHandler) affordableAudio(ctx context.Context, tenantID uuid.UUID, reg registry.Registry, plan media.AdPlan) (string, bool) {
	if plan.AudioExtrasUSD() <= 0 {
		return plan.Audio, false
	}
	full, err := adCredits(reg, plan)
	if err != nil {
		return plan.Audio, false
	}
	if bal := h.balance(ctx, tenantID); bal >= 0 && bal < full {
		return media.AudioWithoutPaidParts(plan.Audio), true
	}
	return plan.Audio, false
}

// adPlanBudget bounds the plan: cached estimates answer at once, a fresh one in 3 s.
const adPlanBudget = 20 * time.Second

// adPlan is the scene plan, or the error answer when no route can make a paid scene.
func (h *OSHandler) adPlan(w http.ResponseWriter, r *http.Request, areq media.AdRequest) (media.AdPlan, bool) {
	ctx, cancel := context.WithTimeout(r.Context(), adPlanBudget)
	defer cancel()
	plan, err := h.ads.Plan(ctx, areq)
	if err != nil {
		h.logger.Warn("video ad plan failed", zap.String("version_id", areq.VersionID), zap.Error(err))
		// A plan the owner can fix (over the per-video limit, a missing photo) says what to change;
		// only a provider outage is a 503 "try again" (2026-12-04: the over-limit plan read as an
		// outage and the owner could never render).
		var ue *media.UserError
		if errors.As(err, &ue) {
			writeError(w, http.StatusUnprocessableEntity, ue.Msg)
			return plan, false
		}
		writeError(w, http.StatusServiceUnavailable, "no video provider can make this ad right now; nothing was charged")
		return plan, false
	}
	return plan, true
}

// sceneCaptions are a script's on-screen captions, in scene order, empty ones left out.
func sceneCaptions(scenes []media.ScriptScene) []string {
	var out []string
	for _, s := range scenes {
		if c := strings.TrimSpace(s.Caption); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// Ad handles POST /api/v1/internal/creative/ad (service key): starts a video ad job, or
// reports the one already running or done for this version without charging again.
func (h *OSHandler) Ad(w http.ResponseWriter, r *http.Request) {
	if !h.jobs.Ready() || !h.ads.Ready() {
		writeError(w, http.StatusServiceUnavailable, "video is not available on this server yet")
		return
	}
	req, areq, tenantID, ok := h.adInput(w, r)
	if !ok {
		return
	}
	// A job already running or done answers before any plan or charge.
	if prev, found, err := h.jobs.Get(r.Context(), req.VersionID); err == nil && found && prev.Status != media.JobFailed {
		status := http.StatusOK
		if prev.Status == media.JobRunning {
			status = http.StatusAccepted
		}
		writeJSON(w, status, prev)
		return
	}
	// The on-screen captions and end card words pass the words review before anything is charged
	// (decisions log 179): one small call; a failing claim is the poster's 422 copy_review.
	if !h.copyPasses(w, r, tenantID, req.VersionID, team.CopyLines{Headline: req.Headline, Subline: req.Subline, CTA: req.CTA,
		Captions: sceneCaptions(req.Scenes), Kind: team.CopyVideo, Facts: req.OfferingFacts}) {
		return
	}
	plan, ok := h.adPlan(w, r, areq)
	if !ok {
		return
	}
	// Paid cues and music are made only when the balance covers the whole quote; otherwise the
	// ad drops to the nearest level without them (it is never made with audio it cannot pay).
	if req.Charge && h.credits != nil && plan.Enhanced && plan.ClipUSD > 0 {
		// Scenes made from the owner's media are made only when the balance covers them; otherwise
		// the ad is made as before, the photos and clips shown as they are.
		if full, err := adCredits(h.registry(r.Context()), plan); err == nil {
			if bal := h.balance(r.Context(), tenantID); bal >= 0 && bal < full {
				h.logger.Info("owner media scenes dropped to fit the balance", zap.String("version_id", req.VersionID))
				areq.Enhance = false
				if plan, ok = h.adPlan(w, r, areq); !ok {
					return
				}
			}
		}
	}
	if req.Charge && h.credits != nil {
		if level, lowered := h.affordableAudio(r.Context(), tenantID, h.registry(r.Context()), plan); lowered {
			h.logger.Info("video ad sound lowered to fit the balance", zap.String("version_id", req.VersionID),
				zap.String("from", plan.Audio), zap.String("to", level))
			areq.Audio = level
			if plan, ok = h.adPlan(w, r, areq); !ok {
				return
			}
		}
	}
	// The render is charged up front without its sound cues and music; those are charged
	// once made, so a cue or a score that fails costs nothing. Both use the same charge key.
	prev, found, _ := h.jobs.Get(r.Context(), req.VersionID)
	_, renderKey := media.NextCharge(req.VersionID, prev, found)
	extras := 0
	price := func(reg registry.Registry) (int, error) {
		extras = audioExtraCredits(reg, plan)
		return adCredits(reg, plan.WithoutAudioExtras())
	}
	h.startJob(w, r, tenantID, req.VersionID, req.Charge, price, "Video ad",
		func(ctx context.Context) (*media.MediaResult, error) {
			res, err := h.ads.Make(ctx, areq)
			if err == nil && res != nil && req.Charge {
				res.AudioCredits = h.chargeAudioExtras(tenantID, req.VersionID, renderKey,
					madeExtraCredits(extras, plan.AudioExtrasUSD(), res.AudioUSD))
			}
			return res, err
		})
}

// adQuote is what a video ad will cost, scene by scene, against the tenant's credits.
type adQuote struct {
	creativeQuote
	Plan media.AdPlan `json:"plan"`
	// PlainCredits is the price with the owner's photos and clips shown as they are, sent when the
	// plan makes scenes from them (owner_media.go).
	PlainCredits int `json:"plain_credits,omitempty"`
	// FullQuality* are set when the plan stepped scenes down to stay under the per-video ceiling:
	// the budget to raise this video to (RaiseBudgetUSD, sent back as budget_usd) and the credits
	// the full-quality ad charges. The owner raises it or keeps the cap (owner, 2026-12-05).
	RaiseBudgetUSD     float64 `json:"raise_budget_usd,omitempty"`
	FullQualityCredits int     `json:"full_quality_credits,omitempty"`
	// FoleyCredits is the part of the price that pays for the clips' foley (foley.go), shown by
	// the Sound panel's Foley switch; charged after the render, for what was made.
	FoleyCredits int `json:"foley_credits,omitempty"`
}

// foleyCredits is the part of an ad's price that pays for its foley.
func foleyCredits(reg registry.Registry, plan media.AdPlan) int {
	if plan.FoleyUSD <= 0 {
		return 0
	}
	without := plan
	without.CostUSD -= plan.FoleyUSD
	without.FoleyUSD = 0
	full, err1 := adCredits(reg, plan)
	base, err2 := adCredits(reg, without)
	if err1 != nil || err2 != nil {
		return 0
	}
	return max(0, full-base)
}

// AdQuote handles POST /api/v1/internal/creative/ad/quote (service key) with the render's
// body: the credits the render would charge now (the scene cache counted), the balance
// and, when short, the smallest covering bundle. Nothing is made or charged.
func (h *OSHandler) AdQuote(w http.ResponseWriter, r *http.Request) {
	if !h.ads.Ready() {
		writeError(w, http.StatusServiceUnavailable, "video is not available on this server yet")
		return
	}
	_, areq, tenantID, ok := h.adInput(w, r)
	if !ok {
		return
	}
	plan, ok := h.adPlan(w, r, areq)
	if !ok {
		return
	}
	reg := h.registry(r.Context())
	credits, err := adCredits(reg, plan)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "video price is not configured")
		return
	}
	q := adQuote{creativeQuote: creativeQuote{Tier: areq.Tier, Count: 1, CreditsEach: credits, CreditsNeeded: credits, Balance: -1, MaxVideoUSD: areq.MaxVideoUSD}, Plan: plan,
		FoleyCredits: foleyCredits(reg, plan)}
	if plan.Enhanced && plan.ClipUSD > 0 {
		// What the same ad costs with the owner's photos and clips shown as they are: the render
		// falls back to it when the balance does not cover the scenes made from them.
		plain := areq
		plain.Enhance = false
		if pp, err := h.ads.Plan(r.Context(), plain); err == nil {
			if c, err := adCredits(reg, pp); err == nil {
				q.PlainCredits = c
			}
		}
	}
	if usd, c, ok := h.fullQualityOf(r, reg, areq, plan); ok {
		q.RaiseBudgetUSD, q.FullQualityCredits = usd, c
	}
	if h.credits != nil {
		q.Balance = h.balance(r.Context(), tenantID)
	}
	q.Enough = q.Balance < 0 || q.Balance >= credits
	if !q.Enough {
		q.Shortfall = credits - q.Balance
		if b, ok := reg.SmallestBundle(q.Shortfall); ok {
			q.SuggestedBundle = &b
		}
	}
	writeJSON(w, http.StatusOK, q)
}

// storyboardRequest asks for a video ad's storyboard.
type storyboardRequest struct {
	TenantID    string              `json:"tenant_id"`
	VersionID   string              `json:"version_id"`
	Format      string              `json:"format"`
	Kind        string              `json:"kind"`
	Scenes      []media.ScriptScene `json:"scenes"`
	PhotoURLs   []string            `json:"photo_urls"`
	PhotoInfo   []media.PhotoInfo   `json:"photo_info"`
	Actor       *media.Actor        `json:"actor"`        // the brief's actor, kept when set
	ActorPrompt string              `json:"actor_prompt"` // who the presenter is, for a new actor
	Charge      bool                `json:"charge"`
	// Delivery is the ad's voice delivery; "ugc" draws the stills as candid phone photos.
	Delivery string `json:"delivery"`
	reviewFacts
	// The end card's words, contacts, colour and logo, composed over its still as a preview.
	Headline string          `json:"headline"`
	Subline  string          `json:"subline"`
	Price    string          `json:"price"`
	CTA      string          `json:"cta"`
	Contacts []media.Contact `json:"contacts"`
	Accent   string          `json:"accent"`
	LogoURL  string          `json:"logo_url"`
	// PreviousStills keep the generated stills whose scene and prompt did not change (owner, 2026-11-24).
	PreviousStills []media.Still `json:"previous_stills"`
	// Branding are the in-scene branding rules (creative.branding); nil places no logo in scenes.
	Branding *media.BrandingRules `json:"branding"`
	// Screens and Screenshots are the tenant's own screens for device scenes (creative.screens).
	Screens     *media.ScreenRules `json:"screens"`
	Screenshots []media.Screenshot `json:"screenshots"`
	// Face is the consented person a new actor takes its look from; marketflow-api sends it only
	// while the consent is live.
	Face *media.Face `json:"face"`
	// Cues are the local cue rules (creative.local_cues).
	Cues *media.CueRules `json:"local_cues"`
	// Palette and Audience name the brand colours and who it is for in the still prompts.
	Palette  posterPalette `json:"palette"`
	Audience string        `json:"audience"`
	// People is the brand market's people (media.Who), resolved by marketflow-api.
	People string `json:"people"`
	// OfferingFacts is the brief's offering (api offering_facts.go) for the words check.
	OfferingFacts string `json:"offering_facts"`
}

// Storyboard handles POST /api/v1/internal/creative/storyboard (service key): starts the
// storyboard job of a version (one still per scene, and a presenter ad's actor) at the
// registry's storyboard price, free when nothing needs generating. Its result is pushed
// like a render's, with kind "storyboard".
func (h *OSHandler) Storyboard(w http.ResponseWriter, r *http.Request) {
	if !h.jobs.Ready() || !h.storyboards.Ready() {
		writeError(w, http.StatusServiceUnavailable, "storyboards are not available on this server yet")
		return
	}
	var req storyboardRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, ok := jobIDs(w, req.TenantID, req.VersionID)
	if !ok {
		return
	}
	if _, ok := media.Formats[req.Format]; !ok {
		writeError(w, http.StatusBadRequest, "format must be "+media.FormatsText)
		return
	}
	if len(req.Scenes) == 0 || len(req.Scenes) > media.MaxAdScenes || utf8.RuneCountInString(req.ActorPrompt) > 300 {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("a storyboard has 1 to %d scenes; actor_prompt is up to 300 characters", media.MaxAdScenes))
		return
	}
	if req.Actor != nil && !strings.HasPrefix(req.Actor.URL, "https://") && !strings.HasPrefix(req.Actor.URL, "http://") {
		req.Actor = nil
	}
	sreq := media.StoryboardRequest{TenantID: tenantID, VersionID: req.VersionID, Format: req.Format, Kind: req.Kind,
		Scenes: req.Scenes, Photos: req.PhotoURLs, PhotoInfo: req.PhotoInfo, Actor: req.Actor, ActorPrompt: req.ActorPrompt, Delivery: req.Delivery,
		Tier: h.premiumTier(r.Context(), tenantID, media.TierStandard), Brand: req.Brand, Place: req.Place, Previous: req.PreviousStills, Branding: req.Branding,
		Screens: req.Screens, Screenshots: req.Screenshots, Face: req.Face, Cues: req.Cues,
		Palette: [][3]int(req.Palette), Audience: req.Audience, People: req.People}
	sreq.Scenes = media.NeutralScenes(media.FitShots(media.StripNotes(sreq.Scenes), req.PhotoURLs, nil, req.PhotoInfo), req.Cues, req.PhotoURLs, nil, req.PhotoInfo)
	if accent, err := parseHexColor(req.Accent); err == nil && strings.TrimSpace(req.Headline+req.CTA) != "" {
		sreq.EndCard = &media.Overlay{Headline: req.Headline, Subline: req.Subline, Price: req.Price, CTA: req.CTA, Contacts: req.Contacts, Accent: accent, Plate: req.LogoPlate}
	}
	sreq.LogoURL = req.LogoURL
	// The logo and its placements are read before pricing, so the plan, the price and the stills agree.
	h.storyboards.PrepareBranding(r.Context(), &sreq)
	price := func(reg registry.Registry) (int, error) {
		if _, generated := h.storyboards.Plan(sreq); generated == 0 {
			return 0, nil // the owner's photos and the kept actor only
		}
		return reg.Credits(registry.Storyboard)
	}
	// A presenter drawn from a consented face is charged on top, once drawn (owner, 2026-11-25): a
	// face that is not drawn costs nothing. The balance must cover both before anything is made.
	faceCredits := 0
	if req.Charge && h.credits != nil && sreq.DrawsFace(r.Context()) {
		reg := h.registry(r.Context())
		base, err := price(reg)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "video price is not configured")
			return
		}
		faceCredits = reg.CostCredits(media.IdentityRoutes[0].PriceUSD)
		if bal := h.balance(r.Context(), tenantID); bal >= 0 && bal < base+faceCredits {
			writeCreditsExhausted(w, "Not enough AI credits for this storyboard with a brand face. Buy a bundle from your billing page to keep going.")
			return
		}
	}
	jobKey := media.StoryboardJobID(req.VersionID)
	prev, found, _ := h.jobs.Get(r.Context(), jobKey)
	// The captions and end card words pass the words review before the stills are paid for, the
	// same one call and 422 copy_review as a video ad's render (decisions log 187). A storyboard
	// already running answers as it is, without a second review.
	if !(found && prev.Status == media.JobRunning) &&
		!h.copyPasses(w, r, tenantID, req.VersionID, team.CopyLines{Headline: req.Headline, Subline: req.Subline, CTA: req.CTA,
			Captions: sceneCaptions(req.Scenes), Kind: team.CopyVideo, Facts: req.OfferingFacts}) {
		return
	}
	_, chargeKey := media.NextCharge(jobKey, prev, found)
	if found && prev.Status == media.JobDone {
		chargeKey = restartKey(jobKey, prev.Attempt)
	}
	h.startJob(w, r, tenantID, jobKey, req.Charge, price, "Storyboard",
		func(ctx context.Context) (*media.MediaResult, error) {
			sb, err := h.storyboards.Make(ctx, sreq)
			if err != nil {
				return nil, err
			}
			res := &media.MediaResult{Storyboard: sb, CostUSD: sb.CostUSD}
			if sb.FaceDrawn && sb.Actor != nil && sb.Actor.FaceID != "" {
				res.AudioCredits = h.chargeExtras(tenantID, req.VersionID, chargeKey, "Brand face", faceCredits)
			}
			return res, nil
		}, true) // a storyboard asked for again is made again (new script or actor)
}

// jobID is the job a status or refund call names: the version's render, or with
// ?kind=storyboard its storyboard.
func jobID(r *http.Request) string {
	id := chi.URLParam(r, "version_id")
	if r.URL.Query().Get("kind") == "storyboard" {
		return media.StoryboardJobID(id)
	}
	return id
}

// JobRefund handles POST /api/v1/internal/creative/jobs/{version_id}/refund (service key)
// with {"tenant_id"}: marketflow-api gave up on a job lost with its pod (out of attempts or
// past its deadline) and its charge goes back. A live, finished or already refunded job is
// not refunded; 409 means the job is still within its time.
func (h *OSHandler) JobRefund(w http.ResponseWriter, r *http.Request) {
	if !h.jobs.Ready() {
		writeError(w, http.StatusServiceUnavailable, "video is not available on this server yet")
		return
	}
	id := jobID(r)
	vid, _ := media.JobVersion(id)
	if _, err := uuid.Parse(vid); err != nil {
		writeError(w, http.StatusBadRequest, "version_id must be a UUID")
		return
	}
	var body struct {
		TenantID string `json:"tenant_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id is required")
		return
	}
	tenantID, err := uuid.Parse(body.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	refund := func(key string) error {
		if h.credits == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return h.credits.Refund(ctx, tenantID, key)
	}
	job, ok, err := h.jobs.RefundLost(r.Context(), id, refund)
	switch {
	case err != nil:
		h.logger.Error("lost job not refunded", zap.String("job", id), zap.Error(err))
		writeError(w, http.StatusServiceUnavailable, "the refund did not go through; try again")
	case !ok && job.Status == "":
		writeError(w, http.StatusNotFound, "no video job for this version")
	case !ok:
		writeJSON(w, http.StatusConflict, job)
	default:
		writeJSON(w, http.StatusOK, job)
	}
}

// HiggsfieldWebhook handles POST /api/v1/webhooks/higgsfield: a finished Higgsfield job,
// signed with the Standard Webhooks scheme. The raw body is verified against the secrets
// saved on the media/higgsfield provider setting, then the result goes to the push box for
// whichever pod waits on it. A bad signature or body is a 400 (Higgsfield does not retry
// a 4xx); with no secret saved the answer is 503, so Higgsfield retries while the owner
// saves it, and polling covers the job meanwhile.
func HiggsfieldWebhook(secrets func(ctx context.Context) []string, box media.PushBox, logger *zap.Logger) http.HandlerFunc {
	if logger == nil {
		logger = zap.NewNop()
	}
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "body too large")
			return
		}
		list := secrets(r.Context())
		if len(list) == 0 || box == nil {
			writeError(w, http.StatusServiceUnavailable, "webhook signing is not configured")
			return
		}
		if err := media.VerifyStandardWebhook(list, r.Header.Get("webhook-id"), r.Header.Get("webhook-timestamp"),
			r.Header.Get("webhook-signature"), body, time.Now()); err != nil {
			logger.Warn("higgsfield webhook refused", zap.Error(err))
			writeError(w, http.StatusBadRequest, "invalid signature")
			return
		}
		d, err := media.ParseHiggsfieldDelivery(body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid body")
			return
		}
		status, err := d.StatusBody()
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid body")
			return
		}
		if err := box.Put(r.Context(), d.RequestID, status); err != nil {
			logger.Warn("higgsfield webhook not stored; polling will pick the job up", zap.Error(err))
			writeError(w, http.StatusServiceUnavailable, "try again")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// FalWebhook handles POST /api/v1/webhooks/fal: a finished fal job (owner's push-first rule,
// 2026-11-11). The ED25519 signature is checked against fal's published keys (refetched once when
// a key is unknown), then the delivery goes to the push box for whichever pod waits on it. A bad
// signature or body is a 400; a storage failure is a 503 so fal retries, and polling covers the
// job meanwhile.

// onceEvery admits one call per interval (per pod).
type onceEvery struct {
	mu       sync.Mutex
	last     time.Time
	interval time.Duration
}

func (o *onceEvery) Allow() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if now := time.Now(); now.Sub(o.last) >= o.interval {
		o.last = now
		return true
	}
	return false
}

var falRefetch = &onceEvery{interval: time.Minute}

// FalWebhook handles POST /api/v1/webhooks/fal (see the comment above onceEvery).
func FalWebhook(keys *media.FalKeys, box media.PushBox, logger *zap.Logger) http.HandlerFunc {
	if logger == nil {
		logger = zap.NewNop()
	}
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "body too large")
			return
		}
		if keys == nil || box == nil {
			writeError(w, http.StatusServiceUnavailable, "webhooks are not configured")
			return
		}
		reqID, userID := r.Header.Get("X-Fal-Webhook-Request-Id"), r.Header.Get("X-Fal-Webhook-User-Id")
		ts, sig := r.Header.Get("X-Fal-Webhook-Timestamp"), r.Header.Get("X-Fal-Webhook-Signature")
		list, err := keys.Get(r.Context(), false)
		if err == nil {
			err = media.VerifyFalWebhook(list, reqID, userID, ts, sig, body, time.Now())
		}
		if err != nil && falRefetch.Allow() {
			// fal may have rotated its keys: refetch before refusing, at most once a minute per
			// pod, so a stream of forged requests cannot turn into a stream of key fetches.
			if fresh, ferr := keys.Get(r.Context(), true); ferr == nil {
				err = media.VerifyFalWebhook(fresh, reqID, userID, ts, sig, body, time.Now())
			}
		}
		if err != nil {
			logger.Warn("fal webhook refused", zap.Error(err))
			writeError(w, http.StatusBadRequest, "invalid signature")
			return
		}
		id := media.FalDeliveryRequestID(body)
		if id == "" || id != reqID {
			writeError(w, http.StatusBadRequest, "invalid body")
			return
		}
		if err := box.Put(r.Context(), id, body); err != nil {
			logger.Warn("fal webhook not stored; polling will pick the job up", zap.Error(err))
			writeError(w, http.StatusServiceUnavailable, "try again")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// endCardPreviewRequest asks for the end card preview again over its still (no redraw).
type endCardPreviewRequest struct {
	TenantID  string           `json:"tenant_id"`
	VersionID string           `json:"version_id"`
	Format    string           `json:"format"`
	SceneID   string           `json:"scene_id"`
	StillURL  string           `json:"still_url"`
	Headline  string           `json:"headline"`
	Subline   string           `json:"subline"`
	Price     string           `json:"price"`
	CTA       string           `json:"cta"`
	Contacts  []media.Contact  `json:"contacts"`
	Accent    string           `json:"accent"`
	LogoURL   string           `json:"logo_url"`
	LogoPlate media.PlateStyle `json:"logo_plate"`
}

// EndCardPreview handles POST /api/v1/internal/creative/end-card-preview (service key): the
// recompose-only path (owner, 2026-11-24). It lays the end card's words, contacts and logo over
// the still the storyboard already drew and stores the preview; nothing is generated and nothing
// is charged, so the approved stills stay as they are.
func (h *OSHandler) EndCardPreview(w http.ResponseWriter, r *http.Request) {
	if h.storyboards == nil {
		writeError(w, http.StatusServiceUnavailable, "storyboards are not available on this server yet")
		return
	}
	var req endCardPreviewRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, ok := jobIDs(w, req.TenantID, req.VersionID)
	if !ok {
		return
	}
	if _, ok := media.Formats[req.Format]; !ok {
		writeError(w, http.StatusBadRequest, "format must be "+media.FormatsText)
		return
	}
	if !strings.HasPrefix(req.StillURL, "https://") && !strings.HasPrefix(req.StillURL, "http://") {
		writeError(w, http.StatusBadRequest, "still_url must be the end card's stored still")
		return
	}
	accent, err := parseHexColor(req.Accent)
	if err != nil || strings.TrimSpace(req.Headline+req.CTA) == "" {
		writeError(w, http.StatusBadRequest, "an end card needs a headline or CTA and an accent #rrggbb")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	p, err := h.storyboards.ComposeEndCardPreview(ctx, media.EndCardPreviewRequest{TenantID: tenantID, VersionID: req.VersionID,
		Format: req.Format, SceneID: req.SceneID, StillURL: req.StillURL, LogoURL: req.LogoURL,
		Name: strconv.FormatInt(time.Now().Unix(), 36),
		EndCard: media.Overlay{Headline: req.Headline, Subline: req.Subline, Price: req.Price, CTA: req.CTA, Contacts: req.Contacts,
			Accent: accent, Plate: req.LogoPlate}})
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("end card preview failed", zap.String("version_id", req.VersionID), zap.Error(err))
		}
		writeError(w, http.StatusBadGateway, "the end card preview could not be made right now")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"end_card_preview": p})
}

// capUSD is the per-video ceiling: the platform's, lowered by a story episode's own cap when it
// sets a smaller one (0 is no limit on either side).
func capUSD(platform, episode float64) float64 {
	switch {
	case episode <= 0:
		return platform
	case platform <= 0 || episode < platform:
		return episode
	}
	return platform
}

// withBudget is the ceiling with the owner's raise for this video: the higher of the two, the
// raise held to the platform's maximum (most), whatever is sent.
func withBudget(ceiling, budget, most float64) float64 {
	budget = min(budget, most)
	if budget > ceiling {
		return budget
	}
	return ceiling
}

// fullQualityOf is what the ad costs with nothing stepped down for the per-video ceiling, when
// the plan had to step down: the raise the owner can choose (raise_budget_usd, rounded up to the
// next half dollar) and its credits. ok is false when the plan kept full quality.
func (h *OSHandler) fullQualityOf(r *http.Request, reg registry.Registry, areq media.AdRequest, plan media.AdPlan) (usd float64, credits int, ok bool) {
	if len(plan.PlainScenes) == 0 && !plan.EnhanceDropped {
		return 0, 0, false
	}
	full := areq
	full.MaxVideoUSD = media.Policy(r.Context()).MaxRaisedBudgetUSD
	fp, err := h.ads.Plan(r.Context(), full)
	if err != nil || len(fp.PlainScenes) > 0 || fp.EnhanceDropped || fp.CostUSD <= plan.CostUSD {
		return 0, 0, false
	}
	c, err := adCredits(reg, fp)
	if err != nil {
		return 0, 0, false
	}
	return math.Ceil(fp.CostUSD*2) / 2, c, true
}
