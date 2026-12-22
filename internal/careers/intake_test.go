package careers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The reader asks erp-api's public postings route for the business's slug, and only an
// internship or attachment posting opens the attachment intake.
func TestIntakeReadsTheERPPostings(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/careers/codevertex/postings":
			_, _ = w.Write([]byte(`{"data":[{"slug":"go-dev","title":"Go developer","employment_type":"full_time"},` +
				`{"slug":"ict-2027","title":"ICT attachment, January 2027","employment_type":"internship","application_deadline":"2027-01-10"}],"count":2}`))
		case "/api/v1/careers/quiet/postings":
			_, _ = w.Write([]byte(`{"data":[],"count":0}`))
		case "/api/v1/careers/jobsonly/postings":
			_, _ = w.Write([]byte(`{"data":[{"slug":"sales","title":"Sales lead","employment_type":"full_time"}],"count":1}`))
		default:
			http.Error(w, `{"error":"not_found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	r := &Reader{BaseURL: srv.URL + "/"}
	ctx := context.Background()

	got := r.Attachment(ctx, " Codevertex ")
	if got.State != Open || len(got.Postings) != 1 || got.Postings[0].Slug != "ict-2027" || got.Postings[0].Deadline != "2027-01-10" {
		t.Fatalf("attachment intake: %+v", got)
	}
	if asked[0] != "GET /api/v1/careers/codevertex/postings" {
		t.Fatalf("request: %q", asked[0])
	}
	if got := r.Jobs(ctx, "codevertex"); got.State != Open || len(got.Postings) != 2 {
		t.Fatalf("jobs: %+v", got)
	}
	if got := r.Attachment(ctx, "jobsonly"); got.State != Closed {
		t.Fatalf("a job posting is no attachment intake: %+v", got)
	}
	if got := r.Attachment(ctx, "quiet"); got.State != Closed {
		t.Fatalf("no postings: %+v", got)
	}
	// A business with no ERP organisation, or an ERP outage, is unknown: nothing is promised.
	if got := r.Attachment(ctx, "nobody"); got.State != Unknown {
		t.Fatalf("no organisation: %+v", got)
	}
	if got := (&Reader{}).Attachment(ctx, "codevertex"); got.State != Unknown {
		t.Fatalf("no ERP configured: %+v", got)
	}
	if got := (&Reader{BaseURL: "http://127.0.0.1:1"}).Attachment(ctx, "codevertex"); got.State != Unknown {
		t.Fatalf("ERP down: %+v", got)
	}
}
