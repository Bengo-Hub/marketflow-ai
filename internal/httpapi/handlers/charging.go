package handlers

import (
	"context"
	"strconv"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/registry"
)

// The one place paid work is priced and topped up (owner, 2026-12-05): every path takes its
// price from the registry (a fixed output price, or CreditsForUSD and CostCredits from a route's
// own USD price) and, once the work is made, tops up to its real provider cost through
// registry.Overrun. Charges go through spend (subscriptions-api), so the tenant's credit
// history shows each one with its label.

// prices is the live registry, or the defaults when none is wired (tests).
func (h *OSHandler) prices(ctx context.Context) registry.Registry {
	if h.registry == nil {
		return registry.Defaults()
	}
	return h.registry(ctx)
}

// PriceSource reads the live registry (app registrySource.Get).
type PriceSource func(ctx context.Context) registry.Registry

// fixedPrice is a fee output's registry price, with fallback when no registry is wired or the
// output is missing, so a handler without prices still charges the old amount.
func fixedPrice(ctx context.Context, src PriceSource, key string, fallback int) int {
	if src == nil {
		return registry.Defaults().Price(key, fallback)
	}
	return src(ctx).Price(key, fallback)
}

// WithPrices prices chat turns and lead replies from the registry's chat turn.
func (h *ChatHandler) WithPrices(src PriceSource) *ChatHandler {
	h.prices = src
	return h
}

// turnCredits is the price of one chat turn or lead reply.
func (h *ChatHandler) turnCredits(ctx context.Context) int64 {
	return int64(fixedPrice(ctx, h.prices, registry.ChatTurn, 1))
}

// WithPrices prices a fresh complaint report from the registry.
func (h *AdIntelHandler) WithPrices(src PriceSource) *AdIntelHandler {
	h.prices = src
	return h
}

// turnCredits is the price of one Marketing team request, chat turn or AI help call: the
// registry's chat turn, never a constant in a handler.
func (h *OSHandler) turnCredits(ctx context.Context) int {
	return h.prices(ctx).Price(registry.ChatTurn, 1)
}

// chargeTurnOverrun tops a charged turn up to the real cost of its model calls (a specialist or
// Vera's answer on a premium model), under the turn's own run key.
func (h *OSHandler) chargeTurnOverrun(ctx context.Context, tenantID uuid.UUID, runID, label string, charged int, m *llm.Meter) int {
	if m == nil || charged <= 0 {
		return 0
	}
	_, usd := m.Totals()
	return h.chargeOverrun(ctx, tenantID, "os:"+runID, label, charged, usd)
}

// chargeOverrun charges what finished work still owes on its real provider cost (registry.Overrun)
// and returns the credits taken. chargeKey is the work's own charge key: empty when nothing was
// charged (exempt tenant, free work), and then nothing is topped up. It runs only after the work
// was made, so a failure never pays it, and the work is always kept.
//
// The short balance rule (owner, decision 267): this is the one post-render charge every paid
// path shares, so it asks subscriptions-api to take the balance down to 0 and record the rest as
// owed when the balance does not cover it. The tenant still gets the work; the owed credits show
// on the billing page and the profile credits card, and the next purchase or grant pays them first.
// The quote and the start of the work still refuse a balance that is short.
func (h *OSHandler) chargeOverrun(ctx context.Context, tenantID uuid.UUID, chargeKey, label string, charged int, costUSD float64) int {
	if h.credits == nil || chargeKey == "" {
		return 0
	}
	extra := h.prices(ctx).Overrun(charged, costUSD)
	if extra <= 0 {
		return 0
	}
	ctx = WithAllowOwed(WithBoughtFirst(context.WithoutCancel(ctx)))
	key := media.CostChargeKey(chargeKey)
	dec, err := h.spend(ctx, tenantID, int64(extra), key, label+" (provider cost)")
	if err != nil || !dec.Allowed || dec.Exempt {
		// An unknown answer or an older subscriptions-api: the work is kept and nothing is taken.
		if err != nil || !dec.Allowed {
			h.logger.Warn("post-run credit spend not taken", zap.String("tenant_id", tenantID.String()), zap.String("key", key),
				zap.String("reason", dec.Reason), zap.Error(err))
		}
		return 0
	}
	h.logger.Info("charged up to the real provider cost", zap.String("key", chargeKey), zap.Int("charged", charged),
		zap.Int("extra", extra), zap.Int64("owed", dec.Owed), zap.Float64("cost_usd", costUSD))
	return extra
}

// attemptKey names a charge for one attempt of a version's work. The first attempt keeps the
// old key; a later attempt gets its own, because subscriptions-api answers a key it has seen
// (even one refunded since) as already paid, so a retry after a refund was made for free.
func attemptKey(base string, attempt int) string {
	if attempt <= 1 {
		return base
	}
	return base + ":" + strconv.Itoa(attempt)
}
