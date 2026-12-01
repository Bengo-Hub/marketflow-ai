package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/guardrail"
)

// A booking needs a phone number; on the public widget it must be one the visitor typed.
func TestCheckPhone(t *testing.T) {
	pub := guardrail.WithActor(context.Background(), guardrail.Actor{Origin: guardrail.OriginPublic, Said: "call me on 0712 345 678, email jane@example.com"})
	owner := guardrail.WithActor(context.Background(), guardrail.Actor{Origin: guardrail.OriginChat, UserID: uuid.New()})
	if msg := checkPhone(pub, ""); !strings.Contains(msg, "phone number") {
		t.Fatalf("missing phone: %q", msg)
	}
	if msg := checkPhone(pub, "12ab"); !strings.Contains(msg, "not a valid") {
		t.Fatalf("invalid phone: %q", msg)
	}
	if msg := checkPhone(pub, "+254712345678"); msg != "" {
		t.Fatalf("the visitor's own number in another format must pass: %q", msg)
	}
	if msg := checkPhone(pub, "0799 000 111"); msg == "" {
		t.Fatal("a number the visitor never typed must be refused")
	}
	if msg := checkPhone(owner, "+44 20 7946 0958"); msg != "" {
		t.Fatalf("a signed-in person may book any number: %q", msg)
	}
	for _, p := range []string{"0712345678", "0110 123 456", "+1 (415) 555-0100", "712345678"} {
		if !validPhone(p) {
			t.Errorf("validPhone(%q) = false", p)
		}
	}
	for _, p := range []string{"071234567", "07123456789", "+12345678", "++254712345678"} {
		if validPhone(p) {
			t.Errorf("validPhone(%q) = true", p)
		}
	}
}

// The lead goes through /internal/leads with require_contact and the service key; a 400 comes
// back as a message for the model; any other failure still lets the call be booked.
func TestCaptureLead(t *testing.T) {
	var got map[string]any
	status := http.StatusCreated
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/internal/leads" || r.Header.Get("X-API-Key") != "svc" || r.Header.Get("X-Tenant-ID") == "" {
			t.Errorf("request %s key %q", r.URL.Path, r.Header.Get("X-API-Key"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
		switch status {
		case http.StatusBadRequest:
			_, _ = w.Write([]byte(`{"error":"Enter your phone number.","code":"missing_phone"}`))
		case http.StatusCreated:
			_, _ = w.Write([]byte(`{"lead":{"id":"1d449ec3-ec0b-4fc5-bffb-dd5334ab129e"},"created":true}`))
		}
	}))
	defer srv.Close()
	bm := NewBookMeeting(BookMeetingConfig{APIBaseURL: srv.URL, APIKey: "api", ServiceKey: "svc", Logger: zap.NewNop()})
	ctx := WithAttribution(context.Background(), map[string]string{"gclid": "g1"})

	id, refused := bm.captureLead(ctx, uuid.New(), "jane@example.com", "0712 345 678", "Jane Wanjiru", "pos_demo")
	if id != "1d449ec3-ec0b-4fc5-bffb-dd5334ab129e" || refused != "" {
		t.Fatalf("id %q refused %q", id, refused)
	}
	md, _ := got["metadata"].(map[string]any)
	if got["require_contact"] != true || got["phone"] != "0712 345 678" || got["last_name"] != "Wanjiru" || got["interest"] != "pos demo" || md["gclid"] != "g1" {
		t.Fatalf("body %v", got)
	}

	status = http.StatusBadRequest
	if _, refused := bm.captureLead(ctx, uuid.New(), "jane@example.com", "", "", ""); !strings.Contains(refused, "Enter your phone number.") {
		t.Fatalf("refused %q", refused)
	}
	status = http.StatusInternalServerError
	if id, refused := bm.captureLead(ctx, uuid.New(), "jane@example.com", "0712345678", "", ""); id != "" || refused != "" {
		t.Fatalf("a server error must not block the booking: %q %q", id, refused)
	}
}
