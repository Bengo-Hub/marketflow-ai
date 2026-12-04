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

// Decision 240 (owner, 2026-12-05): media and premium team turns are paid from bought credits
// first; light chat keeps the plan's included credits first.
func TestSpendSendsBoughtFirstOnlyWhenMarked(t *testing.T) {
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		_ = json.NewEncoder(w).Encode(CreditDecision{Allowed: true})
	}))
	defer srv.Close()
	c := NewHTTPCreditSpender(srv.URL, "k", zap.NewNop())
	tid := uuid.New()

	if _, err := c.SpendFor(context.Background(), tid, 1, "chat:1", "AI chat message"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SpendFor(WithBoughtFirst(context.Background()), tid, 1, "render:1", "Storyboard"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d calls", len(got))
	}
	if _, ok := got[0]["bought_first"]; ok {
		t.Fatalf("a chat turn keeps the default order: %v", got[0])
	}
	if got[1]["bought_first"] != true {
		t.Fatalf("a media spend asks for bought credits first: %v", got[1])
	}
}
