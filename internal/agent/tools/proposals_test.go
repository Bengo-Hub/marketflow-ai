package tools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

func proposalTool(t *testing.T, name, base string) *Proposal {
	t.Helper()
	for _, tool := range NewProposalTools(base, "key", zap.NewNop()) {
		if tool.Name() == name {
			return tool.(*Proposal)
		}
	}
	t.Fatalf("no tool %s", name)
	return nil
}

func TestProposalToolsAreTheSix(t *testing.T) {
	got := NewProposalTools("http://x", "k", zap.NewNop())
	if len(got) != len(ProposalToolNames) {
		t.Fatalf("got %d tools, want %d", len(got), len(ProposalToolNames))
	}
	for i, tool := range got {
		if tool.Name() != ProposalToolNames[i] {
			t.Errorf("tool %d is %s, want %s", i, tool.Name(), ProposalToolNames[i])
		}
	}
}

func TestProposalOutsideARunIsRefused(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer srv.Close()
	out, err := proposalTool(t, "pause_campaign", srv.URL).Invoke(context.Background(), uuid.New(),
		`{"campaign_id":"`+uuid.NewString()+`","reason":"cost per lead doubled"}`)
	if err != nil || !strings.Contains(out, "only a custom agent run") || called {
		t.Fatalf("out=%s err=%v called=%v", out, err, called)
	}
}

func TestProposalSavesCleanArgs(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/internal/agents/proposals" || r.Header.Get("X-API-Key") != "key" {
			t.Errorf("unexpected call %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"id":"p1"}`))
	}))
	defer srv.Close()
	tenant := uuid.New()
	ctx := WithRunID(context.Background(), "run-1")
	out, err := proposalTool(t, "generate_ad_brief", srv.URL).Invoke(ctx, tenant,
		`{"title":"Python course January","offering_name":"Python for kids","objective":"leads","language":"sw","tenant_id":"other"}`)
	if err != nil || !strings.Contains(out, `"proposal_id":"p1"`) || !strings.Contains(out, "waiting_for_approval") {
		t.Fatalf("out=%s err=%v", out, err)
	}
	if got["tenant_id"] != tenant.String() || got["run_id"] != "run-1" || got["tool"] != "generate_ad_brief" {
		t.Fatalf("body %v", got)
	}
	args := got["args"].(map[string]any)
	if args["objective"] != "leads" || args["language"] != "sw" || args["tenant_id"] != nil {
		t.Fatalf("args %v", args)
	}
}

func TestProposalBadArgsNeverCallTheAPI(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer srv.Close()
	ctx := WithRunID(context.Background(), "run-1")
	cases := map[string]string{
		"generate_ad_brief": `{"title":"x","offering_name":"y","objective":"fame"}`,
		"generate_script":   `{"brief_id":"../../campaigns"}`,
		"schedule_publish":  `{"version_id":"` + uuid.NewString() + `","platforms":["myspace"]}`,
		"launch_campaign":   `{}`,
	}
	for name, args := range cases {
		out, err := proposalTool(t, name, srv.URL).Invoke(ctx, uuid.New(), args)
		if err != nil || !strings.Contains(out, `"error"`) {
			t.Errorf("%s: out=%s err=%v", name, out, err)
		}
	}
	if called {
		t.Fatal("a bad proposal reached the API")
	}
}

func TestProposalRefusalIsShownToTheModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"Proposal tools need a plan with Autopilot","code":"plan_required"}`))
	}))
	defer srv.Close()
	out, _ := proposalTool(t, "render_creative", srv.URL).Invoke(WithRunID(context.Background(), "r"), uuid.New(),
		`{"version_id":"`+uuid.NewString()+`"}`)
	if !strings.Contains(out, "need a plan with Autopilot") {
		t.Fatalf("out=%s", out)
	}
}

func TestCampaignInsightsReadsWithTheRunTenant(t *testing.T) {
	tenant := uuid.New()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tenant_id") != tenant.String() || r.URL.Query().Get("days") != "30" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"campaigns":[]}`))
	}))
	defer srv.Close()
	out, err := NewGetCampaignInsights(srv.URL, "k", zap.NewNop()).Invoke(context.Background(), tenant, `{"days":400}`)
	if err != nil || out != `{"campaigns":[]}` {
		t.Fatalf("out=%s err=%v", out, err)
	}
}
