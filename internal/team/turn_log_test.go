package team

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/llm"
)

func TestTurnOfKeepsWhoWorkedNotWhatWasWritten(t *testing.T) {
	tid := uuid.New()
	res := &Result{Route: RouteDone,
		Steps: []Step{
			{Member: "performance_analyst", Playbook: "weekly-report", Task: "Why leads dropped", Tools: []string{"get_results"}, Text: "The long answer"},
			{Member: "content_creator", Playbook: "captions", Error: "no answer"}},
		Findings: []Finding{{Issue: "AI tell"}, {}},
		Calls:    []llm.Call{{Usage: ai.Usage{TotalTokens: 40}}, {Usage: ai.Usage{TotalTokens: 2}}}}
	turn, ok := TurnOf(tid, "r1", SourcePortal, "Why did leads drop?", res)
	if !ok || len(turn.Steps) != 2 || turn.Steps[0].Tools[0] != "get_results" || turn.Steps[1].Error != "no answer" || turn.Tokens != 42 || len(turn.Notes) != 1 {
		t.Fatalf("%+v", turn)
	}
	b, _ := json.Marshal(turn)
	if strings.Contains(string(b), "The long answer") {
		t.Fatalf("the draft itself stays out: %s", b)
	}
	for name, r := range map[string]*Result{"none": nil, "a quote": {Route: RouteQuote}, "Vera alone": {Route: RouteChat}, "nobody worked": {Route: RouteDone}} {
		if _, ok := TurnOf(tid, "r1", SourcePortal, "x", r); ok {
			t.Errorf("%s is not a turn of the team", name)
		}
	}
}

func TestScriptTurnNamesThePlay(t *testing.T) {
	turn, ok := ScriptTurn(uuid.New(), "v1", "Shea butter", true, &VideoScriptResult{
		Script: &VideoScript{Strategy: &Strategy{Play: "question.pain.discount"}}, SettingBrief: &SettingBrief{}})
	if !ok || turn.RunID != "script:v1" || len(turn.Steps) != 2 || turn.Steps[1].Playbook != "ugc-video" || turn.Plays[0] != "question.pain.discount" {
		t.Fatalf("%+v", turn)
	}
	if _, ok := ScriptTurn(uuid.New(), "v1", "Shea butter", false, &VideoScriptResult{}); ok {
		t.Fatal("no script, nothing to keep")
	}
}

func TestKeepTurnMasksPersonalDetails(t *testing.T) {
	var path, key string
	var sent Turn
	status := http.StatusNoContent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, key = r.URL.Path, r.Header.Get("X-API-Key")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &sent)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	s := &APISource{BaseURL: srv.URL, Key: "k"}
	turn := Turn{TenantID: uuid.New(), RunID: "r1", Source: SourcePortal, Request: "Write to jane@example.com",
		Steps: []TurnStep{{Member: "sales_rep", Task: "Message for jane@example.com"}}}
	if err := s.KeepTurn(context.Background(), turn); err != nil {
		t.Fatal(err)
	}
	if path != "/api/v1/internal/os/team/runs" || key != "k" || sent.RunID != "r1" {
		t.Fatalf("%s %s %+v", path, key, sent)
	}
	if strings.Contains(sent.Request, "jane@") || strings.Contains(sent.Steps[0].Task, "jane@") {
		t.Fatalf("masked: %+v", sent)
	}
	if turn.Steps[0].Task != "Message for jane@example.com" {
		t.Fatal("the turn itself is not changed")
	}
	status = http.StatusInternalServerError
	if err := s.KeepTurn(context.Background(), turn); err == nil {
		t.Fatal("a refusal is an error")
	}
	if err := (&APISource{}).KeepTurn(context.Background(), turn); err == nil {
		t.Fatal("not set up is an error")
	}
}
