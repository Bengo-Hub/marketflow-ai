package app

import (
	"context"
	"errors"
	"time"

	agenttools "github.com/bengobox/marketflow-ai/internal/agent/tools"
	"github.com/bengobox/marketflow-ai/internal/config"
	"github.com/bengobox/marketflow-ai/internal/providers"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// webSearch picks the web search provider from Platform > Providers (env fallback) while the
// service runs. The web_search group's default ("Set as default") picks Tavily or Google Vertex AI
// Search; Tavily is the default and always the fallback, so tenants keep a working search when
// Vertex is not configured. Google's Custom Search JSON API is gone (it shuts down on 2027-01-01).
type webSearch struct {
	resolver *providers.Resolver
	cfg      *config.Config
	redis    *redis.Client
	logger   *zap.Logger
	live     *providers.Live[webSearchers]
}

// webSearchSettings is everything the searchers are built from. It is comparable, so they are only
// built again when something changed and Vertex keeps its OAuth token.
type webSearchSettings struct {
	tavily providers.SearchSettings
	vertex providers.VertexSearchSettings
	def    string
}

type webSearchers struct {
	from   webSearchSettings
	built  bool
	tool   agenttools.Searcher // what web_search uses; nil when nothing is set up
	tavily agenttools.Searcher // Tavily alone, for looking up a business's own website
}

func newWebSearch(resolver *providers.Resolver, cfg *config.Config, rdb *redis.Client, logger *zap.Logger) *webSearch {
	w := &webSearch{resolver: resolver, cfg: cfg, redis: rdb, logger: logger}
	w.live = providers.NewLive(nil, w.load)
	return w
}

// Tool is the web_search tool; Website searches with Tavily only.
func (w *webSearch) Tool() agenttools.LiveSearcher {
	return agenttools.LiveSearcher{Source: func(ctx context.Context) agenttools.Searcher { return w.live.Get(ctx).tool }}
}

func (w *webSearch) Website() agenttools.LiveSearcher {
	return agenttools.LiveSearcher{Source: func(ctx context.Context) agenttools.Searcher { return w.live.Get(ctx).tavily }}
}

func (w *webSearch) load(parent context.Context, prev webSearchers) (webSearchers, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	tavily, terr := w.resolver.ResolveTavilySettings(ctx)
	vertex, verr := w.resolver.ResolveVertexSearchSettings(ctx)
	def, derr := w.resolver.ProviderDefault(ctx, "web_search", w.cfg.AI.WebSearchProvider)
	err := errors.Join(terr, verr, derr)
	if err != nil && prev.tool != nil {
		w.logger.Warn("web search settings not read; keeping the ones in use", zap.Error(err))
		return prev, err
	}
	from := webSearchSettings{tavily: *tavily, vertex: vertex, def: def}
	if prev.built && prev.from == from {
		return prev, err
	}
	next := w.build(from)
	switch {
	case next.tool == nil && err != nil:
		w.logger.Warn("web search settings not read yet; trying again soon", zap.Error(err))
	case next.tool == nil:
		w.logger.Warn("neither Tavily nor Vertex AI Search configured; web_search answers with an error until one is set at /platform/providers")
	default:
		w.logger.Info("web_search ready", zap.Bool("tavily", next.tavily != nil), zap.Bool("vertex", vertex.Configured()), zap.String("default", def))
	}
	return next, err
}

func (w *webSearch) build(from webSearchSettings) webSearchers {
	out := webSearchers{from: from, built: true}
	if from.tavily.APIKey != "" {
		out.tavily = agenttools.NewTavilySearcher(agenttools.TavilyConfig{
			APIKey: from.tavily.APIKey, BaseURL: from.tavily.BaseURL, DailyCap: from.tavily.DailyCap,
			Redis: w.redis, Namespace: w.cfg.Redis.Namespace, Logger: w.logger,
		})
		out.tool = out.tavily
	}
	if v := from.vertex; v.Configured() && (from.def == "vertex_search" || out.tavily == nil) {
		out.tool = agenttools.NewVertexSearcher(agenttools.VertexConfig{
			ProjectID: v.ProjectID, Location: v.Location, EngineID: v.EngineID,
			ServingConfig: v.ServingConfig, ServiceAccountJSON: v.ServiceAccountJSON,
			APIKey: v.APIKey, DailyCap: v.DailyCap,
			Redis: w.redis, Namespace: w.cfg.Redis.Namespace, Logger: w.logger, Fallback: out.tavily,
		})
	}
	return out
}
