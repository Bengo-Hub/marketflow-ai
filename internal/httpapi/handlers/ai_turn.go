package handlers

import (
	"net/http"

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
	if !h.chatFree.left(ctx, tenantID) && h.credits != nil && h.balance(ctx, tenantID) == 0 {
		writeJSON(w, http.StatusPaymentRequired, map[string]any{
			"error": "credits_exhausted", "message": "Your free AI turns for today are used up and there are no AI credits left. Buy a bundle from your billing page to keep going.",
		})
		return false
	}
	if !h.chatFree.count(ctx, tenantID) {
		_, _ = h.chargeQuiet(ctx, tenantID, 1, "os:help:"+uuid.NewString(), what)
	}
	return true
}
