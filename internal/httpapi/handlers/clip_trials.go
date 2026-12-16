package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/bengobox/marketflow-ai/internal/costledger"
	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// SetClipTrials wires the clip model comparisons (nil: not available here).
func (h *OSHandler) SetClipTrials(t *media.ClipTrials) { h.trials = t }

// ClipTrials handles GET /api/v1/internal/creative/clip-trials (service key): the models a
// comparison can run with their cost, the cost limit and the last comparisons, newest first.
func (h *OSHandler) ClipTrials(w http.ResponseWriter, r *http.Request) {
	if !h.trials.Ready() {
		writeError(w, http.StatusServiceUnavailable, "clip comparisons are not available on this server yet")
		return
	}
	trials, err := h.trials.List(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "the comparisons could not be read right now")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": media.ClipCandidates(), "seconds": media.ClipTrialSeconds,
		"max_usd": h.trials.MaxUSD(), "trials": trials})
}

type clipTrialRequest struct {
	TenantID  string   `json:"tenant_id"`
	SceneURL  string   `json:"scene_url"`
	Prompt    string   `json:"prompt"`
	Endpoints []string `json:"endpoints"`
}

// StartClipTrial handles POST /api/v1/internal/creative/clip-trials (service key): starts a
// comparison and answers 202 with it; the caller reads ClipTrials until it is done. The provider
// cost is the platform's, recorded against the tenant sent.
func (h *OSHandler) StartClipTrial(w http.ResponseWriter, r *http.Request) {
	if !h.trials.Ready() {
		writeError(w, http.StatusServiceUnavailable, "clip comparisons are not available on this server yet")
		return
	}
	var req clipTrialRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	if !strings.HasPrefix(req.SceneURL, "https://") {
		writeError(w, http.StatusBadRequest, "the picture must be an https link")
		return
	}
	if p := strings.TrimSpace(req.Prompt); p == "" || len([]rune(p)) > 1000 {
		writeError(w, http.StatusBadRequest, "describe the motion in up to 1000 characters")
		return
	}
	trial, err := h.trials.Start(r.Context(), media.ClipTrialRequest{TenantID: tenantID, SceneURL: req.SceneURL, Prompt: req.Prompt, Endpoints: req.Endpoints},
		func(usd float64) {
			if h.costs == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			h.costs.Add(ctx, tenantID, costledger.KindMedia, usd)
		})
	switch {
	case errors.Is(err, media.ErrTrialModels), errors.Is(err, media.ErrTrialCost), errors.Is(err, media.ErrTrialFunds):
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), "media: "))
	case errors.Is(err, media.ErrJobsBusy):
		writeError(w, http.StatusTooManyRequests, strings.TrimPrefix(err.Error(), "media: "))
	case err != nil:
		h.logger.Warn("clip comparison not started", zap.Error(err))
		writeError(w, http.StatusServiceUnavailable, "the comparison could not be started right now")
	default:
		writeJSON(w, http.StatusAccepted, trial)
	}
}
