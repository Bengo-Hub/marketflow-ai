package handlers

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/sessions"
)

// An owner's conversation with the Marketing team is one session per user and channel: the
// portal (the Team page and every other signed-in entry point that asks the team) and WhatsApp.
// It continues after hours or days away; compaction keeps it small (sessions/compact.go) and
// the 30-day retention job removes it once it goes quiet. A client may pass its own session id
// to start a fresh conversation.
const (
	channelTeam     = "team"
	channelWhatsApp = "whatsapp"
)

// teamSessionNS scopes the per-user, per-channel conversation ids. It is the namespace the
// per-day WhatsApp ids used, so nothing else shares it.
var teamSessionNS = uuid.MustParse("3c1f8e2a-7d4b-4a9e-8f05-2b6d9c1e4a73")

// teamSessionID is one user's conversation with the team on one channel; uuid.Nil without a user.
func teamSessionID(tenantID, userID, channel string) uuid.UUID {
	if strings.TrimSpace(userID) == "" {
		return uuid.Nil
	}
	return uuid.NewSHA1(teamSessionNS, []byte(tenantID+"/"+userID+"/"+channel))
}

// Recap bounds for the specialists' brief: the summary and the last 6 messages, 400 characters
// each, 2000 in all.
const (
	recapMessages = 6
	recapPerMsg   = 400
	recapMax      = 2000
)

// teamConversation finds the turn's conversation and its history. The client's session id wins
// when it is a UUID (it must belong to this tenant: another tenant's id starts a fresh one);
// otherwise the user's own conversation on the channel. A missing session store, or no user,
// gives no memory and never fails the turn.
func (h *OSHandler) teamConversation(ctx context.Context, tenantID uuid.UUID, req askRequest) (uuid.UUID, string, []ai.Message) {
	if h.sessions == nil {
		return uuid.Nil, "", nil
	}
	channel := channelTeam
	if req.viaWhatsApp {
		channel = channelWhatsApp
	}
	sid := teamSessionID(tenantID.String(), req.userID, channel)
	if id, err := uuid.Parse(strings.TrimSpace(req.SessionID)); err == nil && id != uuid.Nil && !req.viaWhatsApp {
		sid = id
	}
	if sid == uuid.Nil {
		return uuid.Nil, channel, nil
	}
	if hist, err := h.sessions.LoadHistory(ctx, tenantID, sid); err == nil {
		return sid, channel, hist
	}
	created, err := h.sessions.CreateSessionWithID(ctx, tenantID, sid, channel)
	if err != nil {
		h.logger.Debug("team conversation not started", zap.Error(err))
		return uuid.Nil, channel, nil
	}
	if !created {
		// The id is taken by another tenant: a fresh conversation, never another's history.
		fresh, err := h.sessions.CreateSession(ctx, tenantID, channel)
		if err != nil {
			return uuid.Nil, channel, nil
		}
		return fresh, channel, nil
	}
	return sid, channel, nil
}

// recordTurn saves one answered turn in the conversation. A failure is logged and never blocks
// the reply.
func (h *OSHandler) recordTurn(ctx context.Context, tenantID, sid uuid.UUID, channel, question, answer, route string) {
	if h.sessions == nil || sid == uuid.Nil || strings.TrimSpace(answer) == "" {
		return
	}
	if _, err := h.sessions.CreateSessionWithID(ctx, tenantID, sid, channel); err != nil {
		h.logger.Debug("team conversation: session not created", zap.Error(err))
		return
	}
	if err := h.sessions.AppendMessages(ctx, tenantID, sid,
		ai.Message{Role: "user", Content: question}, ai.Message{Role: "assistant", Content: answer},
		sessions.AnswerMeta{Route: route}); err != nil {
		h.logger.Debug("team conversation: turn not saved", zap.Error(err))
	}
}

// chatReply is a team turn in plain words for a chat view: Vera's answer or question, else each
// specialist's written work under their name; structured work (ad variants, calendars) and a
// plan waiting for approval point to the Marketing team page, where they are reviewed.
func chatReply(out askResponse) string {
	if out.Answer != "" {
		return out.Answer
	}
	res := out.Result
	if res == nil {
		return ""
	}
	if res.Question != "" {
		return res.Question
	}
	var b strings.Builder
	structured := false
	for _, st := range res.Steps {
		switch {
		case st.Error != "":
		case strings.TrimSpace(st.Text) != "":
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(strings.TrimSpace(st.Text))
		case st.Output != nil:
			structured = true
		}
	}
	if res.Plan != nil && len(res.Steps) == 0 {
		return "Your marketing team worked out a Creative Plan for this. Open the Marketing team page to see what your budget and credits cover and approve it."
	}
	if structured {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("Your marketing team prepared the rest for review. Open the Marketing team page to see it and approve what should go out.")
	}
	return strings.TrimSpace(b.String())
}

// turnAnswer is what the conversation keeps of a team turn: the answer, the clarifying
// question, or the steps' outputs in short.
func turnAnswer(out askResponse) string {
	if out.Answer != "" {
		return out.Answer
	}
	res := out.Result
	if res == nil {
		return ""
	}
	if res.Question != "" {
		return res.Question
	}
	var b strings.Builder
	for _, st := range res.Steps {
		if st.Error != "" || st.Output == nil {
			continue
		}
		text := strings.Join(strings.Fields(string(st.Output)), " ")
		if r := []rune(text); len(r) > 600 {
			text = string(r[:600]) + "…"
		}
		b.WriteString(st.Member + " (" + st.Playbook + "): " + text + "\n")
	}
	if b.Len() == 0 && res.Plan != nil {
		return "A Creative Plan was quoted for approval."
	}
	return strings.TrimSpace(b.String())
}
