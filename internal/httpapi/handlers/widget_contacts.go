package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	sharedcache "github.com/Bengo-Hub/cache"
)

// WidgetContact is one way to reach a business from the chat widget's header: the business's own
// support line, then each outlet's numbers (owner, 7 December 2026: "show all the contacts listed
// under a tenant and its outlets, with WhatsApp and call buttons at the top").
type WidgetContact struct {
	Label    string `json:"label"`
	Phone    string `json:"phone,omitempty"`
	WhatsApp string `json:"whatsapp,omitempty"`
	Email    string `json:"email,omitempty"`
}

// WidgetExtras is what the widget config adds from auth-api, the owner of tenants and outlets.
type WidgetExtras struct {
	Contacts []WidgetContact `json:"contacts,omitempty"`
	// ReviewURL is the tenant's "Rate us on Google" link (auth-api tenant metadata
	// google_review_url, owner 7 December 2026: one setting in the SSO client area every service
	// reuses). Only https Google links are passed on.
	ReviewURL string `json:"review_url,omitempty"`
}

// WidgetExtrasFunc answers the extras for a tenant slug; a failure answers none.
type WidgetExtrasFunc func(ctx context.Context, slug string) WidgetExtras

// maxWidgetContacts keeps the header sheet short.
const maxWidgetContacts = 8

// widgetExtrasTTL is how long the extras stay cached; a contact change shows within minutes.
const widgetExtrasTTL = 5 * time.Minute

// NewWidgetExtras reads the tenant (shared tenant cache) and its active outlets from auth-api,
// cached together in Redis. Each read has a 3 second budget, so a slow auth-api never holds up
// the widget.
func NewWidgetExtras(aside *sharedcache.Aside, authURL string, client *http.Client) WidgetExtrasFunc {
	authURL = strings.TrimSuffix(authURL, "/")
	return func(ctx context.Context, slug string) WidgetExtras {
		out, err := sharedcache.GetOrSet(ctx, aside, "widget-extras:v1:"+slug, widgetExtrasTTL, func(ctx context.Context) (WidgetExtras, error) {
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			d, err := sharedcache.GetTenantDetails(ctx, aside, authURL, slug, 0)
			if err != nil {
				return WidgetExtras{}, err
			}
			outlets, _ := fetchOutlets(ctx, client, authURL, slug)
			return buildWidgetExtras(d, outlets), nil
		})
		if err != nil {
			return WidgetExtras{}
		}
		return out
	}
}

// widgetOutlet is the part of auth-api's public outlet the widget uses.
type widgetOutlet struct {
	Name     string         `json:"name"`
	IsHQ     bool           `json:"is_hq"`
	Status   string         `json:"status"`
	Metadata map[string]any `json:"metadata"`
}

func fetchOutlets(ctx context.Context, client *http.Client, authURL, slug string) ([]widgetOutlet, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, authURL+"/api/v1/tenants/"+url.PathEscape(slug)+"/outlets", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxUpstreamBody))
		return nil, fmt.Errorf("outlets: %d", resp.StatusCode)
	}
	var list []widgetOutlet
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamBody)).Decode(&list); err != nil {
		return nil, err
	}
	return list, nil
}

// buildWidgetExtras lists the support contact first, then each active outlet's numbers, without
// repeating a number.
func buildWidgetExtras(d sharedcache.TenantDetails, outlets []widgetOutlet) WidgetExtras {
	var out WidgetExtras
	seen := map[string]bool{}
	add := func(c WidgetContact) {
		key := phoneDigits(c.Phone) + "|" + phoneDigits(c.WhatsApp)
		if (c.Phone == "" && c.WhatsApp == "") || seen[key] || len(out.Contacts) >= maxWidgetContacts {
			return
		}
		seen[key] = true
		out.Contacts = append(out.Contacts, c)
	}
	sc := sharedcache.ResolveSupportContact(d)
	label := strings.TrimSpace(d.Name)
	if label == "" {
		label = "Main line"
	}
	add(WidgetContact{Label: label, Phone: cleanPhone(sc.Phone), WhatsApp: cleanPhone(sc.WhatsApp), Email: strings.TrimSpace(sc.Email)})
	for _, o := range outlets {
		if o.Status != "" && !strings.EqualFold(o.Status, "active") {
			continue
		}
		name := strings.TrimSpace(o.Name)
		for _, p := range outletPhones(o.Metadata) {
			l := name
			if p.label != "" && !strings.EqualFold(p.label, name) {
				l = name + " (" + p.label + ")"
			}
			add(WidgetContact{Label: l, Phone: p.value, WhatsApp: p.value})
		}
	}
	if u, ok := googleReviewURL(d.Metadata); ok {
		out.ReviewURL = u
	}
	return out
}

type labelledPhone struct{ label, value string }

// outletPhones reads metadata.contact_phones [{label, value}] (the outlet form) or a plain phone.
func outletPhones(meta map[string]any) []labelledPhone {
	var out []labelledPhone
	if list, ok := meta["contact_phones"].([]any); ok {
		for _, item := range list {
			m, _ := item.(map[string]any)
			v, _ := m["value"].(string)
			l, _ := m["label"].(string)
			if v = cleanPhone(v); v != "" {
				out = append(out, labelledPhone{strings.TrimSpace(l), v})
			}
		}
	}
	if len(out) == 0 {
		for _, k := range []string{"phone", "contact_phone"} {
			if v, _ := meta[k].(string); cleanPhone(v) != "" {
				return []labelledPhone{{"", cleanPhone(v)}}
			}
		}
	}
	return out
}

// cleanPhone keeps a leading plus and digits; anything shorter than 7 digits is not a number.
func cleanPhone(s string) string {
	s = strings.TrimSpace(s)
	d := phoneDigits(s)
	if len(d) < 7 || len(d) > 15 {
		return ""
	}
	if strings.HasPrefix(s, "+") {
		return "+" + d
	}
	return d
}

func phoneDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// googleReviewHosts are the hosts a review link may point at (same list as auth-api's check).
var googleReviewHosts = map[string]bool{
	"search.google.com": true, "www.google.com": true, "google.com": true, "maps.google.com": true,
	"g.page": true, "maps.app.goo.gl": true, "goo.gl": true, "g.co": true,
}

// googleReviewURL reads metadata google_review_url and keeps it only when it is an https Google link.
func googleReviewURL(meta map[string]any) (string, bool) {
	raw, _ := meta["google_review_url"].(string)
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || len(raw) > 1000 {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if !googleReviewHosts[host] && !strings.HasSuffix(host, ".google.com") {
		return "", false
	}
	return u.String(), true
}
