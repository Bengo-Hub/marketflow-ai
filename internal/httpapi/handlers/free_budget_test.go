package handlers

import (
	"context"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/chatallowance"
	"github.com/google/uuid"
)

// Free turns follow the plan until the month's free use has cost the budget, then stop.
func TestFreeTurnsStopWhenTheBudgetIsUsed(t *testing.T) {
	budget := FreeBudget{SpentKES: 100, BudgetKES: 375}
	h := (&ChatHandler{}).WithFreeBudget(func(context.Context, uuid.UUID) (FreeBudget, bool) { return budget, true })
	h.planTurns = func(context.Context, uuid.UUID) int { return 30 }
	if got := h.freeTurns(context.Background(), uuid.New()); got != 30 {
		t.Fatalf("under budget: %d free turns, want the plan's 30", got)
	}
	budget.SpentKES = 375
	if got := h.freeTurns(context.Background(), uuid.New()); got != chatallowance.NoFreeTurns {
		t.Fatalf("budget used: %d free turns, want none", got)
	}
	budget.BudgetKES = 0 // the platform tenant: no budget
	if got := h.freeTurns(context.Background(), uuid.New()); got != 30 {
		t.Fatalf("no budget: %d free turns, want the plan's 30", got)
	}
}
