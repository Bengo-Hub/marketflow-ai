package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/config"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// Resolver resolves AI provider config at platform level.
// AI models (Groq, Ollama, Claude, Tavily) are shared resources configured once
// by the platform admin — NOT per-tenant. Tenant-specific config only applies
// to Meta Page tokens, Google Calendar refresh tokens, and FBO-specific
// settings (handled elsewhere).
//
// This resolver calls marketflow-api's /admin/providers/resolve endpoint,
// which returns DECRYPTED secret values (unlike /admin/providers/settings
// which masks). Authenticated via platform X-API-Key.
type Resolver struct {
	apiBaseURL string
	apiKey     string
	redis      *redis.Client
	envConfig  *config.AIConfig
	httpClient *http.Client
	namespace  string
	logger     *zap.Logger

	retiredOnce sync.Once // one warning per process about retired Groq models
}

// NewResolver creates a new platform-level provider config resolver.
func NewResolver(apiBaseURL, platformAPIKey string, redis *redis.Client, envConfig *config.AIConfig, namespace string, logger *zap.Logger) *Resolver {
	return &Resolver{
		apiBaseURL: apiBaseURL,
		apiKey:     platformAPIKey,
		redis:      redis,
		envConfig:  envConfig,
		httpClient: &http.Client{Timeout: 5 * time.Second},
		namespace:  namespace,
		logger:     logger.Named("providers.resolver"),
	}
}

// AISettings holds resolved AI provider settings (platform-level, shared across all tenants).
type AISettings struct {
	BaseURL       string `json:"base_url"`
	APIKey        string `json:"api_key"`
	RouterModel   string `json:"router_model"`
	MainModel     string `json:"main_model"`
	FallbackModel string `json:"fallback_model"`
	Temperature   string `json:"temperature"`
	MaxTokens     string `json:"max_tokens"`
}

// retiredGroqModels maps model ids Groq no longer serves on pay-as-you-go to their
// replacements (console.groq.com/docs/deprecations, checked 2026-10-24). The Llama
// ids became enterprise-only on 2026-08-16 and answer 404 model_not_found, which
// silently emptied every chat that still named them.
var retiredGroqModels = map[string]string{
	"llama-3.3-70b-versatile": "openai/gpt-oss-120b",
	"llama-3.1-8b-instant":    "openai/gpt-oss-20b",
	"gemma2-9b-it":            "openai/gpt-oss-20b",
}

// upgradeRetired swaps retired Groq model ids for their replacements, so a value
// saved on /platform/providers before a retirement keeps working.
func (r *Resolver) upgradeRetired(s *AISettings) *AISettings {
	for _, m := range []*string{&s.MainModel, &s.RouterModel, &s.FallbackModel} {
		if next, ok := retiredGroqModels[*m]; ok {
			r.retiredOnce.Do(func() {
				r.logger.Warn("groq settings name retired models; using replacements, update /platform/providers",
					zap.String("example", *m), zap.String("replacement", next))
			})
			*m = next
		}
	}
	return s
}

// ResolveGroqSettings gets the platform-level Groq AI config, with caching and env fallback. The
// settings are always returned; ErrUnread with them means they are only the env ones, because the
// platform row could not be read.
func (r *Resolver) ResolveGroqSettings(ctx context.Context) (*AISettings, error) {
	s, err := r.resolveGroqSettings(ctx)
	if s != nil {
		s = r.upgradeRetired(s)
	}
	return s, err
}

func (r *Resolver) resolveGroqSettings(ctx context.Context) (*AISettings, error) {
	cacheKey := r.namespace + ":provider:platform:ai_llm:groq"

	// 1. Check Redis cache
	cached, err := r.redis.Get(ctx, cacheKey).Result()
	if err == nil && cached != "" {
		var settings AISettings
		if json.Unmarshal([]byte(cached), &settings) == nil {
			return &settings, nil
		}
	}

	// 2. Try fetching from marketflow-api (platform-level provider settings)
	settings, err := r.fetchFromAPI(ctx, "ai_llm", "groq")
	if err == nil && settings.APIKey != "" {
		data, _ := json.Marshal(settings)
		_ = r.redis.Set(ctx, cacheKey, string(data), 5*time.Minute).Err()
		return settings, nil
	}

	if err != nil {
		r.logger.Debug("API fetch failed, using env fallback", zap.Error(err))
	}

	// 3. Fallback to env vars
	return &AISettings{
		BaseURL:       r.envConfig.GroqBaseURL,
		APIKey:        r.envConfig.GroqAPIKey,
		RouterModel:   r.envConfig.GroqRouterModel,
		MainModel:     r.envConfig.GroqMainModel,
		FallbackModel: r.envConfig.GroqFallback,
	}, unread(err)
}

// unread keeps only the error that matters to a caller holding an env fallback: the platform row
// could not be read. A provider with no saved row is an ordinary answer.
func unread(err error) error {
	if errors.Is(err, ErrUnread) {
		return err
	}
	return nil
}

// SearchSettings holds the platform-level Tavily config. Values are resolved DB-first then
// env-var fallback.
type SearchSettings struct {
	Provider string // "tavily"
	APIKey   string
	BaseURL  string
	DailyCap int
}

// ResolveTavilySettings returns the Tavily web-search config with DB-first,
// env fallback, 5-min Redis cache. The settings are always returned; ErrUnread with them means
// they are only the env ones.
func (r *Resolver) ResolveTavilySettings(ctx context.Context) (*SearchSettings, error) {
	cacheKey := r.namespace + ":provider:platform:ai_search:tavily"
	if cached, err := r.redis.Get(ctx, cacheKey).Result(); err == nil && cached != "" {
		var s SearchSettings
		if json.Unmarshal([]byte(cached), &s) == nil {
			return &s, nil
		}
	}
	settings, err := r.fetchRawSettings(ctx, "ai_search", "tavily")
	if err == nil && settings["api_key"] != "" {
		s := &SearchSettings{
			Provider: "tavily",
			APIKey:   settings["api_key"],
			BaseURL:  firstNonEmpty(settings["base_url"], r.envConfig.TavilyBaseURL),
			DailyCap: parseIntOr(settings["daily_cap"], r.envConfig.TavilyDailyCap),
		}
		data, _ := json.Marshal(s)
		_ = r.redis.Set(ctx, cacheKey, string(data), 5*time.Minute).Err()
		return s, nil
	}
	return &SearchSettings{
		Provider: "tavily",
		APIKey:   r.envConfig.TavilyAPIKey,
		BaseURL:  r.envConfig.TavilyBaseURL,
		DailyCap: r.envConfig.TavilyDailyCap,
	}, unread(err)
}

// VertexSearchSettings is Google Vertex AI Search (Discovery Engine), the replacement for the
// Custom Search JSON API that Google closes on 2027-01-01. Saved as ai_search/vertex_search.
type VertexSearchSettings struct {
	ProjectID     string
	Location      string // global, us or eu
	EngineID      string
	ServingConfig string
	// ServiceAccountJSON (OAuth, the search method) or APIKey (searchLite, public website
	// data stores only). The service account wins when both are set.
	ServiceAccountJSON string
	APIKey             string
	DailyCap           int
}

// Configured reports whether a search can be sent.
func (s VertexSearchSettings) Configured() bool {
	return s.ProjectID != "" && s.EngineID != "" && (s.ServiceAccountJSON != "" || s.APIKey != "")
}

// ResolveVertexSearchSettings reads ai_search/vertex_search (cached five minutes by ResolveRaw).
// The error is ErrUnread, or nil.
func (r *Resolver) ResolveVertexSearchSettings(ctx context.Context) (VertexSearchSettings, error) {
	m, err := r.ResolveRaw(ctx, "ai_search", "vertex_search")
	if err != nil {
		return VertexSearchSettings{}, unread(err)
	}
	return VertexSearchSettings{
		ProjectID:          strings.TrimSpace(m["project_id"]),
		Location:           firstNonEmpty(strings.TrimSpace(m["location"]), "global"),
		EngineID:           strings.TrimSpace(m["engine_id"]),
		ServingConfig:      firstNonEmpty(strings.TrimSpace(m["serving_config"]), "default_search"),
		ServiceAccountJSON: strings.TrimSpace(m["service_account_json"]),
		APIKey:             strings.TrimSpace(m["api_key"]),
		DailyCap:           parseIntOr(m["daily_cap"], 100),
	}, nil
}

// ProviderDefault returns the platform's default provider for a provider group (Platform >
// Providers, "Set as default"; provider_defaults/platform, one key per group), or fallback. The
// error is ErrUnread, or nil.
func (r *Resolver) ProviderDefault(ctx context.Context, group, fallback string) (string, error) {
	m, err := r.ResolveRaw(ctx, "provider_defaults", "platform")
	if err != nil {
		return fallback, unread(err)
	}
	return firstNonEmpty(strings.TrimSpace(m[group]), fallback), nil
}

// fetchRawSettings calls marketflow-api's /admin/providers/resolve endpoint with the platform
// X-API-Key and returns the provider's decrypted settings. ErrUnread means there was no usable
// answer; a 404 is an answer.
func (r *Resolver) fetchRawSettings(ctx context.Context, providerType, providerName string) (map[string]string, error) {
	if r.apiKey == "" {
		return nil, errors.New("no platform api key: provider settings are not looked up")
	}
	url := fmt.Sprintf("%s/api/v1/admin/providers/resolve?type=%s&name=%s",
		r.apiBaseURL, providerType, providerName)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-Key", r.apiKey)
	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnread, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		err := fmt.Errorf("API returned %d: %s", resp.StatusCode, body)
		if resp.StatusCode != http.StatusNotFound {
			err = fmt.Errorf("%w: %w", ErrUnread, err)
		}
		return nil, err
	}
	var result struct {
		Settings map[string]string `json:"settings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnread, err)
	}
	return result.Settings, nil
}

func parseIntOr(s string, fallback int) int {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err == nil && n > 0 {
		return n
	}
	return fallback
}

// fetchFromAPI is fetchRawSettings with the AI provider's keys mapped.
func (r *Resolver) fetchFromAPI(ctx context.Context, providerType, providerName string) (*AISettings, error) {
	raw, err := r.fetchRawSettings(ctx, providerType, providerName)
	if err != nil {
		return nil, err
	}
	return &AISettings{
		BaseURL:       raw["base_url"],
		APIKey:        raw["api_key"],
		RouterModel:   raw["router_model"],
		MainModel:     firstNonEmpty(raw["responder_model"], raw["main_model"]),
		FallbackModel: raw["fallback_model"],
		Temperature:   raw["temperature"],
		MaxTokens:     raw["max_tokens"],
	}, nil
}

// errNoKey is a provider without a saved key, the ordinary state of an optional one.
var errNoKey = errors.New("no api key saved")

// ResolveOpenAIClient resolves OpenAI config DB-first, no env fallback (optional provider).
func (r *Resolver) ResolveOpenAIClient(ctx context.Context) (*ai.Client, string, error) {
	settings, err := r.fetchFromAPI(ctx, "ai_llm", "openai")
	if err == nil && settings.APIKey == "" {
		err = errNoKey
	}
	if err != nil {
		return nil, "", fmt.Errorf("OpenAI not configured: %w", err)
	}
	baseURL := firstNonEmpty(settings.BaseURL, "https://api.openai.com/v1")
	model := firstNonEmpty(settings.MainModel, "gpt-6-luna")
	return ai.NewClient(baseURL, settings.APIKey, r.logger), model, nil
}

// ResolveAnthropicClientFromDB resolves Anthropic/Claude config DB-first, env fallback. A client
// that comes with ErrUnread is the env one, because the platform row could not be read.
func (r *Resolver) ResolveAnthropicClientFromDB(ctx context.Context) (*ai.AnthropicClient, string, error) {
	settings, err := r.fetchFromAPI(ctx, "ai_llm", "anthropic")
	if err == nil && settings.APIKey != "" {
		baseURL := firstNonEmpty(settings.BaseURL, r.envConfig.ClaudeBaseURL)
		model := firstNonEmpty(settings.MainModel, r.envConfig.ClaudeModel)
		return ai.NewAnthropicClient(baseURL, settings.APIKey, r.envConfig.ClaudeVersion, r.logger), model, nil
	}
	if r.envConfig.ClaudeAPIKey != "" {
		return ai.NewAnthropicClient(r.envConfig.ClaudeBaseURL, r.envConfig.ClaudeAPIKey, r.envConfig.ClaudeVersion, r.logger), r.envConfig.ClaudeModel, unread(err)
	}
	if err == nil {
		err = errNoKey
	}
	return nil, "", fmt.Errorf("Anthropic not configured in DB or env: %w", err)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// ResolveRaw returns a platform provider's decrypted settings map (for example
// ai_routing/policy or decide/typesafe), cached in Redis for five minutes. A
// provider with no saved row returns an empty map and no error, so callers fall
// back to code defaults.
func (r *Resolver) ResolveRaw(ctx context.Context, providerType, providerName string) (map[string]string, error) {
	cacheKey := r.namespace + ":provider:platform:" + providerType + ":" + providerName
	// The cache is an optimisation: a slow Redis must not hold up the lookup.
	gctx, gcancel := context.WithTimeout(ctx, 300*time.Millisecond)
	cached, gerr := r.redis.Get(gctx, cacheKey).Result()
	gcancel()
	if gerr == nil && cached != "" {
		var m map[string]string
		if json.Unmarshal([]byte(cached), &m) == nil {
			return m, nil
		}
	}
	settings, err := r.fetchRawSettings(ctx, providerType, providerName)
	if err != nil {
		return nil, err
	}
	if settings == nil {
		settings = map[string]string{}
	}
	data, _ := json.Marshal(settings)
	sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), 300*time.Millisecond)
	_ = r.redis.Set(sctx, cacheKey, string(data), 5*time.Minute).Err()
	scancel()
	return settings, nil
}
