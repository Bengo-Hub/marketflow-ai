package handlers

import (
	"net/http"
	"strings"
)

// modelPrice is one text model's list price in USD per million tokens.
type modelPrice struct {
	Input  float64 `json:"input_usd_per_m"`
	Output float64 `json:"output_usd_per_m"`
}

// ModelPrices handles GET /api/v1/internal/models/prices?provider=openai&models=a,b (service key):
// the price of each model in the routing policy in force, which is also what every call is costed
// at. A model no price family names is left out, so the console says the price is not known.
func (h *OSHandler) ModelPrices(w http.ResponseWriter, r *http.Request) {
	provider := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	models := strings.Split(r.URL.Query().Get("models"), ",")
	if provider == "" || len(models) > 20 {
		writeError(w, http.StatusBadRequest, "provider and 1 to 20 models required")
		return
	}
	if h.router == nil {
		writeError(w, http.StatusServiceUnavailable, "prices are not available on this server")
		return
	}
	policy := h.router.Policy(r.Context())
	out := map[string]modelPrice{}
	for _, m := range models {
		if m = strings.TrimSpace(m); m != "" && policy.PriceListed(provider, m) {
			p := policy.PriceFor(provider, m)
			out[m] = modelPrice{Input: p.In, Output: p.Out}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"prices": out})
}
