package team

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/guardrail"
)

// Every finished turn of the team is kept at marketflow-api as a run of the Marketing Manager
// (marketingos/team_runs.go), so the owner can see who worked on it and from which figures.

// Ways into the team.
const (
	SourcePortal   = "portal"
	SourceWhatsApp = "whatsapp"
	SourcePlanner  = "planner"
	SourceScript   = "script"
	SourceIdeas    = "ideas"
)

// TurnStep is one specialist's part of a turn: what it did, never what it wrote.
type TurnStep struct {
	Member   string   `json:"member"`
	Playbook string   `json:"playbook,omitempty"`
	Task     string   `json:"task,omitempty"`
	Tools    []string `json:"tools,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// Turn is one finished turn.
type Turn struct {
	TenantID  uuid.UUID  `json:"tenant_id"`
	RunID     string     `json:"run_id"`
	Source    string     `json:"source"`
	Request   string     `json:"request,omitempty"`
	Steps     []TurnStep `json:"steps"`
	Plays     []string   `json:"plays,omitempty"`
	Notes     []string   `json:"notes,omitempty"`
	Tokens    int        `json:"tokens,omitempty"`
	StartedAt time.Time  `json:"started_at"`
}

// TurnKeeper keeps finished turns; APISource implements it.
type TurnKeeper interface {
	KeepTurn(ctx context.Context, t Turn) error
}

// TurnOf is what an answered request leaves to keep. false when no specialist worked: a question, a
// quote, or Vera's own answer.
func TurnOf(tenantID uuid.UUID, runID, source, request string, res *Result) (Turn, bool) {
	if res == nil || res.Route != RouteDone || len(res.Steps) == 0 {
		return Turn{}, false
	}
	t := Turn{TenantID: tenantID, RunID: runID, Source: source, Request: request, Notes: notesOf(res.Findings)}
	for _, st := range res.Steps {
		t.Steps = append(t.Steps, TurnStep{Member: st.Member, Playbook: st.Playbook, Task: st.Task, Tools: st.Tools, Error: st.Error})
	}
	for _, c := range res.Calls {
		t.Tokens += c.Usage.TotalTokens
	}
	return t, true
}

// ScriptTurn is what a written video script leaves to keep.
func ScriptTurn(tenantID uuid.UUID, versionID, offering string, ugc bool, res *VideoScriptResult) (Turn, bool) {
	if res == nil || res.Script == nil {
		return Turn{}, false
	}
	step := TurnStep{Member: "content_creator", Playbook: "video-script", Task: "Video script for " + offering}
	if ugc {
		step.Playbook = "ugc-video"
	}
	t := Turn{TenantID: tenantID, RunID: "script:" + versionID, Source: SourceScript, Notes: notesOf(res.Findings)}
	if res.SettingBrief != nil {
		t.Steps = append(t.Steps, TurnStep{Member: "strategist", Task: "Where the scenes happen"})
	}
	t.Steps = append(t.Steps, step)
	if s := res.Script.Strategy; s != nil && s.Play != "" {
		t.Plays = []string{s.Play}
	}
	for _, c := range res.Calls {
		t.Tokens += c.Usage.TotalTokens
	}
	return t, true
}

// notesOf are the reviewer's remarks in one line each.
func notesOf(findings []Finding) []string {
	var out []string
	for _, f := range findings {
		if f.Issue != "" {
			out = append(out, f.Issue)
		}
	}
	return out
}

// KeepTurn implements TurnKeeper. Phone numbers and e-mail addresses are masked first.
func (s *APISource) KeepTurn(ctx context.Context, t Turn) error {
	if s == nil || s.BaseURL == "" || s.Key == "" {
		return fmt.Errorf("team turn: marketflow-api not configured")
	}
	t.Request = guardrail.MaskPII(t.Request)
	t.Steps = append([]TurnStep(nil), t.Steps...)
	for i := range t.Steps {
		t.Steps[i].Task = guardrail.MaskPII(t.Steps[i].Task)
	}
	body, err := json.Marshal(t)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(s.BaseURL, "/")+"/api/v1/internal/os/team/runs", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", s.Key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client().Do(req)
	if err != nil {
		return fmt.Errorf("team turn: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("team turn: status %d", resp.StatusCode)
	}
	return nil
}
