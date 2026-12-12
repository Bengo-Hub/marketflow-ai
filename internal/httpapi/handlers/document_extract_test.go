package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"
)

const tinyPNG = "data:image/png;base64,iVBORw0KGgo="

func TestFilterDocumentLines(t *testing.T) {
	in := []DocumentLine{
		{Date: "2026-12-04", Amount: 26270, Direction: "Credit", Payer: "JOHN KIHORO", Reference: "  RLK8X2  "},
		{Date: "04/12/2026", Amount: 100, Direction: "credit"},             // not ISO
		{Date: "2026-12-04", Amount: 0, Direction: "debit"},                // no amount
		{Date: "2026-12-04", Amount: 50, Direction: "transfer"},            // unknown direction
		{Date: "2026-12-04", Amount: 119, Direction: "debit", Balance: -5}, // bad balance cleared
	}
	kept, dropped := FilterDocumentLines(in)
	if len(kept) != 2 || dropped != 3 {
		t.Fatalf("kept %d dropped %d", len(kept), dropped)
	}
	if kept[0].Direction != "credit" || kept[0].Reference != "RLK8X2" {
		t.Errorf("first line = %+v", kept[0])
	}
	if kept[1].Balance != 0 {
		t.Errorf("negative balance kept: %+v", kept[1])
	}
}

func TestDocumentExtractValidatesAndFilters(t *testing.T) {
	var gotImages int
	vision := func(_ context.Context, system, user string, images []string) (string, string, float64, error) {
		gotImages = len(images)
		if !strings.Contains(user, "bank or M-Pesa statement") {
			t.Errorf("user prompt = %q", user)
		}
		return `{"lines":[{"date":"2026-12-03","amount":22078,"direction":"credit","payer":"JAMES MWANIKI"},{"date":"bad","amount":1,"direction":"credit"}]}`, "anthropic/claude-haiku-5-5", 0.002, nil
	}
	h := NewDocumentExtractHandler(vision, zap.NewNop())
	call := func(body map[string]any) (*httptest.ResponseRecorder, map[string]any) {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		h.Extract(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b)))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec, out
	}

	if rec, _ := call(map[string]any{"tenant_id": "t", "kind": "invoice", "images": []string{tinyPNG}}); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown kind = %d", rec.Code)
	}
	if rec, _ := call(map[string]any{"tenant_id": "t", "kind": "receipt", "images": []string{"https://example.com/a.png"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("an address instead of a data URL = %d", rec.Code)
	}
	rec, out := call(map[string]any{"tenant_id": "t", "kind": "bank_statement", "images": []string{tinyPNG, tinyPNG}})
	if rec.Code != http.StatusOK || gotImages != 2 {
		t.Fatalf("status %d images %d", rec.Code, gotImages)
	}
	lines, _ := out["lines"].([]any)
	if len(lines) != 1 || out["dropped"] != float64(1) {
		t.Fatalf("lines %v dropped %v", lines, out["dropped"])
	}
}
