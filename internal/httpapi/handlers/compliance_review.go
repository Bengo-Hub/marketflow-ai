package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/team"
)

// The compliance gate's two questions from marketflow-api (service key; owner, 2026-12-26): are
// these words fit to go out, and what does this uploaded file say. Both are free for the business.

const (
	complianceBudget = 25 * time.Second
	mediaWordsBudget = 60 * time.Second
)

// ComplianceReview handles POST /api/v1/internal/os/compliance-review {tenant_id, lines: [{key,
// text}], offering, facts}. 200 is the verdict (team.ComplianceVerdict); 503 when the business's
// own rules could not be read, as a review without its banned claims would pass too much.
func (h *OSHandler) ComplianceReview(w http.ResponseWriter, r *http.Request) {
	if h.runtime == nil || h.source == nil {
		writeError(w, http.StatusServiceUnavailable, "the review is not configured")
		return
	}
	var req struct {
		TenantID string            `json:"tenant_id"`
		Lines    []team.ReviewLine `json:"lines"`
		Offering string            `json:"offering"`
		Facts    string            `json:"facts"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), complianceBudget)
	defer cancel()
	tc, err := h.source.Load(ctx, tenantID)
	if err != nil {
		h.logger.Warn("compliance review: no tenant facts", zap.String("tenant_id", req.TenantID), zap.Error(err))
		writeError(w, http.StatusServiceUnavailable, "the business's rules could not be read; try again")
		return
	}
	v := h.runtime.ReviewCompliance(ctx, tc, team.ComplianceInput{Lines: req.Lines, Offering: req.Offering, Facts: req.Facts})
	if !v.Full {
		h.logger.Warn("compliance review without the model", zap.String("tenant_id", req.TenantID), zap.String("status", v.Status))
	}
	writeJSON(w, http.StatusOK, v)
}

// MediaWords handles POST /api/v1/internal/os/media-words {tenant_id, url, video}: the words one of
// the tenant's stored files shows (media.MediaWords). 400 for a file that is not theirs, 503 when
// it cannot be read right now.
func (h *OSHandler) MediaWords(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenantID string `json:"tenant_id"`
		URL      string `json:"url"`
		Video    bool   `json:"video"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil || strings.TrimSpace(req.URL) == "" {
		writeError(w, http.StatusBadRequest, "tenant_id and url are required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), mediaWordsBudget)
	defer cancel()
	out, err := media.ReadWords(ctx, h.posters, h.ads, tenantID, req.URL, req.Video)
	switch {
	case errors.Is(err, media.ErrReframeSource):
		writeError(w, http.StatusBadRequest, "this file is not one of the business's own")
	case err != nil:
		h.logger.Warn("media words not read", zap.String("tenant_id", req.TenantID), zap.Bool("video", req.Video), zap.Error(err))
		writeError(w, http.StatusServiceUnavailable, "the file could not be read right now")
	default:
		writeJSON(w, http.StatusOK, out)
	}
}
