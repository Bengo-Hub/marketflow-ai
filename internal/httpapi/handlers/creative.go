package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"image/color"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/registry"
	"github.com/bengobox/marketflow-ai/internal/team"
)

// SetPosters wires the poster pipeline (Sprint 15, creative studio).
func (h *OSHandler) SetPosters(p *media.Posters) { h.posters = p }

// posterRequest is marketflow-api's creative module asking for one poster.
type posterRequest struct {
	TenantID  string        `json:"tenant_id"`
	VersionID string        `json:"version_id"` // CreativeVersion id: the charge key and the file name
	Prompt    string        `json:"prompt"`     // the visual line of the approved copy variant
	PhotoURLs []string      `json:"photo_urls"` // the owner's product photos
	Format    string        `json:"format"`     // 1080x1080 | 1080x1350 | 1080x1920
	Tier      string        `json:"tier"`       // standard | premium
	Palette   posterPalette `json:"palette"`    // hex strings from marketflow-api, or RGB triples
	Accent    string        `json:"accent"`     // brand colour, #rrggbb
	LogoURL   string        `json:"logo_url"`
	Headline  string        `json:"headline"`
	Subline   string        `json:"subline"`
	Price     string        `json:"price"`
	CTA       string        `json:"cta"`
	// Contacts are the real ways to reach the business, drawn with icons under the CTA.
	Contacts []media.Contact `json:"contacts"`
	reviewFacts
	// Charge is false only when the caller already paid for this version.
	Charge bool `json:"charge"`
	// Attempt is marketflow-api's attempt at this version's poster: a later attempt is its own
	// charge (attemptKey), so a poster made again after a refunded failure is paid for.
	Attempt int `json:"attempt"`
	// SceneURL asks for a text-only revision over this stored scene (the
	// scene_url of an earlier poster): no generation and never a charge.
	SceneURL string `json:"scene_url"`
	// Cues are the local cue rules (creative.local_cues) a video's scenes get too: the scene
	// prompt passes media.NeutralPrompt before any image model sees it.
	Cues *media.CueRules `json:"local_cues"`
	// TextCard asks for a branded text card (media/text_card.go): no image model, never a charge.
	TextCard bool `json:"text_card"`
	// Layout, Points and AccentWord pick the compositor layout (media/poster_layout.go); Audience
	// is who the offering is for, shown in the scene (decisions log 164).
	Layout     string   `json:"layout"`
	Points     []string `json:"points"`
	AccentWord string   `json:"accent_word"`
	Audience   string   `json:"audience"`
	// People is the brand market's people (media.Who), resolved by marketflow-api.
	People string `json:"people"`
	// Language is the brief's ad language (en, sw or mix): the words the compositor adds itself,
	// such as the DM note's lead, are drawn in it. The owner's words are drawn as written.
	Language string `json:"language"`
	// OfferingFacts is the brief's offering (api offering_facts.go) for the words check.
	OfferingFacts string `json:"offering_facts"`
	// HeadlineVariants are candidate headlines (a story cover's title, cliffhanger and hook): they
	// are scored with the video hook scorer and the best becomes the headline (Phase 5).
	HeadlineVariants []string `json:"headline_variants,omitempty"`
}

// maxHeadlineVariants caps the variants scored for one poster.
const maxHeadlineVariants = 5

// pickHeadline scores the request's headline variants and sets the best as its headline. Without
// variants (or a scorer) it changes nothing and returns nil. The scorer never fails: a slow or
// failed model falls back to the heuristic inside the hook budget.
func (h *OSHandler) pickHeadline(ctx context.Context, req *posterRequest) []team.HookScore {
	var list []string
	seen := map[string]bool{}
	for _, v := range append([]string{req.Headline}, req.HeadlineVariants...) {
		v = strings.TrimSpace(v)
		if v == "" || seen[strings.ToLower(v)] || len(list) == maxHeadlineVariants {
			continue
		}
		seen[strings.ToLower(v)] = true
		list = append(list, v)
	}
	if len(req.HeadlineVariants) == 0 || len(list) < 2 || h.runtime == nil {
		return nil
	}
	scores, best := h.runtime.ScoreHeadlines(ctx, list, req.Brand, req.OfferingFacts)
	if best >= 0 {
		req.Headline = scores[best].Hook
	}
	return scores
}

// posterOutput is the registry price key of a poster at a tier, after the platform's premium
// default, and the tier it is made at. The quote and the make use it, so they always agree.
func (h *OSHandler) posterOutput(ctx context.Context, tenantID uuid.UUID, asked string) (output, tier string) {
	tier = h.premiumTier(ctx, tenantID, asked)
	if tier == media.TierPremium {
		return registry.PosterPremium, tier
	}
	return registry.Poster, media.TierStandard
}

// posterBudget covers a slow scene route (Seedream edits measured 65 s of
// inference), a fallback and the self-review. It runs past the router's 120 s
// request timeout on purpose: posterContext lifts that cap for these handlers.
const posterBudget = 240 * time.Second

// posterContext gives a poster handler its own posterBudget deadline in place
// of the router's shorter one, and stretches the response write deadline to
// match. The work still stops when the caller hangs up.
func posterContext(w http.ResponseWriter, r *http.Request) (context.Context, context.CancelFunc) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(posterBudget + 15*time.Second))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), posterBudget)
	parent := r.Context()
	stop := context.AfterFunc(parent, func() {
		if errors.Is(parent.Err(), context.Canceled) {
			cancel() // the caller left; a router deadline alone does not stop the work
		}
	})
	return ctx, func() { stop(); cancel() }
}

// Poster handles POST /api/v1/internal/creative/poster (service key). It charges
// the poster price once per version (a retry of the same version is not charged
// again), makes the poster on the best route with fallbacks, and refunds when no
// route could make it.
func (h *OSHandler) Poster(w http.ResponseWriter, r *http.Request) {
	if h.posters == nil {
		writeError(w, http.StatusServiceUnavailable, "poster generation is not configured")
		return
	}
	var req posterRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	if _, err := uuid.Parse(req.VersionID); err != nil {
		writeError(w, http.StatusBadRequest, "version_id must be a UUID")
		return
	}
	if _, ok := media.Formats[req.Format]; !ok {
		writeError(w, http.StatusBadRequest, "format must be "+media.FormatsText)
		return
	}
	// The owner's words pass the team's marketing-laws review before anything is made or charged.
	// Headline variants are scored first, so the words check reads the headline that is drawn.
	headlineScores := h.pickHeadline(r.Context(), &req)
	if !h.posterCopyPasses(w, r, tenantID, req) {
		return
	}
	if req.SceneURL != "" {
		h.recompose(w, r, tenantID, req)
		return
	}
	if req.TextCard {
		h.textCard(w, r, tenantID, req)
		return
	}
	if strings.TrimSpace(req.Prompt) == "" || len([]rune(req.Prompt)) > 2000 {
		writeError(w, http.StatusBadRequest, "prompt is required (max 2000 characters)")
		return
	}
	// The platform owner's tenant gets the premium poster route by default (routing policy).
	var output string
	output, req.Tier = h.posterOutput(r.Context(), tenantID, req.Tier)
	accent, err := parseHexColor(req.Accent)
	if err != nil {
		writeError(w, http.StatusBadRequest, "accent must be a #rrggbb colour")
		return
	}

	chargeKey := ""
	credits := 0
	if req.Charge && h.credits != nil {
		price, err := h.registry(r.Context()).Credits(output)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "poster price is not configured")
			return
		}
		key := attemptKey("render:"+req.VersionID, req.Attempt)
		dec, err := h.spend(WithBoughtFirst(r.Context()), tenantID, int64(price), key, "Poster")
		switch {
		case err != nil:
			h.logger.Warn("poster credit check failed", zap.String("version_id", req.VersionID), zap.Error(err))
			writeError(w, http.StatusServiceUnavailable, "could not check AI credits; nothing was made or charged")
			return
		case !dec.Allowed:
			writeCreditsExhausted(w, "Not enough AI credits for this poster. Buy a bundle from your billing page to keep going.")
			return
		case !dec.Exempt:
			chargeKey, credits = key, price
		}
	}

	ctx, cancel := posterContext(w, r)
	defer cancel()
	res, err := h.posters.Make(ctx, media.PosterRequest{
		TenantID: tenantID, VersionID: req.VersionID, Prompt: media.NeutralPrompt(req.Prompt, req.Cues), PhotoURLs: req.PhotoURLs,
		Format: req.Format, Tier: req.Tier, Palette: [][3]int(req.Palette), LogoURL: req.LogoURL, Brand: req.Brand, Place: req.Place, Audience: req.Audience, People: req.People,
		Overlay: media.Overlay{Headline: req.Headline, Subline: req.Subline, Price: req.Price, CTA: req.CTA, Contacts: req.Contacts, Accent: accent, Plate: req.LogoPlate,
			Layout: req.Layout, Points: req.Points, AccentWord: req.AccentWord, Language: req.Language},
	})
	if err != nil {
		h.refund(r, tenantID, chargeKey)
		h.logger.Warn("poster failed", zap.String("version_id", req.VersionID), zap.Error(err))
		status := http.StatusBadGateway
		if errors.Is(err, media.ErrNoRoute) {
			status = http.StatusServiceUnavailable
		}
		writeError(w, status, "the poster could not be made right now; nothing was charged")
		return
	}
	// The scene route and the review's redraws: at least their real cost.
	credits += h.chargeOverrun(r.Context(), tenantID, chargeKey, "Poster", credits, res.CostUSD)
	out := map[string]any{"poster": res, "credits_charged": credits}
	if len(headlineScores) > 0 {
		out["headline"], out["headline_scores"] = req.Headline, headlineScores
	}
	writeJSON(w, http.StatusOK, out)
}

// creativeQuote is what a set of posters costs against the tenant's credits.
type creativeQuote struct {
	Tier            string           `json:"tier"`
	Format          string           `json:"format,omitempty"`
	Count           int              `json:"count"`
	CreditsEach     int              `json:"credits_each"`
	CreditsNeeded   int              `json:"credits_needed"`
	Balance         int              `json:"balance"` // -1: unlimited or unknown
	Enough          bool             `json:"enough"`
	Shortfall       int              `json:"shortfall"`
	SuggestedBundle *registry.Bundle `json:"suggested_bundle,omitempty"`
	// MaxVideoUSD is the per-video and per-poster provider-cost ceiling in force (platform / media /
	// routing max_video_budget_usd), shown with every quote so the owner sees the cap.
	MaxVideoUSD float64 `json:"max_video_usd"`
}

// CreativeQuote handles GET /api/v1/os/creative/quote?tier=standard|premium&count=N:
// credits for N posters, the balance and, when short, the smallest bundle that
// covers the gap (the pre-buy rule: clients without a plan buy a bundle first).
// Text-only revisions are free and never need a quote.
func (h *OSHandler) CreativeQuote(w http.ResponseWriter, r *http.Request) {
	tenantID, status, msg := tenantFromAuth(r)
	if status != 0 {
		writeError(w, status, msg)
		return
	}
	q := creativeQuote{Count: 1, MaxVideoUSD: media.Policy(r.Context()).MaxVideoUSD, Format: r.URL.Query().Get("format")}
	if n, err := strconv.Atoi(r.URL.Query().Get("count")); err == nil {
		q.Count = n
	}
	if q.Count < 1 || q.Count > 20 {
		writeError(w, http.StatusBadRequest, "count must be 1 to 20")
		return
	}
	// The format is checked like the make checks it; every format costs the same scene, so it
	// never changes the price, but a format the make would refuse is never quoted.
	if q.Format != "" {
		if _, ok := media.Formats[q.Format]; !ok {
			writeError(w, http.StatusBadRequest, "format must be "+media.FormatsText)
			return
		}
	}
	// The same tier the make uses: the platform's premium default included, so the quote shows
	// the price that is charged.
	output, tier := h.posterOutput(r.Context(), tenantID, r.URL.Query().Get("tier"))
	q.Tier = tier
	reg := h.registry(r.Context())
	each, err := reg.Credits(output)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "poster price is not configured")
		return
	}
	// A branded text card has no image model and is never charged (text_card.go).
	if r.URL.Query().Get("text_card") == "true" {
		each = 0
	}
	q.CreditsEach, q.CreditsNeeded = each, each*q.Count
	q.Balance = -1
	if h.credits != nil {
		q.Balance = h.balance(r.Context(), tenantID)
	}
	q.Enough = q.Balance < 0 || q.Balance >= q.CreditsNeeded
	if !q.Enough {
		q.Shortfall = q.CreditsNeeded - q.Balance
		if b, ok := reg.SmallestBundle(q.Shortfall); ok {
			q.SuggestedBundle = &b
		}
	}
	writeJSON(w, http.StatusOK, q)
}

// recompose is the text-only revision: the stored scene with new words, free.
// 410 when the scene was purged with its draft (the caller then asks for a new render).
func (h *OSHandler) recompose(w http.ResponseWriter, r *http.Request, tenantID uuid.UUID, req posterRequest) {
	accent, err := parseHexColor(req.Accent)
	if err != nil {
		writeError(w, http.StatusBadRequest, "accent must be a #rrggbb colour")
		return
	}
	ctx, cancel := posterContext(w, r)
	defer cancel()
	res, err := h.posters.Recompose(ctx, media.PosterRequest{
		TenantID: tenantID, VersionID: req.VersionID, Format: req.Format, LogoURL: req.LogoURL,
		Overlay: media.Overlay{Headline: req.Headline, Subline: req.Subline, Price: req.Price, CTA: req.CTA, Contacts: req.Contacts, Accent: accent, Plate: req.LogoPlate,
			Layout: req.Layout, Points: req.Points, AccentWord: req.AccentWord, Language: req.Language},
	}, req.SceneURL)
	if err != nil {
		h.logger.Warn("recompose failed", zap.String("version_id", req.VersionID), zap.Error(err))
		if errors.Is(err, media.ErrSceneGone) {
			writeError(w, http.StatusGone, "the original image is no longer stored; make a new poster")
			return
		}
		writeError(w, http.StatusBadGateway, "the poster could not be updated right now")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"poster": res, "credits_charged": 0})
}

// textCard draws a branded text card for a post with no picture (owner, 2026-12-03): the brand's
// colours and logo, the post's words, the poster's legibility rules. Free: no image model runs.
func (h *OSHandler) textCard(w http.ResponseWriter, r *http.Request, tenantID uuid.UUID, req posterRequest) {
	if strings.TrimSpace(req.Headline) == "" {
		writeError(w, http.StatusBadRequest, "a text card needs a headline")
		return
	}
	accent, err := parseHexColor(req.Accent)
	if err != nil {
		writeError(w, http.StatusBadRequest, "accent must be a #rrggbb colour")
		return
	}
	ctx, cancel := posterContext(w, r)
	defer cancel()
	res, err := h.posters.TextCard(ctx, media.PosterRequest{
		TenantID: tenantID, VersionID: req.VersionID, Format: req.Format, Palette: [][3]int(req.Palette), LogoURL: req.LogoURL,
		Brand: req.Brand, Place: req.Place,
		Overlay: media.Overlay{Headline: req.Headline, Subline: req.Subline, Price: req.Price, CTA: req.CTA, Contacts: req.Contacts, Accent: accent, Plate: req.LogoPlate},
	})
	if err != nil {
		h.logger.Warn("text card failed", zap.String("version_id", req.VersionID), zap.Error(err))
		writeError(w, http.StatusBadGateway, "the text card could not be made right now; nothing was charged")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"poster": res, "credits_charged": 0})
}

// copyReviewBudget bounds the poster words' review (one small model call) inside the poster budget.
const copyReviewBudget = 15 * time.Second

// posterCopyPasses runs the headline, subline and call to action through the team's
// marketing-laws review (team.ReviewCopy, owner 2026-12-03). A failing claim is a 422
// copy_review with a plain message and the suggested honest lines; nothing is made or charged.
// Without the team or the tenant's facts the words pass, as before.
func (h *OSHandler) posterCopyPasses(w http.ResponseWriter, r *http.Request, tenantID uuid.UUID, req posterRequest) bool {
	return h.copyPasses(w, r, tenantID, req.VersionID, team.CopyLines{Headline: req.Headline, Subline: req.Subline, CTA: req.CTA, Facts: firstNonEmpty(req.OfferingFacts, req.Prompt)})
}

// copyPasses is the words review for posters, moving posters and video ads' on-screen words
// (decisions log 179): one small model call before anything is made or charged, the same 422
// copy_review answer on a failing claim.
func (h *OSHandler) copyPasses(w http.ResponseWriter, r *http.Request, tenantID uuid.UUID, versionID string, lines team.CopyLines) bool {
	if h.runtime == nil || h.source == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), copyReviewBudget)
	defer cancel()
	tc, err := h.source.Load(ctx, tenantID)
	if err != nil {
		h.logger.Warn("copy review skipped: no tenant facts", zap.String("version_id", versionID), zap.Error(err))
		return true
	}
	v := h.runtime.ReviewCopy(ctx, tc, lines)
	if v.OK {
		return true
	}
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": v.Message, "code": "copy_review",
		"claim": v.Claim, "reason": v.Reason, "honest": v.Honest})
	return false
}

// parseHexColor reads #rrggbb; empty means the default accent.
func parseHexColor(s string) (color.RGBA, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if s == "" {
		return color.RGBA{}, nil
	}
	if len(s) != 6 {
		return color.RGBA{}, errors.New("bad colour")
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return color.RGBA{}, err
	}
	return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 0xff}, nil
}

// reviewFacts are the brand facts every creative request carries: whose picture it is and where
// the business is, for the self-review (media/review.go), and how its logo is backed.
type reviewFacts struct {
	// LogoPlate is how logos are backed (creative.logo_plate_* settings and the brand colours).
	LogoPlate media.PlateStyle `json:"logo_plate"`
	Brand     string           `json:"brand"`
	Place     string           `json:"place"`
}
