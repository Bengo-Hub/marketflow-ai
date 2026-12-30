package rag

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/kbaudience"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// cachedEmbed returns the question embedding, preferring the L4 cache
// and falling back to a live Ollama call + cache write.
func (p *Pipeline) cachedEmbed(ctx context.Context, question string) []float32 {
	if emb, ok := p.cache.getEmbedding(ctx, question); ok {
		return emb
	}
	if p.ollamaClient == nil {
		return nil
	}
	emb, err := p.ollamaClient.Embed(ctx, p.embeddingModel, question)
	if err != nil {
		p.logger.Warn("embedding failed", zap.Error(err))
		return nil
	}
	p.cache.setEmbedding(ctx, question, emb)
	return emb
}

// cachedKBSearch returns pgvector results, preferring the L5 cache. A public request (a visitor on
// /p, /f, the widget or a lead reply) never sees the internal entries (kbaudience.InternalSources),
// and its results are cached apart from the owner's.
func (p *Pipeline) cachedKBSearch(ctx context.Context, input ChatInput, emb []float32, topK int) ([]SearchResult, error) {
	aud := p.cacheAudience(ctx, input)
	if results, ok := p.cache.getKBResults(ctx, input.TenantID, aud, emb); ok {
		return results, nil
	}
	results, err := p.searchPgVector(ctx, input.TenantID, emb, topK, input.PublicMode)
	if err != nil {
		return nil, err
	}
	p.cache.setKBResults(ctx, input.TenantID, aud, emb, results)
	return results, nil
}

// kbSearchSQL is the similarity search over tenant and platform rows; public drops the internal
// entries.
func kbSearchSQL(public bool) string {
	// Include tenant-private KB rows AND platform-shared KB rows (scope='platform').
	// The FLP platform sets (catalogue, FAQ, business, compliance) reach FLP tenants only.
	// Tenant rows remain isolated.
	// The entry's own text comes back only when it is short enough to be a direct
	// answer (see kbanswer.go), so long documents never ride along.
	// The search is exact over the rows this tenant may read. The table's former ivfflat index
	// (lists 100, probes 1) scanned one list before the tenant filter, so a question often got 0 to
	// 2 rows of 5 and an entry ranked first by exact distance was missed (24 December 2026: the
	// part-time entry, 0.78, behind nothing). marketflow-api drops that index at startup. The materialised set is one tenant's rows plus the platform's,
	// a few thousand at most, about 3 ms.
	return `
		WITH near AS MATERIALIZED (
			SELECT e.entry_id, e.chunk_text, e.category, e.title, e.chunk_index,
			       CASE WHEN length(kb.content) <= $4 THEN kb.content ELSE '' END AS content,
			       e.embedding <=> $1::vector AS distance,
			       COALESCE(kb.metadata->>'help_url', '') AS help_url
			FROM knowledge_base_embeddings e
			JOIN knowledge_base_entries kb ON kb.id = e.entry_id
			WHERE (kb.scope = 'platform' OR kb.tenant_id = $2)
			  AND ` + kbaudience.Clause("kb", "$2") + `
			  AND ` + kbaudience.PublicClause("kb", "$2", public) + `
		)
		SELECT entry_id, chunk_text, category, title, chunk_index, content, 1 - distance AS similarity, help_url
		FROM near
		ORDER BY distance
		LIMIT $3`
}

// searchPgVector queries the knowledge_base_embeddings for similar chunks.
func (p *Pipeline) searchPgVector(ctx context.Context, tenantID uuid.UUID, queryEmbedding []float32, topK int, public bool) ([]SearchResult, error) {
	parts := make([]string, len(queryEmbedding))
	for i, v := range queryEmbedding {
		parts[i] = fmt.Sprintf("%f", v)
	}
	vectorStr := "[" + strings.Join(parts, ",") + "]"

	rows, err := p.db.QueryContext(ctx, kbSearchSQL(public), vectorStr, tenantID, topK, maxDirectAnswerLen)
	if err != nil {
		return nil, fmt.Errorf("pgvector search: %w", err)
	}
	defer rows.Close()

	var results []SearchResult
	for rows.Next() {
		var r SearchResult
		if err := rows.Scan(&r.EntryID, &r.ChunkText, &r.Category, &r.Title, &r.ChunkIndex, &r.Content, &r.Similarity, &r.HelpURL); err != nil {
			continue
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

// applyFilter runs the compliance filter for the business and returns the filtered response.
// Blocked responses are replaced with a safe fallback message. A visitor reads Forever's required
// notes once in a conversation; a signed-in person may copy any one reply into a post, so each of
// those keeps its own.
func (p *Pipeline) applyFilter(raw string, input ChatInput) string {
	var earlier []string
	if visitorFacing(input) {
		for _, m := range input.History {
			if m.Role == "assistant" {
				earlier = append(earlier, m.Content)
			}
		}
	}
	filtered, blocked, reason := p.filter.CheckChat(raw, input.BusinessType, earlier)
	if blocked {
		p.logger.Warn("response blocked by compliance filter", zap.String("reason", reason))
		return FallbackReply(input.BusinessType)
	}
	return filtered
}

// HistoryText is the assistant text to store in a conversation: the checked answer before the
// compliance filter (so later turns do not repeat disclaimers), unless the answer was replaced by
// the fallback, in which case the fallback is stored and the blocked draft never returns as context.
func HistoryText(result *ChatResult) string {
	if result == nil {
		return ""
	}
	if result.RawResponse == "" || IsFallback(result.Response) {
		return result.Response
	}
	return result.RawResponse
}

// IsFallback reports whether a reply is one of the fallback replies (the answer was blocked or
// needed facts the assistant did not have).
func IsFallback(reply string) bool {
	for _, bt := range []string{"flp", "codevertex", "cafe", ""} {
		if reply == FallbackReply(bt) {
			return true
		}
	}
	return false
}

// FallbackReply is the safe answer when a reply cannot be sent: it points to the business itself.
func FallbackReply(businessType string) string {
	switch businessType {
	case "flp":
		return "That's one I'd rather not guess on. Leave your phone number here, or message us on WhatsApp, and a person will answer you."
	case "codevertex":
		return "I appreciate your question! For the most accurate information about Codevertex Africa Limited services, please visit codevertexafrica.com or contact our team at info@codevertexafrica.com."
	case "cafe":
		return "I appreciate your question! For the most accurate information, please contact the cafe directly or visit us in person."
	default:
		return "I appreciate your question! Please contact the business directly for the most accurate and up-to-date information."
	}
}

// filterAndCache writes the checked (pre-compliance-filter) response to the L1 and L2 caches of
// the request's audience, so future hits get the filter for their own businessType, and returns
// the compliance-filtered response. Nothing is cached when the request has history or is a form
// turn (session-specific), or when cacheable is false: an agent answer that read tools or outside
// text is never reused for someone else.
func (p *Pipeline) filterAndCache(ctx context.Context, input ChatInput, raw string, emb []float32, cacheable bool) string {
	// An applicant's answer depends on today's intake, so it is never reused.
	if cacheable && len(input.History) == 0 && !input.formTurn && input.Sales == nil && input.Owner == "" && input.applicant == "" && !personal(input) {
		aud := p.cacheAudience(ctx, input)
		p.cache.setExact(ctx, input.TenantID, aud, input.Question, raw)
		p.cache.setSemantic(ctx, input.TenantID, aud, input.Question, emb, raw)
	}
	// A closing line Vera already said in this conversation is dropped, and so is a goodbye wish
	// after a bare "ok" (voice.go).
	out := dropRepeated(raw, input.History)
	if isAck(input.Question) && visitorFacing(input) {
		out = dropWish(out)
	}
	return p.applyFilter(out, input)
}
