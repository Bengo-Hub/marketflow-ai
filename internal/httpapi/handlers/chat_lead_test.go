package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/agent/tools"
	"github.com/bengobox/marketflow-ai/internal/chatlead"
	"github.com/bengobox/marketflow-ai/internal/rag"
)

// A number a visitor types becomes a lead; the business's own chat and a verified owner's do not.
func TestChatKeepsAVisitorsNumber(t *testing.T) {
	got := make(chan map[string]any, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		got <- b
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	h := NewChatHandler(nil, nil, nil, zap.NewNop()).
		WithLeadSaver(&chatlead.Saver{BaseURL: srv.URL, Key: "k", Logger: zap.NewNop()})
	turn := rag.ChatInput{TenantID: uuid.New(), SessionID: uuid.New(), Question: "Jane, 0712 345 678", PublicMode: true}
	ctx := tools.WithAttribution(context.Background(), map[string]string{"gclid": "g1"})

	own, owner := turn, turn
	own.PublicMode, owner.Owner = false, "the owner"
	h.keepLead(ctx, own, "")
	h.keepLead(ctx, owner, "")
	h.keepLead(ctx, turn, "product_qa")
	select {
	case b := <-got:
		md, _ := b["metadata"].(map[string]any)
		if b["phone"] != "0712345678" || b["first_name"] != "Jane" || md["gclid"] != "g1" {
			t.Fatalf("lead = %v", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no lead was sent")
	}
	select {
	case b := <-got:
		t.Fatalf("a second lead: %v", b)
	case <-time.After(150 * time.Millisecond):
	}
	// Without a saver nothing happens.
	NewChatHandler(nil, nil, nil, zap.NewNop()).keepLead(ctx, turn, "")
}
