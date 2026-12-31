package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	sharedcache "github.com/Bengo-Hub/cache"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Service manages chat session persistence.
// Uses the shared marketflow database (same as marketflow-api) via raw SQL
// since marketflow-ai doesn't have its own Ent client for chat_sessions.
type Service struct {
	db     *sql.DB
	logger *zap.Logger

	// tenantCache memoises slug/uuid -> real tenant UUID lookups so chat_sessions rows
	// satisfy the FK to tenants. Keyed by the raw X-Tenant-ID header value, which callers
	// control, so it is bounded (LRU) and expiring: an unbounded map grew with every value.
	tenantCache *sharedcache.Local[string, uuid.UUID]

	// Long conversations are summarised and kept small (compact.go).
	compact      Compactor
	compactCfg   CompactConfig
	compactSlots chan struct{}
}

// NewService creates a new session service.
func NewService(db *sql.DB, logger *zap.Logger) *Service {
	return &Service{
		db:          db,
		logger:      logger.Named("sessions"),
		tenantCache: sharedcache.NewLocal[string, uuid.UUID](5000, time.Hour),
		// Without a summariser a conversation is still capped (WithCompaction adds summaries).
		compactCfg:   DefaultCompactConfig(),
		compactSlots: make(chan struct{}, 1),
	}
}

// ResolveTenantID maps a raw X-Tenant-ID header value (either a tenant slug or a
// UUID) to the REAL tenant UUID stored in the shared tenants table. The chat
// handler used to synthesise a deterministic SHA1 UUID from the slug, but that
// value never matched a tenants row — so every chat_sessions insert failed its
// foreign key (SQLSTATE 23503) and conversation history silently stopped
// persisting. Resolving against the actual table keeps the FK satisfied.
//
// Returns (uuid, true) when a real tenant exists; (Nil, false) for unknown
// tenants (e.g. arbitrary public-widget embeds) so the caller can fall back to
// an ephemeral, non-persisted session instead of triggering an FK error.
func (s *Service) ResolveTenantID(ctx context.Context, raw string) (uuid.UUID, bool) {
	if s == nil || s.db == nil || raw == "" {
		return uuid.Nil, false
	}
	if cached, ok := s.tenantCache.Get(raw); ok {
		return cached, true
	}

	var id uuid.UUID
	var err error
	if parsed, perr := uuid.Parse(raw); perr == nil {
		// Looks like a UUID — confirm it actually exists before trusting it.
		err = s.db.QueryRowContext(ctx, `SELECT id FROM tenants WHERE id = $1`, parsed).Scan(&id)
	} else {
		// Treat as a slug.
		err = s.db.QueryRowContext(ctx, `SELECT id FROM tenants WHERE slug = $1`, raw).Scan(&id)
	}
	if err != nil {
		if err != sql.ErrNoRows {
			s.logger.Warn("resolve tenant failed", zap.String("raw", raw), zap.Error(err))
		}
		return uuid.Nil, false
	}

	s.tenantCache.Set(raw, id)
	return id, true
}

// CreateSession creates a new chat session.
func (s *Service) CreateSession(ctx context.Context, tenantID uuid.UUID, channel string) (uuid.UUID, error) {
	sessionID := uuid.New()
	if _, err := s.CreateSessionWithID(ctx, tenantID, sessionID, channel); err != nil {
		return uuid.Nil, err
	}
	return sessionID, nil
}

// CreateSessionWithID starts a session under an id the client chose, so a client
// that generates its own id keeps one conversation from the first turn. It
// reports false when the id is already taken (by another tenant: the caller then
// starts a fresh session instead, so no history crosses tenants).
func (s *Service) CreateSessionWithID(ctx context.Context, tenantID, sessionID uuid.UUID, channel string) (bool, error) {
	now := time.Now()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO chat_sessions (id, tenant_id, status, channel, messages, message_count, ai_responses, escalations, started_at, last_activity_at)
		 VALUES ($1, $2, 'active', $3, '[]'::jsonb, 0, 0, 0, $4, $4)
		 ON CONFLICT (id) DO NOTHING`,
		sessionID, tenantID, channel, now)
	if err != nil {
		return false, fmt.Errorf("create session: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// LoadHistory loads message history from a chat session. A summary of earlier turns, when the
// conversation has one (compact.go), comes first as an ai.SummaryRole message; ai.Conversation
// folds it into the system prompt.
func (s *Service) LoadHistory(ctx context.Context, tenantID, sessionID uuid.UUID) ([]ai.Message, error) {
	var messagesJSON []byte
	var summary sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT messages, metadata->>'summary' FROM chat_sessions WHERE id = $1 AND tenant_id = $2`,
		sessionID, tenantID).Scan(&messagesJSON, &summary)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("session not found")
		}
		return nil, fmt.Errorf("load history: %w", err)
	}

	var rawMessages []map[string]any
	if err := json.Unmarshal(messagesJSON, &rawMessages); err != nil {
		return nil, fmt.Errorf("parse messages: %w", err)
	}

	messages := make([]ai.Message, 0, len(rawMessages)+1)
	if summary.Valid && summary.String != "" {
		messages = append(messages, ai.Message{Role: ai.SummaryRole, Content: summary.String})
	}
	for _, m := range rawMessages {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		if role != "" && content != "" {
			messages = append(messages, ai.Message{Role: role, Content: content})
		}
	}

	return messages, nil
}

// AnswerMeta is what produced an answer, kept on it so a later rating can be counted against the
// route and question kind (rag/retrieval_stats.go).
type AnswerMeta struct {
	Route  string
	Intent string
	// Handoff marks an answer that passed the visitor's question to the business (rag.IsHandoff).
	// The session then records handoff_at and handoff_question for marketflow-api, which alerts
	// the business at once. The first one counts, and later ones once handoffAgainAfter has passed.
	Handoff bool
}

// handoffAgainAfter is how long one alert covers a conversation. A lead's WhatsApp conversation goes
// on for weeks, and every later promise to confirm something would reach nobody without it.
const handoffAgainAfter = 6 * time.Hour

// AppendMessages adds user question and AI response to the session history. meta, when given,
// is stored on the answer.
func (s *Service) AppendMessages(ctx context.Context, tenantID, sessionID uuid.UUID, userMsg, assistantMsg ai.Message, meta ...AnswerMeta) error {
	now := time.Now()

	answer := map[string]any{"role": assistantMsg.Role, "content": s.clip(assistantMsg.Content), "timestamp": now.Format(time.RFC3339)}
	handoff := len(meta) > 0 && meta[0].Handoff
	if len(meta) > 0 {
		if handoff {
			answer["handoff"] = true
		}
		if meta[0].Route != "" {
			answer["route"] = meta[0].Route
		}
		if meta[0].Intent != "" {
			answer["intent"] = meta[0].Intent
		}
	}
	newMessages := []map[string]any{
		{"role": userMsg.Role, "content": s.clip(userMsg.Content), "timestamp": now.Format(time.RFC3339)},
		answer,
	}
	newJSON, err := json.Marshal(newMessages)
	if err != nil {
		return fmt.Errorf("marshal messages: %w", err)
	}

	var stored int
	err = s.db.QueryRowContext(ctx,
		`UPDATE chat_sessions
		 SET messages = COALESCE(messages, '[]'::jsonb) || $1::jsonb,
		     message_count = message_count + 2,
		     ai_responses = ai_responses + 1,
		     last_activity_at = $4
		 WHERE id = $2 AND tenant_id = $3
		 RETURNING jsonb_array_length(messages)`,
		string(newJSON), sessionID, tenantID, now).Scan(&stored)
	if err == sql.ErrNoRows {
		return nil // an unknown session is not an error (the old UPDATE matched nothing too)
	}
	if err != nil {
		return fmt.Errorf("append messages: %w", err)
	}
	if handoff {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE chat_sessions
			 SET metadata = (COALESCE(metadata, '{}'::jsonb) - 'handoff_alerted_at') || jsonb_build_object('handoff_at', $3::text, 'handoff_question', $4::text),
			     escalations = escalations + 1
			 WHERE id = $1 AND tenant_id = $2 AND (NOT (COALESCE(metadata, '{}'::jsonb) ? 'handoff_at')
			   OR (metadata ? 'handoff_alerted_at' AND metadata->>'handoff_at' < $5))`,
			sessionID, tenantID, now.UTC().Format(time.RFC3339), s.clip(userMsg.Content),
			now.Add(-handoffAgainAfter).UTC().Format(time.RFC3339)); err != nil {
			return fmt.Errorf("record handoff: %w", err)
		}
	}
	s.maybeCompact(tenantID, sessionID, stored)
	return nil
}

// MarkTest marks a conversation as a trial: marketflow-api then leaves it out of its mails and
// alerts (worker/chat_mail.go notTestChat).
func (s *Service) MarkTest(ctx context.Context, tenantID, sessionID uuid.UUID) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE chat_sessions SET metadata = COALESCE(metadata, '{}'::jsonb) || '{"test": true}'::jsonb
		 WHERE id = $1 AND tenant_id = $2`, sessionID, tenantID); err != nil {
		return fmt.Errorf("mark test session: %w", err)
	}
	return nil
}

// CloseSession marks a session as closed.
// ClearSession erases a conversation's messages and closes it ("Clear chat").
// The row stays for the counts the analytics read (ai_responses, escalations);
// the words are gone. An unknown session is not an error.
func (s *Service) ClearSession(ctx context.Context, tenantID, sessionID uuid.UUID) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE chat_sessions
		 SET messages = '[]'::jsonb, message_count = 0, status = 'closed', ended_at = $1, last_activity_at = $1
		 WHERE id = $2 AND tenant_id = $3`,
		time.Now(), sessionID, tenantID)
	if err != nil {
		return fmt.Errorf("clear session: %w", err)
	}
	return nil
}

// ErrNoTurn means the session (for this tenant) has no turn at that position.
var ErrNoTurn = errors.New("no such turn")

// RatedTurn is a turn after its answer was rated.
type RatedTurn struct {
	Question string
	Answer   string
	// WasHelpful is true when the answer was already rated helpful before this rating, so the
	// caller does not suggest it twice.
	WasHelpful bool
	// Previous is the earlier rating ("up", "down" or empty), so a changed rating moves one count.
	Previous string
	// Route and Intent are what produced the answer, when it was stored with them.
	Route, Intent string
}

// RateTurn records helpful or not helpful on the n-th answer (0-based), on the answer itself
// (`feedback`: "up" or "down"), so a rating needs no table of its own. The rating and the read of
// the earlier one are one statement, so two taps at once cannot both see "not rated yet".
func (s *Service) RateTurn(ctx context.Context, tenantID, sessionID uuid.UUID, n int, helpful bool) (RatedTurn, error) {
	if n < 0 {
		return RatedTurn{}, ErrNoTurn
	}
	value := "down"
	if helpful {
		value = "up"
	}
	// n counts turns from the start of the conversation; turns folded into the summary
	// (compact.go) are no longer stored, so the stored position is shifted by summary_upto. The
	// guard on summary_upto keeps a compaction in between from rating another turn.
	var upto int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE((metadata->>'summary_upto')::int, 0) FROM chat_sessions WHERE id = $1 AND tenant_id = $2`,
		sessionID, tenantID).Scan(&upto); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RatedTurn{}, ErrNoTurn
		}
		return RatedTurn{}, fmt.Errorf("rate turn: %w", err)
	}
	pos := 2*n - upto
	if pos < 0 {
		return RatedTurn{}, ErrNoTurn // summarised: the words are gone
	}
	var out RatedTurn
	var prev sql.NullString
	err := s.db.QueryRowContext(ctx,
		`WITH old AS (
		   SELECT messages->($1::int + 1)->>'feedback' AS prev
		   FROM chat_sessions
		   WHERE id = $2 AND tenant_id = $3 AND jsonb_array_length(messages) >= $1::int + 2
		     AND messages->($1::int + 1)->>'role' = 'assistant'
		     AND COALESCE((metadata->>'summary_upto')::int, 0) = $5
		   FOR UPDATE
		 )
		 UPDATE chat_sessions c
		 SET messages = jsonb_set(c.messages, ARRAY[($1::int + 1)::text, 'feedback'], to_jsonb($4::text))
		 FROM old
		 WHERE c.id = $2 AND c.tenant_id = $3
		 RETURNING c.messages->$1::int->>'content', c.messages->($1::int + 1)->>'content', old.prev,
		           COALESCE(c.messages->($1::int + 1)->>'route', ''), COALESCE(c.messages->($1::int + 1)->>'intent', '')`,
		pos, sessionID, tenantID, value, upto).Scan(&out.Question, &out.Answer, &prev, &out.Route, &out.Intent)
	if errors.Is(err, sql.ErrNoRows) {
		return RatedTurn{}, ErrNoTurn
	}
	if err != nil {
		return RatedTurn{}, fmt.Errorf("rate turn: %w", err)
	}
	out.Previous = prev.String
	out.WasHelpful = out.Previous == "up"
	return out, nil
}

// DeleteTurn removes the n-th question and answer (0-based) of a conversation.
// AppendMessages always stores a turn as two consecutive messages, so turn n is
// elements 2n and 2n+1; the length check and the removal are one statement.
func (s *Service) DeleteTurn(ctx context.Context, tenantID, sessionID uuid.UUID, n int) error {
	if n < 0 {
		return ErrNoTurn
	}
	// As in RateTurn, n counts from the start of the conversation: the stored position is shifted
	// by the turns folded into the summary, and a turn already summarised cannot be deleted.
	res, err := s.db.ExecContext(ctx,
		`UPDATE chat_sessions
		 SET messages = (messages - ($1::int - COALESCE((metadata->>'summary_upto')::int, 0))) - ($1::int - COALESCE((metadata->>'summary_upto')::int, 0)),
		     message_count = GREATEST(message_count - 2, 0),
		     last_activity_at = $4
		 WHERE id = $2 AND tenant_id = $3
		   AND $1::int - COALESCE((metadata->>'summary_upto')::int, 0) >= 0
		   AND jsonb_array_length(messages) >= $1::int - COALESCE((metadata->>'summary_upto')::int, 0) + 2`,
		2*n, sessionID, tenantID, time.Now())
	if err != nil {
		return fmt.Errorf("delete turn: %w", err)
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return ErrNoTurn
	}
	return nil
}

// LinkLead records the lead a conversation made, so the inbox and the lead's page show both
// together. The first lead stays: a second number in the same chat does not move the conversation.
func (s *Service) LinkLead(ctx context.Context, tenantID, sessionID, leadID uuid.UUID) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE chat_sessions SET lead_id = $3 WHERE id = $1 AND tenant_id = $2 AND lead_id IS NULL`,
		sessionID, tenantID, leadID); err != nil {
		return fmt.Errorf("link lead to chat: %w", err)
	}
	return nil
}

func (s *Service) CloseSession(ctx context.Context, tenantID, sessionID uuid.UUID) error {
	now := time.Now()
	_, err := s.db.ExecContext(ctx,
		`UPDATE chat_sessions SET status = 'closed', ended_at = $1 WHERE id = $2 AND tenant_id = $3`,
		now, sessionID, tenantID)
	return err
}
