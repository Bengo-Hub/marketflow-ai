package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/registry"
)

// subsSpendRequest is subscriptions-api's creditSpendRequest (internal/http/handlers/credits.go),
// field for field: the fake decodes with DisallowUnknownFields, so a renamed or extra field fails
// here instead of being dropped there.
type subsSpendRequest struct {
	TenantID      string `json:"tenant_id"`
	Units         int64  `json:"units"`
	Key           string `json:"key"`
	Description   string `json:"description"`
	PlatformScope bool   `json:"platform_scope"`
	BoughtFirst   bool   `json:"bought_first"`
	AllowOwed     bool   `json:"allow_owed"`
}

// Decision 267: the post-render charge asks for the short balance rule, the answer's owed part is
// read, and the work keeps its full top-up; a start charge never asks for it.
func TestPostRenderChargeAllowsOwed(t *testing.T) {
	var got []subsSpendRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/s2s/credits/ai_credits/consume" {
			t.Errorf("path %s", r.URL.Path)
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		var req subsSpendRequest
		if err := dec.Decode(&req); err != nil {
			t.Errorf("subscriptions-api would not read this body: %v", err)
		}
		got = append(got, req)
		// subscriptions-api's credits.Decision with the embedded billing.ConsumeResult.
		owed := int64(0)
		if req.AllowOwed {
			owed = req.Units - 2
		}
		_, _ = w.Write([]byte(`{"allowed":true,"from_quota":0,"from_bundle":2,"overage_units":0,"overage_kes":0,"owed":` +
			jsonInt(owed) + `,"bundle_balance":0,"quota_balance":0}`))
	}))
	defer srv.Close()
	h := &OSHandler{credits: NewHTTPCreditSpender(srv.URL, "k", zap.NewNop()), logger: zap.NewNop(),
		registry: func(context.Context) registry.Registry { return registry.Defaults() }}
	tid := uuid.New()

	if _, err := h.spend(WithBoughtFirst(context.Background()), tid, 5, "render:v1", "Video ad"); err != nil {
		t.Fatal(err)
	}
	extra := h.chargeOverrun(context.Background(), tid, "render:v1", "Video ad", 1, 1.3)
	want := registry.Defaults().CostCredits(1.3) - 1
	if extra != want {
		t.Fatalf("top-up %d, want %d (the owed part still counts toward the work)", extra, want)
	}
	if len(got) != 2 {
		t.Fatalf("%d calls", len(got))
	}
	if got[0].AllowOwed {
		t.Fatalf("a start charge must never owe: %+v", got[0])
	}
	if c := got[1]; !c.AllowOwed || !c.BoughtFirst || c.Key != "render:v1:cost" || c.Units != int64(want) || c.TenantID != tid.String() {
		t.Fatalf("post-render charge: %+v", c)
	}
}

// The decision decodes the owed part subscriptions-api answers.
func TestCreditDecisionReadsOwed(t *testing.T) {
	var d CreditDecision
	if err := json.Unmarshal([]byte(`{"allowed":true,"owed":7,"from_bundle":3}`), &d); err != nil || !d.Allowed || d.Owed != 7 {
		t.Fatalf("%+v %v", d, err)
	}
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
