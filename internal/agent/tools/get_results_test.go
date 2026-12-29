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
)

// The connected accounts are the business's own, never the platform's app settings, and an answer
// that cannot be read is an error rather than "not connected".
func TestConnectionsAreTheBusinesssOwn(t *testing.T) {
	tenant := uuid.New()
	broken, drafts := false, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/campaigns":
			drafts++
			_, _ = w.Write([]byte(`{"id":"c1"}`))
		case r.URL.Path != resultsPath || r.URL.Query().Get("tenant_id") != tenant.String() || r.Header.Get("X-API-Key") != "k":
			t.Errorf("asked %s", r.URL)
		case broken:
			http.Error(w, "down", http.StatusBadGateway)
		default:
			_, _ = w.Write([]byte(`{"days":1,"connected_accounts":["google_ads_customer","google_calendar"]}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	check := NewCheckIntegrations(srv.URL, "k", zap.NewNop())
	raw, err := check.Invoke(ctx, tenant, `{}`)
	var got map[string]struct {
		Connected bool `json:"connected"`
	}
	if err != nil || json.Unmarshal([]byte(raw), &got) != nil {
		t.Fatalf("raw=%s err=%v", raw, err)
	}
	if !got["google_ads"].Connected || !got["google_calendar"].Connected || got["meta_ads"].Connected || got["facebook"].Connected || len(got) != len(connections) {
		t.Fatalf("connections = %s", raw)
	}

	create := NewCreateCampaign(srv.URL, "k", zap.NewNop())
	if out, err := create.Invoke(ctx, tenant, `{"name":"Gel","platform":"Meta"}`); err != nil || !strings.Contains(out, "not connected") || drafts != 0 {
		t.Fatalf("a Meta draft without a Meta account: %s %v (%d drafts)", out, err, drafts)
	}
	if out, err := create.Invoke(ctx, tenant, `{"name":"Gel","platform":"google"}`); err != nil || drafts != 1 {
		t.Fatalf("a Google draft: %s %v (%d drafts)", out, err, drafts)
	}

	broken = true
	if out, err := check.Invoke(ctx, tenant, `{}`); err == nil {
		t.Fatalf("a broken answer read as %s", out)
	}
	if out, err := NewGetResults(srv.URL, "k", zap.NewNop()).Invoke(ctx, tenant, `{"days":7}`); err == nil {
		t.Fatalf("broken figures read as %s", out)
	}
}
