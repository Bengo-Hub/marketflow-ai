package rag

import (
	"context"
	"database/sql"

	"github.com/bengobox/marketflow-ai/internal/agent"
	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/careers"
	"github.com/bengobox/marketflow-ai/internal/compliance"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/salesplay"
	"github.com/bengobox/marketflow-ai/internal/sessions"
	"github.com/bengobox/marketflow-ai/internal/tasks"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// SearchResult represents a vector similarity search result from pgvector.
type SearchResult struct {
	EntryID    uuid.UUID
	ChunkText  string
	Similarity float64
	Category   string
	Title      string
	// ChunkIndex is the chunk's place in its entry; 0 is the opening chunk.
	ChunkIndex int
	// HelpURL is the help article the entry was made from (metadata.help_url), "" for none.
	// Answers built on it end with a link to it (8 December 2026).
	HelpURL string
	// Content is the whole entry when it is short enough to answer with as is
	// (FAQ-sized), else empty.
	Content string
}

// Pipeline orchestrates the full RAG flow: embed, search, prompt, LLM, filter.
//
// Every generative call goes through the model router (internal/llm) by class,
// so provider fallback, circuit breaking and usage metering live in one place
// instead of a ladder copied per code path.
type Pipeline struct {
	db             *sql.DB
	redis          *redis.Client
	llm            *llm.Router
	ollamaClient   *ai.Client // embeddings only (native Ollama API)
	router         *ai.Router
	filter         *compliance.Filter
	sessionService *sessions.Service
	taskExecutor   *tasks.Executor
	agentLoop      *agent.Loop
	agentEnabled   bool
	embeddingModel string
	embeddingDim   int
	redisNamespace string
	facts          func(ctx context.Context, tenantID uuid.UUID) string
	voice          func(ctx context.Context, tenantID uuid.UUID) Voice
	intake         func(ctx context.Context, tenantSlug, kind string) careers.Intake
	card           func(ctx context.Context, tenantID uuid.UUID) BusinessCard
	cache          *cacheLayer
	kbRevs         *kbRevisions // the tenant's knowledge revision, part of every cache key
	logger         *zap.Logger
}

// Config holds pipeline configuration.
type Config struct {
	DB             *sql.DB
	Redis          *redis.Client
	LLM            *llm.Router
	OllamaClient   *ai.Client // embeddings (native Ollama /api/embeddings)
	Router         *ai.Router
	SessionService *sessions.Service
	TaskExecutor   *tasks.Executor
	Agent          *agent.Loop
	AgentEnabled   bool
	EmbeddingModel string
	EmbeddingDim   int
	RedisNamespace string
	Logger         *zap.Logger
	// Facts returns what Vera may state as true about the business (facts.go); nil gives none,
	// and the no-guessing rule still applies.
	Facts func(ctx context.Context, tenantID uuid.UUID) string
	// Voice is how Vera talks to the business's visitors (voice.go); nil gives DefaultVoice.
	Voice func(ctx context.Context, tenantID uuid.UUID) Voice
	// Intake is what an applicant may apply for, from erp-api (applicant.go); kind is
	// ai.ApplicantAttachment or ai.ApplicantJob. nil gives careers.Unknown.
	Intake func(ctx context.Context, tenantSlug, kind string) careers.Intake
	// Card is the business's name and the ways to reach it, for the replies its visitors get
	// (visitor.go); nil leaves both out.
	Card func(ctx context.Context, tenantID uuid.UUID) BusinessCard
}

// ChatInput represents a user chat message.
type ChatInput struct {
	TenantID     uuid.UUID
	TenantSlug   string // original slug from X-Tenant-ID (may differ from UUID)
	SessionID    uuid.UUID
	Question     string
	History      []ai.Message // previous messages in this session
	BusinessType string       // "flp" | "codevertex" | "cafe" | "generic"
	PublicMode   bool         // true for /public/chat — prefer cache/KB, avoid agent loops
	// OwnerReview asks for review notes on a public answer whose caller is the business, not the
	// visitor (the WhatsApp lead reply goes back to marketflow-api's worker). Never set it on a
	// route a visitor reads.
	OwnerReview bool
	// Continuing marks a conversation the business opened (a lead follow-up on WhatsApp): even
	// the first reply must not introduce Vera again.
	Continuing bool
	// Sales makes the answer a campaign-aware sales reply (sales.go); set by the lead-reply route.
	Sales *SalesContext
	// Owner is the verified account owner's own summary from the tenant's product (ownerverify,
	// plan A5/C3). A reply with it is for this owner only: never read from or written to a cache.
	Owner string
	// formTurn is set by the pipeline when the reply comes with a prefilled form: such a reply
	// is written for this visitor's details, so it is neither read from nor written to the caches.
	formTurn bool
	// applicant is the kind of applicant the visitor is (ai.ApplicantAttachment or
	// ai.ApplicantJob), set with the applicant intent; its answer depends on today's intake, so
	// it skips the caches.
	applicant string
	// noJokes is set for a sign-off when the business turned Vera's humour off: the canned
	// sign-off lines then leave out the playful ones (closingReply).
	noJokes bool
	// card is the business the visitor is talking to, read once a turn (withCard).
	card   BusinessCard
	carded bool
	// toolRun marks the prompt of a run that has tools, which may book a time for the visitor.
	toolRun bool
	// NoForm says that the visitor closed or sent the form under a reply: none is offered again.
	NoForm bool
	// What this question is about and what was looked up for it (settleTopic, closing.go).
	topic string
	place *salesplay.Place
	items []salesplay.Item
}

// ChatResult contains the AI response and metadata.
type ChatResult struct {
	Response    string  `json:"response"`
	RawResponse string  `json:"-"` // pre-compliance-filter; used for session history only
	Intent      string  `json:"intent"`
	Confidence  float64 `json:"confidence"`
	Sources     int     `json:"sources"`
	Cached      bool    `json:"cached"`
	Model       string  `json:"model"`
	// ReviewNotes are the marketing laws the answer uses without a fact behind it (urgency,
	// scarcity, a "was" price). Advice for a signed-in person only, never set for a public visitor;
	// the answer is sent as it is.
	ReviewNotes []string `json:"review_notes,omitempty"`
	// Next is what opens under the reply in the chat window: a form, a video, a call (closing.go).
	Next *Next `json:"next,omitempty"`
	// confirm is the form for an answer that promises to confirm something (NextFor).
	confirm *Next
}

// NewPipeline creates a new RAG pipeline.
func NewPipeline(cfg Config) *Pipeline {
	p := &Pipeline{
		db:             cfg.DB,
		redis:          cfg.Redis,
		llm:            cfg.LLM,
		ollamaClient:   cfg.OllamaClient,
		router:         cfg.Router,
		filter:         compliance.NewFilter(),
		sessionService: cfg.SessionService,
		taskExecutor:   cfg.TaskExecutor,
		agentLoop:      cfg.Agent,
		agentEnabled:   cfg.AgentEnabled,
		embeddingModel: cfg.EmbeddingModel,
		embeddingDim:   cfg.EmbeddingDim,
		redisNamespace: cfg.RedisNamespace,
		facts:          cfg.Facts,
		voice:          cfg.Voice,
		intake:         cfg.Intake,
		card:           cfg.Card,
		logger:         cfg.Logger.Named("rag"),
	}
	p.cache = newCacheLayer(cfg.Redis, cfg.RedisNamespace, p.logger)
	p.kbRevs = newKBRevisions(cfg.DB, p.logger)
	return p
}
