package sessions

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Compactor writes the summary of a conversation's older turns, building on the summary so far
// (a cheap model; app wiring). It must be short: it is shown before every later reply.
type Compactor func(ctx context.Context, prevSummary string, older []ai.Message) (string, error)

// CompactConfig keeps every stored conversation small on one node. After a turn, a conversation
// with more than After messages has all but its last Keep folded into its summary
// (metadata.summary). When the summary cannot be made, a conversation over HardCap messages
// still drops its oldest ones, so a row never grows without bound. Each message is cut to
// MaxChars when stored.
type CompactConfig struct {
	After    int
	Keep     int
	HardCap  int
	MaxChars int
	Timeout  time.Duration
	// Workers bounds the compactions running at once on this pod; a turn that finds them all
	// busy skips (the next turn tries again).
	Workers int
}

// DefaultCompactConfig is 40 messages before a summary, the last 20 kept word for word, a hard
// cap of 80, 8000 characters a message, 30 s and 2 workers.
func DefaultCompactConfig() CompactConfig {
	return CompactConfig{After: 40, Keep: 20, HardCap: 80, MaxChars: 8000, Timeout: 30 * time.Second, Workers: 2}
}

// CompactConfigFromEnv reads MF_CHAT_COMPACT_AFTER, MF_CHAT_KEEP_MESSAGES, MF_CHAT_HARD_CAP and
// MF_CHAT_MAX_MESSAGE_CHARS. A bad value keeps its default and is named in the error.
func CompactConfigFromEnv(getenv func(string) string) (CompactConfig, error) {
	cfg := DefaultCompactConfig()
	var bad []string
	num := func(key string, dst *int, min, max int) {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < min || n > max {
			bad = append(bad, key)
			return
		}
		*dst = n
	}
	num("MF_CHAT_COMPACT_AFTER", &cfg.After, 10, 500)
	num("MF_CHAT_KEEP_MESSAGES", &cfg.Keep, 4, 200)
	num("MF_CHAT_HARD_CAP", &cfg.HardCap, 20, 1000)
	num("MF_CHAT_MAX_MESSAGE_CHARS", &cfg.MaxChars, 500, 50000)
	// Messages are stored in pairs (question, answer): an even Keep never splits one, and
	// RateTurn's turn numbers stay whole after a cut.
	if cfg.Keep%2 == 1 {
		cfg.Keep++
	}
	if cfg.Keep >= cfg.After || cfg.After > cfg.HardCap {
		bad = append(bad, "MF_CHAT_* (keep < after <= hard cap)")
		cfg = DefaultCompactConfig()
	}
	if len(bad) > 0 {
		return cfg, fmt.Errorf("invalid chat memory settings: %s", strings.Join(bad, ", "))
	}
	return cfg, nil
}

// EnvCompactConfig is CompactConfigFromEnv on the process environment.
func EnvCompactConfig() (CompactConfig, error) { return CompactConfigFromEnv(os.Getenv) }

// WithCompaction turns on summaries for long conversations. Without it a conversation is still
// cut to the default hard cap.
func (s *Service) WithCompaction(fn Compactor, cfg CompactConfig) *Service {
	if cfg.Workers < 1 {
		cfg.Workers = 1
	}
	s.compact, s.compactCfg = fn, cfg
	s.compactSlots = make(chan struct{}, cfg.Workers)
	return s
}

// clip cuts a stored message to the configured length.
func (s *Service) clip(text string) string {
	max := s.compactCfg.MaxChars
	if max <= 0 || len(text) <= max {
		return text
	}
	cut := text[:max]
	// Do not split a UTF-8 character.
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "…"
}

// maybeCompact starts a compaction of the session in the background when it is over the limit
// and a worker is free; it never blocks the turn.
func (s *Service) maybeCompact(tenantID, sessionID uuid.UUID, count int) {
	limit := s.compactCfg.After
	if s.compact == nil {
		limit = s.compactCfg.HardCap // nothing to summarise with: only the hard cap applies
	}
	if count <= limit || s.compactSlots == nil {
		return
	}
	select {
	case s.compactSlots <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-s.compactSlots }()
		ctx, cancel := context.WithTimeout(context.Background(), s.compactCfg.Timeout)
		defer cancel()
		if err := s.Compact(ctx, tenantID, sessionID); err != nil {
			s.logger.Warn("conversation not compacted", zap.String("session", sessionID.String()), zap.Error(err))
		}
	}()
}

// Compact folds all but the last Keep messages into the summary. Two pods compacting the same
// conversation cannot both cut it: the update only applies while summary_upto is still the value
// that was read.
func (s *Service) Compact(ctx context.Context, tenantID, sessionID uuid.UUID) error {
	var raw, meta []byte
	if err := s.db.QueryRowContext(ctx,
		`SELECT messages, COALESCE(metadata, '{}'::jsonb) FROM chat_sessions WHERE id = $1 AND tenant_id = $2`,
		sessionID, tenantID).Scan(&raw, &meta); err != nil {
		return fmt.Errorf("read session: %w", err)
	}
	var stored []map[string]any
	if err := json.Unmarshal(raw, &stored); err != nil {
		return fmt.Errorf("parse messages: %w", err)
	}
	var md struct {
		Summary     string `json:"summary"`
		SummaryUpto int    `json:"summary_upto"`
	}
	_ = json.Unmarshal(meta, &md)
	cfg := s.compactCfg
	if len(stored) <= cfg.After {
		return nil
	}
	cut := len(stored) - cfg.Keep
	if cut%2 == 1 {
		cut-- // never split a question from its answer (an odd row from before pairs were kept)
	}
	older := make([]ai.Message, 0, cut)
	for _, m := range stored[:cut] {
		role, _ := m["role"].(string)
		content, _ := m["content"].(string)
		if role != "" && content != "" {
			older = append(older, ai.Message{Role: role, Content: content})
		}
	}
	summary := md.Summary
	if s.compact != nil {
		next, err := s.compact(ctx, md.Summary, older)
		switch {
		case err == nil && strings.TrimSpace(next) != "":
			summary = strings.TrimSpace(next)
		case len(stored) <= cfg.HardCap:
			// Keep the words until the summary can be made; the next turn tries again.
			return fmt.Errorf("summary: %v", err)
		default:
			s.logger.Warn("conversation over the hard cap without a summary; oldest messages dropped",
				zap.String("session", sessionID.String()), zap.Int("messages", len(stored)), zap.Error(err))
		}
	} else if len(stored) <= cfg.HardCap {
		return nil
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE chat_sessions
		 SET messages = COALESCE((SELECT jsonb_agg(e ORDER BY i) FROM jsonb_array_elements(messages) WITH ORDINALITY AS t(e, i) WHERE i > $3), '[]'::jsonb),
		     metadata = COALESCE(metadata, '{}'::jsonb) || jsonb_build_object('summary', $4::text, 'summary_upto', $5::int, 'summarised_at', $6::text)
		 WHERE id = $1 AND tenant_id = $2 AND COALESCE((metadata->>'summary_upto')::int, 0) = $7`,
		sessionID, tenantID, cut, summary, md.SummaryUpto+cut, time.Now().UTC().Format(time.RFC3339), md.SummaryUpto)
	if err != nil {
		return fmt.Errorf("store summary: %w", err)
	}
	return nil
}
