package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ChargeCredits handles POST /api/v1/internal/credits/charge (S2S, marketflow-api): spends AI
// credits for work marketflow-api starts, such as a paid ad launch (Sprint 18), through the same
// subscriptions-api spender as every other charge. The key makes a repeat call free, so a retried
// launch is never charged twice.
func (h *OSHandler) ChargeCredits(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenantID    string `json:"tenant_id"`
		Units       int64  `json:"units"`
		Key         string `json:"key"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tid, err := uuid.Parse(req.TenantID)
	if err != nil || req.Units <= 0 || req.Units > 1000 || strings.TrimSpace(req.Key) == "" {
		writeError(w, http.StatusBadRequest, "tenant_id, units (1 to 1000) and key are required")
		return
	}
	if h.credits == nil {
		writeJSON(w, http.StatusOK, CreditDecision{Allowed: true, Exempt: true})
		return
	}
	dec, err := h.spend(r.Context(), tid, req.Units, req.Key, req.Description)
	if err != nil {
		h.logger.Warn("internal credit charge failed", zap.String("tenant_id", tid.String()), zap.Error(err))
		writeError(w, http.StatusServiceUnavailable, "AI credits could not be checked right now")
		return
	}
	writeJSON(w, http.StatusOK, dec)
}

// CreditsExhaustedCode is the one error code for work refused because the business has no AI
// credits left. marketflow-api and the UI read it to show the Buy AI credits prompt.
const CreditsExhaustedCode = "credits_exhausted"

// creditsUsedUp is the default message of a credits refusal.
const creditsUsedUp = "AI credits are used up. Buy a bundle from your billing page to keep going."

// writeCreditsExhausted answers every refusal for lack of AI credits the same way: 402 with
// {"error":"credits_exhausted","message":...}. An empty message uses the default.
func writeCreditsExhausted(w http.ResponseWriter, message string) {
	if strings.TrimSpace(message) == "" {
		message = creditsUsedUp
	}
	writeJSON(w, http.StatusPaymentRequired, map[string]any{"error": CreditsExhaustedCode, "message": message})
}

// CreditBalanceInternal handles GET /api/v1/internal/credits/balance?tenant_id= (S2S,
// marketflow-api): the tenant's spendable AI credits, read only, so paid work is refused before
// it is accepted instead of failing later. balance is -1 when there is no limit (an exempt
// tenant, an unlimited plan) or it could not be read; exhausted is true only at a known 0.
func (h *OSHandler) CreditBalanceInternal(w http.ResponseWriter, r *http.Request) {
	tid, err := uuid.Parse(r.URL.Query().Get("tenant_id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id is required")
		return
	}
	bal := -1
	if h.credits != nil {
		bal = h.balance(r.Context(), tid)
	}
	paid, trial := h.paidBalance(r.Context(), tid, bal)
	writeJSON(w, http.StatusOK, map[string]any{"balance": bal, "exhausted": bal == 0, "paid_balance": paid, "trial": trial,
		"paid_exhausted": paid == 0})
}

// paidBalance is what media and paid models may use: bought credits only on a trial (owner,
// 2026-12-03). -1 when unlimited; fallback when it could not be read.
func (h *OSHandler) paidBalance(ctx context.Context, tenantID uuid.UUID, fallback int) (paid int, trial bool) {
	p, ok := h.credits.(interface {
		PaidBalance(context.Context, uuid.UUID) (int64, bool, bool, error)
	})
	if !ok {
		return fallback, false
	}
	n, trial, unlimited, err := p.PaidBalance(ctx, tenantID)
	switch {
	case err != nil:
		return fallback, false
	case unlimited:
		return -1, trial
	}
	return int(n), trial
}

// ForecastCredits handles POST /api/v1/internal/credits/forecast (S2S, marketflow-api): what one
// registry output costs now against the tenant's balance, and the smallest covering bundle when
// short (Sprint 20). Nothing is spent. A balance that cannot be read reports -1 and enough, because
// the charge itself still refuses a spend that does not fit.
func (h *OSHandler) ForecastCredits(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TenantID string `json:"tenant_id"`
		Output   string `json:"output"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tid, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id is required")
		return
	}
	reg := h.registry(r.Context())
	price, err := reg.Credits(req.Output)
	if err != nil {
		writeError(w, http.StatusBadRequest, "unknown output")
		return
	}
	q := creativeQuote{Count: 1, CreditsEach: price, CreditsNeeded: price, Balance: -1}
	if h.credits != nil {
		q.Balance = h.balance(r.Context(), tid)
	}
	q.Enough = q.Balance < 0 || q.Balance >= price
	if !q.Enough {
		q.Shortfall = price - q.Balance
		if b, ok := reg.SmallestBundle(q.Shortfall); ok {
			q.SuggestedBundle = &b
		}
	}
	writeJSON(w, http.StatusOK, q)
}
