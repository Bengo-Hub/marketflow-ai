package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/ownerverify"
)

// OwnerVerifyHandler is the widget's owner check (plan A5/C3): an account owner of the tenant's
// own product (Hadia) proves their phone or email with a code, and the chat then knows whose
// account it is talking about. The product sends the code and keeps the accounts; the token it
// returns goes back to the widget, which sends it with each chat message as owner_token.
type OwnerVerifyHandler struct {
	client *ownerverify.Client
	logger *zap.Logger
}

// NewOwnerVerifyHandler builds the handler.
func NewOwnerVerifyHandler(client *ownerverify.Client, logger *zap.Logger) *OwnerVerifyHandler {
	return &OwnerVerifyHandler{client: client, logger: logger.Named("owner-verify")}
}

type ownerVerifyBody struct {
	Phone       string `json:"phone"`
	Email       string `json:"email"`
	ChallengeID string `json:"challenge_id"`
	Code        string `json:"code"`
}

func readOwnerVerifyBody(w http.ResponseWriter, r *http.Request) (ownerVerifyBody, bool) {
	var in ownerVerifyBody
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
	if err != nil || json.Unmarshal(raw, &in) != nil {
		writeError(w, http.StatusBadRequest, "send your phone number or email")
		return in, false
	}
	in.Phone = strings.TrimSpace(in.Phone)
	in.Email = strings.TrimSpace(in.Email)
	if in.Phone == "" && in.Email == "" || len(in.Phone) > 32 || len(in.Email) > 254 {
		writeError(w, http.StatusBadRequest, "send your phone number or email")
		return in, false
	}
	return in, true
}

// Start handles POST /api/v1/public/owner-verify/start {phone | email}: a code to the owner's own
// phone (WhatsApp) or email. The answer is the same whether or not the contact has an account.
func (h *OwnerVerifyHandler) Start(w http.ResponseWriter, r *http.Request) {
	slug, ok := widgetSlug(w, r)
	if !ok {
		return
	}
	in, ok := readOwnerVerifyBody(w, r)
	if !ok {
		return
	}
	ch, err := h.client.Start(r.Context(), slug, in.Phone, in.Email, remoteIP(r))
	if !h.answer(w, err) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ch)
}

// Check handles POST /api/v1/public/owner-verify/check {challenge_id, code, phone | email} and
// returns {owner_token, expires_in, first_name} for the widget to keep for this chat.
func (h *OwnerVerifyHandler) Check(w http.ResponseWriter, r *http.Request) {
	slug, ok := widgetSlug(w, r)
	if !ok {
		return
	}
	in, ok := readOwnerVerifyBody(w, r)
	if !ok {
		return
	}
	if in.ChallengeID == "" || in.Code == "" || len(in.ChallengeID) > 64 || len(in.Code) > 12 {
		writeError(w, http.StatusBadRequest, "send the code you received")
		return
	}
	v, err := h.client.Check(r.Context(), slug, in.ChallengeID, in.Code, in.Phone, in.Email)
	if !h.answer(w, err) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"owner_token": v.Token, "expires_in": v.ExpiresIn, "first_name": v.Summary.FirstName,
	})
}

// answer writes the refusal for err and reports whether the caller may go on.
func (h *OwnerVerifyHandler) answer(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, ownerverify.ErrOff):
		writeError(w, http.StatusNotFound, "account checks are not available here")
	case errors.Is(err, ownerverify.ErrRefused):
		writeError(w, http.StatusUnprocessableEntity, "that code does not match, ask for a new one")
	default:
		h.logger.Warn("owner verify failed", zap.Error(err))
		writeError(w, http.StatusBadGateway, "we could not check that right now, please try again")
	}
	return false
}
