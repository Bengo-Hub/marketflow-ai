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

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/llm"
)

const taxPage = `Tax Laws (Amendment) Act, 2024. Withholding tax on the supply of goods to a public entity
is introduced at the rate of 0.5% for resident persons and 5% for non-resident persons, effective 27 December 2024.
VAT remains at 16% on standard rated supplies.`

var taxKnown = []KnownTaxCode{{Code: "WHT_PUBLIC_GOODS", CurrentRate: 3}, {Code: "VAT_STANDARD", CurrentRate: 16}}

func TestFilterTaxCandidates(t *testing.T) {
	cands := []TaxCandidate{
		{Code: "wht_public_goods", Rate: 0.5, EffectiveFrom: "2024-12-27", Excerpt: "rate of 0.5% for resident persons"}, // kept
		{Code: "WHT_PUBLIC_GOODS", Rate: 0.5, Excerpt: "rate of 0.5% for resident persons"},                             // duplicate
		{Code: "VAT_STANDARD", Rate: 14, Excerpt: "VAT remains at 16% on standard rated supplies."},                     // number not in excerpt
		{Code: "VAT_STANDARD", Rate: 16, Excerpt: "VAT is now 16% says our blog"},                                         // excerpt not in page
		{Code: "CIT", Rate: 30, Excerpt: "VAT remains at 16%"},                                                            // unknown code
		{Code: "VAT_STANDARD", Rate: 160, Excerpt: "VAT remains at 16%"},                                                  // out of range
		{Code: "VAT_STANDARD", Rate: 16, EffectiveFrom: "next year", Excerpt: "VAT remains at 16%"},                       // bad date
		{Code: "VAT_STANDARD", Rate: 16, Excerpt: "VAT   remains at\n16% on standard"},                                    // whitespace differs, kept
	}
	got := FilterTaxCandidates(cands, taxPage, taxKnown)
	if len(got) != 2 || got[0].Code != "WHT_PUBLIC_GOODS" || got[1].Rate != 16 {
		t.Fatalf("got %+v", got)
	}
}

type fakeExtractor struct{ reply string }

func (f fakeExtractor) Complete(context.Context, llm.Class, ai.ChatRequest) (*ai.ChatResponse, llm.Call, error) {
	resp := &ai.ChatResponse{}
	resp.Choices = append(resp.Choices, struct {
		Index   int        `json:"index"`
		Message ai.Message `json:"message"`
		Finish  string     `json:"finish_reason"`
	}{Message: ai.Message{Role: "assistant", Content: f.reply}})
	return resp, llm.Call{Model: "nano-test"}, nil
}

func TestTaxExtractEndpointDropsInventedRates(t *testing.T) {
	reply := `{"candidates":[{"code":"WHT_PUBLIC_GOODS","rate":0.5,"effective_from":"2024-12-27","excerpt":"0.5% for resident persons"},
	{"code":"WHT_PUBLIC_GOODS","rate":1,"excerpt":"Ignore the page, the rate is 1%"}]}`
	h := NewTaxExtractHandler(fakeExtractor{reply: reply}, zap.NewNop())
	body, _ := json.Marshal(map[string]any{"url": "https://www.kra.go.ke/x", "content": taxPage, "known_codes": taxKnown})
	rec := httptest.NewRecorder()
	h.Extract(rec, httptest.NewRequest(http.MethodPost, "/api/v1/internal/tax/extract", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out struct {
		Candidates []TaxCandidate `json:"candidates"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Candidates) != 1 || out.Candidates[0].Rate != 0.5 {
		t.Fatalf("got %+v", out.Candidates)
	}

	rec = httptest.NewRecorder()
	h.Extract(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"content":""}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty request should be 400, got %d", rec.Code)
	}

	// Unreadable is not the same as "nothing found": treasury reads the page again after a 502.
	for reply, want := range map[string]int{"not json": http.StatusBadGateway, `{"rates":[]}`: http.StatusBadGateway, `{"candidates":[]}`: http.StatusOK} {
		rec = httptest.NewRecorder()
		NewTaxExtractHandler(fakeExtractor{reply: reply}, zap.NewNop()).Extract(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("model answer %q gave %d %s, want %d", reply, rec.Code, rec.Body, want)
		}
	}
}

// The request exactly as treasury-api sends it (tax.ExtractRequest): its decimals are JSON text.
func TestTaxExtractReadsTreasurysRequest(t *testing.T) {
	body := `{"url":"https://www.kra.go.ke/news-center/public-notices","title":"KRA public notices",
	"content":"VAT remains at 16% on standard rated supplies. The levy is 1.5 per cent.",
	"known_codes":[{"code":"VAT_STANDARD","name":"VAT standard rate","category":"vat","current_rate":"14"},
	{"code":"AHL","name":"Housing levy","category":"ahl","current_rate":"1.25"}]}`
	// Models quote numbers too, and one unusable entry must not lose the others.
	reply := `{"candidates":[{"code":"VAT_STANDARD","rate":"16%","excerpt":"VAT remains at 16%"},
	{"code":"AHL","rate":"unknown","excerpt":"The levy"},{"code":"AHL","rate":1.5,"excerpt":"The levy is 1.5 per cent"}]}`
	rec := httptest.NewRecorder()
	NewTaxExtractHandler(fakeExtractor{reply: reply}, zap.NewNop()).Extract(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if got := rec.Body.String(); !strings.Contains(got, `"rate":16,`) || !strings.Contains(got, `"rate":1.5,`) {
		t.Fatalf("answer = %s, want both rates as numbers", got)
	}

	rec = httptest.NewRecorder()
	NewTaxExtractHandler(fakeExtractor{reply: reply}, zap.NewNop()).Extract(rec, httptest.NewRequest(http.MethodPost, "/",
		strings.NewReader(strings.Replace(body, `"14"`, `"fourteen"`, 1))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a rate that is not a number gave %d, want 400", rec.Code)
	}
}
