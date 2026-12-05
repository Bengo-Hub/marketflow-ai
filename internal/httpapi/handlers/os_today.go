package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/team"
)

// todayPromptsRequest is marketflow-api's ask for one business's ideas of the day.
type todayPromptsRequest struct {
	TenantID     string               `json:"tenant_id"`
	Date         string               `json:"date"`
	Count        int                  `json:"count"`
	ModelClass   string               `json:"model_class"`
	Shared       bool                 `json:"shared"`
	BusinessType string               `json:"business_type"`
	Offerings    []team.TodayOffering `json:"offerings"`
	MarketFacts  []string             `json:"market_facts"`
	Language     string               `json:"language"`
	Place        string               `json:"place"`
	// StoryCount asks for story ideas too (plan feature marketflow_story_ideas); 0 writes none.
	StoryCount int `json:"story_count"`
}

// TodayPrompts handles POST /api/v1/internal/os/today-prompts (S2S): the Marketing Manager, the
// Research Analyst and the Strategist write the day's "Made for you today" ideas in one call.
// marketflow-api decides who gets them and caches the set for the day; no credit is charged (a
// bounded background call, one a business a day).
func (h *OSHandler) TodayPrompts(w http.ResponseWriter, r *http.Request) {
	var req todayPromptsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil && !req.Shared {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	if len(req.Offerings) > 40 {
		req.Offerings = req.Offerings[:40]
	}
	if len(req.MarketFacts) > 20 {
		req.MarketFacts = req.MarketFacts[:20]
	}
	res, err := h.runtime.TodayPrompts(r.Context(), team.TodayRequest{
		TenantID: tenantID, Date: req.Date, Count: req.Count, ModelClass: req.ModelClass, Shared: req.Shared,
		BusinessType: req.BusinessType, Offerings: req.Offerings, MarketFacts: req.MarketFacts, Language: req.Language, Place: req.Place,
		StoryCount: req.StoryCount,
	})
	if err != nil {
		h.logger.Warn("today's ideas not written", zap.String("tenant_id", req.TenantID), zap.Error(err))
		cost := 0.0
		if res != nil {
			cost = res.CostUSD
		}
		status := http.StatusBadGateway
		if errors.Is(err, team.ErrNoTodayIdeas) {
			status = http.StatusUnprocessableEntity
		}
		writeJSON(w, status, map[string]any{"error": err.Error(), "cost_usd": cost})
		return
	}
	writeJSON(w, http.StatusOK, res)
}
