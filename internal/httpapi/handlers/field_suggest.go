package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/team"
)

type fieldSuggestRequest struct {
	Field    string            `json:"field"`
	Form     map[string]string `json:"form"`
	Language string            `json:"language"`
}

// FieldSuggest handles POST /api/v1/os/field-suggest: "Generate with AI" for one field of the
// public profile or brand context (owner, 2026-11-11). It runs on the free model tier and counts
// against the business's free daily AI allowance, then a credit (takeAITurn, owner 2026-12-02);
// nothing is saved.
func (h *OSHandler) FieldSuggest(w http.ResponseWriter, r *http.Request) {
	tenantID, status, msg := tenantFromAuth(r)
	if status != 0 {
		writeError(w, status, msg)
		return
	}
	if h.runtime == nil {
		writeError(w, http.StatusServiceUnavailable, "the assistant is not configured")
		return
	}
	var req fieldSuggestRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Form) > 30 {
		writeError(w, http.StatusBadRequest, "too many form fields")
		return
	}
	if !h.takeAITurn(w, r, tenantID, "Generate with AI") {
		return
	}
	h.suggestField(w, r, tenantID, req)
}

// internalFields are the fields marketflow-api's worker may ask for with the service key: the ad
// material the auto-optimiser adds, the hashtags a post is tuned with and the presence profile's
// bios (growth plan Phase 7), the headline of a Meta boost that has none (owner, 2026-12-08), its
// text and the interests its audience starts from. The text was missing here until 2026-12-28, so
// every Boost form opened with an empty or bare text; TestInternalFields holds the list. Also the
// message a person sends to a lead who went quiet (the daily follow-up tasks).
var internalFields = map[string]bool{"ad_headline": true, "ad_long_headline": true, "ad_description": true, "post_hashtags": true,
	"search_theme": true, "review_reply": true, "presence_bio_short": true, "presence_bio_medium": true, "presence_bio_long": true,
	"meta_ad_headline": true, "meta_primary_text": true, "meta_interests": true, "gbp_update": true,
	"follow_up_message": true}

// InternalFieldSuggest handles POST /api/v1/internal/os/field-suggest (service key) for a named
// tenant: the same free-tier writer and checks as FieldSuggest, for the auto-optimiser and post
// tuning (owner, 2026-11-30). Nothing is saved here.
func (h *OSHandler) InternalFieldSuggest(w http.ResponseWriter, r *http.Request) {
	if h.runtime == nil {
		writeError(w, http.StatusServiceUnavailable, "the assistant is not configured")
		return
	}
	var req struct {
		fieldSuggestRequest
		TenantID string `json:"tenant_id"`
		// Charge counts a broadcast copy field against the tenant's free AI turns, then a credit,
		// as the owner's own "Generate with AI" does. notifications-api leaves it off for the platform.
		Charge bool `json:"charge"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id is required")
		return
	}
	field := strings.TrimSpace(req.Field)
	broadcast := team.BroadcastFields[field]
	if !(internalFields[field] || broadcast) || len(req.Form) > 30 {
		writeError(w, http.StatusBadRequest, "this field cannot be generated here")
		return
	}
	if broadcast && req.Charge && !h.takeAITurn(w, r, tenantID, "Broadcast copy with AI") {
		return
	}
	h.suggestField(w, r, tenantID, req.fieldSuggestRequest)
}

func (h *OSHandler) suggestField(w http.ResponseWriter, r *http.Request, tenantID uuid.UUID, req fieldSuggestRequest) {
	out, err := h.runtime.SuggestField(r.Context(), team.FieldSuggestRequest{
		TenantID: tenantID, Field: strings.TrimSpace(req.Field), Form: req.Form, Language: req.Language,
	})
	switch {
	case errors.Is(err, team.ErrUnknownField):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, team.ErrSuggestionBlocked):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case err != nil:
		h.logger.Warn("field suggestion failed", zap.String("field", req.Field), zap.Error(err))
		writeError(w, http.StatusBadGateway, "the assistant could not write this field just now; try again")
	default:
		writeJSON(w, http.StatusOK, out)
	}
}
