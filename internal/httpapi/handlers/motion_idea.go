package handlers

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/compliance"
	"github.com/bengobox/marketflow-ai/internal/costledger"
	"github.com/bengobox/marketflow-ai/internal/media"
)

// MotionIdea handles POST /api/v1/internal/creative/motion-idea (service key): the movement the
// "Make it move" box starts with, written from the poster itself, the brand context and what the
// poster advertises (owner, 2026-12-28), and the parts of the poster that stay as printed. It is
// free for the business; marketflow-api keeps the answer with the poster, so a poster is read once.
func (h *OSHandler) MotionIdea(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenantID string `json:"tenant_id"`
		ImageURL string `json:"image_url"`
		Business string `json:"business"`
		Offering string `json:"offering"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	if !strings.HasPrefix(req.ImageURL, "https://") && !strings.HasPrefix(req.ImageURL, "http://") {
		writeError(w, http.StatusBadRequest, "image_url must be an http(s) link")
		return
	}
	if h.clips == nil {
		writeError(w, http.StatusServiceUnavailable, "video is not available on this server yet")
		return
	}
	brief := media.PosterBrief{Business: strings.TrimSpace(req.Business), Offering: strings.TrimSpace(req.Offering)}
	if h.source != nil {
		if tc, lerr := h.source.Load(r.Context(), tenantID); lerr == nil {
			brief.Context = strings.TrimSpace(tc.MarketingContext + "\n" + compliance.PromptRules(tc.BusinessType))
		} else {
			h.logger.Warn("motion idea: no brand context", zap.String("tenant_id", req.TenantID), zap.Error(lerr))
		}
	}
	read, err := h.clips.Read(r.Context(), req.ImageURL, brief)
	if err != nil {
		h.logger.Warn("motion idea not written", zap.String("tenant_id", req.TenantID), zap.Error(err))
		writeError(w, http.StatusBadGateway, "the poster could not be read just now")
		return
	}
	if h.costs != nil {
		h.costs.Add(r.Context(), tenantID, costledger.KindMedia, read.CostUSD)
	}
	writeJSON(w, http.StatusOK, read)
}
