package app

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	sharedcache "github.com/Bengo-Hub/cache"
	"github.com/Bengo-Hub/httpware"
	"github.com/Bengo-Hub/httpware/objectstore"
	ratelimit "github.com/Bengo-Hub/shared-ratelimit"
	"github.com/google/uuid"

	authclient "github.com/Bengo-Hub/shared-auth-client"
	"github.com/bengobox/marketflow-ai/internal/adintel"
	"github.com/bengobox/marketflow-ai/internal/agent"
	agenttools "github.com/bengobox/marketflow-ai/internal/agent/tools"
	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/assistgate"
	"github.com/bengobox/marketflow-ai/internal/careers"
	"github.com/bengobox/marketflow-ai/internal/chatallowance"
	"github.com/bengobox/marketflow-ai/internal/config"
	"github.com/bengobox/marketflow-ai/internal/costledger"
	"github.com/bengobox/marketflow-ai/internal/decide"
	"github.com/bengobox/marketflow-ai/internal/fxrate"
	"github.com/bengobox/marketflow-ai/internal/httpapi"
	"github.com/bengobox/marketflow-ai/internal/httpapi/handlers"
	"github.com/bengobox/marketflow-ai/internal/library"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/media"
	mw "github.com/bengobox/marketflow-ai/internal/middleware"
	"github.com/bengobox/marketflow-ai/internal/osrun"
	"github.com/bengobox/marketflow-ai/internal/ownerverify"
	"github.com/bengobox/marketflow-ai/internal/promptopt"
	"github.com/bengobox/marketflow-ai/internal/providers"
	"github.com/bengobox/marketflow-ai/internal/rag"
	"github.com/bengobox/marketflow-ai/internal/reqid"
	"github.com/bengobox/marketflow-ai/internal/sessions"
	"github.com/bengobox/marketflow-ai/internal/tasks"
	"github.com/bengobox/marketflow-ai/internal/team"
	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// App wires core dependencies and exposes server lifecycle controls.
type App struct {
	cfg        *config.Config
	logger     *zap.Logger
	db         *sql.DB
	redis      *redis.Client
	httpServer *http.Server
	// mediaJobs runs video jobs; Drain lets them finish on shutdown (nil without Redis).
	mediaJobs *media.Jobs
	// stopBackground ends the provider balance watcher and its NATS connection.
	stopBackground func()
}

// New constructs the application.
func New(ctx context.Context, cfg *config.Config, logger *zap.Logger) (*App, error) {
	// Calls to other Codevertex services carry the incoming request's X-Request-ID, so logs line
	// up across marketflow-api, marketflow-ai and the rest; third parties never get it.
	reqid.Install(reqid.HostsFrom(cfg.AI.MarketFlowAPIURL, cfg.AI.TicketingURL, cfg.AI.AuthAPIURL,
		cfg.Security.AuthServiceURL, cfg.Security.SubscriptionsURL, cfg.App.TreasuryURL, cfg.AI.NotificationsURL, cfg.AI.ERPAPIURL))

	// ── Database (shared with marketflow-api, for pgvector queries) ────────
	db, err := sql.Open("pgx", cfg.Database.URL)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	db.SetMaxOpenConns(cfg.Database.MaxOpenConns)
	db.SetMaxIdleConns(cfg.Database.MaxIdleConns)
	db.SetConnMaxLifetime(cfg.Database.ConnMaxLifetime)
	db.SetConnMaxIdleTime(1 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	// ── Redis ─────────────────────────────────────────────────────────────
	redisClient, err := sharedcache.NewRedis(ctx, sharedcache.RedisConfig{
		Addr: cfg.Redis.Addr, Password: cfg.Redis.Password, DB: cfg.Redis.DB,
	})
	if err != nil {
		return nil, fmt.Errorf("ping redis: %w", err)
	}

	// ── Provider Resolver (platform-level AI config from DB, cached in Redis) ─
	resolver := providers.NewResolver(cfg.AI.MarketFlowAPIURL, cfg.AI.MarketFlowAPIKey, redisClient, &cfg.AI, cfg.Redis.Namespace, logger)
	// Output registry (credit prices, FX): the OS, the creative endpoints and the
	// agent's ad-cost tool all price from it.
	// Exchange rates come from treasury-api (centralised forex, refreshed daily there).
	fxSource := fxrate.New(cfg.App.TreasuryURL, cfg.App.InternalServiceKey, cfg.App.PlatformTenantSlug, redisClient, cfg.Redis.Namespace).
		WithPolicy(cfg.App.FXCacheTTL, cfg.App.FXDefaultKESPerUSD)
	// The AI credit bundles on sale come from subscriptions-api, which owns them.
	registrySource := newRegistrySource(resolver, fxSource, logger).withBundles(cfg.Security.SubscriptionsURL)

	// ── Model router ──────────────────────────────────────────────────────
	// Every generative call names a class (nano, standard, premium, premium_plus);
	// providers are resolved DB-first with env fallback and re-read every five
	// minutes, and the routing policy is the platform ProviderSetting
	// ai_routing/policy merged over the code defaults.
	// Every model call's cost is recorded per tenant and per day (costledger; owner 2026-12-04).
	costLedger := costledger.New(redisClient, cfg.Redis.Namespace, logger)
	costledger.SetDefault(costLedger)
	modelRouter := llm.NewRouter(llm.Config{
		OnCall:    func(ctx context.Context, c llm.Call) { costLedger.Record(ctx, c.CostUSD) },
		Providers: newLLMProviders(resolver, &cfg.AI, logger),
		Policy:    routingPolicySource(resolver),
		// The default routing names provider aliases; the models behind them come from
		// Platform > Providers, then MF_AI_* env (newLLMProviders).
		Defaults: llm.DefaultPolicy(llm.Defaults{}),
		Logger:   logger,
	})
	nanoLLM := modelRouter.Client(llm.Nano)
	standardLLM := modelRouter.Client(llm.Standard)

	var ollamaClient *ai.Client
	if cfg.AI.OllamaURL != "" {
		ollamaClient = ai.NewClient(cfg.AI.OllamaURL, "", logger) // embeddings: /api/embeddings
	}

	// ── Intent Router ─────────────────────────────────────────────────────
	router := ai.NewRouter(nanoLLM, cfg.AI.GroqRouterModel, logger)

	// ── Chat Session Service ──────────────────────────────────────────────
	// Long conversations are summarised on the nano class and kept small (sessions/compact.go).
	compactCfg, cerr := sessions.EnvCompactConfig()
	if cerr != nil {
		logger.Warn("chat memory settings invalid; defaults used", zap.Error(cerr))
	}
	sessionService := sessions.NewService(db, logger).WithCompaction(conversationSummariser(modelRouter), compactCfg)
	// A platform owner on a tenant's pages names that tenant by slug only.
	handlers.SetTenantSlugResolver(sessionService.ResolveTenantID)

	// ── Task Executor ─────────────────────────────────────────────────────
	taskExecutor := tasks.NewExecutor(logger)

	// ── Agentic RAG Loop (platform-level tools: KB + Tavily web search) ───
	var agentLoop *agent.Loop
	var meetingPrep *agenttools.MeetingPrep
	var agentTools []agent.Tool // shared with the Marketing OS team (read-only subset)
	// competitorWeb finds a competitor's website from its name for the ad scan (Tavily).
	var competitorWeb adintel.WebSearch
	if cfg.AI.AgentEnabled {
		tools := []agent.Tool{
			agenttools.NewKBSearcher(db, ollamaClient, cfg.AI.EmbeddingModel, logger),
			agenttools.NewGetProduct(db, logger),
			agenttools.NewGetFAQ(db, logger),
			agenttools.NewGetComplianceRules(),
		}
		// Build web_search: credentials DB-first (ProviderSetting rows written from
		// /platform/providers), env fallback. The web_search group's default (Platform >
		// Providers, "Set as default") picks Tavily or Google Vertex AI Search; Tavily is
		// the default and always the fallback, so tenants keep a working search when
		// Vertex is not configured. Google's Custom Search JSON API is gone (it shuts down
		// on 2027-01-01).
		resolveCtx, resolveCancel := context.WithTimeout(context.Background(), 5*time.Second)
		tavilyCfg := resolver.ResolveTavilySettings(resolveCtx)
		vertexCfg := resolver.ResolveVertexSearchSettings(resolveCtx)
		searchDefault := resolver.ProviderDefault(resolveCtx, "web_search", cfg.AI.WebSearchProvider)
		resolveCancel()

		var tavily *agenttools.TavilySearcher
		if tavilyCfg.APIKey != "" {
			tavily = agenttools.NewTavilySearcher(agenttools.TavilyConfig{
				APIKey:    tavilyCfg.APIKey,
				BaseURL:   tavilyCfg.BaseURL,
				DailyCap:  tavilyCfg.DailyCap,
				Redis:     redisClient,
				Namespace: cfg.Redis.Namespace,
				Logger:    logger,
			})
			competitorWeb = tavily
		}
		switch {
		case (searchDefault == "vertex_search" || tavily == nil) && vertexCfg.Configured():
			var fallback agenttools.Searcher
			if tavily != nil {
				fallback = tavily
			}
			tools = append(tools, agenttools.NewVertexSearcher(agenttools.VertexConfig{
				ProjectID: vertexCfg.ProjectID, Location: vertexCfg.Location, EngineID: vertexCfg.EngineID,
				ServingConfig: vertexCfg.ServingConfig, ServiceAccountJSON: vertexCfg.ServiceAccountJSON,
				APIKey: vertexCfg.APIKey, DailyCap: vertexCfg.DailyCap,
				Redis: redisClient, Namespace: cfg.Redis.Namespace, Logger: logger, Fallback: fallback,
			}))
			logger.Info("web_search: Google Vertex AI Search", zap.Bool("has_tavily_fallback", tavily != nil))
		case tavily != nil:
			tools = append(tools, tavily)
			logger.Info("web_search: Tavily", zap.Int("daily_cap", tavilyCfg.DailyCap))
		default:
			logger.Warn("neither Tavily nor Vertex AI Search configured; web_search tool disabled, configure at /platform/providers")
		}
		// query_service_data: queries live data from any registered Codevertex
		// microservice (ordering, inventory, treasury, codevertex-website, etc.)
		// using the shared INTERNAL_SERVICE_KEY.
		if cfg.App.InternalServiceKey != "" {
			tools = append(tools, agenttools.NewQueryServiceData(agenttools.QueryServiceDataConfig{
				ServiceKey: cfg.App.InternalServiceKey,
				Logger:     logger,
				// Routes the platform owner approved through endpoint discovery (Sprint 25).
				APIBaseURL: cfg.AI.MarketFlowAPIURL,
				APIKey:     cfg.AI.MarketFlowAPIKey,
			}))
			logger.Info("query_service_data tool enabled (codevertex, ordering, treasury, ...)")

			// tax_advisor: Kenya tax/statutory rates + compliance calendar from the
			// treasury Smart Tax & Compliance module (read-only S2S).
			tools = append(tools, agenttools.NewTaxAdvisor(agenttools.TaxAdvisorConfig{
				ServiceKey: cfg.App.InternalServiceKey,
				Logger:     logger,
			}))
			logger.Info("tax_advisor tool enabled (Kenya tax rates + compliance calendar)")

			// create_ticket: opens a support ticket in ticketing-service. (Was defined but
			// never actually registered here -- fixed alongside adding request_integration below.)
			if cfg.AI.TicketingURL != "" {
				tools = append(tools, agenttools.NewCreateTicket(agenttools.CreateTicketConfig{
					TicketingURL: cfg.AI.TicketingURL,
					ServiceKey:   cfg.App.InternalServiceKey,
					Logger:       logger,
				}))
				logger.Info("create_ticket tool enabled")
			}

			// request_integration: submits a platform-integration request (eTIMS, TruLoad
			// weighing, cameras, PLCs, Arduino/IoT) and notifies support via auth-api's
			// existing Slack/email notifier.
			if cfg.AI.AuthAPIURL != "" {
				tools = append(tools, agenttools.NewRequestIntegration(agenttools.RequestIntegrationConfig{
					AuthAPIURL: cfg.AI.AuthAPIURL,
					ServiceKey: cfg.App.InternalServiceKey,
					Logger:     logger,
				}))
				logger.Info("request_integration tool enabled")
			}
		} else {
			logger.Warn("MF_AI_INTERNAL_SERVICE_KEY not set; query_service_data tool disabled — set it to enable live course/enrollment/order queries")
		}

		// Tools that require marketflow-api service-to-service calls.
		if cfg.AI.MarketFlowAPIKey != "" {
			// Also served to the worker's meeting reminders (/internal/os/meeting-prep).
			meetingPrep = agenttools.NewMeetingPrep(agenttools.MeetingPrepConfig{
				APIBaseURL: cfg.AI.MarketFlowAPIURL,
				ServiceKey: cfg.AI.MarketFlowAPIKey,
				LLMClient:  standardLLM,
				LLMModel:   string(llm.Standard),
				Logger:     logger,
			})
			profileTool := agenttools.NewGetFBOProfile(agenttools.FBOProfileConfig{
				APIBaseURL: cfg.AI.MarketFlowAPIURL,
				APIKey:     cfg.AI.MarketFlowAPIKey,
				Logger:     logger,
			})
			tools = append(tools,
				agenttools.NewBookMeeting(agenttools.BookMeetingConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					APIKey:     cfg.AI.MarketFlowAPIKey,
					// The visitor's lead is captured through /internal/leads before booking.
					ServiceKey: cfg.App.InternalServiceKey,
					Logger:     logger,
				}),
				// The business's booking reasons and free times, read before book_meeting.
				agenttools.NewCheckAvailability(agenttools.BookMeetingConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					APIKey:     cfg.AI.MarketFlowAPIKey,
					Logger:     logger,
				}),
				profileTool,
				agenttools.NewCheckIntegrations(cfg.AI.MarketFlowAPIURL, cfg.AI.MarketFlowAPIKey, logger),
				// Links take the distributor id and number from the tenant's own profile.
				agenttools.NewGenerateLinks(logger, profileTool),
				agenttools.NewCreateCampaign(cfg.AI.MarketFlowAPIURL, cfg.AI.MarketFlowAPIKey, logger),
				agenttools.NewCreateFunnel(cfg.AI.MarketFlowAPIURL, cfg.AI.MarketFlowAPIKey, logger),
				// Sprint 20 #83: campaign figures (read only) for custom agents.
				agenttools.NewGetCampaignInsights(cfg.AI.MarketFlowAPIURL, cfg.AI.MarketFlowAPIKey, logger),
				agenttools.NewCalculateCost(registrySource.Get, logger),
				// Sprint 10: CRM agent tools
				agenttools.NewCreateDeal(agenttools.CreateDealConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					ServiceKey: cfg.AI.MarketFlowAPIKey,
					Logger:     logger,
				}),
				agenttools.NewMovePipelineStage(agenttools.MovePipelineStageConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					ServiceKey: cfg.AI.MarketFlowAPIKey,
					Logger:     logger,
				}),
				agenttools.NewCreateActivity(agenttools.CreateActivityConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					ServiceKey: cfg.AI.MarketFlowAPIKey,
					Logger:     logger,
				}),
				agenttools.NewCreateTask(agenttools.CreateTaskConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					ServiceKey: cfg.AI.MarketFlowAPIKey,
					Logger:     logger,
				}),
				agenttools.NewDraftEmail(agenttools.DraftEmailConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					ServiceKey: cfg.AI.MarketFlowAPIKey,
					LLMClient:  standardLLM,
					LLMModel:   string(llm.Standard),
					Logger:     logger,
				}),
				agenttools.NewAnalyzeDeal(agenttools.AnalyzeDealConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					ServiceKey: cfg.AI.MarketFlowAPIKey,
					LLMClient:  standardLLM,
					LLMModel:   string(llm.Standard),
					Logger:     logger,
				}),
				agenttools.NewScoreLead(agenttools.ScoreLeadConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					ServiceKey: cfg.AI.MarketFlowAPIKey,
					Logger:     logger,
				}),
				agenttools.NewGetContact360(agenttools.GetContact360Config{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					ServiceKey: cfg.AI.MarketFlowAPIKey,
					Logger:     logger,
				}),
				agenttools.NewEnrichContact(agenttools.EnrichContactConfig{
					APIBaseURL: cfg.AI.MarketFlowAPIURL,
					ServiceKey: cfg.AI.MarketFlowAPIKey,
					Logger:     logger,
				}),
				meetingPrep,
			)
			// Sprint 20 #83: tools that only save a proposal a person approves in the portal.
			tools = append(tools, agenttools.NewProposalTools(cfg.AI.MarketFlowAPIURL, cfg.AI.MarketFlowAPIKey, logger)...)
			// search_images ran on Google's Custom Search JSON API, which shuts down on
			// 2027-01-01, so it went with that API; product photos come from the catalogue.
		} else {
			logger.Warn("MF_AI_MARKETFLOW_API_KEY not set; service tools disabled (book_meeting, get_fbo_profile, check_integrations, generate_links)")
		}
		agentTools = tools
		agentLoop = agent.New(agent.Config{
			Client:   standardLLM,
			Model:    string(llm.Standard),
			Tools:    tools,
			MaxIters: cfg.AI.AgentMaxIters,
			TokenCap: cfg.AI.AgentTokenCap,
			Logger:   logger,
		})
		logger.Info("agentic RAG enabled", zap.Int("tools", len(tools)))
	}

	// ── RAG Pipeline ──────────────────────────────────────────────────────
	// marketflow-api's internal reads (OS context, learning, business facts), one client for all.
	osContext := &team.APISource{
		BaseURL: cfg.AI.MarketFlowAPIURL, Key: cfg.App.InternalServiceKey,
		Redis: redisClient, Namespace: cfg.Redis.Namespace,
	}
	// erp-api owns recruitment; Vera only reads which postings are open.
	careersReader := &careers.Reader{BaseURL: cfg.AI.ERPAPIURL, Redis: redisClient, Namespace: cfg.Redis.Namespace}
	pipeline := rag.NewPipeline(rag.Config{
		DB:             db,
		Redis:          redisClient,
		LLM:            modelRouter,
		OllamaClient:   ollamaClient,
		Router:         router,
		SessionService: sessionService,
		TaskExecutor:   taskExecutor,
		Agent:          agentLoop,
		AgentEnabled:   cfg.AI.AgentEnabled,
		EmbeddingModel: cfg.AI.EmbeddingModel,
		EmbeddingDim:   cfg.AI.EmbeddingDim,
		RedisNamespace: cfg.Redis.Namespace,
		Logger:         logger,
		// What Vera may state as true about the business, so she never invents a location.
		Facts: osContext.BusinessFacts,
		// How Vera talks to the business's visitors, from the cached tenant context.
		Voice: func(ctx context.Context, tenantID uuid.UUID) rag.Voice {
			tc, err := osContext.Load(ctx, tenantID)
			if err != nil || tc.VeraVoice == nil {
				return rag.DefaultVoice()
			}
			return rag.Voice{Humour: tc.VeraVoice.Humour, MirrorLanguage: tc.VeraVoice.MirrorLanguage}
		},
		// What an applicant may apply for, from erp-api's open careers postings.
		Intake: func(ctx context.Context, slug, kind string) careers.Intake {
			if kind == ai.ApplicantAttachment {
				return careersReader.Attachment(ctx, slug)
			}
			return careersReader.Jobs(ctx, slug)
		},
	})

	// ── Auth Middleware ────────────────────────────────────────────────────
	// Accepts BOTH JWT (from human callers via the UI) AND the platform
	// X-API-Key (from service-to-service callers, internal smoke tests,
	// and the embeddable widget's SSE stream). Mirrors the marketflow-api
	// setup so the chat endpoint is reachable with the same auth options.
	var authMiddleware *authclient.AuthMiddleware
	if cfg.Security.RequireJWT {
		authConfig := authclient.DefaultConfig(
			cfg.Security.JWKSUrl,
			cfg.Security.JWTIssuer,
			cfg.Security.JWTAudience,
		)
		authConfig.RedisClient = redisClient
		validator, err := authclient.NewValidator(authConfig)
		if err != nil {
			return nil, fmt.Errorf("create JWT validator: %w", err)
		}
		apiKeyValidator := authclient.NewAPIKeyValidator(cfg.Security.AuthServiceURL, nil)
		authMiddleware = authclient.NewAuthMiddlewareWithAPIKey(validator, apiKeyValidator)
		logger.Info("auth middleware initialized (JWT + platform X-API-Key)",
			zap.String("jwks_url", cfg.Security.JWKSUrl),
			zap.String("auth_service", cfg.Security.AuthServiceURL),
		)
	}

	// ── Chat Handler ──────────────────────────────────────────────────────
	// AI credits are owned by subscriptions-api: each chat message spends one there.
	var creditSpender handlers.CreditSpender
	if cfg.Security.SubscriptionsURL != "" && cfg.Security.SubscriptionsKey != "" {
		creditSpender = handlers.NewHTTPCreditSpender(cfg.Security.SubscriptionsURL, cfg.Security.SubscriptionsKey, logger)
	}
	chatHandler := handlers.NewChatHandler(pipeline, sessionService, creditSpender, logger).
		// A paid turn is priced from the registry's chat turn, like every other paid path.
		WithPrices(registrySource.Get).
		// Owner, 2026-11-11: chat free up to a daily allowance, then 1 credit per 5 turns.
		WithAllowance(chatallowance.New(redisClient, cfg.Redis.Namespace, chatallowance.DefaultFreePerDay, chatallowance.DefaultTurnsPerCredit),
			// The free turns a day follow the business's plan (chat_turns_daily), read from the
			// cached tenant context. A plan that sets none (PowerSuite Basic) gives no free turns
			// (owner, 2026-11-14); the default applies only when the plan is unknown.
			func(ctx context.Context, tenantID uuid.UUID) int {
				if tc, err := osContext.Load(ctx, tenantID); err == nil {
					return chatallowance.PlanFreeTurns(tc.HasPlan, tc.Exempt, tc.ChatTurnsDaily)
				}
				return 0
			}).
		// The tenant's own business type picks the chat's compliance rules (Sprint 7 #34).
		WithTenantType(func(ctx context.Context, tenantID uuid.UUID) (string, bool) {
			if tc, err := osContext.Load(ctx, tenantID); err == nil {
				// The platform owner's own tenant is Codevertex: its MarketFlow type ("saas")
				// would give the generic persona, which knows nothing of Digitika (13 Dec 2026).
				if tc.Exempt {
					return "codevertex", true
				}
				return tc.BusinessType, tc.BusinessTypeChosen
			}
			return "", false
		})
	// ── Marketing OS (Sprint 21): decide layer, library, optimiser, team ──
	lib := library.MustLoad()
	decider := decide.New(decide.Config{
		Primary:  typeSafeSource(resolver),
		Fallback: decide.NewLLMFallback(modelRouter),
		Ceiling:  func(ctx context.Context) float64 { return modelRouter.Policy(ctx).Decide.MonthlyUSDCeiling },
		Spend:    decide.RedisSpend{Client: redisClient, Namespace: cfg.Redis.Namespace},
		Logger:   logger,
	})
	optimizer := promptopt.New(promptopt.Config{
		Library: lib, Decider: decider, Router: modelRouter,
		Redis: redisClient, Namespace: cfg.Redis.Namespace, Logger: logger,
	})
	// Answers rated helpful become FAQ suggestions the owner approves (Sprint 25).
	chatHandler.WithFAQSuggester(osContext.SuggestFAQ)
	// The usage card shows KES values in USD at the platform's treasury rate.
	chatHandler.WithKESPerUSD(fxSource.KESPerUSD)
	// The free-use budget (owner, 2026-12-04): free turns stop for the month once their
	// month-to-date cost passes the tenant's budget (marketflow-api ai.free_use_budget, a share of
	// the plan price, in the cached tenant context). The platform tenant has none.
	chatHandler.WithFreeBudget(func(ctx context.Context, tenantID uuid.UUID) (handlers.FreeBudget, bool) {
		tc, err := osContext.Load(ctx, tenantID)
		if err != nil || tc.Exempt || tc.FreeAIBudgetKES <= 0 {
			return handlers.FreeBudget{}, false
		}
		usd, ok := costLedger.FreeMonthUSD(ctx, tenantID)
		if !ok {
			return handlers.FreeBudget{}, false
		}
		rate, ok := fxSource.KESPerUSD(ctx)
		if !ok || rate <= 0 {
			return handlers.FreeBudget{}, false
		}
		return handlers.FreeBudget{SpentKES: usd * rate, BudgetKES: tc.FreeAIBudgetKES}, true
	})
	// Two voices in UGC ads (owner, 2026-11-14): MF_AD_TWO_VOICE_PLAYBOOKS names the playbooks
	// whose scripts may be read by a man and a woman taking turns (default ugc-video; "off").
	// Hook scoring before render (drama-grade ads, Phase 4): MF_HOOK_SCORE_BUDGET, MF_HOOK_SWAP_MARGIN.
	hookCfg, hookErr := team.HookScoreConfigFromEnv(os.Getenv)
	if hookErr != nil {
		logger.Warn("hook scoring config: using the defaults for the bad values", zap.Error(hookErr))
	}
	teamRuntime := team.New(team.Config{
		HookScore: &hookCfg,
		Library:   lib, Opt: optimizer, Router: modelRouter, Decider: decider,
		Registry: registrySource.Get, Tools: agentTools, Source: osContext, Logger: logger,
		TwoVoicePlaybooks: team.TwoVoicePlaybooksFromEnv(os.Getenv("MF_AD_TWO_VOICE_PLAYBOOKS")),
		Nearby:            team.RedisNearbyCache(redisClient, cfg.Redis.Namespace),
	})
	osHandler := handlers.NewOSHandler(handlers.OSConfig{
		Runtime: teamRuntime, Opt: optimizer, Library: lib, Source: osContext, Pipeline: pipeline,
		Agent: agentLoop, Credits: creditSpender, Registry: registrySource.Get, Logger: logger,
	})
	if meetingPrep != nil {
		osHandler.SetMeetingPrep(meetingPrep)
	}
	// WhatsApp assistant (Sprint 17): the same decider, so Jev with the free fallback model.
	osHandler.WithGate(assistgate.New(decider)).WithSessions(sessionService).
		// Vera's own answers use the chat page's free daily allowance; team work costs credits
		// (owner 2026-12-01).
		WithChatAllowance(chatHandler.FreeTurnLeft, chatHandler.CountChatTurn).
		// Media jobs' and pictures' provider costs per tenant (costledger).
		WithCostLedger(costLedger).
		// "Describe your agent" drafts an agent on the nano class (agent_draft.go).
		WithRouter(modelRouter)
	// Kept media turns, WhatsApp approval codes and make-media (Sprint 15 #134/#138, Sprint 17):
	// MF_OS_RUN_TTL, MF_OS_APPROVAL_CODE_TTL and MF_OS_APPROVAL_CODE_ATTEMPTS, defaults in osrun;
	// MF_OS_OTP_CREDIT_THRESHOLD and MF_OS_OTP_TTL for the one-time code above a spend, and
	// MF_OS_TOPUP_TTL for the WhatsApp Buy credits button (Sprint 17).
	// Studio is marketflow-api's /api/v1/creative, called with the platform key for the tenant.
	osRunCfg, osRunErr := osrun.ConfigFromEnv(os.Getenv)
	if osRunErr != nil {
		logger.Warn("os run settings invalid; using the defaults", zap.Error(osRunErr))
	}
	// The background work after a WhatsApp YES reports failures to marketflow-api's internal
	// route with the shared internal key; MF_OS_MEDIA_TIMEOUT bounds it.
	osHandler.WithMakeMedia(osrun.NewStore(redisClient, cfg.Redis.Namespace, osRunCfg.RunTTL),
		osrun.NewCodes(redisClient, cfg.Redis.Namespace, osRunCfg), osRunCfg,
		cfg.AI.MarketFlowAPIURL, cfg.AI.MarketFlowAPIKey, cfg.App.InternalServiceKey)
	// Competitor ad intel (Sprint 24): SerpApi from Platform, Providers adintel/serpapi.
	adIntelHandler := handlers.NewAdIntelHandler(adintel.NewSearcher(adIntelSettings(resolver), redisClient, cfg.Redis.Namespace), logger).
		// The Fix step: complaint themes from public reviews through Serper (adintel/serper).
		WithComplaints(adintel.NewComplaints(complaintSettings(resolver), redisClient, cfg.Redis.Namespace, decider)).
		WithPrices(registrySource.Get).
		// Decide tags on the top winners and the Ads Specialist's summary (tags and shapes only).
		WithTagging(decider, modelRouter).
		WithCredits(creditSpender)
	if competitorWeb != nil {
		adIntelHandler.WithResolver(&adintel.Resolver{Web: competitorWeb, Redis: redisClient, NS: cfg.Redis.Namespace})
	}
	// Social inbox intent tags (Sprint 22): typed judgments only, no tools.
	inboxIntentHandler := handlers.NewInboxIntentHandler(decider, logger)
	// Creative studio posters (Sprint 15). Finished posters go to the shared
	// object storage (OBJECT_STORAGE_*, or MEDIA_ROOT locally); without it the
	// endpoint answers 503 rather than paying for an image it cannot keep.
	mediaStore, err := objectstore.New("marketflow", objectstore.FromEnv())
	// Provider balances feed every media pipeline's route choice and the platform
	// owner's low-balance alerts, so the watcher runs whatever the storage state.
	stopBackground := startBalanceWatch(cfg, resolver, modelRouter, redisClient, logger)
	// Each finished day of per-tenant AI cost goes to subscriptions-api (costledger.Run: bounded
	// tries per day, backoff between failed runs). It stops with the other background work.
	if rep, ok := creditSpender.(costledger.Reporter); ok {
		flushCtx, stopFlush := context.WithCancel(context.Background())
		go costLedger.Run(flushCtx, rep, cfg.App.CostFlushEvery)
		stopBalance := stopBackground
		stopBackground = func() {
			stopFlush()
			if stopBalance != nil {
				stopBalance()
			}
		}
	}
	var mediaJobs *media.Jobs
	switch {
	case err != nil:
		logger.Warn("object storage unavailable; posters disabled", zap.Error(err))
		mediaStore = nil
	case !mediaStore.Enabled():
		logger.Warn("object storage not configured (OBJECT_STORAGE_* or MEDIA_ROOT); posters disabled")
	default:
		media.SetBases(os.Getenv("MF_MEDIA_FAL_QUEUE_URL"), os.Getenv("MF_MEDIA_HIGGSFIELD_API_URL"))
		// Provider endpoint ids from MF_MEDIA_ENDPOINT_* over the defaults (image_endpoints.go).
		imageEndpoints, eerr := media.ImageEndpointsFromEnv(os.Getenv)
		if eerr != nil {
			logger.Warn("media endpoint settings invalid; using defaults for those", zap.Error(eerr))
		}
		// The routing policy: the bake-off defaults per scenario and premium for the platform owner.
		media.SetPolicySource(mediaPolicySource(resolver))
		// The model behind each media tier (Platform > Providers, media/routes), checked against fal's list.
		falCatalog := media.NewFalCatalog(mediaKeySource(resolver), logger)
		media.SetRouteModelSource(mediaRouteModelSource(resolver, falCatalog, logger), falCatalog)
		// The self-review of posters, stills and videos on a cheap vision model (media/review.go).
		media.SetReviewer(mediaReviewer(resolver, modelRouter))
		posters := media.NewPosters(mediaKeySource(resolver), media.ObjectStore{S: mediaStore}, logger).WithEndpoints(imageEndpoints)
		osHandler.SetPosters(posters)
		// Motion posters and template video ads: background jobs in Redis; ffmpeg
		// draws the exact words and assembles the ads.
		store := media.ObjectStore{S: mediaStore}
		// MF_MEDIA_FFMPEG_THREADS keeps several encodes from fighting over the pod's small CPU limit.
		ffThreads, terr := media.EncodeThreadsFromEnv(os.Getenv)
		if terr != nil {
			logger.Warn("ffmpeg threads setting invalid; ffmpeg chooses", zap.Error(terr))
		}
		clips := media.NewClips(mediaKeySource(resolver), store, posters, logger).WithThreads(ffThreads)
		if !clips.Ready() {
			logger.Warn("ffmpeg not found; motion posters and video ads disabled")
		}
		// Voices: the best voice for each content from the ElevenLabs account, the
		// owner's collection (codevertex-voices unless set) and default list preferred.
		voices := media.NewVoices(mediaKeySource(resolver), store, logger).
			WithCollection(os.Getenv("MF_ELEVENLABS_VOICE_COLLECTION")).
			WithDefaults(splitList(os.Getenv("MF_ELEVENLABS_DEFAULT_VOICES"))).
			// The voice models follow Platform > Providers (ElevenLabs, Sync models).
			WithModels(func(ctx context.Context) (string, string) {
				if resolver == nil {
					return "", ""
				}
				m, err := resolver.ResolveRaw(ctx, "media", "elevenlabs")
				if err != nil {
					return "", ""
				}
				return m["voice_model"], m["voice_premium_model"]
			})
		// Presenter ads: the presenter routes, the clip routes for product and b-roll
		// scenes, and the scene cache's files in the same store.
		// Audio by plan (owner, 2026-11-12): voice clean up, sound cues, backing track and
		// generated music, all from MF_AUDIO_* / MF_VOICE_* settings with defaults in code.
		audioCfg, aerr := media.AudioConfigFromEnv(os.Getenv)
		if aerr != nil {
			logger.Warn("audio settings invalid; using defaults", zap.Error(aerr))
		}
		uploadMax, _ := strconv.Atoi(strings.TrimSpace(os.Getenv("MF_UPLOAD_MAX_SECONDS")))
		ads := media.NewAds(voices, media.NewAssembler(store, posters, logger).WithThreads(ffThreads).WithUploadMaxSeconds(uploadMax)).
			WithPresenters(media.NewPresenters(mediaKeySource(resolver), logger)).
			WithClips(clips, store).WithFrames(store, posters).WithLogger(logger).WithAudio(audioCfg)
		storyboards := media.NewStoryboards(mediaKeySource(resolver), store, posters, logger).WithEndpoints(imageEndpoints)
		// A settled job is pushed to marketflow-api's job callback; its renderer
		// polls only when a callback is overdue.
		mediaJobs = media.NewJobs(redisClient, cfg.Redis.Namespace, logger).
			WithNotify(media.NewJobCallback(cfg.AI.MarketFlowAPIURL, cfg.App.InternalServiceKey, logger)).
			// A running render's steps go the same way, once per step (J6).
			WithProgressPush(media.NewJobProgressPush(cfg.AI.MarketFlowAPIURL, cfg.App.InternalServiceKey, logger))
		osHandler.SetVideo(mediaJobs, clips, ads, storyboards)
		osHandler.SetClipTrials(media.NewClipTrials(clips, mediaJobs, redisClient, cfg.Redis.Namespace, media.ClipTrialMaxUSD(os.Getenv), logger))
	}
	// Higgsfield pushes finished jobs to this service (signed); polling is the fallback.
	hfSecrets := higgsfieldWebhookSecrets(resolver)
	var hfBox media.PushBox
	if redisClient != nil {
		hfBox = media.RedisPushBox{Redis: redisClient, NS: cfg.Redis.Namespace}
	}
	if base := publicBaseURL(); base != "" && hfBox != nil {
		media.SetHiggsfieldPush(base+"/api/v1/webhooks/higgsfield", hfBox,
			func(ctx context.Context) bool { return len(hfSecrets(ctx)) > 0 })
		// fal pushes finished jobs too (ED25519-signed, keys from fal's JWKS); polling is the fallback.
		media.SetFalPush(base+"/api/v1/webhooks/fal", hfBox)
	}
	falKeys := &media.FalKeys{}

	triageHandler := handlers.NewTriageHandler(nanoLLM, string(llm.Nano), logger)
	publicForms := handlers.NewPublicFormsHandler(cfg.AI.AuthAPIURL, cfg.AI.TicketingURL, cfg.AI.MarketFlowAPIURL, logger)
	// The widget header's contacts (tenant and outlets) and the Google review link, from auth-api.
	publicForms.WithWidgetExtras(handlers.NewWidgetExtras(sharedcache.New(redisClient, logger), cfg.AI.AuthAPIURL, &http.Client{Timeout: 3 * time.Second}))
	// The widget's support form: technical problems to Codevertex, business questions to the
	// business's own team, gated on its plan (internal/support, owner 2026-11-28).
	// Account owners of a tenant's own product (Hadia) prove their phone or email in the chat,
	// then Vera answers about their own account (plan A5/C3). Per tenant: customer_verify rows.
	ownerVerify := &ownerverify.Client{Settings: resolver.ResolveRaw, DefaultKey: cfg.App.InternalServiceKey,
		HTTP: &http.Client{Timeout: 10 * time.Second}}
	chatHandler.WithOwnerVerify(ownerVerify)
	ownerVerifyHandler := handlers.NewOwnerVerifyHandler(ownerVerify, logger)
	supportRouter, supportCodes := newSupportRouter(cfg, resolver, redisClient, decider, logger)
	publicSupport := handlers.NewPublicSupportHandler(publicForms, supportRouter, supportCodes, sessionService.ResolveTenantID, logger)
	crmAIHandler := handlers.NewCRMAIHandler(standardLLM, string(llm.Standard), cfg.AI.MarketFlowAPIURL, cfg.App.InternalServiceKey, logger)

	// ── HTTP Router ───────────────────────────────────────────────────────
	r := chi.NewRouter()
	r.Use(httpware.RequestID)
	// Never chi RealIP: it trusts client-sent True-Client-IP/X-Forwarded-For.
	r.Use(ratelimit.TrustedRealIP)
	// One access log line per request with its request_id (and tenant when known), the same
	// middleware marketflow-api uses, so a request can be followed across both services.
	r.Use(httpware.Logging(logger))
	r.Use(httpware.Recover(logger))
	// An empty cost scope per request; handlers name the tenant and the kind of use (costledger).
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(costledger.WithScope(req.Context())))
		})
	})
	// Longer for AI responses; streamed (SSE) answers end on their own or on disconnect.
	r.Use(httpware.BypassForStreaming(chimiddleware.Timeout(120 * time.Second)))
	// Platform apps and ALLOWED_ORIGINS get credentialed CORS. The embeddable chat widget runs on
	// customer sites, so any other origin is answered with "*" (no credentials); the pattern order
	// matters because the first match wins.
	corsOrigins := []string{"http://localhost:*", "https://*.codevertexafrica.com"}
	for _, o := range strings.Split(cfg.HTTP.AllowedOrigins, ",") {
		if o = strings.TrimSpace(o); o != "" {
			corsOrigins = append(corsOrigins, o)
		}
	}
	corsOrigins = append(corsOrigins, "*")
	r.Use(httpware.CORS(httpware.StandardCORS(corsOrigins, "X-Widget-Mode", "X-Widget-Persona", "X-OTP-Token")))

	// Base URL redirects to Swagger docs
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/v1/docs/", http.StatusMovedPermanently)
	})

	r.Get("/healthz", handlers.Health)
	r.Method("GET", "/metrics", promhttp.Handler())
	// Local media (MEDIA_ROOT, MEDIA_URL_BASE=<this service>/media) in development;
	// with object storage it redirects public keys to the bucket's public URL.
	if h := mediaStore.MediaHandler(); h != nil {
		r.Handle("/media/*", http.StripPrefix("/media", h))
	}

	// Swagger UI and OpenAPI spec
	r.Get("/v1/docs/*", httpapi.SwaggerUI)
	r.Get("/api/v1/openapi.json", httpapi.OpenAPIJSON)

	// The Vera widget's settings for a tenant (white label). Read on every page that embeds the
	// widget, so it sits outside the public chat group: a page view must never count against the
	// tenant's chat limits. Its own per-address limit is generous; browsers also cache it 5 minutes.
	r.With(ratelimit.NewLimiter(redisClient, logger, "marketflow-ai").MiddlewareWith(ratelimit.IPKey,
		ratelimit.Options{Name: "widget-config-ip", Limit: 60, Window: time.Minute})).
		Get("/api/v1/public/widget-config", publicForms.WidgetConfig)

	// Public chat endpoint — no auth required. The embeddable widget on
	// /p/{slug} and external sites uses this. Rate-limited per-IP (15/min)
	// and per-tenant (100/min) to prevent flooding. The tenant limits key on the tenant the
	// header resolves to (the same resolver the chat handler bills with), so spelling one
	// tenant several ways does not multiply its limits.
	r.Route("/api/v1/public", func(r chi.Router) {
		r.Use(mw.PublicChatLimits(ratelimit.NewLimiter(redisClient, logger, "marketflow-ai"), sessionService.ResolveTenantID, 15, 100, cfg.App.PublicChatDailyLimit))
		r.Post("/chat", chatHandler.Chat)
		// The widget's in-chat forms, forwarded to the service that owns each record.
		r.Post("/integration-requests", publicForms.IntegrationRequest)
		r.Post("/otp/send", publicForms.SendCode)
		r.Post("/otp/verify", publicForms.VerifyCode)
		r.Post("/tickets", publicForms.Ticket)
		// Support form with routing: platform ticket, tenant ticket or staff notice.
		r.Post("/support", publicSupport.Submit)
		r.Post("/leads", publicForms.Lead)
		// Owner check for a tenant's own product (Hadia): the product sends the code and keeps
		// its own per-number budgets; these routes sit under the per-IP and per-tenant limits.
		r.Post("/owner-verify/start", ownerVerifyHandler.Start)
		r.Post("/owner-verify/check", ownerVerifyHandler.Check)
		// Clear chat and delete a message; the session id is the credential, as for history.
		r.Delete("/chat/sessions/{id}", chatHandler.ClearSession)
		r.Delete("/chat/sessions/{id}/turns/{n}", chatHandler.DeleteTurn)
		r.Post("/chat/sessions/{id}/turns/{n}/feedback", chatHandler.RateTurn)
	})

	// Provider webhooks: no auth header, the Standard Webhooks signature is the credential.
	r.Post("/api/v1/webhooks/higgsfield", handlers.HiggsfieldWebhook(hfSecrets, hfBox, logger))
	r.Post("/api/v1/webhooks/fal", handlers.FalWebhook(falKeys, hfBox, logger))

	// Authenticated chat + CRM AI — JWT or platform X-API-Key.
	r.Route("/api/v1", func(r chi.Router) {
		if authMiddleware != nil {
			r.Use(authMiddleware.RequireAuth)
		}
		// Restricted roles (the app reviewer) never reach AI chat or make media.
		r.Use(mw.DenyRestrictedRoles(cfg.Security.RestrictedRoles))
		r.Post("/chat", chatHandler.Chat)
		// Today's free chat turns for the usage card (gift a friend, WP2).
		r.Get("/chat/allowance", chatHandler.Allowance)
		r.Delete("/chat/sessions/{id}", chatHandler.ClearSession)
		r.Delete("/chat/sessions/{id}/turns/{n}", chatHandler.DeleteTurn)
		r.Post("/chat/sessions/{id}/turns/{n}/feedback", chatHandler.RateTurn)
		// CRM AI calls a model with the tenant's CRM data: limited like the OS routes so one
		// account cannot loop it (audit 2026-11-16).
		r.Group(func(r chi.Router) {
			r.Use(mw.PublicChatLimits(ratelimit.NewLimiter(redisClient, logger, "marketflow-ai-crm"), sessionService.ResolveTenantID, 20, 60, 0))
			r.Post("/ai/pipeline-summary", crmAIHandler.PipelineSummary)
			r.Post("/ai/score-lead", crmAIHandler.ScoreLead)
		})

		// Marketing OS. Tenant comes from the token; a mismatched X-Tenant-ID is refused.
		r.Route("/os", func(r chi.Router) {
			r.Use(mw.PublicChatLimits(ratelimit.NewLimiter(redisClient, logger, "marketflow-ai-os"), sessionService.ResolveTenantID, 30, 120, 0))
			r.Post("/ask", osHandler.Ask)
			r.Post("/optimize", osHandler.Optimize)
			r.Post("/agent-draft", osHandler.AgentDraft)
			// Remix: read a working post's structure and style from its link; the tactics catalogue.
			r.Post("/remix", osHandler.RemixAnalyze)
			r.Get("/tactics", osHandler.Tactics)
			// "Generate with AI" for one profile or brand-context field (free model tier).
			r.Post("/field-suggest", osHandler.FieldSuggest)
			r.Post("/plan/quote", osHandler.Quote)
			// An approved turn's script becomes a Studio video ad and its storyboard.
			r.Post("/make-media", osHandler.MakeMedia)
			r.Get("/creative/quote", osHandler.CreativeQuote)
			r.Get("/creative/voices", osHandler.CreativeVoices)
			r.Get("/creative/voices/library", osHandler.VoiceLibrary)
			r.Get("/library/templates", osHandler.Templates)
			r.Get("/team", osHandler.Team)
		})
	})

	// Custom-agent runs from the worker (the route it always called), S2S only.
	r.With(httpware.RequireServiceKey(cfg.App.InternalServiceKey)).Post("/api/v1/agent/run", osHandler.AgentRun)

	// Internal S2S routes — X-API-Key only (ticketing-api, marketflow-worker).
	internalKey := cfg.App.InternalServiceKey
	r.Route("/api/v1/internal", func(r chi.Router) {
		r.Use(httpware.RequireServiceKey(internalKey))
		r.Post("/triage", triageHandler.Triage)
		r.Post("/os/daily-brief", osHandler.DailyBrief)
		// "Made for you today": one set of video and poster ideas per business per day (plan item 55).
		r.Post("/os/today-prompts", osHandler.TodayPrompts)
		r.Post("/os/meeting-prep", osHandler.MeetingPrep)
		// A content_planner agent's weekly calendar (Sprint 20 #84); it only plans.
		r.Post("/os/content-calendar", osHandler.InternalContentCalendar)
		// Ad material for the auto-optimiser and hashtags for post tuning (free class, owner 2026-11-30).
		r.Post("/os/field-suggest", osHandler.InternalFieldSuggest)
		r.Post("/os/whatsapp-ask", osHandler.WhatsAppAsk)
		// Make-media for a named tenant, and the storyboard and finished-ad messages of a video
		// made from a WhatsApp turn (marketflow-api sends them).
		r.Post("/os/make-media", osHandler.InternalMakeMedia)
		r.Post("/os/whatsapp-notify", osHandler.WhatsAppNotify)
		// Which of a sender's businesses a bare "YES <code>" is for, once their pick expired.
		r.Post("/os/approval-tenant", osHandler.ApprovalTenant)
		// A credit purchase started by a WhatsApp Buy credits tap was paid: resume what waited.
		r.Post("/os/whatsapp-topup-paid", osHandler.WhatsAppTopupPaid)
		// A lead's WhatsApp reply after the instant follow-up (Sprint 23, customer-safe tools).
		r.Post("/os/lead-reply", chatHandler.LeadReply)
		r.Post("/inbox/intent", inboxIntentHandler.Tag)
		// Treasury's tax source watch: rate statements from a fetched page, free model class,
		// every candidate checked against the page in code (approval happens in treasury).
		r.Post("/tax/extract", handlers.NewTaxExtractHandler(modelRouter, logger).Extract)
		// Treasury's statement and receipt photos (cash control C36): a vision model lists the rows,
		// checked in code; images arrive as data URLs, nothing is fetched.
		r.Post("/documents/extract", handlers.NewDocumentExtractHandler(documentVision(resolver, modelRouter), logger).Extract)
		r.Post("/credits/charge", osHandler.ChargeCredits)
		r.Post("/credits/forecast", osHandler.ForecastCredits)
		r.Get("/credits/balance", osHandler.CreditBalanceInternal)
		r.Post("/adintel/scan", adIntelHandler.Scan)
		r.Get("/adintel/quota", adIntelHandler.Quota)
		r.Post("/adintel/complaints", adIntelHandler.Complaints)
		// The weekly research feed: what is new for the KB and brand suggestions (free class).
		r.Post("/adintel/new-facts", adIntelHandler.NewFacts)
		r.Post("/adintel/brand-suggest", adIntelHandler.BrandSuggest)
		r.Post("/creative/poster", osHandler.Poster)
		// Pictures made with AI for the Studio's picture picker (plan item 35).
		r.Post("/creative/pictures", osHandler.Pictures)
		// A picture marketflow-api could not keep (its library filled meanwhile) gets its charge back.
		r.Post("/creative/pictures/{job_id}/{index}/refund", osHandler.PictureRefund)
		r.Post("/creative/clip", osHandler.Clip)
		// One picture animated on several fal models, compared on Platform > Providers.
		r.Get("/creative/clip-trials", osHandler.ClipTrials)
		r.Get("/models/prices", osHandler.ModelPrices)
		r.Post("/creative/clip-trials", osHandler.StartClipTrial)
		r.Post("/creative/script", osHandler.Script)
		r.Post("/creative/script/settings", osHandler.ScriptSettings)
		r.Post("/creative/script/scene-change", osHandler.SceneChange)
		r.Post("/creative/ad", osHandler.Ad)
		r.Post("/creative/ad/quote", osHandler.AdQuote)
		// A finished ad in another shape for a platform (9:16 Shorts and Reels); local ffmpeg, free.
		r.Post("/creative/reframe", osHandler.Reframe)
		r.Post("/creative/transcode", osHandler.Transcode)
		r.Post("/creative/storyboard", osHandler.Storyboard)
		r.Post("/creative/end-card-preview", osHandler.EndCardPreview)
		// The ad templates for the Studio's picker (owner, 2026-11-14).
		r.Get("/creative/ad-templates", osHandler.AdTemplates)
		r.Get("/creative/jobs/{version_id}", osHandler.JobStatus)
		r.Post("/creative/jobs/{version_id}/refund", osHandler.JobRefund)
	})

	// classify — used by ticketing-api (same X-API-Key auth).
	r.Route("/api/v1/classify", func(r chi.Router) {
		r.Use(httpware.RequireServiceKey(internalKey))
		r.Post("/", triageHandler.Classify)
	})

	server := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", cfg.HTTP.Host, cfg.HTTP.Port),
		Handler:           r,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
	}

	app := &App{
		cfg:            cfg,
		logger:         logger,
		db:             db,
		redis:          redisClient,
		httpServer:     server,
		stopBackground: stopBackground,
		mediaJobs:      mediaJobs,
	}
	return app, nil
}

// Run starts the HTTP server.
func (a *App) Run() error {
	a.logger.Info("starting HTTP server", zap.String("addr", a.httpServer.Addr))
	return a.httpServer.ListenAndServe()
}

// Shutdown gracefully stops the HTTP server and closes resources.
func (a *App) Shutdown(ctx context.Context) error {
	shutdownErr := a.httpServer.Shutdown(ctx)
	if a.stopBackground != nil {
		a.stopBackground()
	}
	if err := a.db.Close(); err != nil && shutdownErr == nil {
		shutdownErr = err
	}
	if err := a.redis.Close(); err != nil && shutdownErr == nil {
		shutdownErr = err
	}
	return shutdownErr
}

// DrainJobs stops new video jobs and waits for the running ones (bounded by ctx). Call it before
// Shutdown: the jobs need Redis and the HTTP callback, which Shutdown closes.
func (a *App) DrainJobs(ctx context.Context) int {
	return a.mediaJobs.Drain(ctx)
}
