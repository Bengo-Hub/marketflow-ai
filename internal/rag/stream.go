package rag

import (
	"context"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/guardrail"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"go.uber.org/zap"
)

// ChatStream processes a user question and returns a streaming channel. It takes
// the same cheap paths as Chat before any model: guards, templates, the answer
// caches and a knowledge-base entry that already answers the question. The
// public widget streams from the light class (free models first). When every
// model fails, or one ends without text, the closest knowledge-base entry (or
// the contact options) answers, so the visitor never gets an empty reply.
func (p *Pipeline) ChatStream(ctx context.Context, input ChatInput) (<-chan ai.StreamDelta, *ChatResult, error) {
	ch, meta, err := p.chatStream(ctx, &input)
	return ch, withNext(meta, input), err
}

// chatStream answers; what it settles about the question stays in in for withNext.
func (p *Pipeline) chatStream(ctx context.Context, in *ChatInput) (<-chan ai.StreamDelta, *ChatResult, error) {
	input := *in
	defer func() { *in = input }()
	// Jailbreak guard — same as Chat()
	if s := guardrail.Check(input.Question); s.Blocked {
		p.logger.Info("input guard blocked a message (stream)", zap.String("tenant", input.TenantSlug), zap.String("kind", s.Kind))
		return staticStream(s.Reply), &ChatResult{Intent: "blocked", Confidence: 1.0, Model: "guard"}, nil
	}
	if input.BusinessType == "" {
		input.BusinessType = detectNiche(input.Question)
	}
	// Scope guard, keyboard mash and template intents are answered by Chat without a model.
	if scopeGuard(input.BusinessType, input.Question) || unclear(input) {
		result, err := p.Chat(ctx, input)
		if err != nil {
			return nil, nil, err
		}
		return staticStream(result.Response), result, nil
	}
	input = p.withCard(ctx, input) // visitor.go
	if asksWho(input) && input.card.Name != "" {
		settleTopic(&input, "") // "who are you" opens the call button too
		return staticStream(whoReply(input)), &ChatResult{Intent: IntentWho, Confidence: 1.0, Model: "template"}, nil
	}

	intent, confidence, _ := p.classify(ctx, input)
	intent = settleApplicant(&input, intent, heuristicHit(input.Question))
	if p.offTopicCovered(ctx, input, intent) {
		intent = ai.IntentSupportRequest // see Chat: covered by the knowledge base, so answered
	}
	settleTopic(&input, intent) // closing.go
	if _, ok := templateReply(input, intent); ok {
		result, err := p.Chat(ctx, input)
		if err != nil {
			return nil, nil, err
		}
		return staticStream(result.Response), result, nil
	}

	// As in Chat: a call is about this visitor's own time, and a number in the message is theirs.
	input.formTurn = intent == ai.IntentBookCall || IntegrationForm(input.BusinessType, intent, input.Question) != nil
	skipCache := len(input.History) > 0 || input.formTurn || input.Sales != nil || input.Owner != "" || input.applicant != "" || personal(input) || ownFacts(input)
	if !skipCache {
		if resp, ok := p.cache.getExact(ctx, input.TenantID, p.cacheAudience(ctx, input), input.Question); ok {
			return staticStream(p.applyFilter(resp, input)),
				&ChatResult{Intent: "cached", Cached: true, Model: "cache"}, nil
		}
	}

	embedding := p.cachedEmbed(ctx, input.Question)
	if !skipCache && embedding != nil {
		if resp, ok := p.cache.getSemantic(ctx, input.TenantID, p.cacheAudience(ctx, input), embedding); ok {
			return staticStream(p.applyFilter(resp, input)),
				&ChatResult{Intent: string(intent), Confidence: confidence, Cached: true, Model: "semantic_cache"}, nil
		}
	}

	var contextChunks []SearchResult
	if embedding != nil {
		var err error
		if contextChunks, err = p.cachedKBSearch(ctx, input, embedding, 5); err != nil {
			p.logger.Warn("KB search failed (stream)", zap.Error(err))
		}
	}
	// The ratings can switch the direct route off for a question kind (retrieval_stats.go).
	if !input.formTurn && input.Owner == "" && input.applicant == "" && !modelOnly(input) && p.routeTrusted(ctx, input.TenantID, string(intent), RouteKBDirect) {
		if answer, ok := p.kbDirect(ctx, input, embedding, contextChunks); ok {
			return staticStream(p.applyFilter(answer, input)),
				&ChatResult{Intent: string(intent), Confidence: confidence, Sources: 1, Model: ModelKnowledgeBase}, nil
		}
	}

	systemPrompt := p.answerPrompt(ctx, input, intent, contextChunks) + ownerBrief(input.Owner) +
		handoffRule(input) + closing(input) + p.applicantRule(ctx, input) + p.voiceRule(ctx, input)
	messages := ai.Conversation(systemPrompt, input.History, ai.DefaultReplayMessages, input.Question)

	// The router opens the stream on the first healthy target of the class. No
	// per-target timeout: the stream outlives this call.
	rawCh, call, err := p.llm.Stream(ctx, answerClass(input), ai.ChatRequest{
		Messages: messages, Temperature: 0.7, MaxTokens: 2048, CacheSystem: true,
	})
	if err != nil {
		p.logger.Warn("all models failed (stream); answering from the knowledge base", zap.Error(err))
		return staticStream(p.applyFilter(kbFallback(input, contextChunks), input)),
			&ChatResult{Intent: string(intent), Confidence: confidence, Sources: len(contextChunks), Model: ModelKBFallback}, nil
	}

	meta := &ChatResult{
		Intent:     string(intent),
		Confidence: confidence,
		Sources:    len(contextChunks),
		Model:      call.Model,
	}

	// Detached: finalize runs when the stream ends and only writes the caches.
	cacheCtx := context.WithoutCancel(ctx)
	return guardStream(rawCh, func(text string) string {
		if strings.TrimSpace(text) == "" {
			p.logger.Warn("model stream ended without text; answering from the knowledge base", zap.String("model", call.Model))
			// Seen by the handler at Done (the channel orders it): no model answered, no credit.
			meta.Model = ModelKBFallback
			return p.applyFilter(kbFallback(input, contextChunks), input)
		}
		// Same output rules as the non-streaming path: jailbreak and schema-leak screen,
		// then the tenant's compliance filter (blocked claims, substitutions, disclaimers).
		// A blocked answer gets one rewrite with the broken rules (rewrite.go); the widget gets
		// it as a replace delta like any other filtered text.
		// The same price and commitment checks as Chat (guardrail.OutputViolations).
		checked := p.rewriteIfBlocked(cacheCtx, input, messages, guardrail.ScreenOutput(text), allowedFigures(input, systemPrompt, nil))
		// Seen by the handler at Done, like Model above: the marketing-law notes for a signed-in person.
		meta.ReviewNotes = reviewNotes(input, messages, checked)
		return p.filterAndCache(cacheCtx, input, guardrail.SafeMarkdown(checked, nil), embedding, true)
	}), meta, nil
}

// answerClass is the model class for a chat answer: the light class for the
// public widget, standard for signed-in users.
func answerClass(input ChatInput) llm.Class {
	if input.PublicMode {
		return llm.Nano
	}
	return llm.Standard
}

// guardStream wraps an upstream delta channel so that finalize (output screen plus
// compliance filter) is applied to the fully-accumulated response. Tokens are forwarded in
// real-time; if the finalized text differs (a blocked claim, a substituted word, an added
// disclaimer, a jailbreak), a replace delta is injected before the Done sentinel so the
// widget overwrites the bubble with the compliant text.
func guardStream(upstream <-chan ai.StreamDelta, finalize func(string) string) <-chan ai.StreamDelta {
	out := make(chan ai.StreamDelta, 32)
	go func() {
		defer close(out)
		var buf strings.Builder
		for delta := range upstream {
			if delta.Done {
				if final := finalize(buf.String()); final != buf.String() {
					out <- ai.StreamDelta{Type: "replace", Content: final}
				}
				out <- ai.StreamDelta{Done: true}
				return
			}
			if delta.Content != "" {
				buf.WriteString(delta.Content)
				out <- delta
			}
		}
		// Upstream closed without Done: still finalize, so an abrupt provider close cannot
		// skip the compliance filter, then forward a Done so the handler terminates.
		if final := finalize(buf.String()); final != buf.String() {
			out <- ai.StreamDelta{Type: "replace", Content: final}
		}
		out <- ai.StreamDelta{Done: true}
	}()
	return out
}
