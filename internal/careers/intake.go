// Package careers reads a business's open careers postings from erp-api, which owns recruitment,
// so Vera can tell an applicant whether an attachment, internship or job intake is open (owner,
// 22 December 2026: applications only while a position is open, closed by default).
package careers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Intake states. Unknown means Vera cannot see it (no ERP, an outage, a business that does not
// use ERP recruitment): the answer then promises nothing either way.
const (
	Open    = "open"
	Closed  = "closed"
	Unknown = "unknown"
)

// Posting is the part of an open posting the answer may name.
type Posting struct {
	Title          string `json:"title"`
	Slug           string `json:"slug"`
	EmploymentType string `json:"employment_type,omitempty"`
	Deadline       string `json:"application_deadline,omitempty"`
}

// Intake is what is open for one kind of applicant.
type Intake struct {
	State    string    `json:"state"`
	Postings []Posting `json:"postings,omitempty"`
}

// Bounds: a visitor is waiting, so one short attempt; the answer is cached so the next applicant
// costs nothing, and a failure is cached briefly so an ERP outage is not asked again each turn.
const (
	fetchBudget = 2 * time.Second
	openTTL     = 10 * time.Minute
	failTTL     = time.Minute
	maxBody     = 256 << 10
)

// Reader reads erp-api's public GET /api/v1/careers/{slug}/postings.
type Reader struct {
	BaseURL   string
	HTTP      *http.Client
	Redis     *redis.Client
	Namespace string
}

// Attachment is the open attachment and internship postings of the business.
func (r *Reader) Attachment(ctx context.Context, slug string) Intake {
	return r.intake(ctx, slug, true)
}

// Jobs is every open posting of the business.
func (r *Reader) Jobs(ctx context.Context, slug string) Intake {
	return r.intake(ctx, slug, false)
}

func (r *Reader) intake(ctx context.Context, slug string, attachment bool) Intake {
	postings, ok := r.postings(ctx, slug)
	if !ok {
		return Intake{State: Unknown}
	}
	out := Intake{State: Closed}
	for _, p := range postings {
		if attachment && !IsAttachment(p) {
			continue
		}
		out.Postings = append(out.Postings, p)
	}
	if len(out.Postings) > 0 {
		out.State = Open
	}
	return out
}

// IsAttachment reports an attachment or internship posting: its employment type, else its title.
func IsAttachment(p Posting) bool {
	t := strings.ToLower(p.EmploymentType + " " + p.Title)
	return strings.Contains(t, "intern") || strings.Contains(t, "attach")
}

type cached struct {
	OK       bool      `json:"ok"`
	Postings []Posting `json:"postings,omitempty"`
}

func (r *Reader) postings(ctx context.Context, slug string) ([]Posting, bool) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if r == nil || r.BaseURL == "" || slug == "" {
		return nil, false
	}
	key := r.Namespace + ":careers:postings:" + slug
	if r.Redis != nil {
		gctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		raw, err := r.Redis.Get(gctx, key).Bytes()
		cancel()
		var c cached
		if err == nil && json.Unmarshal(raw, &c) == nil {
			return c.Postings, c.OK
		}
	}
	postings, err := r.fetch(ctx, slug)
	c, ttl := cached{OK: err == nil, Postings: postings}, openTTL
	if err != nil {
		ttl = failTTL
	}
	if r.Redis != nil {
		if raw, merr := json.Marshal(c); merr == nil {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 300*time.Millisecond)
			_ = r.Redis.Set(sctx, key, raw, ttl).Err()
			cancel()
		}
	}
	return c.Postings, c.OK
}

func (r *Reader) fetch(ctx context.Context, slug string) ([]Posting, error) {
	fctx, cancel := context.WithTimeout(ctx, fetchBudget)
	defer cancel()
	u := strings.TrimSuffix(r.BaseURL, "/") + "/api/v1/careers/" + url.PathEscape(slug) + "/postings"
	req, err := http.NewRequestWithContext(fctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	client := r.HTTP
	if client == nil {
		client = &http.Client{Timeout: fetchBudget}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// 404 is a business with no ERP organisation: Unknown, not Closed.
		return nil, fmt.Errorf("careers postings: status %d", resp.StatusCode)
	}
	var body struct {
		Data []Posting `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&body); err != nil {
		return nil, err
	}
	return body.Data, nil
}
