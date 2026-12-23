package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/registry"
)

func picturesCall(h *OSHandler, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.Pictures(rec, httptest.NewRequest(http.MethodPost, "/api/v1/internal/creative/pictures", strings.NewReader(body)))
	return rec
}

func picturesBody(extra string) string {
	return `{"tenant_id":"` + uuid.NewString() + `","job_id":"` + uuid.NewString() +
		`","prompts":["Children coding on laptops in a Nairobi classroom","A girl showing her Scratch game"]` + extra + `}`
}

func TestPicturesEndpointGuardsChargesAndRefunds(t *testing.T) {
	h := &OSHandler{logger: zap.NewNop(), registry: func(context.Context) registry.Registry { return registry.Defaults() }}
	if rec := picturesCall(h, picturesBody("")); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured = %d", rec.Code)
	}
	// No provider keys: every route is unavailable, so making fails cleanly.
	h.SetPosters(media.NewPosters(func(context.Context, string) string { return "" }, noStore{}, nil))
	for _, bad := range []string{
		`{"tenant_id":"x"}`,
		`{"tenant_id":"` + uuid.NewString() + `","job_id":"nope","prompts":["a"]}`,
		picturesBody(`,"format":"800x600"`),
		`{"tenant_id":"` + uuid.NewString() + `","job_id":"` + uuid.NewString() + `","prompts":[]}`,
		`{"tenant_id":"` + uuid.NewString() + `","job_id":"` + uuid.NewString() + `","prompts":[" "]}`,
		`{"tenant_id":"` + uuid.NewString() + `","job_id":"` + uuid.NewString() + `","prompts":["a","b","c","d","e","f","g","h","i"]}`,
	} {
		if rec := picturesCall(h, bad); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s -> %d, want 400", bad, rec.Code)
		}
	}

	broke := &fakeSpender{decision: CreditDecision{Allowed: false}}
	h.credits = broke
	if rec := picturesCall(h, picturesBody("")); rec.Code != http.StatusPaymentRequired {
		t.Fatalf("no credits = %d", rec.Code)
	}

	paid := &fakeSpender{decision: CreditDecision{Allowed: true}}
	h.credits = paid
	rec := picturesCall(h, picturesBody(""))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "nothing was charged") {
		t.Fatalf("failed pictures = %d %s", rec.Code, rec.Body.String())
	}
	if paid.spent != 4 || len(paid.refunded) != 2 || !strings.HasPrefix(paid.refunded[0], "picture:") {
		t.Fatalf("charged %d and refunded %v; want the poster price twice, then two picture refunds", paid.spent, paid.refunded)
	}
}

func TestPicturePromptKeepsWordsOut(t *testing.T) {
	p := media.NeutralPrompt("Children coding on laptops at a counter with a Lipa na M-Pesa sign", &media.CueRules{
		Marks: map[string]string{"lipa na m-pesa": "mobile money"}, Realism: "Real photo look."})
	if strings.Contains(strings.ToLower(p), "m-pesa") || !strings.Contains(p, "Real photo look") {
		t.Fatalf("neutral prompt = %q", p)
	}
}

// A picture marketflow-api could not keep gets its charge and its cost top-up back, by the
// picture's own key only (Sprint 28: the library filled while the pictures were made).
func TestPictureRefundReturnsOnlyThatPicture(t *testing.T) {
	paid := &fakeSpender{decision: CreditDecision{Allowed: true}}
	h := &OSHandler{logger: zap.NewNop(), credits: paid}
	r := chi.NewRouter()
	r.Post("/pictures/{job_id}/{index}/refund", h.PictureRefund)
	call := func(path, body string) int {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		return rec.Code
	}
	job, tenant := uuid.NewString(), `{"tenant_id":"`+uuid.NewString()+`"}`
	if code := call("/pictures/"+job+"/1/refund", tenant); code != http.StatusOK {
		t.Fatalf("refund = %d", code)
	}
	want := "picture:" + job + ":1"
	if len(paid.refunded) != 2 || paid.refunded[0] != want || paid.refunded[1] != media.CostChargeKey(want) {
		t.Fatalf("refunded %v, want %s and its cost key", paid.refunded, want)
	}
	for _, bad := range []struct{ path, body string }{
		{"/pictures/not-a-job/1/refund", tenant},
		{"/pictures/" + job + "/-1/refund", tenant},
		{"/pictures/" + job + "/8/refund", tenant},
		{"/pictures/" + job + "/x/refund", tenant},
		{"/pictures/" + job + "/1/refund", `{"tenant_id":"nope"}`},
	} {
		if code := call(bad.path, bad.body); code != http.StatusBadRequest {
			t.Errorf("%s %s = %d, want 400", bad.path, bad.body, code)
		}
	}
	if len(paid.refunded) != 2 {
		t.Fatalf("a bad call refunded: %v", paid.refunded)
	}
}
