package adintel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// WebSearch is the web search tool (Tavily) the resolver asks for a competitor's website.
type WebSearch interface {
	Invoke(ctx context.Context, tenantID uuid.UUID, argsJSON string) (string, error)
}

// Resolver finds a competitor's own website from its name (owner 2026-11-29): Google's Ads
// Transparency Center finds an advertiser by domain or advertiser id, and a plain name ("Zoho
// One") returns nothing. A found domain is kept 90 days, so a name is looked up about once a
// quarter.
type Resolver struct {
	Web   WebSearch
	Redis *redis.Client
	NS    string
}

// resolveTTL keeps a name's domain; a name with no clear website is retried after a day.
const (
	resolveTTL     = 90 * 24 * time.Hour
	resolveMissTTL = 24 * time.Hour
)

// NeedsResolve reports whether a competitor entry is a plain name rather than a domain or an
// advertiser id.
func NeedsResolve(q string) bool {
	q = strings.TrimSpace(q)
	if q == "" || (strings.HasPrefix(q, "AR") && !strings.ContainsAny(q, " .")) {
		return false
	}
	return !strings.Contains(q, ".")
}

// notOwnSite are hosts that talk about a business but are not its own website.
var notOwnSite = []string{"facebook.", "instagram.", "linkedin.", "twitter.", "x.com", "youtube.", "tiktok.", "wikipedia.",
	"crunchbase.", "g2.", "capterra.", "trustpilot.", "play.google.", "apps.apple.", "softwareadvice.", "getapp.", "glassdoor.", "reddit.", "medium.", "bloomberg."}

// Domain returns the competitor's website host (no www), or "" when no result looks like its own
// site.
func (r *Resolver) Domain(ctx context.Context, tenantID uuid.UUID, name string) (string, error) {
	if r == nil || r.Web == nil {
		return "", nil
	}
	name = strings.TrimSpace(name)
	key := fmt.Sprintf("%s:adintel:domain:%s", r.NS, strings.ToLower(name))
	if r.Redis != nil {
		if v, err := r.Redis.Get(ctx, key).Result(); err == nil {
			return v, nil
		}
	}
	args, _ := json.Marshal(map[string]any{"query": name + " official website", "max_results": 5})
	raw, err := r.Web.Invoke(ctx, tenantID, string(args))
	if err != nil {
		return "", err
	}
	var res struct {
		Results []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return "", fmt.Errorf("web search reply: %w", err)
	}
	urls := make([]string, 0, len(res.Results))
	for _, x := range res.Results {
		urls = append(urls, x.URL)
	}
	domain := PickDomain(name, urls)
	if r.Redis != nil {
		ttl := resolveTTL
		if domain == "" {
			ttl = resolveMissTTL
		}
		r.Redis.Set(ctx, key, domain, ttl)
	}
	return domain, nil
}

// PickDomain chooses the result that is most likely the business's own site: never a social,
// review or app-store page, and preferably a host that contains a word of the name.
func PickDomain(name string, urls []string) string {
	words := []string{}
	for _, w := range strings.Fields(strings.ToLower(name)) {
		w = strings.Trim(w, ".,&()-")
		if len(w) >= 3 {
			words = append(words, w)
		}
	}
	first := ""
	for _, raw := range urls {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" {
			continue
		}
		host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
		skip := false
		for _, bad := range notOwnSite {
			if strings.Contains(host, bad) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		for _, w := range words {
			if strings.Contains(host, w) {
				return host
			}
		}
		if first == "" {
			first = host
		}
	}
	// A host with none of the name's words is too likely someone else's page.
	if len(words) == 0 {
		return first
	}
	return ""
}
