package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/team"
)

// Every field marketflow-api asks for is allowed and written. The Boost text was asked for and
// refused with 400 from 7 to 28 December 2026.
func TestInternalFields(t *testing.T) {
	for _, f := range []string{"ad_headline", "ad_long_headline", "ad_description", "post_hashtags", "search_theme", "review_reply",
		"presence_bio_short", "presence_bio_medium", "presence_bio_long", "meta_ad_headline", "meta_primary_text", "meta_interests", "gbp_update",
		"follow_up_message"} {
		if !internalFields[f] {
			t.Errorf("%s is refused", f)
		}
	}
	for f := range internalFields {
		if _, ok := team.FieldSpecs[f]; !ok {
			t.Errorf("%s has no writer", f)
		}
	}
	h := &OSHandler{runtime: &team.Runtime{}, logger: zap.NewNop()}
	rec := httptest.NewRecorder()
	h.InternalFieldSuggest(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"tenant_id":"`+uuid.NewString()+`","field":"positioning"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a field of the owner's own form: status %d", rec.Code)
	}
}
