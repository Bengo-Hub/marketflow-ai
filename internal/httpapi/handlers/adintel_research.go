package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/bengobox/marketflow-ai/internal/adintel"
	"github.com/bengobox/marketflow-ai/internal/llm"
)

// researchClass is the model class of the research feed: the scan's summary class (nano unless
// the adintel/serpapi row says otherwise), so it runs on the free tier with the router's fallback.
func (h *AdIntelHandler) researchClass(r *http.Request) llm.Class {
	if h.searcher == nil {
		return llm.Nano
	}
	return h.searcher.SummaryClass(r.Context())
}

// NewFacts handles POST /api/v1/internal/adintel/new-facts {tenant_id, existing, candidates}
// (S2S, the weekly research feed): which candidates say something new. It always answers 200;
// checked is false when no model answered, and the caller keeps its own text check alone.
func (h *AdIntelHandler) NewFacts(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenantID   string   `json:"tenant_id"`
		Existing   []string `json:"existing"`
		Candidates []string `json:"candidates"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "existing and candidates are required")
		return
	}
	if len(req.Candidates) > adintel.MaxResearchItems {
		req.Candidates = req.Candidates[:adintel.MaxResearchItems]
	}
	keep, ok := adintel.NewFacts(r.Context(), h.models, h.researchClass(r), req.Existing, req.Candidates)
	if !ok {
		keep = []int{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"new": keep, "checked": ok})
}

// BrandSuggest handles POST /api/v1/internal/adintel/brand-suggest {tenant_id, brief, facts,
// earlier, max} (S2S, the weekly research feed): proposed brand context edits for the owner to
// approve. It always answers 200; checked is false when no model answered.
func (h *AdIntelHandler) BrandSuggest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenantID string         `json:"tenant_id"`
		Brief    map[string]any `json:"brief"`
		Facts    []string       `json:"facts"`
		Earlier  []string       `json:"earlier"`
		Max      int            `json:"max"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "brief and facts are required")
		return
	}
	list, ok := adintel.SuggestBrand(r.Context(), h.models, h.researchClass(r), req.Brief, req.Facts, req.Earlier, req.Max)
	if !ok {
		list = []adintel.BrandSuggestion{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"suggestions": list, "checked": ok})
}
