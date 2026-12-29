package app

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bengobox/marketflow-ai/internal/adintel"
	"github.com/bengobox/marketflow-ai/internal/decide"
	"github.com/bengobox/marketflow-ai/internal/fxrate"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/providers"
	"github.com/bengobox/marketflow-ai/internal/registry"
	"go.uber.org/zap"
)

// typeSafeSourceTTL is how long the resolved Jev settings, or their absence,
// are reused in memory. Every decision asks for the adapter, so without this a
// Redis or marketflow-api hiccup would add a settings lookup to each one.
const typeSafeSourceTTL = time.Minute

// typeSafeSource resolves the Jev adapter from the platform ProviderSetting
// decide/typesafe (api_key, optional model and base_url). The adapter is reused
// while the settings are unchanged, so its HTTP client keeps its connections.
func typeSafeSource(resolver *providers.Resolver) decide.PrimarySource {
	var (
		mu       sync.Mutex
		cached   *decide.TypeSafe
		sig      string
		checked  time.Time
		inflight bool
	)
	return func(ctx context.Context) (decide.Adapter, bool) {
		mu.Lock()
		if time.Since(checked) < typeSafeSourceTTL || inflight {
			// Fresh, or another caller is already refreshing: use what we have.
			a := cached
			mu.Unlock()
			return a, a != nil
		}
		inflight = true
		mu.Unlock()

		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		settings, err := resolver.ResolveRaw(rctx, "decide", "typesafe")
		cancel()

		mu.Lock()
		defer mu.Unlock()
		inflight, checked = false, time.Now()
		if err != nil {
			// Keep the last good adapter through a lookup failure; it is retried after the TTL.
			return cached, cached != nil
		}
		if settings["api_key"] == "" {
			cached, sig = nil, ""
			return nil, false
		}
		key := settings["api_key"] + "|" + settings["model"] + "|" + settings["base_url"]
		if cached == nil || key != sig {
			cached = decide.NewTypeSafe(decide.TypeSafeConfig{
				APIKey: settings["api_key"], Model: settings["model"], BaseURL: settings["base_url"],
			})
			sig = key
		}
		return cached, true
	}
}

// registrySource serves the output registry (platform ProviderSetting
// ai_registry/outputs, key "registry", merged over the code defaults), reloaded
// at most every five minutes. A failed read keeps the registry in use and is tried again within
// seconds; a stored value that does not parse falls back to the defaults.
type registrySource struct {
	resolver *providers.Resolver
	logger   *zap.Logger
	// fx is treasury-api's USD to KES rate, the platform's one source of exchange rates (cached,
	// else its last rate, else MF_FX_DEFAULT_KES_PER_USD). The registry's stored fx_rate is no
	// longer a source; it is only the code default if fx has nothing at all.
	fx *fxrate.Source
	// bundles reads the AI credit bundles on sale from subscriptions-api (the owner of them);
	// nil or a failed read keeps the registry's own list as the fallback.
	bundles func(ctx context.Context) ([]registry.Bundle, error)

	mu       sync.Mutex
	current  registry.Registry
	loadedAt time.Time
}

// withBundles reads the bundles on sale from subscriptions-api's credits catalog.
func (s *registrySource) withBundles(subscriptionsURL string) *registrySource {
	hc := &http.Client{Timeout: 5 * time.Second}
	s.bundles = func(ctx context.Context) ([]registry.Bundle, error) {
		return registry.CatalogBundles(ctx, hc, subscriptionsURL)
	}
	return s
}

func newRegistrySource(resolver *providers.Resolver, fx *fxrate.Source, logger *zap.Logger) *registrySource {
	return &registrySource{resolver: resolver, fx: fx, logger: logger.Named("registry"), current: registry.Defaults()}
}

// Get returns the current registry.
func (s *registrySource) Get(ctx context.Context) registry.Registry {
	s.mu.Lock()
	if time.Since(s.loadedAt) < providers.RefreshEvery {
		r := s.current
		s.mu.Unlock()
		return r
	}
	s.loadedAt = time.Now() // one reload at a time; others use the current value
	last := s.current
	s.mu.Unlock()

	next, wait := registry.Defaults(), providers.RefreshEvery
	settings, err := s.resolver.ResolveRaw(ctx, "ai_registry", "outputs")
	if err != nil {
		// The prices in use stay: the code defaults are not what the platform saved.
		next, wait = last, providers.RetryFirst
		s.logger.Warn("stored output registry not read, keeping the one in use", zap.Error(err))
	} else if merged, merr := registry.Merge(next, settings["registry"]); merr == nil {
		next = merged
	} else {
		s.logger.Warn("stored output registry is invalid, keeping defaults", zap.Error(merr))
	}
	// The exchange rate always comes from treasury when it has one (centralised forex).
	if rate, ok := s.fx.KESPerUSD(ctx); ok {
		next.Settings.FXRate = rate
	}
	// The bundles on sale always come from subscriptions-api when it answers.
	if s.bundles != nil {
		if b, err := s.bundles(ctx); err == nil {
			next.Bundles = b
		} else {
			wait = providers.RetryFirst
			s.logger.Warn("credit bundles not read from subscriptions; using the registry's list", zap.Error(err))
		}
	}
	s.mu.Lock()
	s.current = next
	s.loadedAt = time.Now().Add(wait - providers.RefreshEvery)
	s.mu.Unlock()
	return next
}

// complaintSettings reads the Serper row (adintel/serper: api_key, monthly_cap, tenant_share)
// through the resolver's cache, and falls back to MF_SERPER_API_KEY, the platform-config rule's
// order (database first, then the environment).
func complaintSettings(resolver *providers.Resolver) func(ctx context.Context) adintel.ComplaintSettings {
	envKey := strings.TrimSpace(os.Getenv("MF_SERPER_API_KEY"))
	return func(ctx context.Context) adintel.ComplaintSettings {
		out := adintel.ComplaintSettings{Key: envKey}
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		m, err := resolver.ResolveRaw(rctx, "adintel", "serper")
		if err != nil {
			return out
		}
		if k := strings.TrimSpace(m["api_key"]); k != "" {
			out.Key = k
		}
		out.MonthlyCap, _ = strconv.Atoi(m["monthly_cap"])
		out.TenantShare, _ = strconv.Atoi(m["tenant_share"])
		return out
	}
}

// adIntelSettings reads the SerpApi row (adintel/serpapi) each call through the resolver's own
// cache: api_key, paid_enabled with paid_monthly_cap, and tenant_share. Paid use counts only
// when the platform owner switched it on; code never switches it on (owner rule, 2026-10-22).
// The details budget for winner tags is details_per_tenant, details_platform_monthly and
// details_k (defaults 10, 100 and 3; 0 turns details off), and summary_model_class picks the
// summary's model class (nano by default).
func adIntelSettings(resolver *providers.Resolver) func(ctx context.Context) adintel.Settings {
	return func(ctx context.Context) adintel.Settings {
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		m, err := resolver.ResolveRaw(rctx, "adintel", "serpapi")
		if err != nil {
			return adintel.Settings{}
		}
		return parseAdIntelSettings(m)
	}
}

// parseAdIntelSettings turns the provider row's raw fields into settings.
func parseAdIntelSettings(m map[string]string) adintel.Settings {
	out := adintel.Settings{Key: m["api_key"], Details: adintel.DefaultDetailSettings(), SummaryClass: llm.Class(strings.TrimSpace(m["summary_model_class"]))}
	if strings.EqualFold(m["paid_enabled"], "true") {
		out.PaidCap, _ = strconv.Atoi(m["paid_monthly_cap"])
	}
	out.TenantShare, _ = strconv.Atoi(m["tenant_share"])
	// A field left empty keeps its default; a set field, 0 included, is used as given.
	for field, dst := range map[string]*int{
		"details_per_tenant":       &out.Details.PerTenant,
		"details_platform_monthly": &out.Details.PlatformMonthly,
		"details_k":                &out.Details.K,
	} {
		if v := strings.TrimSpace(m[field]); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				*dst = n
			}
		}
	}
	return out
}
