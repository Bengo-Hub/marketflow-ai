package chatlead

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// Saver keeps a visitor's number as a lead in marketflow-api, which owns leads and matches the same
// person by phone or email.
type Saver struct {
	BaseURL string
	Key     string // the internal service key
	HTTP    *http.Client
	Logger  *zap.Logger
	// Own is the business's own numbers: a visitor who quotes one of them is no lead.
	Own func(ctx context.Context, tenantID uuid.UUID) []string
	// Link writes the lead on the conversation, so the inbox shows both together.
	Link func(ctx context.Context, tenantID, sessionID, leadID uuid.UUID) error
	// wait is the pause before each further try; tests set none.
	wait []time.Duration
}

// Turn is one message of a public visitor.
type Turn struct {
	TenantID, SessionID uuid.UUID
	Text                string
	Before              []ai.Message // the conversation before this message
	// Intent is what the visitor asked for: a business question makes a recruit, else a customer.
	Intent      string
	Attribution map[string]string
}

const (
	saveTimeout = 45 * time.Second
	// maxNumbers bounds the leads of one conversation: a corrected number is kept, a stream of
	// made-up numbers is not.
	maxNumbers = 2
	maxMessage = 500
)

// Keep saves the visitor in the background when the message holds a new phone number, and reports
// whether it does. The reply never waits for it.
func (s *Saver) Keep(ctx context.Context, t Turn) bool {
	if s == nil || s.BaseURL == "" || s.Key == "" {
		return false
	}
	phone := Phone(t.Text)
	if phone == "" || ai.ApplicantKind(t.Text) != "" || !isNew(phone, t.Before) {
		return false
	}
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	go func() {
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				s.Logger.Error("chat lead panicked", zap.Any("panic", r))
			}
		}()
		s.save(bg, t, phone)
	}()
	return true
}

// isNew reports a number the visitor has not typed before, while the conversation holds fewer than
// maxNumbers of them. Someone who said they look for a job stays an applicant.
func isNew(phone string, before []ai.Message) bool {
	var seen []string
	for _, m := range before {
		if m.Role != "user" {
			continue
		}
		if ai.ApplicantKind(m.Content) != "" {
			return false
		}
		if p := Phone(m.Content); p != "" {
			if samePhone(p, phone) {
				return false
			}
			seen = append(seen, p)
		}
	}
	return len(seen) < maxNumbers
}

func (s *Saver) save(ctx context.Context, t Turn, phone string) {
	if s.Own != nil {
		for _, own := range s.Own(ctx, t.TenantID) {
			if samePhone(own, phone) {
				return
			}
		}
	}
	body, _ := json.Marshal(payload(t, phone))
	waits := s.wait
	if waits == nil {
		waits = []time.Duration{2 * time.Second, 8 * time.Second}
	}
	for try := 0; ; try++ {
		id, again, err := s.post(ctx, t.TenantID, body)
		if err == nil {
			if id != uuid.Nil && s.Link != nil {
				if err := s.Link(ctx, t.TenantID, t.SessionID, id); err != nil {
					s.Logger.Warn("chat lead saved but not linked to its chat", zap.Error(err))
				}
			}
			return
		}
		if !again || try == len(waits) {
			s.Logger.Warn("a phone number from the chat was not saved as a lead", zap.String("tenant_id", t.TenantID.String()),
				zap.String("session_id", t.SessionID.String()), zap.Error(err))
			return
		}
		select {
		case <-time.After(waits[try]):
		case <-ctx.Done():
			return
		}
	}
}

// payload is the lead as marketflow-api's POST /internal/leads takes it.
func payload(t Turn, phone string) map[string]any {
	md := map[string]any{"captured_via": "chat", "chat_session_id": t.SessionID.String(), "chat_message": clip(t.Text, maxMessage)}
	for k, v := range t.Attribution {
		md[k] = v
	}
	body := map[string]any{"service_origin": "marketflow-ai", "source": "vera_chat", "phone": phone, "lead_type": "customer", "metadata": md}
	if t.Intent == string(ai.IntentBusinessOpp) || t.Intent == string(ai.IntentRecruitment) {
		body["lead_type"] = "recruit"
	}
	name, email := Name(t.Text), Email(t.Text)
	for i := len(t.Before) - 1; i >= 0 && (name == "" || email == ""); i-- {
		if m := t.Before[i]; m.Role == "user" {
			if name == "" && introRe.MatchString(m.Content) {
				name = Name(m.Content)
			}
			if email == "" {
				email = Email(m.Content)
			}
		}
	}
	if name != "" {
		first, last, _ := strings.Cut(name, " ")
		body["first_name"] = first
		if last != "" {
			body["last_name"] = last
		}
	}
	if email != "" {
		body["email"] = email
	}
	return body
}

// post sends the lead once. again is true when another try may work: the service did not answer or
// failed on its side.
func (s *Saver) post(ctx context.Context, tenantID uuid.UUID, body []byte) (id uuid.UUID, again bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.BaseURL, "/")+"/api/v1/internal/leads", bytes.NewReader(body))
	if err != nil {
		return uuid.Nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", s.Key)
	req.Header.Set("X-Tenant-ID", tenantID.String())
	client := s.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return uuid.Nil, true, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return uuid.Nil, resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests, fmt.Errorf("leads: status %d", resp.StatusCode)
	}
	var out struct {
		Lead *struct {
			ID uuid.UUID `json:"id"`
		} `json:"lead"`
	}
	_ = json.Unmarshal(raw, &out)
	if out.Lead != nil {
		id = out.Lead.ID
	}
	return id, false, nil
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}
