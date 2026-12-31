package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/config"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/providers"
	"go.uber.org/zap"
)

// llmProviders resolves the router's providers from platform settings (DB first,
// env fallback) and keeps the clients (providers.Live): a changed key is picked up
// within minutes, a slow read never stalls chat, and a read that fails keeps the
// providers in use.
type llmProviders struct {
	resolver *providers.Resolver
	cfg      *config.AIConfig
	logger   *zap.Logger
	nowFn    func() time.Time // time.Now, replaced in tests

	set *providers.Live[map[string]llm.Provider]

	mu    sync.Mutex
	extra map[string]*providers.Live[*llm.Provider] // compatible(): nil when a name has no usable row
}

func newLLMProviders(resolver *providers.Resolver, cfg *config.AIConfig, logger *zap.Logger) *llmProviders {
	s := &llmProviders{resolver: resolver, cfg: cfg, logger: logger.Named("llm.providers"), nowFn: time.Now,
		extra: map[string]*providers.Live[*llm.Provider]{}}
	s.set = providers.NewLive(s.now, s.load)
	return s
}

func (s *llmProviders) now() time.Time { return s.nowFn() }

// Provider implements llm.ProviderSource.
func (s *llmProviders) Provider(ctx context.Context, name string) (llm.Provider, bool) {
	if p, ok := s.set.Get(ctx)[name]; ok {
		return p, true
	}
	return s.compatible(ctx, name)
}

// compatible resolves a provider the fixed set does not know: any platform row
// ai_llm/<name> with a base_url and an api_key is an OpenAI-compatible endpoint
// (OpenRouter, Google Gemini's OpenAI endpoint, Cerebras and the like). A routing
// policy or the media review names it, and Platform > Providers holds its key, so
// a new free fallback needs no code. A name without a row is remembered like a
// provider, so it is not looked up on every call.
func (s *llmProviders) compatible(ctx context.Context, name string) (llm.Provider, bool) {
	s.mu.Lock()
	live, ok := s.extra[name]
	if !ok {
		live = providers.NewLive(s.now, func(ctx context.Context, prev *llm.Provider) (*llm.Provider, error) {
			return s.loadCompatible(ctx, name, prev)
		})
		s.extra[name] = live
	}
	s.mu.Unlock()
	if p := live.Get(ctx); p != nil {
		return *p, true
	}
	return llm.Provider{}, false
}

func (s *llmProviders) loadCompatible(parent context.Context, name string, prev *llm.Provider) (*llm.Provider, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	raw, err := s.resolver.ResolveRaw(ctx, "ai_llm", name)
	if errors.Is(err, providers.ErrUnread) {
		return prev, err
	}
	if err != nil || raw["base_url"] == "" || raw["api_key"] == "" {
		return nil, nil
	}
	if prev == nil {
		s.logger.Info("openai-compatible llm provider resolved", zap.String("provider", name))
	}
	return &llm.Provider{
		Client: ai.NewClient(raw["base_url"], raw["api_key"], s.logger),
		Models: llm.Models{Main: raw["main_model"], Fallback: raw["fallback_model"], Premium: raw["premium_model"]},
	}, nil
}

// load reads the fixed set. A provider whose settings could not be read keeps the client in use
// (prev); with none in use yet its env fallback serves until the next try.
func (s *llmProviders) load(parent context.Context, prev map[string]llm.Provider) (map[string]llm.Provider, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	set := make(map[string]llm.Provider, 4)
	var failed error
	// unread notes a failed read and puts the provider in use back.
	unread := func(name string, errs ...error) {
		err := errors.Join(errs...)
		if !errors.Is(err, providers.ErrUnread) {
			return
		}
		failed = err
		if p, ok := prev[name]; ok {
			set[name] = p
		}
	}

	gs, err := s.resolver.ResolveGroqSettings(ctx)
	if gs != nil && gs.APIKey != "" {
		set["groq"] = llm.Provider{
			Client: ai.NewClient(firstNonEmpty(gs.BaseURL, s.cfg.GroqBaseURL), gs.APIKey, s.logger),
			Models: llm.Models{
				Main:     firstNonEmpty(gs.MainModel, s.cfg.GroqMainModel),
				Fallback: firstNonEmpty(gs.FallbackModel, s.cfg.GroqFallback),
				Router:   firstNonEmpty(gs.RouterModel, s.cfg.GroqRouterModel),
			},
		}
	}
	unread("groq", err)
	// Every provider's models come from Platform > Providers first (what Sync models
	// preselects), then the env fallback, so the default routing follows them.
	if s.cfg.OllamaURL != "" {
		// Cluster-internal and keyless.
		local, err := s.resolver.ResolveRaw(ctx, "ai_embed", "ollama")
		set["ollama"] = llm.Provider{
			Client: ai.NewClient(s.cfg.OllamaURL+"/v1", "", s.logger),
			Models: llm.Models{Main: firstNonEmpty(local["fallback_model"], s.cfg.OllamaFallbackModel)},
			Loaded: ai.NewClient(s.cfg.OllamaURL, "", s.logger).Loaded,
		}
		unread("ollama", err)
	}
	openAI, model, err := s.resolver.ResolveOpenAIClient(ctx)
	var rawErr error
	if openAI != nil {
		var raw map[string]string
		raw, rawErr = s.resolver.ResolveRaw(ctx, "ai_llm", "openai")
		set["openai"] = llm.Provider{Client: openAI, Models: llm.Models{Main: model, Premium: raw["premium_model"]}}
	}
	unread("openai", err, rawErr)
	claude, model, err := s.resolver.ResolveAnthropicClientFromDB(ctx)
	rawErr = nil
	if claude != nil {
		var raw map[string]string
		raw, rawErr = s.resolver.ResolveRaw(ctx, "ai_llm", "anthropic")
		set["anthropic"] = llm.Provider{Client: claude, Models: llm.Models{Main: model,
			Premium: firstNonEmpty(raw["plus_model"], s.cfg.ClaudePlusModel)}}
	}
	unread("anthropic", err, rawErr)

	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	if failed != nil {
		s.logger.Warn("llm provider settings not read; keeping the ones in use and trying again soon",
			zap.Strings("providers", names), zap.Error(failed))
		return set, failed
	}
	s.logger.Info("llm providers resolved", zap.Strings("providers", names))
	return set, nil
}

// routingPolicySource reads the stored routing policy JSON (platform
// ProviderSetting ai_routing/policy, key "policy").
func routingPolicySource(resolver *providers.Resolver) llm.PolicySource {
	return func(ctx context.Context) (string, error) {
		m, err := resolver.ResolveRaw(ctx, "ai_routing", "policy")
		if err != nil {
			return "", err
		}
		return m["policy"], nil
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
