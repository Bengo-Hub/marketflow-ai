package config

import (
	"fmt"
	"os"
	"time"

	"github.com/caarlos0/env/v11"
)

// Config aggregates all runtime settings for the AI service.
type Config struct {
	App      AppConfig      `envPrefix:""`
	HTTP     HTTPConfig     `envPrefix:"HTTP_"`
	Database DatabaseConfig `envPrefix:""`
	Redis    RedisConfig    `envPrefix:"REDIS_"`
	Security SecurityConfig `envPrefix:""`
	AI       AIConfig       `envPrefix:"MF_AI_"`
	Events   EventsConfig   `envPrefix:"MF_EVENTS_"`
}

// EventsConfig is the NATS connection marketflow-ai publishes platform events on (the
// provider balance alerts). Empty means alerts are logged, not published.
type EventsConfig struct {
	NATSURL string `env:"NATS_URL"`
}

type AppConfig struct {
	Environment string `env:"APP_ENV" envDefault:"development"`
	ServiceName string `env:"APP_NAME" envDefault:"marketflow-ai"`
	// PublicChatDailyLimit caps public (widget) chat per tenant per 24 hours (audit MF #10).
	PublicChatDailyLimit int    `env:"MF_PUBLIC_CHAT_DAILY_LIMIT" envDefault:"2000"`
	InternalServiceKey   string `env:"INTERNAL_SERVICE_KEY"` // shared S2S key, same name across all services
	// TreasuryURL is treasury-api, the platform's one source of exchange rates (fetched daily
	// from the configured forex provider). The credit engine reads USD to KES from it.
	TreasuryURL string `env:"TREASURY_API_URL" envDefault:"https://booksapi.codevertexafrica.com"`
	// PlatformTenantSlug is the tenant whose (platform-level) rates are read.
	PlatformTenantSlug string `env:"MF_PLATFORM_TENANT_SLUG" envDefault:"codevertex"`
	// FXCacheTTL is how long treasury's rate is reused before it is read again; the last good
	// rate is kept with no expiry for outages.
	FXCacheTTL time.Duration `env:"MF_FX_CACHE_TTL" envDefault:"6h"`
	// CostFlushEvery is how often finished days of per-tenant AI cost are sent to
	// subscriptions-api (costledger.Run); failed runs back off up to six hours.
	CostFlushEvery time.Duration `env:"MF_COST_FLUSH_EVERY" envDefault:"15m"`
	// FXDefaultKESPerUSD is the configured last resort when treasury has never answered. It
	// replaces the output registry's own fx_rate, which is no longer a source of rates.
	FXDefaultKESPerUSD float64 `env:"MF_FX_DEFAULT_KES_PER_USD" envDefault:"129"`
}

type HTTPConfig struct {
	Host              string        `env:"HOST" envDefault:"0.0.0.0"`
	Port              int           `env:"PORT" envDefault:"4001"`
	AllowedOrigins    string        `env:"ALLOWED_ORIGINS" envDefault:"http://localhost:3000"`
	ReadTimeout       time.Duration `env:"READ_TIMEOUT" envDefault:"30s"`
	WriteTimeout      time.Duration `env:"WRITE_TIMEOUT" envDefault:"120s"`
	IdleTimeout       time.Duration `env:"IDLE_TIMEOUT" envDefault:"120s"`
	ReadHeaderTimeout time.Duration `env:"READ_HEADER_TIMEOUT" envDefault:"5s"`
	ShutdownTimeout   time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"25s"`
}

type DatabaseConfig struct {
	URL             string        `env:"POSTGRES_URL"`
	MaxOpenConns    int           `env:"POSTGRES_MAX_OPEN_CONNS" envDefault:"4"`
	MaxIdleConns    int           `env:"POSTGRES_MAX_IDLE_CONNS" envDefault:"2"`
	ConnMaxLifetime time.Duration `env:"POSTGRES_CONN_MAX_LIFETIME" envDefault:"15m"`
}

type RedisConfig struct {
	Addr      string `env:"ADDR" envDefault:"127.0.0.1:6379"`
	Password  string `env:"PASSWORD"`
	DB        int    `env:"DB" envDefault:"0"`
	EnableTLS bool   `env:"ENABLE_TLS" envDefault:"false"`
	Namespace string `env:"NAMESPACE" envDefault:"marketflow-ai"`
}

// SecurityConfig fields carry their full, previously MF_SECURITY_-prefixed names explicitly
// (envPrefix on the parent field removed) except SubscriptionsURL, which uses the canonical,
// service-agnostic SUBSCRIPTION_BASE_URL name standardized fleet-wide 2026-08-07.
type SecurityConfig struct {
	JWKSUrl       string `env:"MF_SECURITY_JWKS_URL" envDefault:"https://sso.codevertexafrica.com/api/v1/.well-known/jwks.json"`
	JWTIssuer     string `env:"MF_SECURITY_JWT_ISSUER" envDefault:"https://sso.codevertexafrica.com"`
	JWTAudience   string `env:"MF_SECURITY_JWT_AUDIENCE" envDefault:"codevertex"`
	RequireJWT    bool   `env:"MF_SECURITY_REQUIRE_JWT" envDefault:"true"`
	EncryptionKey string `env:"MF_SECURITY_ENCRYPTION_KEY"`
	// RestrictedRoles are SSO roles that may not use AI chat or make media when they are the
	// caller's only roles (the Meta App Review account). Empty switches the guard off.
	RestrictedRoles []string `env:"MF_SECURITY_RESTRICTED_ROLES" envSeparator:"," envDefault:"marketflow_reviewer"`
	// AuthServiceURL points at auth-api for platform X-API-Key validation
	// (same server that exposes JWKS). Kept separate because JWKS sits at
	// /.well-known/jwks.json while the key-introspection endpoint is at /api/v1/keys/validate.
	AuthServiceURL string `env:"MF_SECURITY_AUTH_SERVICE_URL" envDefault:"https://sso.codevertexafrica.com"`
	// SubscriptionsURL points to subscriptions-api, which owns AI credit balances (each chat message
	// spends one through the internal service key).
	SubscriptionsURL string `env:"SUBSCRIPTION_BASE_URL" envDefault:"http://subscription-api.subscriptions.svc.cluster.local:4000"`
	SubscriptionsKey string `env:"MF_SECURITY_SUBSCRIPTIONS_API_KEY"`
}

// AIConfig holds AI/LLM provider settings (defaults; overridden by ProviderSetting DB).
type AIConfig struct {
	// Groq (primary LLM)
	GroqAPIKey      string  `env:"GROQ_API_KEY"`
	GroqBaseURL     string  `env:"GROQ_BASE_URL" envDefault:"https://api.groq.com/openai/v1"`
	GroqRouterModel string  `env:"GROQ_ROUTER_MODEL" envDefault:"openai/gpt-oss-20b"`
	GroqMainModel   string  `env:"GROQ_MAIN_MODEL" envDefault:"openai/gpt-oss-120b"`
	GroqFallback    string  `env:"GROQ_FALLBACK_MODEL" envDefault:"openai/gpt-oss-20b"`
	Temperature     float64 `env:"TEMPERATURE" envDefault:"0.7"`
	MaxTokens       int     `env:"MAX_TOKENS" envDefault:"2048"`

	// Ollama (embeddings) — shared cluster-wide pod in shared-infra namespace.
	OllamaURL           string `env:"OLLAMA_URL" envDefault:"http://ollama.shared-infra.svc.cluster.local:11434"`
	EmbeddingModel      string `env:"EMBEDDING_MODEL" envDefault:"nomic-embed-text"`
	EmbeddingDim        int    `env:"EMBEDDING_DIM" envDefault:"768"`
	OllamaFallbackModel string `env:"OLLAMA_FALLBACK_MODEL" envDefault:"llama3.1:8b"`

	// Anthropic. Which classes use Claude is set by the routing policy
	// (ai_routing/policy); this model is only the provider's default.
	ClaudeAPIKey string `env:"CLAUDE_API_KEY"`
	ClaudeModel  string `env:"CLAUDE_MODEL" envDefault:"claude-haiku-5-5"`
	// ClaudePlusModel is Anthropic's premium (premium_plus class) model when Platform >
	// Providers has no plus_model; ClaudeModel is the same fallback for main_model.
	ClaudePlusModel string `env:"CLAUDE_PLUS_MODEL" envDefault:"claude-sonnet-5-5"`
	ClaudeBaseURL   string `env:"CLAUDE_BASE_URL" envDefault:"https://api.anthropic.com/v1"`
	ClaudeVersion   string `env:"CLAUDE_VERSION" envDefault:"2023-06-01"`

	// MarketFlow API for KB/provider config
	MarketFlowAPIURL string `env:"MARKETFLOW_API_URL" envDefault:"http://marketflow-api.marketflow.svc.cluster.local:4000"`

	// Agentic RAG (platform-level, not per-tenant).
	AgentEnabled   bool   `env:"AGENT_ENABLED" envDefault:"true"`
	AgentMaxIters  int    `env:"AGENT_MAX_ITERS" envDefault:"5"`
	AgentTokenCap  int    `env:"AGENT_TOKEN_CAP" envDefault:"16000"`
	TavilyAPIKey   string `env:"TAVILY_API_KEY"`
	TavilyBaseURL  string `env:"TAVILY_URL" envDefault:"https://api.tavily.com"`
	TavilyDailyCap int    `env:"TAVILY_DAILY_CAP" envDefault:"20"`

	// WebSearchProvider is the web_search default when the platform has not set one in
	// Platform > Providers: tavily or vertex_search.
	WebSearchProvider string `env:"WEB_SEARCH_PROVIDER" envDefault:"tavily"`

	// Platform API key for service-to-service calls back to marketflow-api
	// (used by the book_meeting agent tool).
	MarketFlowAPIKey string `env:"MARKETFLOW_API_KEY"`

	// Ticketing service for create_ticket agent tool
	TicketingURL string `env:"TICKETING_URL" envDefault:"http://ticketing-api.ticketing.svc.cluster.local:4009"`

	// Auth service for the request_integration agent tool (in-cluster DNS, not the public
	// ingress -- this is a plain S2S call, not JWKS/token validation).
	AuthAPIURL string `env:"AUTH_API_URL" envDefault:"http://auth-api.auth.svc.cluster.local:4000"`

	// Notifications service for the widget's support routing: the email and WhatsApp notice to a
	// business's team when its plan has no ticketing (internal/support).
	NotificationsURL string `env:"NOTIFICATIONS_URL" envDefault:"http://notifications-api.notifications.svc.cluster.local:4000"`

	// erp-api owns recruitment: before answering someone who asks for an attachment or a job, Vera
	// reads the business's open careers postings (public GET /api/v1/careers/{slug}/postings).
	// Empty turns the check off, and the answer says it cannot see an intake.
	ERPAPIURL string `env:"ERP_API_URL" envDefault:"http://erp-api.erp.svc.cluster.local:80"`
}

func Load() (*Config, error) {
	cfg := &Config{}
	if err := env.Parse(cfg); err != nil {
		return nil, fmt.Errorf("parse env: %w", err)
	}
	if cfg.Database.URL == "" {
		return nil, fmt.Errorf("POSTGRES_URL is required")
	}
	if cfg.AI.GroqAPIKey == "" {
		cfg.AI.GroqAPIKey = os.Getenv("GROQ_API_KEY")
	}
	// subscriptions-api takes the shared INTERNAL_SERVICE_KEY on its s2s credit routes, as
	// ticketing-api does. MF_SECURITY_SUBSCRIPTIONS_API_KEY was never set in the cluster, so the
	// credit spender was off: no chat, Ask or Studio turn was charged or counted for any tenant
	// (found 28 November 2026). The dedicated key still wins when set.
	if cfg.Security.SubscriptionsKey == "" {
		cfg.Security.SubscriptionsKey = cfg.App.InternalServiceKey
	}
	return cfg, nil
}
