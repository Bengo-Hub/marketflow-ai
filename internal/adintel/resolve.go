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
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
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
// site. country is the business's two-letter country: the same name is another company elsewhere
// (Artcafe of Nairobi was searched as artcafe.co.jp until 2026-12-29).
func (r *Resolver) Domain(ctx context.Context, tenantID uuid.UUID, name, country string) (string, error) {
	if r == nil || r.Web == nil {
		return "", nil
	}
	name = strings.TrimSpace(name)
	country = countryCode(country)
	key := fmt.Sprintf("%s:adintel:domain:%s:%s", r.NS, country, strings.ToLower(name))
	if r.Redis != nil {
		if v, err := r.Redis.Get(ctx, key).Result(); err == nil {
			return v, nil
		}
	}
	args, _ := json.Marshal(map[string]any{"query": strings.TrimSpace(name+" "+countryName(country)) + " official website", "max_results": 5})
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
	domain := PickDomain(name, country, urls)
	if r.Redis != nil {
		ttl := resolveTTL
		if domain == "" {
			ttl = resolveMissTTL
		}
		r.Redis.Set(ctx, key, domain, ttl)
	}
	return domain, nil
}

// countryCode is a two-letter country in small letters, "ke" when it is missing or unknown.
func countryCode(country string) string {
	country = strings.ToLower(strings.TrimSpace(country))
	if len(country) != 2 {
		return "ke"
	}
	if r, err := language.ParseRegion(country); err != nil || !r.IsCountry() {
		return "ke"
	}
	return country
}

// countryName is the country's English name for the web search.
func countryName(country string) string {
	r, err := language.ParseRegion(country)
	if err != nil {
		return ""
	}
	return display.English.Regions().Name(r)
}

// openEndings are two-letter endings that companies anywhere use, so they say nothing about the
// country.
var openEndings = map[string]bool{"ai": true, "co": true, "io": true, "me": true, "tv": true, "eu": true, "cc": true, "ly": true, "gg": true, "fm": true}

// abroad reports whether a host ends in another country's code (artcafe.co.jp for a Kenyan
// business).
func abroad(host, country string) bool {
	end := host[strings.LastIndex(host, ".")+1:]
	if len(end) != 2 || end == country || openEndings[end] {
		return false
	}
	if end == "uk" {
		return country != "gb"
	}
	r, err := language.ParseRegion(end)
	return err == nil && r.IsCountry()
}

// PickDomain chooses the result that is most likely the business's own site: never a social,
// review or app-store page, never a site of another country, and only a host that contains a word
// of the name.
func PickDomain(name, country string, urls []string) string {
	country = countryCode(country)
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
		if skip || abroad(host, country) {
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
