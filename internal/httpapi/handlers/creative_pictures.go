package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/costledger"
	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/registry"
)

// maxPictures is the most pictures one request makes; marketflow-api's own limit
// (creative.asset_candidates ai_count) sits at or under it.
const maxPictures = 8

// picturesRequest is marketflow-api's picture picker asking for pictures made with AI.
type picturesRequest struct {
	TenantID string `json:"tenant_id"`
	// JobID names the request: each picture's charge key is picture:<job_id>:<n>, so a repeat of
	// the same job is never charged twice.
	JobID string `json:"job_id"`
	// Prompts are one scene per picture, in plain words.
	Prompts []string        `json:"prompts"`
	Format  string          `json:"format"`
	Tier    string          `json:"tier"`
	Cues    *media.CueRules `json:"local_cues"`
}

// madePicture is one picture in the answer.
type madePicture struct {
	Index   int     `json:"index"`
	Prompt  string  `json:"prompt"`
	JPEG    string  `json:"jpeg_base64"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	SHA256  string  `json:"sha256"`
	Route   string  `json:"route"`
	CostUSD float64 `json:"cost_usd"`
	Credits int     `json:"credits"`
}

// Pictures handles POST /api/v1/internal/creative/pictures (service key): plain photo-style
// pictures of an ad's offering for the Studio's picture picker, made on the poster scene routes
// with the local cue and realism rules, no words drawn. Each picture is charged the poster price
// once (key picture:<job_id>:<n>) and refunded when it could not be made.
func (h *OSHandler) Pictures(w http.ResponseWriter, r *http.Request) {
	if h.posters == nil {
		writeError(w, http.StatusServiceUnavailable, "picture generation is not configured")
		return
	}
	var req picturesRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	if _, err := uuid.Parse(req.JobID); err != nil {
		writeError(w, http.StatusBadRequest, "job_id must be a UUID")
		return
	}
	if req.Format == "" {
		req.Format = "1080x1080"
	}
	if _, ok := media.Formats[req.Format]; !ok {
		writeError(w, http.StatusBadRequest, "format must be "+media.FormatsText)
		return
	}
	if n := len(req.Prompts); n == 0 || n > maxPictures {
		writeError(w, http.StatusBadRequest, "prompts must hold 1 to "+strconv.Itoa(maxPictures)+" scenes")
		return
	}
	for _, p := range req.Prompts {
		if strings.TrimSpace(p) == "" || len([]rune(p)) > 2000 {
			writeError(w, http.StatusBadRequest, "each prompt is required (max 2000 characters)")
			return
		}
	}
	req.Tier = h.premiumTier(r.Context(), tenantID, req.Tier)
	output := registry.Poster
	if req.Tier == media.TierPremium {
		output = registry.PosterPremium
	} else {
		req.Tier = media.TierStandard
	}
	price := 0
	if h.credits != nil {
		if price, err = h.registry(r.Context()).Credits(output); err != nil {
			writeError(w, http.StatusInternalServerError, "picture price is not configured")
			return
		}
	}

	// Charge each picture before it is made; stop at the first one the credits do not cover.
	keys := make([]string, 0, len(req.Prompts))
	credits := make([]int, 0, len(req.Prompts))
	for i := range req.Prompts {
		if h.credits == nil {
			keys, credits = append(keys, ""), append(credits, 0)
			continue
		}
		key := "picture:" + req.JobID + ":" + strconv.Itoa(i)
		dec, err := h.spend(WithBoughtFirst(r.Context()), tenantID, int64(price), key, "Picture made with AI")
		if err != nil {
			h.logger.Warn("picture credit check failed", zap.String("job_id", req.JobID), zap.Error(err))
			break
		}
		if !dec.Allowed {
			break
		}
		if dec.Exempt {
			keys, credits = append(keys, ""), append(credits, 0)
		} else {
			keys, credits = append(keys, key), append(credits, price)
		}
	}
	if len(keys) == 0 {
		writeCreditsExhausted(w, "Not enough AI credits to make pictures. Buy a bundle from your billing page to keep going.")
		return
	}

	ctx, cancel := posterContext(w, r)
	defer cancel()
	out := make([]*madePicture, len(keys))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range keys {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			prompt := media.NeutralPrompt(req.Prompts[i], req.Cues)
			// The picture's own cost is recorded below, so its calls run outside the cost scope.
			res, err := h.posters.Picture(costledger.With(ctx, uuid.Nil, ""), media.PictureRequest{Prompt: prompt, Format: req.Format, Tier: req.Tier})
			if err != nil {
				h.logger.Warn("picture failed", zap.String("job_id", req.JobID), zap.Int("index", i), zap.Error(err))
				return
			}
			if h.costs != nil {
				h.costs.Add(ctx, tenantID, costledger.KindMedia, res.CostUSD)
				h.costs.Count(ctx, tenantID, costledger.KindMedia)
			}
			out[i] = &madePicture{Index: i, Prompt: req.Prompts[i], JPEG: base64.StdEncoding.EncodeToString(res.JPEG),
				Width: res.Width, Height: res.Height, SHA256: res.SHA256, Route: res.Route, CostUSD: res.CostUSD, Credits: credits[i]}
		}(i)
	}
	wg.Wait()
	made := make([]madePicture, 0, len(out))
	charged := 0
	for i, p := range out {
		if p == nil {
			h.refund(r, tenantID, keys[i]) // not made: its credits go back
			continue
		}
		// A picture's scene route and the review's redraws: at least their real cost.
		p.Credits += h.chargeOverrun(r.Context(), tenantID, keys[i], "Picture made with AI", p.Credits, p.CostUSD)
		made = append(made, *p)
		charged += p.Credits
	}
	if len(made) == 0 {
		writeError(w, http.StatusBadGateway, "the pictures could not be made right now; nothing was charged")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pictures": made, "asked": len(req.Prompts),
		"not_covered": len(req.Prompts) - len(keys), "credits_charged": charged})
}

// PictureRefund handles POST /api/v1/internal/creative/pictures/{job_id}/{index}/refund (service
// key, body {"tenant_id"}): marketflow-api was charged for a picture it could not keep, because
// the library filled while the pictures were made or the save failed. The picture's charge goes
// back, and its top-up to the real provider cost when one was taken. Only a picture's own key can
// be refunded here, and a refund is idempotent by key, so a repeat returns nothing more.
func (h *OSHandler) PictureRefund(w http.ResponseWriter, r *http.Request) {
	job, index := chi.URLParam(r, "job_id"), chi.URLParam(r, "index")
	n, nerr := strconv.Atoi(index)
	if _, err := uuid.Parse(job); err != nil || nerr != nil || n < 0 || n >= maxPictures {
		writeError(w, http.StatusBadRequest, "job_id must be a UUID and index a picture number")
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
	if h.credits == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "refunded"})
		return
	}
	key := "picture:" + job + ":" + strconv.Itoa(n)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	if err := h.credits.Refund(ctx, tenantID, key); err != nil {
		h.logger.Error("picture not kept, refund did not go through", zap.String("key", key), zap.Error(err))
		writeError(w, http.StatusServiceUnavailable, "the refund did not go through; try again")
		return
	}
	// Usually no top-up was taken under this key, so a failure here is only logged.
	if err := h.credits.Refund(ctx, tenantID, media.CostChargeKey(key)); err != nil {
		h.logger.Info("no provider cost top-up to refund", zap.String("key", key), zap.Error(err))
	}
	h.logger.Info("picture not kept, refunded", zap.String("key", key), zap.String("tenant_id", tenantID.String()))
	writeJSON(w, http.StatusOK, map[string]string{"status": "refunded"})
}
