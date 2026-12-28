package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	call := func(body map[string]any) (*httptest.ResponseRecorder, map[string]any) { return readDoc(h, body) }

	bad := map[string]map[string]any{
		"unknown kind":        {"tenant_id": docTenant, "kind": "invoice", "images": []string{tinyPNG}},
		"no tenant":           {"tenant_id": "t", "kind": "receipt", "images": []string{tinyPNG}},
		"an address":          {"tenant_id": docTenant, "kind": "receipt", "images": []string{"https://example.com/a.png"}},
		"nothing to read":     {"tenant_id": docTenant, "kind": "receipt"},
		"images and a pdf":    {"tenant_id": docTenant, "kind": "receipt", "images": []string{tinyPNG}, "pdf": tinyPDF},
		"a pdf that is a png": {"tenant_id": docTenant, "kind": "receipt", "pdf": strings.Replace(tinyPNG, "image/png", "application/pdf", 1)},
		"a pdf as an image":   {"tenant_id": docTenant, "kind": "receipt", "images": []string{tinyPDF}},
	}
	for name, body := range bad {
		if rec, _ := call(body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", name, rec.Code)
		}
	}
	rec, out := call(map[string]any{"tenant_id": docTenant, "kind": "bank_statement", "images": []string{tinyPNG, tinyPNG}})
	if rec.Code != http.StatusOK || gotImages != 2 {
		t.Fatalf("status %d images %d", rec.Code, gotImages)
	}
	lines, _ := out["lines"].([]any)
	if len(lines) != 1 || out["dropped"] != float64(1) {
		t.Fatalf("lines %v dropped %v", lines, out["dropped"])
	}
}

const (
	docTenant = "5b8a7d52-0f0e-4a57-9c0e-3f1f0a4f2b11"
	tinyPDF   = "data:application/pdf;base64,JVBERi0xLjQK"
	oneRow    = `{"lines":[{"date":"2026-12-03","amount":22078,"direction":"credit"}]}`
)

func readDoc(h *DocumentExtractHandler, body map[string]any) (*httptest.ResponseRecorder, map[string]any) {
	b, _ := json.Marshal(body)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b))
	req.Header.Set("Idempotency-Key", "doc-1")
	h.Extract(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

// Claude may wrap its answer in a code fence; the rows still count.
func TestDocumentExtractReadsAPDFAndAFencedAnswer(t *testing.T) {
	var got []string
	h := NewDocumentExtractHandler(func(_ context.Context, _, _ string, images []string) (string, string, float64, error) {
		got = images
		return "```json\n" + oneRow + "\n```", "anthropic/m", 0.01, nil
	}, zap.NewNop())
	rec, out := readDoc(h, map[string]any{"tenant_id": docTenant, "kind": "bank_statement", "pdf": tinyPDF})
	if rec.Code != http.StatusOK || len(got) != 1 || got[0] != tinyPDF {
		t.Fatalf("status %d sent %v", rec.Code, got)
	}
	if lines, _ := out["lines"].([]any); len(lines) != 1 {
		t.Fatalf("lines = %v", out)
	}
}

func TestDocumentExtractChargesTheRead(t *testing.T) {
	body := map[string]any{"tenant_id": docTenant, "kind": "bank_statement", "images": []string{tinyPNG}}
	key := "docread:" + docTenant + ":doc-1"
	answer := func(reply string, cost float64, err error, calls *int) VisionFunc {
		return func(context.Context, string, string, []string) (string, string, float64, error) {
			*calls++
			return reply, "anthropic/m", cost, err
		}
	}
	allowed := CreditDecision{Allowed: true}

	calls, paid := 0, &keySpender{decision: allowed}
	h := NewDocumentExtractHandler(answer(oneRow, 0.05, nil, &calls), zap.NewNop()).WithCredits(osWith(paid))
	if rec, _ := readDoc(h, body); rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	// 0.05 USD is 8 KES of cost with the buffers: 2 credits, so 1 more than the base price.
	if len(paid.keys) != 2 || paid.keys[0] != key || paid.units[0] != 1 || paid.keys[1] != key+":cost" || paid.units[1] != 1 {
		t.Fatalf("charges %v %v", paid.keys, paid.units)
	}

	calls = 0
	none := &fakeSpender{decision: CreditDecision{Allowed: false}}
	h = NewDocumentExtractHandler(answer(oneRow, 0.01, nil, &calls), zap.NewNop()).WithCredits(osWith(none))
	if rec, out := readDoc(h, body); rec.Code != http.StatusPaymentRequired || out["error"] != CreditsExhaustedCode || calls != 0 {
		t.Fatalf("no credits = %d %v, model calls %d", rec.Code, out, calls)
	}

	for name, c := range map[string]struct {
		vision VisionFunc
		code   int
	}{
		"no model":      {answer("", 0, errors.New("503"), &calls), http.StatusServiceUnavailable},
		"cut answer":    {answer("", 0.04, ErrReplyCut, &calls), http.StatusUnprocessableEntity},
		"nothing found": {answer(`{"lines":[]}`, 0.01, nil, &calls), http.StatusOK},
	} {
		sp := &fakeSpender{decision: allowed}
		h = NewDocumentExtractHandler(c.vision, zap.NewNop()).WithCredits(osWith(sp))
		if rec, _ := readDoc(h, body); rec.Code != c.code || sp.spent != 1 || len(sp.refunded) != 1 || sp.refunded[0] != key {
			t.Errorf("%s: status %d spent %d refunded %v", name, rec.Code, sp.spent, sp.refunded)
		}
	}
}
