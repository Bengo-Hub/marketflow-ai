package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/team"
)

func postRaw(h http.HandlerFunc, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	return rec
}

// The business's own banned claims block even when no model answers, and the verdict says that the
// model did not read the words.
func TestComplianceReviewAnswers(t *testing.T) {
	h := &OSHandler{runtime: team.New(team.Config{}), source: bannedSource{`{"banned_claims":["cures eczema"]}`}, logger: zap.NewNop()}
	rec := postRaw(h.ComplianceReview, `{"tenant_id":"`+uuid.NewString()+`","lines":[{"key":"caption","text":"This lotion cures eczema"}]}`)
	var v team.ComplianceVerdict
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
	if v.Status != team.VerdictBlocked || v.Full || len(v.Findings) == 0 || v.Findings[0].Line != "caption" || !v.Findings[0].Blocks {
		t.Fatalf("%+v", v)
	}
}

// Rules that cannot be read are never taken for "no rules".
func TestComplianceReviewRefuses(t *testing.T) {
	ok := `{"tenant_id":"` + uuid.NewString() + `","lines":[{"key":"caption","text":"Soft skin"}]}`
	ready := &OSHandler{runtime: team.New(team.Config{}), source: bannedSource{`{}`}, logger: zap.NewNop()}
	noRules := &OSHandler{runtime: team.New(team.Config{}), source: fakeContextSource{err: errors.New("down")}, logger: zap.NewNop()}
	for name, c := range map[string]struct {
		h    *OSHandler
		body string
		want int
	}{
		"not configured":   {&OSHandler{logger: zap.NewNop()}, ok, http.StatusServiceUnavailable},
		"rules not read":   {noRules, ok, http.StatusServiceUnavailable},
		"broken body":      {ready, `{`, http.StatusBadRequest},
		"no tenant":        {ready, `{"lines":[{"key":"caption","text":"Soft skin"}]}`, http.StatusBadRequest},
		"clean words pass": {ready, ok, http.StatusOK},
	} {
		if rec := postRaw(c.h.ComplianceReview, c.body); rec.Code != c.want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

// Only the business's own files are read; a file that cannot be read now says so.
func TestMediaWordsAnswers(t *testing.T) {
	h := &OSHandler{ads: media.NewAds(nil, nil), logger: zap.NewNop()}
	id := uuid.NewString()
	for name, c := range map[string]struct {
		body string
		want int
	}{
		"broken body":     {`{`, http.StatusBadRequest},
		"no tenant":       {`{"url":"https://cdn.example/x.jpg"}`, http.StatusBadRequest},
		"no link":         {`{"tenant_id":"` + id + `","url":" "}`, http.StatusBadRequest},
		"another's file":  {`{"tenant_id":"` + id + `","url":"https://cdn.example/marketflow/` + uuid.NewString() + `/x.jpg"}`, http.StatusBadRequest},
		"not a link":      {`{"tenant_id":"` + id + `","url":"x.jpg"}`, http.StatusBadRequest},
		"nothing to read": {`{"tenant_id":"` + id + `","url":"https://cdn.example/marketflow/` + id + `/x.jpg"}`, http.StatusServiceUnavailable},
	} {
		if rec := postRaw(h.MediaWords, c.body); rec.Code != c.want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}
