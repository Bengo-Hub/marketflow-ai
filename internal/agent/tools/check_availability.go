package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// CheckAvailability reads what a visitor can book with the business and when (owner 2026-11-29):
// the business's own booking reasons (a POS demo, a gift registry consultation) and the free start
// times on a date, from marketflow-api GET /api/v1/meetings/availability. The model offers those
// reasons and times, then calls book_meeting with the chosen reason and time. Read only.
type CheckAvailability struct {
	apiBaseURL string
	apiKey     string
	http       *http.Client
	logger     *zap.Logger
}

func NewCheckAvailability(cfg BookMeetingConfig) *CheckAvailability {
	return &CheckAvailability{
		apiBaseURL: strings.TrimSuffix(cfg.APIBaseURL, "/"),
		apiKey:     cfg.APIKey,
		http:       serviceHTTP(15 * time.Second),
		logger:     cfg.Logger.Named("tool.check_availability"),
	}
}

func (*CheckAvailability) Name() string { return "check_availability" }

func (*CheckAvailability) Description() string {
	return "Lists what a visitor can book a call about with this business (its own booking reasons, each with a length) and the free start times (UTC) on a date. Call it before book_meeting, offer the reasons and a few of the times in the visitor's words, then book the chosen reason and time."
}

func (*CheckAvailability) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"date":   map[string]any{"type": "string", "description": "YYYY-MM-DD, the day the visitor wants"},
			"reason": map[string]any{"type": "string", "description": "Optional booking reason key from an earlier answer; changes the meeting length"},
		},
		"required": []string{"date"},
	}
}

func (t *CheckAvailability) Invoke(ctx context.Context, tenantID uuid.UUID, argsJSON string) (string, error) {
	if t.apiBaseURL == "" || t.apiKey == "" {
		return "", fmt.Errorf("check_availability: marketflow-api is not configured")
	}
	var args struct {
		Date   string `json:"date"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("parse args: %w", err)
	}
	if _, err := time.Parse("2006-01-02", args.Date); err != nil {
		return `{"error":"date must be YYYY-MM-DD"}`, nil
	}
	q := url.Values{"date": {args.Date}}
	if args.Reason != "" {
		q.Set("reason", args.Reason)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.apiBaseURL+"/api/v1/meetings/availability?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-API-Key", t.apiKey)
	req.Header.Set("X-Tenant-ID", tenantID.String())
	resp, err := t.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("check_availability http: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		t.logger.Warn("check_availability api error", zap.Int("status", resp.StatusCode))
		return fmt.Sprintf(`{"error":"could not read the calendar (%d); try again shortly"}`, resp.StatusCode), nil
	}
	return string(body), nil
}
