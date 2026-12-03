package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// creditsSpender is a spender that also reports a balance (creative_test.go has its own
// balanceSpender with another shape).
type creditsSpender struct {
	fakeSpender
	credits   int64
	unlimited bool
}

func (b *creditsSpender) Balance(context.Context, uuid.UUID) (int64, bool, error) {
	return b.credits, b.unlimited, nil
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, rec.Body.String())
	}
	return body
}

func TestCreditRefusalsShareOneCode(t *testing.T) {
	f := &fakeSpender{decision: CreditDecision{Allowed: false, Reason: "insufficient_credits"}}
	rec := httptest.NewRecorder()
	newChat(f).chargeMessage(rec, httptest.NewRequest(http.MethodPost, "/chat", nil), uuid.New(), true)
	body := decodeBody(t, rec)
	if rec.Code != http.StatusPaymentRequired || body["error"] != CreditsExhaustedCode || body["message"] == "" {
		t.Fatalf("a credits refusal must be 402 credits_exhausted with a message: %d %v", rec.Code, body)
	}
}

func TestCreditBalanceInternal(t *testing.T) {
	cases := []struct {
		name      string
		credits   int64
		unlimited bool
		want      float64
		exhausted bool
	}{
		{"empty", 0, false, 0, true},
		{"some left", 12, false, 12, false},
		{"unlimited", 0, true, -1, false},
	}
	for _, c := range cases {
		h := &OSHandler{credits: &creditsSpender{credits: c.credits, unlimited: c.unlimited}, logger: zap.NewNop()}
		rec := httptest.NewRecorder()
		h.CreditBalanceInternal(rec, httptest.NewRequest(http.MethodGet, "/credits/balance?tenant_id="+uuid.NewString(), nil))
		body := decodeBody(t, rec)
		if rec.Code != http.StatusOK || body["balance"] != c.want || body["exhausted"] != c.exhausted {
			t.Fatalf("%s: got %d %v", c.name, rec.Code, body)
		}
	}
	rec := httptest.NewRecorder()
	(&OSHandler{logger: zap.NewNop()}).CreditBalanceInternal(rec, httptest.NewRequest(http.MethodGet, "/credits/balance", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a missing tenant must be 400, got %d", rec.Code)
	}
}
