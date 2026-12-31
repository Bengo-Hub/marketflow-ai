package handlers

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/guardrail"
	"github.com/bengobox/marketflow-ai/internal/rag"
	"github.com/bengobox/marketflow-ai/internal/sessions"
	"github.com/bengobox/marketflow-ai/internal/team"
)

// Sprint 23 L25/L26 (away decision 25): a lead's WhatsApp reply after the instant follow-up is
// answered by the same customer-safe assistant as the website widget (public tool allowlist:
// knowledge base, catalogue, booking), one conversation per lead. A lead who asks for a person,
// or names a budget at or above the business's hand-off value, goes to the owner instead.

type leadReplyRequest struct {
	TenantID   string `json:"tenant_id"`
	TenantSlug string `json:"tenant_slug"`
	LeadID     string `json:"lead_id"`
	Text       string `json:"text"`
	// HandoffValue is the business's hand-off amount (0: amounts never hand off).
	HandoffValue float64 `json:"handoff_value"`
	// BusinessType selects the compliance rules every reply passes (Sprint 23 L34); empty
	// falls back to the pipeline's own guess.
	BusinessType string `json:"business_type"`
	// BannedClaims are the claims this business never makes (brand context); an answer that
	// makes one is not sent and the lead goes to the owner.
	BannedClaims []string `json:"banned_claims"`
	// LastSent is the business's latest message to the lead (the follow-up the lead is answering).
	// It opens the history of a conversation the assistant has not spoken in yet, so a reply like
	// "is this you?" is read against it.
	LastSent string `json:"last_sent"`

	// The sales context (Vera campaign-aware brief, 9 December 2026): who the lead is, the ad they
	// answered, and where this reply sits in the capped conversation. All optional; without a
	// campaign Vera still sells from the knowledge base.
	LeadName    string        `json:"lead_name"`
	Channel     string        `json:"channel"`
	Source      string        `json:"source"`
	Campaign    *leadCampaign `json:"campaign"`
	ReplyNumber int           `json:"reply_number"`
	ReplyCap    int           `json:"reply_cap"`
	Closing     bool          `json:"closing"`
	SentLinks   []string      `json:"sent_links"`
}

// leadCampaign is the ad the lead answered.
type leadCampaign struct {
	Name   string `json:"name"`
	AdText string `json:"ad_text"`
	Link   string `json:"link"`
}

// salesContext is the campaign brief for one lead reply.
func salesContext(req leadReplyRequest) *rag.SalesContext {
	s := &rag.SalesContext{
		Channel: req.Channel, LeadName: req.LeadName, Source: req.Source,
		Reply: req.ReplyNumber, Cap: req.ReplyCap, Closing: req.Closing,
	}
	if s.Channel == "" {
		s.Channel = "whatsapp"
	}
	if req.Campaign != nil {
		s.CampaignName, s.AdText, s.OfferLink = req.Campaign.Name, req.Campaign.AdText, req.Campaign.Link
	}
	if len(req.SentLinks) > 20 {
		req.SentLinks = req.SentLinks[:20]
	}
	s.SentLinks = req.SentLinks
	return s
}

// leadHistory opens a lead conversation with the follow-up the lead is answering.
func leadHistory(history []ai.Message, lastSent string) []ai.Message {
	lastSent = strings.TrimSpace(lastSent)
	if len(history) > 0 || lastSent == "" {
		return history
	}
	if len(lastSent) > 2000 {
		lastSent = lastSent[:2000]
	}
	return []ai.Message{{Role: "assistant", Content: lastSent}}
}

// bannedAnswer reports the banned claim an answer makes, or "".
func bannedAnswer(answer string, claims []string) string {
	if len(claims) > 20 {
		claims = claims[:20]
	}
	return team.MatchBanned(answer, claims)
}

// leadChatInput is the customer-safe pipeline input for one lead message.
func leadChatInput(req leadReplyRequest, tenantID, sid uuid.UUID, history []ai.Message) rag.ChatInput {
	return rag.ChatInput{
		TenantID: tenantID, TenantSlug: req.TenantSlug, SessionID: sid, Question: req.Text,
		History: leadHistory(history, req.LastSent), PublicMode: true, BusinessType: req.BusinessType,
		// The business wrote first (the follow-up), so Vera never opens with an introduction.
		Continuing: true,
		Sales:      salesContext(req),
		// The reply comes back to marketflow-api's worker, so the owner may see the review notes.
		OwnerReview: true,
	}
}

// LeadReplyResponse is what marketflow-worker sends back on WhatsApp.
type LeadReplyResponse struct {
	Reply         string `json:"reply"`
	Handoff       bool   `json:"handoff"`
	HandoffReason string `json:"handoff_reason,omitempty"`
	// ReviewNotes are the marketing-law notes on Reply (advice for the owner, never sent to the
	// lead): urgency, scarcity or a "was" price with no fact behind it.
	ReviewNotes []string `json:"review_notes,omitempty"`
}

// handoffReply goes to a lead whose message a person of the business answers next, on the same number.
const handoffReply = "Thank you. Let me look into this for you, and I'll come back to you here shortly."

var humanAsk = regexp.MustCompile(`(?i)\b(human|real person|a person|someone real|agent|call me|phone me|ring me|speak to|talk to (someone|the owner|a manager)|manager|the owner|customer care)\b`)

// amountPattern finds amounts like 150k, 1.2m, KES 120,000 or 120000.
var amountPattern = regexp.MustCompile(`(?i)(\d[\d,]*(?:\.\d+)?)\s*(k|m|million|thousand)?\b`)

// detectHandoff reports whether the lead should go to the owner, and why.
func detectHandoff(text string, threshold float64) (bool, string) {
	if humanAsk.MatchString(text) {
		return true, "asked for a person"
	}
	if threshold <= 0 {
		return false, ""
	}
	for _, m := range amountPattern.FindAllStringSubmatch(text, -1) {
		n, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
		if err != nil {
			continue
		}
		switch strings.ToLower(m[2]) {
		case "k", "thousand":
			n *= 1_000
		case "m", "million":
			n *= 1_000_000
		}
		if n >= threshold {
			return true, "budget at or above the hand-off value"
		}
	}
	return false, ""
}

// leadSessionNS scopes the per-lead conversation ids.
var leadSessionNS = uuid.MustParse("8a0d6f3c-1b8e-4d55-9a7e-5f2c0d4b9e17")

// leadSessionID is the one conversation of a lead with the business.
func leadSessionID(tenantID, leadID string) uuid.UUID {
	return uuid.NewSHA1(leadSessionNS, []byte(tenantID+"/"+leadID))
}

// LeadReply handles POST /api/v1/internal/os/lead-reply (S2S, marketflow-worker).
func (h *ChatHandler) LeadReply(w http.ResponseWriter, r *http.Request) {
	var req leadReplyRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	tenantID, err := uuid.Parse(req.TenantID)
	if err != nil || req.LeadID == "" {
		writeError(w, http.StatusBadRequest, "tenant_id and lead_id are required")
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" {
		writeJSON(w, http.StatusOK, LeadReplyResponse{})
		return
	}
	if ok, why := detectHandoff(req.Text, req.HandoffValue); ok {
		writeJSON(w, http.StatusOK, LeadReplyResponse{Reply: handoffReply, Handoff: true, HandoffReason: why})
		return
	}
	if blocked, reply := guardrail.ScreenInput(req.Text); blocked {
		writeJSON(w, http.StatusOK, LeadReplyResponse{Reply: reply})
		return
	}
	// The tenant's own stored business type wins over the request (the same rule as the widget).
	if h.tenantType != nil {
		if own, chosen := h.tenantType(r.Context(), tenantID); own != "" {
			req.BusinessType = chooseBusinessType(own, chosen, req.BusinessType, "")
		}
	}
	ctx := guardrail.WithActor(r.Context(), guardrail.Actor{Origin: guardrail.OriginPublic})
	// Free inside the daily chat allowance, then one credit per block of turns; without credits
	// the owner takes over, so the lead is never left unanswered.
	chargeKey := ""
	if h.credits != nil && !h.turnIsFree(ctx, tenantID) {
		key := "lead-reply:" + uuid.NewString()
		dec, err := h.credits.Spend(ctx, tenantID, h.turnCredits(ctx), key)
		if err != nil || !dec.Allowed {
			writeJSON(w, http.StatusOK, LeadReplyResponse{Reply: handoffReply, Handoff: true, HandoffReason: "no AI credits"})
			return
		}
		if !dec.Exempt {
			chargeKey = key
		}
	}
	sid := leadSessionID(tenantID.String(), req.LeadID)
	var history []ai.Message
	if h.sessions != nil {
		if hist, err := h.sessions.LoadHistory(ctx, tenantID, sid); err == nil {
			history = hist
		} else {
			_, _ = h.sessions.CreateSessionWithID(ctx, tenantID, sid, "whatsapp_lead")
		}
	}
	ctx = guardrail.WithActor(ctx, guardrail.Actor{Origin: guardrail.OriginPublic, Said: visitorSaid(req.Text, history)})
	result, err := h.pipeline.Chat(ctx, leadChatInput(req, tenantID, sid, history))
	if err != nil || result == nil || strings.TrimSpace(result.Response) == "" {
		h.logger.Warn("lead reply failed; handing to the owner", zap.String("tenant_id", tenantID.String()), zap.Error(err))
		h.refund(r, tenantID, chargeKey)
		writeJSON(w, http.StatusOK, LeadReplyResponse{Reply: handoffReply, Handoff: true, HandoffReason: "the assistant could not answer"})
		return
	}
	if claim := bannedAnswer(result.Response, req.BannedClaims); claim != "" {
		h.logger.Info("lead reply made a banned claim; handing to the owner", zap.String("tenant_id", tenantID.String()))
		writeJSON(w, http.StatusOK, LeadReplyResponse{Reply: handoffReply, Handoff: true, HandoffReason: "the answer touched a claim the business never makes"})
		return
	}
	// A fallback means the answer was blocked or needed a price or promise the business never
	// gave: a person answers instead of sending "contact the business" to someone already doing so.
	if rag.IsFallback(result.Response) {
		writeJSON(w, http.StatusOK, LeadReplyResponse{Reply: handoffReply, Handoff: true, HandoffReason: "the answer needed details the assistant does not have"})
		return
	}
	if h.sessions != nil {
		_ = h.sessions.AppendMessages(ctx, tenantID, sid,
			ai.Message{Role: "user", Content: req.Text}, ai.Message{Role: "assistant", Content: rag.HistoryText(result)},
			// "I'll confirm that for you" is a promise the business has to hear of (rag/handoff.go).
			sessions.AnswerMeta{Route: rag.RouteOf(result.Model), Intent: result.Intent, Handoff: rag.IsHandoff(result.Response)})
	}
	reply := result.Response
	if rag.IsChatChannel(salesContext(req).Channel) {
		// WhatsApp and Messenger show markdown as raw asterisks (9 December 2026, **KES 22,000**).
		reply = rag.PlainChat(reply)
	}
	writeJSON(w, http.StatusOK, LeadReplyResponse{Reply: reply, ReviewNotes: result.ReviewNotes})
}
