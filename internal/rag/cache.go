package rag

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// cacheLayer is the multi-tier Redis cache that sits in front of every
// expensive operation (classification, embedding, KB search, response).
//
// Key hierarchy:
//   {ns}:chat:exact:{hash16}      → response (24h)       ← L1 exact match
//   {ns}:chat:sem:{tenant}:{hash16} → response (48h)     ← L2 semantic (embedding-based)
//   {ns}:cls:{hash16}             → ClassificationJSON (7d) ← L3 classification
//   {ns}:emb:{hash16}             → []float32 JSON (24h) ← L4 question embedding
//   {ns}:kb:{tenant}:{hash16}     → []SearchResult JSON (1h) ← L5 KB results
type cacheLayer struct {
	redis     *redis.Client
	namespace string
	logger    *zap.Logger
}

func newCacheLayer(r *redis.Client, ns string, logger *zap.Logger) *cacheLayer {
	return &cacheLayer{redis: r, namespace: ns, logger: logger.Named("cache")}
}

// ── L1: exact response cache ────────────────────────────────────────────

// answerCacheVersion is part of every cached answer's key. Raise it when answers change in a way
// old ones must not be served: v2 (2026-11-09) added business facts and the no-guessing rule, after
// a cached answer invented a cafe's location; v3 (2026-11-16) split answers by audience and added
// the price and commitment checks; v4 (2026-12-22) Vera's voice (no stock sign-offs, no call to
// action on every reply, the applicant rules), after cached first answers kept the old tone; v5
// (2026-12-22) after an agent run that hit its token cap had its canned "let me summarise" line
// cached as the answer to a visitor's question; v6 (2026-12-23) after public runs that called a
// private tool were refused and cached "I don't have the current course list"; v7 (2026-12-23)
// after "the courses are full-time", read into a knowledge base that never says so, was cached;
// v8 (2026-12-24) after the agent, never given the knowledge found for the visitor's own words,
// answered "no part-time options" while an entry had the answer; v9 (2026-12-24) after the
// knowledge search went exact, since the ivfflat index had returned 0 to 2 of 5 rows and those
// short results and the answers made from them were cached; v10 (2026-12-30) after visitors of
// other businesses were answered from Codevertex's own product texts, and Forever visitors got a
// company product list instead of the distributor's own; v11 (2026-12-31) after answers that said
// "I don't have that detail" about a delivery or a price, and named product codes (closing.go);
// v12 (2026-12-31) after "how does the business work" opened with how few earn a bonus and answers
// wrote out the text of the form under them; v13 (2027-01-01) after a table was promised as booked;
// v14 (2027-01-01) after "yes, we have it" about a product the shop does not list.
// Old keys expire on their own TTL.
const answerCacheVersion = "v14"

// Audiences. A public visitor never receives an answer written for a signed-in person (which may
// carry CRM or business data), and the other way round (Sprint 26, owner decision G8).
const (
	audiencePublic  = "pub"
	audiencePrivate = "prv"
)

func audienceOf(input ChatInput) string {
	if input.PublicMode {
		return audiencePublic
	}
	return audiencePrivate
}

func (c *cacheLayer) exactKey(tenantID uuid.UUID, audience, question string) string {
	h := sha256.Sum256([]byte(tenantID.String() + ":" + audience + ":" + normalizeQ(question)))
	return c.namespace + ":chat:" + answerCacheVersion + ":exact:" + hex.EncodeToString(h[:16])
}

func (c *cacheLayer) getExact(ctx context.Context, tenantID uuid.UUID, audience, q string) (string, bool) {
	v, err := c.redis.Get(ctx, c.exactKey(tenantID, audience, q)).Result()
	if err != nil || v == "" {
		return "", false
	}
	return v, true
}

func (c *cacheLayer) setExact(ctx context.Context, tenantID uuid.UUID, audience, q, response string) {
	_ = c.redis.Set(ctx, c.exactKey(tenantID, audience, q), response, 24*time.Hour).Err()
}

// ── L2: semantic response cache (embedding-based, threshold 0.92) ───────

type semCacheEntry struct {
	Response  string    `json:"r"`
	Embedding []float32 `json:"e"`
}

func (c *cacheLayer) semPrefix(tenantID uuid.UUID, audience string) string {
	return c.namespace + ":chat:" + answerCacheVersion + ":sem:" + tenantID.String() + ":" + audience + ":"
}

// semIndexKey is a sorted set of the tenant's recent semantic entries for one audience (score =
// time written). Reading it costs one ZREVRANGE plus one MGET whatever the size of Redis, where the
// old SCAN walked the whole keyspace on every question.
func (c *cacheLayer) semIndexKey(tenantID uuid.UUID, audience string) string {
	return c.semPrefix(tenantID, audience) + "idx"
}

const (
	semCandidates = 50  // entries compared per question
	semIndexCap   = 200 // entries kept in the index
	semTTL        = 48 * time.Hour
)

func (c *cacheLayer) getSemantic(ctx context.Context, tenantID uuid.UUID, audience string, embedding []float32) (string, bool) {
	if len(embedding) == 0 {
		return "", false
	}
	keys, err := c.redis.ZRevRange(ctx, c.semIndexKey(tenantID, audience), 0, semCandidates-1).Result()
	if err != nil || len(keys) == 0 {
		return "", false
	}
	vals, err := c.redis.MGet(ctx, keys...).Result()
	if err != nil {
		return "", false
	}
	best, bestSim := "", 0.0
	for i, v := range vals {
		raw, ok := v.(string)
		if !ok || raw == "" {
			continue
		}
		var entry semCacheEntry
		if json.Unmarshal([]byte(raw), &entry) != nil || len(entry.Embedding) == 0 {
			continue
		}
		if sim := cosineSim(embedding, entry.Embedding); sim >= 0.92 && sim > bestSim {
			best, bestSim = entry.Response, sim
			c.logger.Debug("semantic cache hit", zap.Float64("sim", sim), zap.String("key", keys[i]))
		}
	}
	return best, best != ""
}

func (c *cacheLayer) setSemantic(ctx context.Context, tenantID uuid.UUID, audience, q string, embedding []float32, response string) {
	if len(embedding) == 0 {
		return
	}
	h := sha256.Sum256([]byte(tenantID.String() + ":" + audience + ":" + normalizeQ(q)))
	key := c.semPrefix(tenantID, audience) + hex.EncodeToString(h[:16])
	entry := semCacheEntry{Response: response, Embedding: embedding}
	data, _ := json.Marshal(entry)
	idx := c.semIndexKey(tenantID, audience)
	pipe := c.redis.TxPipeline()
	pipe.Set(ctx, key, string(data), semTTL)
	pipe.ZAdd(ctx, idx, redis.Z{Score: float64(time.Now().Unix()), Member: key})
	pipe.ZRemRangeByRank(ctx, idx, 0, -semIndexCap-1)
	pipe.Expire(ctx, idx, semTTL)
	_, _ = pipe.Exec(ctx)
}

// ── L3: classification cache ────────────────────────────────────────────

func (c *cacheLayer) clsKey(q string) string {
	h := sha256.Sum256([]byte(normalizeQ(q)))
	return c.namespace + ":cls:" + hex.EncodeToString(h[:16])
}

type clsCache struct {
	Intent        string  `json:"i"`
	Confidence    float64 `json:"c"`
	NeedsLiveInfo bool    `json:"n"`
}

func (c *cacheLayer) getClassification(ctx context.Context, q string) (clsCache, bool) {
	raw, err := c.redis.Get(ctx, c.clsKey(q)).Result()
	if err != nil || raw == "" {
		return clsCache{}, false
	}
	var cc clsCache
	if json.Unmarshal([]byte(raw), &cc) != nil {
		return clsCache{}, false
	}
	return cc, true
}

func (c *cacheLayer) setClassification(ctx context.Context, q string, cc clsCache) {
	data, _ := json.Marshal(cc)
	_ = c.redis.Set(ctx, c.clsKey(q), string(data), 7*24*time.Hour).Err()
}

// ── L4: embedding cache ─────────────────────────────────────────────────

func (c *cacheLayer) embKey(q string) string {
	h := sha256.Sum256([]byte(normalizeQ(q)))
	return c.namespace + ":emb:" + hex.EncodeToString(h[:16])
}

func (c *cacheLayer) getEmbedding(ctx context.Context, q string) ([]float32, bool) {
	raw, err := c.redis.Get(ctx, c.embKey(q)).Result()
	if err != nil || raw == "" {
		return nil, false
	}
	var emb []float32
	if json.Unmarshal([]byte(raw), &emb) != nil {
		return nil, false
	}
	return emb, true
}

func (c *cacheLayer) setEmbedding(ctx context.Context, q string, emb []float32) {
	data, _ := json.Marshal(emb)
	_ = c.redis.Set(ctx, c.embKey(q), string(data), 24*time.Hour).Err()
}

// ── L5: KB search result cache ──────────────────────────────────────────

// kbKey keeps the audiences apart: a public search leaves the internal entries out
// (kbaudience.PublicClause), so it must never read an owner's cached results. The audience
// segment also retires the older keys that had none, and answerCacheVersion retires results a
// changed search would not return (v9: the short results of the ivfflat search).
func (c *cacheLayer) kbKey(tenantID uuid.UUID, audience, embHash string) string {
	return c.namespace + ":kb:" + answerCacheVersion + ":" + audience + ":" + tenantID.String() + ":" + embHash
}

func (c *cacheLayer) getKBResults(ctx context.Context, tenantID uuid.UUID, audience string, emb []float32) ([]SearchResult, bool) {
	h := sha256.Sum256([]byte(fmt.Sprintf("%v", emb[:min(8, len(emb))])))
	key := c.kbKey(tenantID, audience, hex.EncodeToString(h[:8]))
	raw, err := c.redis.Get(ctx, key).Result()
	if err != nil || raw == "" {
		return nil, false
	}
	var results []SearchResult
	if json.Unmarshal([]byte(raw), &results) != nil {
		return nil, false
	}
	return results, true
}

func (c *cacheLayer) setKBResults(ctx context.Context, tenantID uuid.UUID, audience string, emb []float32, results []SearchResult) {
	h := sha256.Sum256([]byte(fmt.Sprintf("%v", emb[:min(8, len(emb))])))
	key := c.kbKey(tenantID, audience, hex.EncodeToString(h[:8]))
	data, _ := json.Marshal(results)
	_ = c.redis.Set(ctx, key, string(data), 1*time.Hour).Err()
}

// ── helpers ─────────────────────────────────────────────────────────────

func normalizeQ(q string) string {
	return strings.ToLower(strings.TrimSpace(q))
}

func cosineSim(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		normA += float64(a[i]) * float64(a[i])
		normB += float64(b[i]) * float64(b[i])
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (sqrt(normA) * sqrt(normB))
}

func sqrt(x float64) float64 {
	if x <= 0 {
		return 0
	}
	z := x
	for i := 0; i < 20; i++ {
		z = (z + x/z) / 2
	}
	return z
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
