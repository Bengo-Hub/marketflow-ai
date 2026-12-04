package handlers

import (
	"context"

	"github.com/bengobox/marketflow-ai/internal/chatallowance"
	"github.com/google/uuid"
)

// FreeBudget is a tenant's free-use budget this month (owner, 2026-12-04): what its free turns
// have cost the platform so far and the most they may cost (marketflow-api ai.free_use_budget,
// a share of the plan price). BudgetKES 0 means no budget (the platform tenant).
type FreeBudget struct {
	SpentKES  float64 `json:"free_budget_used_kes"`
	BudgetKES float64 `json:"free_budget_kes"`
}

// Reached reports a budget that is used up.
func (b FreeBudget) Reached() bool { return chatallowance.OverBudget(b.SpentKES, b.BudgetKES) }

// WithFreeBudget stops the free turns for the rest of the month once the tenant's free use has
// cost its budget; turns then use credits like any turn past the free ones. nil keeps no budget.
func (h *ChatHandler) WithFreeBudget(f func(ctx context.Context, tenantID uuid.UUID) (FreeBudget, bool)) *ChatHandler {
	h.freeBudget = f
	return h
}

// budget reads the tenant's free-use budget; ok is false when there is none or it could not be
// read (the free turns then follow the plan alone).
func (h *ChatHandler) budget(ctx context.Context, tenantID uuid.UUID) (FreeBudget, bool) {
	if h.freeBudget == nil {
		return FreeBudget{}, false
	}
	return h.freeBudget(ctx, tenantID)
}

// freeTurns is the tenant's free turns a day: its plan's, or none once its free-use budget for
// the month is used up.
func (h *ChatHandler) freeTurns(ctx context.Context, tenantID uuid.UUID) int {
	if b, ok := h.budget(ctx, tenantID); ok && b.Reached() {
		return chatallowance.NoFreeTurns
	}
	if h.planTurns != nil {
		return h.planTurns(ctx, tenantID)
	}
	return 0
}
