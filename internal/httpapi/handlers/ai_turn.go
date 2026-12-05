package handlers

import (
	"net/http"

	"github.com/bengobox/marketflow-ai/internal/costledger"
	"github.com/google/uuid"
)

// takeAITurn counts one small AI help call (Generate with AI on a form field, an agent draft, a
// remix read) against the business's free daily AI allowance, the same allowance chat and Vera's
// own answers use (owner, 2026-12-02: those calls were never counted). Past the free turns it
// charges one credit, like a chat turn; with no free turn and no credits it answers 402 and the
// call does not run. Without the allowance wired (tests, a service call) nothing is counted.
func (h *OSHandler) takeAITurn(w http.ResponseWriter, r *http.Request, tenantID uuid.UUID, what string) bool {
	if h.chatFree == nil {
		return true
	}
	ctx := r.Context()
	left := h.chatFree.left(ctx, tenantID)
	if !left && h.credits != nil && h.balance(ctx, tenantID) == 0 {
		writeCreditsExhausted(w, "Your free AI turns are used up (for today, or for this month once their cost reached your plan's free share) and there are no AI credits left. Buy a bundle from your billing page to keep going.")
		return false
	}
	// A free help call is costed as free use and kept on the cheaper models (costledger,
	// llm.Policy.FreeTurnClass).
	costledger.SetTenant(ctx, tenantID)
	if left {
		costledger.SetKind(ctx, costledger.KindHelpFree)
	} else {
		costledger.SetKind(ctx, costledger.KindHelpPaid)
	}
	costledger.CountUnit(ctx)
	if !h.chatFree.count(ctx, tenantID) {
		_, _ = h.chargeQuiet(ctx, tenantID, int64(h.turnCredits(ctx)), "os:help:"+uuid.NewString(), what)
	}
	return true
}
