package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/bengobox/marketflow-ai/internal/agent/tools"
	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/chatallowance"
	"github.com/bengobox/marketflow-ai/internal/chatlead"
	"github.com/bengobox/marketflow-ai/internal/compliance"
	"github.com/bengobox/marketflow-ai/internal/costledger"
	"github.com/bengobox/marketflow-ai/internal/guardrail"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/ownerverify"
	"github.com/bengobox/marketflow-ai/internal/rag"
	"github.com/bengobox/marketflow-ai/internal/sessions"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ChatHandler handles AI chat HTTP requests.
type ChatHandler struct {
	pipeline *rag.Pipeline
	sessions *sessions.Service
	credits  CreditSpender
	logger   *zap.Logger
	// suggestFAQ passes an answer rated helpful on as an FAQ suggestion; nil turns it off.
	suggestFAQ func(ctx context.Context, tenantID uuid.UUID, question, answer string) error
	// allowance makes chat free up to a daily allowance, then one credit per block of turns
	// (owner, 2026-11-11); nil charges every turn.
	allowance *chatallowance.Allowance
	// planTurns is the business's free chat turns a day from its plan (nil or 0: the default).
	planTurns func(ctx context.Context, tenantID uuid.UUID) int
	// freeBudget is the tenant's free-use budget this month (free_budget.go); nil keeps none.
	freeBudget func(ctx context.Context, tenantID uuid.UUID) (FreeBudget, bool)
	// kesPerUSD is the platform rate for showing KES values in USD (usage card).
	kesPerUSD func(ctx context.Context) (float64, bool)
	// tenantType reads the tenant's own business type and whether the owner chose it (cached
	// tenant context); nil or "" leaves the request and auto-detect to decide.
	tenantType func(ctx context.Context, tenantID uuid.UUID) (string, bool)
	// prices is the registry a paid turn is priced from (WithPrices); nil uses the defaults.
	prices PriceSource
	// owners reads a verified owner's summary for an owner_token (WithOwnerVerify); nil ignores it.
	owners *ownerverify.Client
	// leads keeps a phone number a visitor types as a lead of the business (WithLeadSaver).
	leads *chatlead.Saver
}

// WithLeadSaver turns a phone number typed in the public chat into a lead. Until December 2026 only
// a form did that: 81 widget chats in 60 days made no lead, and visitors type their number.
func (h *ChatHandler) WithLeadSaver(s *chatlead.Saver) *ChatHandler {
	h.leads = s
	return h
}

type testChatKey struct{}

// withTestChat marks the turn of a trial conversation (chatRequest.Test).
func withTestChat(ctx context.Context) context.Context {
	return context.WithValue(ctx, testChatKey{}, true)
}

func isTestChat(ctx context.Context) bool {
	on, _ := ctx.Value(testChatKey{}).(bool)
	return on
}

// keepLead saves the visitor's number, if this message holds one. Only a stored conversation of a
// real business counts, never the signed-in owner's own chat.
func (h *ChatHandler) keepLead(ctx context.Context, input rag.ChatInput, intent string) {
	if !input.PublicMode || input.Owner != "" || isTestChat(ctx) {
		return
	}
	h.leads.Keep(ctx, chatlead.Turn{
		TenantID: input.TenantID, SessionID: input.SessionID, Text: input.Question, Before: input.History,
		Intent: intent, Attribution: tools.AttributionFrom(ctx),
	})
}

// WithOwnerVerify lets a public chat turn carry a verified owner's token (plan A5/C3).
func (h *ChatHandler) WithOwnerVerify(c *ownerverify.Client) *ChatHandler {
	h.owners = c
	return h
}

// ownerContext is the verified owner's summary for this turn, "" when there is no token, the
// tenant has no owner verification, or the token no longer holds (the chat then goes on as for
// any visitor).
func (h *ChatHandler) ownerContext(r *http.Request, token string) string {
	token = strings.TrimSpace(token)
	if h.owners == nil || token == "" || len(token) > 512 {
		return ""
	}
	slug := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Tenant-ID")))
	if !widgetSlugRe.MatchString(slug) {
		return ""
	}
	s, err := h.owners.Context(r.Context(), slug, token)
	if err != nil {
		if !errors.Is(err, ownerverify.ErrRefused) && !errors.Is(err, ownerverify.ErrOff) {
			h.logger.Warn("owner context unavailable", zap.String("tenant", slug), zap.Error(err))
		}
		return ""
	}
	return strings.TrimSpace(s.Text)
}

// WithTenantType makes the tenant's own business type pick the chat's compliance rules
// (Sprint 7 #34).
func (h *ChatHandler) WithTenantType(f func(ctx context.Context, tenantID uuid.UUID) (businessType string, chosen bool)) *ChatHandler {
	h.tenantType = f
	return h
}

// WithAllowance prices chat turns with the daily free allowance.
func (h *ChatHandler) WithAllowance(a *chatallowance.Allowance, planTurns func(ctx context.Context, tenantID uuid.UUID) int) *ChatHandler {
	h.allowance = a
	h.planTurns = planTurns
	return h
}

// turnIsFree reports a turn inside the free allowance or an already paid block.
func (h *ChatHandler) turnIsFree(ctx context.Context, tenantID uuid.UUID) bool {
	if h.allowance == nil {
		return false
	}
	free := h.freeTurns(ctx, tenantID)
	return !h.allowance.NeedsCreditFor(ctx, tenantID, time.Now(), free)
}

// FreeTurnLeft reports, without counting a turn, whether today's free chat allowance still has a
// turn for this business (its plan's free turns, else the default).
func (h *ChatHandler) FreeTurnLeft(ctx context.Context, tenantID uuid.UUID) bool {
	if h.allowance == nil {
		return false
	}
	free := h.freeTurns(ctx, tenantID)
	return h.allowance.Status(ctx, tenantID, time.Now(), free).HasFreeTurn()
}

// CountChatTurn counts one chat turn against the allowance and reports whether it is free (inside
// the allowance or an already paid block of turns). The Marketing team uses it for the turns
// Vera answers herself, so a question costs the same on the chat page and the team page.
func (h *ChatHandler) CountChatTurn(ctx context.Context, tenantID uuid.UUID) bool {
	return h.turnIsFree(ctx, tenantID)
}

// WithFAQSuggester turns answers rated helpful into FAQ suggestions for the owner.
func (h *ChatHandler) WithFAQSuggester(f func(ctx context.Context, tenantID uuid.UUID, question, answer string) error) *ChatHandler {
	h.suggestFAQ = f
	return h
}

// RateTurn handles POST /api/v1/chat/sessions/{id}/turns/{n}/feedback {helpful} and its public
// twin (the session id is the credential, as for history). The rating sits on the answer. The
// first helpful rating of an answer is offered to the owner as an FAQ suggestion, after the reply.
// @Summary Rate one of Vera's answers helpful or not helpful
// @Tags Chat
// @Accept json
// @Param X-Tenant-ID header string true "Tenant slug or UUID"
// @Param id path string true "Session UUID"
// @Param n path int true "Turn index, 0-based"
// @Success 204
// @Failure 404 {object} map[string]string
// @Router /chat/sessions/{id}/turns/{n}/feedback [post]
func (h *ChatHandler) RateTurn(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(chi.URLParam(r, "n"))
	if err != nil || n < 0 {
		writeError(w, http.StatusBadRequest, "turn must be a number from 0")
		return
	}
	var in struct {
		Helpful *bool `json:"helpful"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil || in.Helpful == nil {
		writeError(w, http.StatusBadRequest, "helpful must be true or false")
		return
	}
	tenantID, sessionID, persisted, ok := h.sessionTarget(w, r)
	if !ok {
		return
	}
	if !persisted {
		writeError(w, http.StatusNotFound, "no such turn")
		return
	}
	turn, err := h.sessions.RateTurn(r.Context(), tenantID, sessionID, n, *in.Helpful)
	if errors.Is(err, sessions.ErrNoTurn) {
		writeError(w, http.StatusNotFound, "no such turn")
		return
	}
	if err != nil {
		h.logger.Error("rate turn failed", zap.Error(err))
		writeError(w, http.StatusInternalServerError, "the rating could not be saved, try again")
		return
	}
	// Count the rating against the route that answered, so the retrieval learns (Sprint 25).
	if h.pipeline != nil {
		h.pipeline.RecordRating(r.Context(), tenantID, turn.Intent, turn.Route, turn.Previous, *in.Helpful)
	}
	if *in.Helpful && !turn.WasHelpful && h.suggestFAQ != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
			defer cancel()
			if err := h.suggestFAQ(ctx, tenantID, turn.Question, turn.Answer); err != nil {
				h.logger.Warn("faq suggestion not kept", zap.String("tenant_id", tenantID.String()), zap.Error(err))
			}
		}()
	}
	w.WriteHeader(http.StatusNoContent)
}

// NewChatHandler creates a new chat handler. credits may be nil (no billing configured, as in local
// development); every message then runs unmetered.
func NewChatHandler(pipeline *rag.Pipeline, sess *sessions.Service, credits CreditSpender, logger *zap.Logger) *ChatHandler {
	return &ChatHandler{
		pipeline: pipeline,
		sessions: sess,
		credits:  credits,
		logger:   logger.Named("chat.handler"),
	}
}

// chargeMessage spends one AI credit for the tenant before a message runs. It returns the charge
// key for a later refund (empty when nothing was charged) and false after writing the refusal.
// Only a tenant that resolved to a real tenant row is billed: a slug the platform could not
// resolve has nobody to charge, and the shared platform tenant answers as exempt.
func (h *ChatHandler) chargeMessage(w http.ResponseWriter, r *http.Request, tenantID uuid.UUID, billable bool) (string, bool) {
	if !billable {
		return "", true
	}
	// The turn's model calls are costed to this tenant, as free use while the free allowance
	// lasts (which also keeps them on the cheaper models, llm.Policy.FreeTurnClass).
	costledger.SetTenant(r.Context(), tenantID)
	costledger.SetKind(r.Context(), costledger.KindChatPaid)
	if h.FreeTurnLeft(r.Context(), tenantID) {
		costledger.SetKind(r.Context(), costledger.KindChatFree)
	}
	costledger.CountUnit(r.Context())
	// The turn is counted first, whatever happens next, so the business's usage card always moves
	// (a missing credit client once left every tenant's count at zero).
	if free := h.turnIsFree(r.Context(), tenantID); free || h.credits == nil {
		if h.credits == nil {
			h.logger.Error("ai credit client not configured; chat turn not charged", zap.String("tenant_id", tenantID.String()))
		}
		return "", true
	}
	key := "chat:" + uuid.NewString()
	dec, err := h.credits.Spend(r.Context(), tenantID, h.turnCredits(r.Context()), key)
	if err != nil {
		h.logger.Warn("ai credit check failed (fail-closed)", zap.String("tenant_id", tenantID.String()), zap.Error(err))
		writeError(w, http.StatusServiceUnavailable, "AI credits could not be checked right now, try again shortly")
		return "", false
	}
	if !dec.Allowed {
		h.logger.Info("ai message refused", zap.String("tenant_id", tenantID.String()), zap.String("reason", dec.Reason))
		writeCreditsExhausted(w, "AI credits are used up. Buy a bundle from your billing page to keep chatting.")
		return "", false
	}
	if dec.Exempt {
		return "", true
	}
	return key, true
}

// refundable reports a message whose credit goes back (owner rule,
// 2026-10-24): only a reply flagged as made without a model (cache, template,
// knowledge base, the fallback after an empty model reply), and only when no
// paid model was used on the way (the classifier or a model that answered
// nothing may have run on a paid provider). A free model's answer is charged:
// it still uses our compute.
func refundable(res *rag.ChatResult, m *llm.Meter) bool {
	return rag.FreeAnswer(res) && !m.Paid()
}

// refund returns the credit when a message produced no answer.
func (h *ChatHandler) refund(r *http.Request, tenantID uuid.UUID, key string) {
	if key == "" || h.credits == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	if err := h.credits.Refund(ctx, tenantID, key); err != nil {
		h.logger.Error("ai credit refund did not go through", zap.String("tenant_id", tenantID.String()), zap.String("key", key), zap.Error(err))
	}
}

type chatRequest struct {
	Question     string `json:"question"`
	SessionID    string `json:"session_id"`
	Stream       bool   `json:"stream"`
	BusinessType string `json:"business_type"` // a compliance business type key, "cafe", "codevertex" or "" (auto-detect); the tenant's own type wins
	// Attribution is the visit's utm_* tags and ad click ids (the public widget); a meeting the
	// assistant books keeps them (tools.WithAttribution).
	Attribution map[string]string `json:"attribution,omitempty"`
	// OwnerToken is the token the widget got from /public/owner-verify/check (plan A5/C3).
	OwnerToken string `json:"owner_token,omitempty"`
	// NoForm says that the visitor closed or sent the form under a reply: none is offered again.
	NoForm bool `json:"no_form,omitempty"`
	// Test marks a trial conversation: it makes no lead and marketflow-api sends no mail or alert
	// about it. On 31 December 2026 six trial questions reached a distributor as a real customer.
	// Anyone may send it; the only thing it hides is the sender's own chat.
	Test bool `json:"test,omitempty"`
}

// Chat handles POST /api/v1/chat
// @Summary Send a chat message to the AI
// @Description Processes user question through RAG pipeline: classify intent → embed → search KB → generate response → compliance filter
// @Tags Chat
// @Accept json
// @Produce json
// @Param X-Tenant-ID header string true "Tenant UUID"
// @Param request body chatRequest true "Chat message"
// @Success 200 {object} rag.ChatResult
// @Security bearerAuth
// @Router /chat [post]
func (h *ChatHandler) Chat(w http.ResponseWriter, r *http.Request) {
	tenantID, err := extractTenantID(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing or invalid X-Tenant-ID header")
		return
	}

	// Resolve the raw header to the REAL tenant UUID so chat_sessions rows
	// satisfy their FK to tenants. extractTenantID returns a synthetic SHA1
	// UUID for slug callers (fine for KB scoping / Redis keys, but it never
	// matches a tenants row). Only persist sessions when the tenant is real;
	// otherwise use an ephemeral session to avoid FK violations (23503).
	rawTenant := r.Header.Get("X-Tenant-ID")
	persist := false
	if h.sessions != nil {
		if realID, ok := h.sessions.ResolveTenantID(r.Context(), rawTenant); ok {
			tenantID = realID
			persist = true
		}
	}

	// A signed-in user may only chat as their own tenant (the header used to be
	// trusted on the authenticated route too). The public widget has no token and
	// is unaffected; it only reaches the public tool allowlist.
	if !strings.Contains(r.URL.Path, "/public/") && !headerTenantAllowed(r, tenantID) {
		writeError(w, http.StatusForbidden, "X-Tenant-ID does not match your account")
		return
	}
	// The public widget answers only for a real business. An unknown slug used to get a free,
	// unbilled model turn (with web search), which made the route an open AI proxy (audit
	// 2026-11-16). Without a session store the check cannot run and the old path stays.
	if strings.Contains(r.URL.Path, "/public/") && h.sessions != nil && !persist {
		writeError(w, http.StatusNotFound, "unknown business")
		return
	}

	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.Question == "" {
		writeError(w, http.StatusBadRequest, "question is required")
		return
	}
	if len([]rune(req.Question)) > 1000 {
		writeError(w, http.StatusBadRequest, "message too long (max 1000 characters)")
		return
	}

	// Resolve or create the session; load history if existing.
	sessionID, history, err := h.resolveSession(r.Context(), tenantID, req.SessionID, persist)
	if err != nil {
		h.logger.Warn("session resolve failed", zap.Error(err))
		sessionID = uuid.New()
	}

	// Detect if this is a public/widget request (no auth required).
	isPublic := strings.Contains(r.URL.Path, "/public/")

	// The tenant's own business type wins (Sprint 7 #34). X-Widget-Persona is a fallback when
	// the widget does not explicitly send business_type in the request body (e.g. older embed
	// codes or non-MarketFlow widgets); with neither, the pipeline auto-detects.
	tenantType, chosen := "", false
	if persist && h.tenantType != nil {
		tenantType, chosen = h.tenantType(r.Context(), tenantID)
	}
	businessType := chooseBusinessType(tenantType, chosen, req.BusinessType, r.Header.Get("X-Widget-Persona"))

	input := rag.ChatInput{
		TenantID:     tenantID,
		TenantSlug:   r.Header.Get("X-Tenant-ID"), // original slug for tool lookups
		SessionID:    sessionID,
		Question:     req.Question,
		History:      history,
		BusinessType: businessType,
		PublicMode:   isPublic,
	}
	if isPublic {
		input.Owner = h.ownerContext(r, req.OwnerToken)
		input.NoForm = req.NoForm
		if req.Test && persist {
			if err := h.sessions.MarkTest(r.Context(), tenantID, sessionID); err != nil {
				// Without the mark the business would be told about a customer who is none.
				h.logger.Warn("test chat not marked", zap.Error(err))
				writeError(w, http.StatusServiceUnavailable, "the test chat could not be marked, try again")
				return
			}
			r = r.WithContext(withTestChat(r.Context()))
		}
	}

	chargeKey, ok := h.chargeMessage(w, r, tenantID, persist)
	if !ok {
		return
	}
	// The visit's attribution reaches the tools (a meeting the assistant books keeps it).
	r = r.WithContext(tools.WithAttribution(r.Context(), req.Attribution))
	// Every model call of this message is metered, so a refund is only given when
	// no paid model was used (see refundable).
	meter := &llm.Meter{}
	origin := guardrail.OriginChat
	if isPublic {
		origin = guardrail.OriginPublic
	}
	actor := actorFor(r, origin)
	if isPublic {
		actor.Said = visitorSaid(req.Question, history)
	}
	r = r.WithContext(guardrail.WithActor(llm.WithMeter(r.Context(), meter), actor))

	if req.Stream {
		h.handleStream(w, r, input, persist, tenantID, chargeKey)
		return
	}

	// Non-streaming response
	result, err := h.pipeline.Chat(r.Context(), input)
	if err != nil {
		h.logger.Error("chat failed", zap.Error(err))
		if !meter.Paid() {
			h.refund(r, tenantID, chargeKey)
		}
		writeError(w, http.StatusInternalServerError, "AI processing failed")
		return
	}
	if refundable(result, meter) {
		h.refund(r, tenantID, chargeKey)
	}

	// Persist user + assistant turns using the checked response before the compliance filter, so
	// later turns do not repeat disclaimers; a blocked answer is stored as its fallback (HistoryText).
	savedAssistant := rag.HistoryText(result)
	if persist && h.sessions != nil {
		_ = h.sessions.AppendMessages(r.Context(), tenantID, sessionID,
			ai.Message{Role: "user", Content: req.Question},
			ai.Message{Role: "assistant", Content: savedAssistant},
			sessions.AnswerMeta{Route: rag.RouteOf(result.Model), Intent: result.Intent, Handoff: rag.IsHandoff(result.Response)},
		)
		h.keepLead(r.Context(), input, result.Intent)
	}

	w.Header().Set("Content-Type", "application/json")
	// Include session_id so the client can continue the conversation.
	respEnvelope := map[string]any{
		"session_id": sessionID.String(),
		"result":     result,
	}
	result.Next = result.NextFor(result.Response)
	// The widget opens the form prefilled; the visitor submits it to the owning service.
	if form := rag.IntegrationForm(input.BusinessType, ai.Intent(result.Intent), input.Question); form != nil {
		respEnvelope["form"] = form
	}
	json.NewEncoder(w).Encode(respEnvelope)
}

// WithKESPerUSD gives the usage card the platform's KES per USD rate (treasury, cached).
func (h *ChatHandler) WithKESPerUSD(rate func(ctx context.Context) (float64, bool)) *ChatHandler {
	h.kesPerUSD = rate
	return h
}

// allowanceStatus is the usage card's chat part plus the rate used to show KES values in USD.
type allowanceStatus struct {
	chatallowance.Status
	KESPerUSD float64 `json:"kes_per_usd,omitempty"`
	// The free-use budget this month (free_budget.go); FreeBudgetReached means the free turns
	// have stopped for the month and turns use credits.
	*FreeBudget
	FreeBudgetReached bool `json:"free_budget_reached,omitempty"`
}

// Allowance handles GET /api/v1/chat/allowance (signed in): today's free chat turns, how many
// are used and left, and when they reset, for the caller's own tenant. Nothing is counted.
// @Summary Today's free chat turns
// @Tags Chat
// @Param X-Tenant-ID header string true "Tenant slug or UUID"
// @Success 200 {object} allowanceStatus
// @Router /chat/allowance [get]
func (h *ChatHandler) Allowance(w http.ResponseWriter, r *http.Request) {
	if h.sessions == nil {
		writeError(w, http.StatusServiceUnavailable, "chat is not available")
		return
	}
	tenantID, known := h.sessions.ResolveTenantID(r.Context(), r.Header.Get("X-Tenant-ID"))
	if !known {
		writeError(w, http.StatusBadRequest, "missing or invalid X-Tenant-ID header")
		return
	}
	if !headerTenantAllowed(r, tenantID) {
		writeError(w, http.StatusForbidden, "X-Tenant-ID does not match your account")
		return
	}
	free := h.freeTurns(r.Context(), tenantID)
	out := allowanceStatus{Status: h.allowance.Status(r.Context(), tenantID, time.Now(), free)}
	if b, ok := h.budget(r.Context(), tenantID); ok && b.BudgetKES > 0 {
		out.FreeBudget, out.FreeBudgetReached = &b, b.Reached()
	}
	if h.kesPerUSD != nil {
		if rate, ok := h.kesPerUSD(r.Context()); ok {
			out.KESPerUSD = rate
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// sessionTarget resolves the tenant and session a delete applies to, the same
// way Chat does: the real tenant from X-Tenant-ID (slug or UUID), and on the
// signed-in route only the caller's own tenant. ok=false means the response is
// written. persisted=false means nothing was ever stored (an unknown tenant's
// ephemeral session), so there is nothing to delete.
func (h *ChatHandler) sessionTarget(w http.ResponseWriter, r *http.Request) (tenantID, sessionID uuid.UUID, persisted, ok bool) {
	sessionID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "session id must be a UUID")
		return
	}
	if h.sessions == nil {
		return uuid.Nil, sessionID, false, true
	}
	tenantID, persisted = h.sessions.ResolveTenantID(r.Context(), r.Header.Get("X-Tenant-ID"))
	if !persisted {
		return uuid.Nil, sessionID, false, true
	}
	if !strings.Contains(r.URL.Path, "/public/") && !headerTenantAllowed(r, tenantID) {
		writeError(w, http.StatusForbidden, "X-Tenant-ID does not match your account")
		return uuid.Nil, uuid.Nil, false, false
	}
	return tenantID, sessionID, true, true
}

// ClearSession handles DELETE /api/v1/chat/sessions/{id} and its public twin:
// "Clear chat" erases the stored conversation. 204 also for an unknown session.
// On the public route the session id is the credential, as it is for history.
// @Summary Clear a chat conversation
// @Tags Chat
// @Param X-Tenant-ID header string true "Tenant slug or UUID"
// @Param id path string true "Session UUID"
// @Success 204
// @Router /chat/sessions/{id} [delete]
func (h *ChatHandler) ClearSession(w http.ResponseWriter, r *http.Request) {
	tenantID, sessionID, persisted, ok := h.sessionTarget(w, r)
	if !ok {
		return
	}
	if persisted {
		if err := h.sessions.ClearSession(r.Context(), tenantID, sessionID); err != nil {
			h.logger.Error("clear chat failed", zap.Error(err))
			writeError(w, http.StatusInternalServerError, "the conversation could not be cleared, try again")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// DeleteTurn handles DELETE /api/v1/chat/sessions/{id}/turns/{n} and its public
// twin: removes the n-th question and answer (0-based). 404 when there is no
// such turn.
// @Summary Delete one question and answer from a conversation
// @Tags Chat
// @Param X-Tenant-ID header string true "Tenant slug or UUID"
// @Param id path string true "Session UUID"
// @Param n path int true "Turn index, 0-based"
// @Success 204
// @Failure 404 {object} map[string]string
// @Router /chat/sessions/{id}/turns/{n} [delete]
func (h *ChatHandler) DeleteTurn(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(chi.URLParam(r, "n"))
	if err != nil || n < 0 {
		writeError(w, http.StatusBadRequest, "turn must be a number from 0")
		return
	}
	tenantID, sessionID, persisted, ok := h.sessionTarget(w, r)
	if !ok {
		return
	}
	if !persisted {
		writeError(w, http.StatusNotFound, "no such turn")
		return
	}
	if err := h.sessions.DeleteTurn(r.Context(), tenantID, sessionID, n); err != nil {
		if errors.Is(err, sessions.ErrNoTurn) {
			writeError(w, http.StatusNotFound, "no such turn")
			return
		}
		h.logger.Error("delete turn failed", zap.Error(err))
		writeError(w, http.StatusInternalServerError, "the message could not be deleted, try again")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// resolveSession loads an existing session's history or creates a new one.
// When persist is false (unknown/public tenant with no tenants row) it returns
// an ephemeral in-memory session id and skips all DB writes, so we never trip
// the chat_sessions → tenants foreign key.
func (h *ChatHandler) resolveSession(ctx context.Context, tenantID uuid.UUID, raw string, persist bool) (uuid.UUID, []ai.Message, error) {
	if h.sessions == nil || !persist {
		return uuid.New(), nil, nil
	}
	if raw != "" {
		if parsed, err := uuid.Parse(raw); err == nil && parsed != uuid.Nil {
			history, err := h.sessions.LoadHistory(ctx, tenantID, parsed)
			if err == nil {
				return parsed, history, nil
			}
			// Not found for this tenant: start the session under the client's id, unless
			// another tenant already owns it, then fall through to a fresh one.
			if created, cerr := h.sessions.CreateSessionWithID(ctx, tenantID, parsed, "web_widget"); cerr == nil && created {
				return parsed, nil, nil
			}
		}
	}
	sid, err := h.sessions.CreateSession(ctx, tenantID, "web_widget")
	if err != nil {
		return uuid.New(), nil, err
	}
	return sid, nil, nil
}

// handleStream sends Server-Sent Events for streaming chat responses.
// When persist is true the assembled answer is written back to the session
// history once the stream completes, so the dashboard chat (which always
// streams) keeps conversation memory across turns.
func (h *ChatHandler) handleStream(w http.ResponseWriter, r *http.Request, input rag.ChatInput, persist bool, tenantID uuid.UUID, chargeKey string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		h.refund(r, tenantID, chargeKey)
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ch, meta, err := h.pipeline.ChatStream(r.Context(), input)
	if err != nil {
		if !llm.MeterFrom(r.Context()).Paid() {
			h.refund(r, tenantID, chargeKey)
		}
		// Provider errors can echo prompt text, so the caller gets a fixed message.
		h.logger.Warn("chat stream failed", zap.Error(err))
		fmt.Fprint(w, "data: {\"error\": \"AI processing failed\"}\n\n")
		flusher.Flush()
		return
	}

	// Settled once, when the reply is complete: by then the meter holds every
	// model call and the guard has marked a knowledge-base fallback.
	settled := false
	settle := func() {
		if !settled && refundable(meta, llm.MeterFrom(r.Context())) {
			h.refund(r, tenantID, chargeKey)
		}
		settled = true
	}
	defer settle()

	// Send metadata first
	if meta != nil {
		m := map[string]any{
			// The client sends it back as session_id to keep the conversation.
			"session_id": input.SessionID.String(),
			"intent":     meta.Intent,
			"confidence": meta.Confidence,
			"sources":    meta.Sources,
			"model":      meta.Model,
		}
		if form := rag.IntegrationForm(input.BusinessType, ai.Intent(meta.Intent), input.Question); form != nil {
			m["form"] = form
		}
		if meta.Next != nil {
			m["next"] = meta.Next
		}
		metaJSON, _ := json.Marshal(m)
		fmt.Fprintf(w, "data: {\"type\":\"meta\",\"data\":%s}\n\n", metaJSON)
		flusher.Flush()
	}

	var assembled strings.Builder
	for delta := range ch {
		if delta.Done {
			settle()
			// Marketing-law notes on the finished answer, for a signed-in person only (advice).
			if meta != nil && len(meta.ReviewNotes) > 0 {
				notesJSON, _ := json.Marshal(meta.ReviewNotes)
				fmt.Fprintf(w, "data: {\"type\":\"review\",\"notes\":%s}\n\n", notesJSON)
			}
			// An answer that promised to confirm something gets the form to send it to, known only now.
			if meta != nil {
				if next := meta.NextFor(assembled.String()); next != meta.Next {
					nextJSON, _ := json.Marshal(next)
					fmt.Fprintf(w, "data: {\"type\":\"next\",\"data\":%s}\n\n", nextJSON)
				}
			}
			fmt.Fprintf(w, "data: [DONE]\n\n")
			flusher.Flush()
			h.persistStreamTurn(r.Context(), input, assembled.String(), persist, meta)
			return
		}
		if delta.Content != "" {
			escaped, _ := json.Marshal(delta.Content)
			evtType := "delta"
			if delta.Type == "replace" {
				evtType = "replace"
				assembled.Reset()
			}
			assembled.WriteString(delta.Content)
			fmt.Fprintf(w, "data: {\"type\":%q,\"content\":%s}\n\n", evtType, escaped)
			flusher.Flush()
		}
	}
	// Channel closed without an explicit Done sentinel — still persist what we have.
	h.persistStreamTurn(r.Context(), input, assembled.String(), persist, meta)
}

// persistStreamTurn appends the user question and the assembled streamed answer
// to the session history. No-op for ephemeral (unknown-tenant) sessions. meta is read
// now, after the stream guard may have marked a knowledge base fallback.
func (h *ChatHandler) persistStreamTurn(ctx context.Context, input rag.ChatInput, answer string, persist bool, meta *rag.ChatResult) {
	if !persist || h.sessions == nil {
		return
	}
	var am sessions.AnswerMeta
	if meta != nil {
		am = sessions.AnswerMeta{Route: rag.RouteOf(meta.Model), Intent: meta.Intent}
	}
	// The visitor's number counts even when the answer never came.
	h.keepLead(ctx, input, am.Intent)
	if answer == "" {
		return
	}
	am.Handoff = rag.IsHandoff(answer)
	_ = h.sessions.AppendMessages(ctx, input.TenantID, input.SessionID,
		ai.Message{Role: "user", Content: input.Question},
		ai.Message{Role: "assistant", Content: answer},
		am,
	)
}

// Health responds with service status.
func Health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"status":  "ok",
		"service": "marketflow-ai",
	})
}

func extractTenantID(r *http.Request) (uuid.UUID, error) {
	header := r.Header.Get("X-Tenant-ID")
	if header == "" {
		return uuid.UUID{}, fmt.Errorf("X-Tenant-ID header is required")
	}
	// Accept UUID directly.
	if id, err := uuid.Parse(header); err == nil {
		return id, nil
	}
	// Accept tenant slug — resolve to UUID via a deterministic namespace UUID.
	// This produces a stable UUID from the slug so the same slug always maps
	// to the same "tenant ID" for caching / session purposes. The pipeline
	// uses this UUID for Redis keys and pgvector tenant scoping.
	//
	// NOTE: this is a BEST-EFFORT mapping. It works because the tenant slug
	// is unique (enforced by the Tenant.slug unique index). The real UUID
	// lives in the Tenant table but we avoid an extra API call here for speed.
	// The KB search uses OR(tenant_id=X, scope='platform') so the platform
	// rows (which power most public chat) are always included regardless.
	slugUUID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("marketflow:tenant:"+header))
	return slugUUID, nil
}

// chooseBusinessType picks the chat's business type. A tenant's own type wins over the request
// body, the widget persona header and auto-detect when the owner chose it (chosen, generic
// included: owner, 2026-11-14) or when it is a specific type; a request naming the same type (a
// "cafe" widget on a restaurant) keeps its value, so the widget keeps its persona. A tenant that
// never chose and is still on "generic", or has no known type, leaves the request, then the
// persona header, then auto-detect (an empty result) to decide, so the cafe and Codevertex
// widgets keep working.
func chooseBusinessType(tenantType string, chosen bool, requested, persona string) string {
	if tenantType == "codevertex" { // the platform tenant (WithTenantType), whatever it asks for
		return "codevertex"
	}
	if compliance.Known(tenantType) && (chosen || compliance.Normalize(tenantType) != compliance.TypeGeneric) {
		own := compliance.Normalize(tenantType)
		if requested != "" && compliance.Normalize(requested) == own {
			return requested
		}
		return own
	}
	if requested != "" {
		return requested
	}
	if persona != "" {
		return personaToBusinessType(persona)
	}
	return ""
}

// personaToBusinessType maps the X-Widget-Persona header value to a businessType
// recognised by the RAG pipeline. Used when the widget embed does not send business_type.
func personaToBusinessType(persona string) string {
	p := strings.ToLower(persona)
	switch {
	case strings.Contains(p, "cafe") || strings.Contains(p, "loft") || strings.Contains(p, "restaurant") || strings.Contains(p, "bistro"):
		return "cafe"
	case strings.Contains(p, "flp") || strings.Contains(p, "forever"):
		return "flp"
	case strings.Contains(p, "codevertex"):
		return "codevertex"
	case compliance.Known(p):
		// A MarketFlow business type or alias ("salon", "hotel", "pharmacy").
		return compliance.Normalize(p)
	default:
		return "generic"
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}
