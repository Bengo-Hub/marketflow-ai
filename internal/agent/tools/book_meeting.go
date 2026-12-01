package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/guardrail"
)

// BookMeeting is the agentic-RAG tool that schedules a meeting for a lead.
//
// The agent collects the attendee email/name + ISO-8601 datetime from the
// conversation, calls this tool, and the tool POSTs to marketflow-api
// /api/v1/meetings with the platform X-API-Key. marketflow-api then pushes
// the event to the tenant's Google Calendar (when linked) and returns the
// meeting URL / event link that the agent can quote back to the user.
//
// Never exposes calendar credentials — the tenant's Google refresh_token
// lives platform-side in the ProviderSetting store.
type BookMeeting struct {
	apiBaseURL string
	apiKey     string
	serviceKey string
	http       *http.Client
	logger     *zap.Logger
}

// BookMeetingConfig configures the tool.
type BookMeetingConfig struct {
	APIBaseURL string
	APIKey     string
	// ServiceKey is the shared INTERNAL_SERVICE_KEY: the visitor's lead is captured through
	// marketflow-api /api/v1/internal/leads before the call is booked. Empty skips the capture.
	ServiceKey string
	Logger     *zap.Logger
}

func NewBookMeeting(cfg BookMeetingConfig) *BookMeeting {
	return &BookMeeting{
		apiBaseURL: strings.TrimSuffix(cfg.APIBaseURL, "/"),
		apiKey:     cfg.APIKey,
		serviceKey: cfg.ServiceKey,
		http:       serviceHTTP(15 * time.Second),
		logger:     cfg.Logger.Named("tool.book_meeting"),
	}
}

func (*BookMeeting) Name() string { return "book_meeting" }

func (*BookMeeting) Description() string {
	return "Books a meeting with the FBO for the lead. The meeting is created in marketflow-api and pushed to the tenant's Google Calendar (if linked). A Google Meet link is generated automatically unless meeting_url is provided. Call this when the user asks to schedule a call / demo / consultation and you have collected: their email AND phone number (both required: ask for whichever is missing before calling), name, a desired start datetime (ISO 8601), and the meeting topic."
}

func (*BookMeeting) Schema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"attendee_email": map[string]any{
				"type":        "string",
				"description": "Lead's email address for the calendar invite",
			},
			"attendee_phone": map[string]any{
				"type":        "string",
				"description": "Lead's phone number as they typed it, Kenyan (0712 345 678) or international (+254 712 345 678). Required: ask for it before booking.",
			},
			"attendee_name": map[string]any{
				"type":        "string",
				"description": "Lead's full name",
			},
			"starts_at": map[string]any{
				"type":        "string",
				"description": "ISO-8601 datetime in UTC, e.g. 2026-04-20T15:00:00Z",
			},
			"duration_minutes": map[string]any{
				"type":        "integer",
				"description": "Meeting length; default 30",
				"default":     30,
			},
			"reason": map[string]any{
				"type":        "string",
				"description": "The business's booking reason key from check_availability (its length and title come from it). Prefer this over meeting_type.",
			},
			"meeting_type": map[string]any{
				"type":        "string",
				"description": "Only when the business has no reasons: product_demo | business_opportunity | follow_up | onboarding",
				"default":     "product_demo",
			},
			"notes": map[string]any{
				"type":        "string",
				"description": "Brief description / agenda that appears in the calendar invite",
			},
			"lead_id": map[string]any{
				"type":        "string",
				"description": "Optional MarketFlow lead UUID to attach the meeting to",
			},
		},
		"required": []string{"attendee_email", "attendee_phone", "starts_at"},
	}
}

func (t *BookMeeting) Invoke(ctx context.Context, tenantID uuid.UUID, argsJSON string) (string, error) {
	if t.apiBaseURL == "" {
		return "", fmt.Errorf("book_meeting: marketflow-api URL not configured")
	}
	if t.apiKey == "" {
		return "", fmt.Errorf("book_meeting: platform X-API-Key not configured")
	}

	var args struct {
		AttendeeEmail   string `json:"attendee_email"`
		AttendeeName    string `json:"attendee_name"`
		AttendeePhone   string `json:"attendee_phone"`
		StartsAt        string `json:"starts_at"`
		DurationMinutes int    `json:"duration_minutes"`
		MeetingType     string `json:"meeting_type"`
		Reason          string `json:"reason"`
		Notes           string `json:"notes"`
		LeadID          string `json:"lead_id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("parse args: %w", err)
	}
	if args.AttendeeEmail == "" || args.StartsAt == "" {
		return "", fmt.Errorf("attendee_email and starts_at are required")
	}
	if msg := checkBooking(ctx, args.AttendeeEmail, args.StartsAt, &args.DurationMinutes, &args.MeetingType, time.Now()); msg != "" {
		return fmt.Sprintf(`{"error":%q}`, msg), nil
	}
	// Email AND phone on every booking (owner, 2026-12-01).
	if msg := checkPhone(ctx, args.AttendeePhone); msg != "" {
		return fmt.Sprintf(`{"error":%q}`, msg), nil
	}
	starts, _ := time.Parse(time.RFC3339, args.StartsAt)
	args.Notes = trimText(args.Notes, 500)

	// The visitor becomes a lead through marketflow-api's one capture path first (attribution,
	// lead.created, alerts, conversions), and the meeting is booked on that lead, which
	// marketflow-api then qualifies like a booking page lead.
	if args.LeadID == "" {
		id, refused := t.captureLead(ctx, tenantID, args.AttendeeEmail, args.AttendeePhone, args.AttendeeName, args.Reason)
		if refused != "" {
			return fmt.Sprintf(`{"error":%q}`, refused), nil
		}
		args.LeadID = id
	}

	body := map[string]any{
		"scheduled_at":     starts.UTC().Format(time.RFC3339),
		"duration_minutes": args.DurationMinutes,
		"meeting_type":     args.MeetingType,
		"attendee_email":   args.AttendeeEmail,
	}
	if args.AttendeeName != "" {
		body["attendee_name"] = args.AttendeeName
	}
	if args.Notes != "" {
		body["notes"] = args.Notes
	}
	if args.LeadID != "" {
		if _, err := uuid.Parse(args.LeadID); err == nil {
			body["lead_id"] = args.LeadID
		}
	}
	// A business reason: marketflow-api checks the time against the business's hours, meetings,
	// calendar and gap, and takes the length and title from the reason.
	if r := strings.TrimSpace(args.Reason); r != "" && reasonKeyRe.MatchString(r) {
		body["reason"] = r
	}

	// Where the visitor came from (the widget's page tags), kept on the meeting like a funnel
	// lead's attribution.
	// "source": "assistant" marks a call a visitor booked (marketflow-api's booking alert tells the
	// team about those); a signed-in person booking for a lead is "assistant_team".
	src := "assistant"
	if a, ok := guardrail.ActorFrom(ctx); ok && a.Origin != guardrail.OriginPublic {
		src = "assistant_team"
	}
	md := map[string]any{"source": src}
	for k, v := range AttributionFrom(ctx) {
		md[k] = v
	}
	body["metadata"] = md

	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		t.apiBaseURL+"/api/v1/meetings", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", t.apiKey)
	req.Header.Set("X-Tenant-ID", tenantID.String())

	resp, err := t.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("book_meeting http: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusConflict {
		return `{"error":"that time is not free; call check_availability again and offer another time"}`, nil
	}
	if resp.StatusCode >= 300 {
		t.logger.Warn("book_meeting api error", zap.Int("status", resp.StatusCode))
		return "", fmt.Errorf("marketflow-api %d: %s", resp.StatusCode, truncate(string(respBody), 200))
	}

	// Return a summarised JSON for the LLM — it will quote the meet_url /
	// google_event_link back to the user.
	var m map[string]any
	_ = json.Unmarshal(respBody, &m)
	summary := map[string]any{
		"success":       true,
		"meeting_id":    m["id"],
		"scheduled_at":  m["scheduled_at"],
		"meeting_url":   m["meeting_url"],
		"calendar_link": m["google_event_link"],
		"duration_mins": m["duration_minutes"],
	}
	out, _ := json.Marshal(summary)
	t.logger.Info("meeting booked via agent tool", zap.String("tenant", tenantID.String()))
	return string(out), nil
}

var (
	// reasonKeyRe matches marketflow-api's booking reason keys.
	reasonKeyRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,39}$`)
	bookingEmailRe = regexp.MustCompile(`^[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}$`)
	meetingTypes   = map[string]bool{"product_demo": true, "business_opportunity": true, "follow_up": true, "onboarding": true}
)

// checkBooking validates a booking before anything is sent, and returns a message for the model
// when it cannot go ahead. The invite goes to an outside address, so on the public widget the
// email must be one the visitor typed (guardrail.Actor.VisitorWrote): an address found in a web
// page or tool result is refused. The time must be in the next 90 days and the length 15 to 120
// minutes; duration and type get their defaults.
func checkBooking(ctx context.Context, email, startsAt string, duration *int, meetingType *string, now time.Time) string {
	email = strings.TrimSpace(email)
	if email == "" || startsAt == "" {
		return "attendee_email and starts_at are required"
	}
	if !bookingEmailRe.MatchString(email) {
		return "attendee_email is not a valid email address"
	}
	if a, ok := guardrail.ActorFrom(ctx); ok && !a.VisitorWrote(email) {
		return "ask the visitor to type the email address the invite should go to"
	}
	starts, err := time.Parse(time.RFC3339, startsAt)
	if err != nil {
		return "starts_at must be an ISO-8601 (RFC 3339) date and time"
	}
	if starts.Before(now.Add(-5*time.Minute)) || starts.After(now.AddDate(0, 0, 90)) {
		return "starts_at must be in the next 90 days"
	}
	if *duration <= 0 {
		*duration = 30
	}
	if *duration < 15 || *duration > 120 {
		return "duration_minutes must be between 15 and 120"
	}
	if *meetingType == "" {
		*meetingType = "product_demo"
	}
	if !meetingTypes[*meetingType] {
		return "meeting_type must be product_demo, business_opportunity, follow_up or onboarding"
	}
	return ""
}

// checkPhone is the phone rule of a booking: required, a Kenyan (0712 345 678) or international
// (+254 712 345 678) number, and on the public widget one the visitor typed (its digits appear in
// what they wrote), like the email. It returns a message for the model, "" when fine.
func checkPhone(ctx context.Context, phone string) string {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return "ask the visitor for their phone number: a booking needs both their email and phone number"
	}
	if !validPhone(phone) {
		return "attendee_phone is not a valid phone number; ask the visitor for it again, like 0712 345 678 or +254 712 345 678"
	}
	if a, ok := guardrail.ActorFrom(ctx); ok && a.Origin == guardrail.OriginPublic {
		d := phoneDigits(phone)
		if len(d) > 9 {
			d = d[len(d)-9:]
		}
		if !strings.Contains(phoneDigits(a.Said), d) {
			return "ask the visitor to type the phone number to reach them on"
		}
	}
	return ""
}

// validPhone matches marketflow-api's leads.ValidPhone: digits with optional spaces, dashes,
// dots and brackets and a leading +; a local number starting with 0 has 10 digits, any other
// 9 to 15.
func validPhone(p string) bool {
	plus := strings.HasPrefix(p, "+")
	if plus {
		p = p[1:]
	}
	digits, first := 0, rune(0)
	for _, r := range p {
		switch {
		case r >= '0' && r <= '9':
			if digits == 0 {
				first = r
			}
			digits++
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return false
		}
	}
	if !plus && first == '0' {
		return digits == 10
	}
	return digits >= 9 && digits <= 15
}

func phoneDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// captureLead saves the visitor as a lead through marketflow-api's capture path
// (POST /api/v1/internal/leads, require_contact) and returns its id. refused is the message for
// the model when marketflow-api turned the details down (400); any other failure is logged and the
// call is still booked without a lead id, because the visitor asked for the call.
func (t *BookMeeting) captureLead(ctx context.Context, tenantID uuid.UUID, email, phone, name, reason string) (id, refused string) {
	if t.serviceKey == "" {
		return "", ""
	}
	body := map[string]any{
		"service_origin":  "marketflow-ai",
		"source":          "assistant_booking",
		"email":           strings.TrimSpace(email),
		"phone":           strings.TrimSpace(phone),
		"require_contact": true,
	}
	if n := strings.TrimSpace(name); n != "" {
		first, last, _ := strings.Cut(n, " ")
		body["first_name"] = first
		if last = strings.TrimSpace(last); last != "" {
			body["last_name"] = last
		}
	}
	if r := strings.TrimSpace(reason); r != "" && reasonKeyRe.MatchString(r) {
		body["interest"] = strings.ReplaceAll(r, "_", " ")
	}
	md := map[string]any{"captured_via": "assistant_book_meeting"}
	for k, v := range AttributionFrom(ctx) {
		md[k] = v
	}
	body["metadata"] = md
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.apiBaseURL+"/api/v1/internal/leads", bytes.NewReader(payload))
	if err != nil {
		return "", ""
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", t.serviceKey)
	req.Header.Set("X-Tenant-ID", tenantID.String())
	resp, err := t.http.Do(req)
	if err != nil {
		t.logger.Warn("book_meeting lead capture failed", zap.Error(err))
		return "", ""
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var out struct {
		Lead *struct {
			ID string `json:"id"`
		} `json:"lead"`
		Message string `json:"error"` // marketflow-api puts the plain message under "error", the code under "code"
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode == http.StatusBadRequest {
		msg := out.Message
		if msg == "" {
			msg = "the email or phone number was not accepted"
		}
		return "", "ask the visitor again: " + msg
	}
	if resp.StatusCode >= 300 {
		t.logger.Warn("book_meeting lead capture refused", zap.Int("status", resp.StatusCode))
		return "", ""
	}
	if out.Lead != nil {
		if _, err := uuid.Parse(out.Lead.ID); err == nil {
			return out.Lead.ID, ""
		}
	}
	return "", ""
}
