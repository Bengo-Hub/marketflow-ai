package rag

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bengobox/marketflow-ai/internal/agent"
	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/guardrail"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"go.uber.org/zap"
)

// Chat processes a user question through the optimized multi-layer RAG pipeline.
//
// Source priority (fastest → richest):
//  1. L1 exact cache (5ms) — SHA256(tenant:question) → response
//  2. Heuristic classifier (0ms) — keyword rules skip Groq for obvious intents
//  3. L3 classification cache (5ms) — saved LLM classifications reused for 7d
//  4. L4 embedding cache (5ms) — reuse cached question vectors
//  5. L2 semantic cache (10ms) — cosine(cached_emb, new_emb) > 0.92 → reuse answer
//  6. L5 KB result cache (5ms) — cached pgvector search results
//  7. KB-only single-shot LLM (800ms) — when KB top-sim > 0.55, skip agent
//  8. Agentic loop (2-4s) — only when KB is insufficient AND needs_live_info
//  9. Web search — last resort, inside the agent loop
func (p *Pipeline) Chat(ctx context.Context, input ChatInput) (*ChatResult, error) {
	res, err := p.chat(ctx, &input)
	return withNext(spoken(res, input), input), err
}

// chat answers; what it settles about the question stays in in for withNext.
func (p *Pipeline) chat(ctx context.Context, in *ChatInput) (*ChatResult, error) {
	input := *in
	defer func() { *in = input }()
	started := time.Now()

	// ── Jailbreak / prompt-injection guard ───────────────────────────────
	if s := guardrail.Check(input.Question); s.Blocked {
		p.logger.Info("input guard blocked a message", zap.String("tenant", input.TenantSlug), zap.String("kind", s.Kind))
		return &ChatResult{Response: s.Reply, Intent: "blocked", Confidence: 1.0, Model: "guard"}, nil
	}

	// ── Niche auto-detection ──────────────────────────────────────────────
	// If the client did not send business_type (public widget on old pages,
	// direct API calls, or the codevertex-website ChatBot), detect it from
	// the question keywords so FLP queries are never routed to the Codevertex
	// persona and vice versa.
	if input.BusinessType == "" {
		input.BusinessType = detectNiche(input.Question)
	}

	// ── Scope guard — pre-classification niche enforcement ───────────────
	// Runs BEFORE any cache lookup or LLM call. Blocks questions that are
	// clearly outside the widget's business scope (e.g. Python code on an
	// FLP health site) without wasting tokens on classification or generation.
	if scopeGuard(input.BusinessType, input.Question) {
		msg := outOfScopeMessage(input)
		return &ChatResult{
			Response: msg, Intent: string(ai.IntentOffTopic),
			Confidence: 0.99, Model: "scope_guard",
		}, nil
	}
	// Keyboard mash is asked about again, without a model and without a credit (visitor.go).
	if unclear(input) {
		return &ChatResult{Response: unclearReply(input), Intent: IntentUnclear, Confidence: 1.0, Model: "template"}, nil
	}
	input = p.withCard(ctx, input)
	settleTopic(&input, "") // from the words alone; again below, once the intent is known
	if asksWho(input) && input.card.Name != "" {
		return &ChatResult{Response: whoReply(input), Intent: IntentWho, Confidence: 1.0, Model: "template"}, nil
	}

	// ── L1: exact cache ──────────────────────────────────────────────────
	// Skip caches when conversation history exists — the response must be
	// generated in the context of the ongoing conversation, not recycled from
	// a previous standalone session.
	// A message that already asks for an integration skips the caches before classifying;
	// the integration intent found by the classifier is checked again below.
	input.formTurn = IntegrationForm(input.BusinessType, "", input.Question) != nil
	// A sales reply is written for this lead and campaign: never read from or written to a cache.
	// An applicant's answer depends on today's intake (applicant.go), and one to a message with the
	// visitor's own number may carry their name (visitor.go).
	skipCache := len(input.History) > 0 || input.formTurn || input.Sales != nil || input.Owner != "" ||
		ai.ApplicantKind(input.Question) != "" || personal(input) || ownFacts(input)
	if !skipCache {
		if resp, ok := p.cache.getExact(ctx, input.TenantID, p.cacheAudience(ctx, input), input.Question); ok {
			p.logger.Debug("L1 exact cache hit", zap.Duration("latency", time.Since(started)))
			filtered := p.applyFilter(resp, input)
			return &ChatResult{Response: filtered, RawResponse: resp, Cached: true, Intent: "cached"}, nil
		}
	}

	// ── Classify: heuristic first, then cached, then the classifier model ─
	intent, confidence, needsLiveInfo := p.classify(ctx, input)
	intent = settleApplicant(&input, intent, heuristicHit(input.Question))
	// A question the business's own knowledge covers is answered even if the model called it off topic.
	if p.offTopicCovered(ctx, input, intent) {
		intent = ai.IntentSupportRequest
	}
	settleTopic(&input, intent)
	if input.applicant != "" || ownFacts(input) {
		skipCache = true
	}
	// A call or a meeting is about this visitor's own time, so no stored answer fits it either.
	if !input.formTurn && (intent == ai.IntentBookCall || IntegrationForm(input.BusinessType, intent, input.Question) != nil) {
		input.formTurn = true
		skipCache = true
	}

	// ── Template intents (0ms, no LLM) ───────────────────────────────────
	// Greetings, sign-offs and escalations need no model; in a conversation already under way
	// they never repeat the introduction (templateReply).
	if visitorFacing(input) && isClosing(input.Question) {
		input.noJokes = p.voiceFor(ctx, input).Humour == HumourOff
	}
	if resp, ok := templateReply(input, intent); ok {
		return &ChatResult{Response: resp, Intent: string(intent), Confidence: confidence, Model: "template"}, nil
	}
	switch intent {
	case ai.IntentTaskExecute:
		// Content tasks (ad copy, posts, emails) are for signed-in people only. A public visitor
		// asking for one gets a normal answer below: the widget must not write marketing copy for
		// anyone on the business's credits (audit 2026-11-16, H-task).
		if p.taskExecutor != nil && !input.PublicMode {
			var ragCtx string
			emb := p.cachedEmbed(ctx, input.Question)
			if emb != nil {
				if chunks, err := p.cachedKBSearch(ctx, input, emb, 3); err == nil {
					for _, c := range chunks {
						ragCtx += fmt.Sprintf("[%s] %s: %s\n", c.Category, c.Title, c.ChunkText)
					}
				}
			}
			result, err := p.taskExecutor.Execute(ctx, p.llm.Client(llm.Standard), string(llm.Standard), input.Question, ragCtx, input.BusinessType)
			if err != nil {
				return nil, fmt.Errorf("task execution failed: %w", err)
			}
			// The same output rules as every chat answer, applied to each text field. The facts a
			// deadline, stock figure or earlier price may come from are the knowledge base context
			// and the signed-in owner's own request.
			p.guardTaskContent(result.Content, input.BusinessType, ragCtx+"\n"+input.Question)
			respJSON, _ := json.Marshal(result)
			// Content tasks are for signed-in people only, so the marketing-law notes the guard put
			// under "_review" also go out as review_notes, which the chat page shows.
			notes, _ := result.Content["_review"].([]string)
			return &ChatResult{Response: string(respJSON), Intent: "task_execute", Confidence: confidence, Model: result.Model, ReviewNotes: notes}, nil
		}
		if input.PublicMode {
			intent = ai.IntentProductQA
		}
	}

	// ── Embed question (cached or live) ──────────────────────────────────
	embedding := p.cachedEmbed(ctx, input.Question)

	// ── L2: semantic cache (check before KB search) ──────────────────────
	if !skipCache && embedding != nil {
		if resp, ok := p.cache.getSemantic(ctx, input.TenantID, p.cacheAudience(ctx, input), embedding); ok {
			// Semantic hit — apply per-request filter (raw responses are cached).
			p.logger.Debug("L2 semantic cache hit", zap.Duration("latency", time.Since(started)))
			filtered := p.applyFilter(resp, input)
			return &ChatResult{Response: filtered, RawResponse: resp, Cached: true, Intent: string(intent), Confidence: confidence, Model: "semantic_cache"}, nil
		}
	}

	// ── KB search (cached or live) ───────────────────────────────────────
	var contextChunks []SearchResult
	var topSim float64
	if embedding != nil {
		var err error
		contextChunks, err = p.cachedKBSearch(ctx, input, embedding, 5)
		if err != nil {
			p.logger.Warn("KB search failed", zap.Error(err))
		}
		if len(contextChunks) > 0 {
			topSim = contextChunks[0].Similarity
		}
	}

	// ── Knowledge base already answers it: no model ─────────────────────
	// Action and live-data intents still go to the agent: a stored text cannot
	// book a meeting or read today's orders.
	// The ratings can switch the direct route off for a question kind (retrieval_stats.go).
	// A sales reply needs the model with the campaign brief, never a stored knowledge base answer.
	// An applicant's answer needs today's intake, which no stored text has.
	if intent != ai.IntentTaskExecute && intent != ai.IntentDataQuery && intent != ai.IntentRecruitment && !input.formTurn &&
		input.applicant == "" && input.Sales == nil && input.Owner == "" && !modelOnly(input) && p.routeTrusted(ctx, input.TenantID, string(intent), RouteKBDirect) {
		if answer, ok := p.kbDirect(ctx, input, embedding, contextChunks); ok {
			answer = withHelpLink(answer, contextChunks) // cite the help article (C4)
			return &ChatResult{
				Response: p.applyFilter(answer, input), RawResponse: answer,
				Intent: string(intent), Confidence: confidence, Sources: 1, Model: ModelKnowledgeBase,
			}, nil
		}
	}

	// ── Source routing decision ──────────────────────────────────────────
	//
	// intentNeedsTools: intents that MUST go through the agent loop because
	// they require tool calls to produce a correct answer. The agent is also
	// forced to call at least one tool on the first iteration (ForceToolUse)
	// so the model cannot skip straight to generating ad copy / plain text.
	//
	// intentNeedsLiveData: intents where the answer requires live service
	// data that is NOT in the knowledge base (course catalog, enrollments,
	// orders, subscriptions). These always trigger the agent so
	// query_service_data can fetch real records.
	//
	// Public mode (widget on /p/{slug}): throttle the agent for general Q&A
	// to keep response times fast. Action intents (task_execute, recruitment)
	// always use the agent regardless of public mode.
	intentNeedsTools := intent == ai.IntentRecruitment ||
		intent == ai.IntentTaskExecute ||
		intent == ai.IntentBusinessOpp ||
		// The free times and the booking come from tools; a sales reply has its own brief.
		(intent == ai.IntentBookCall && input.Sales == nil)
	intentNeedsLiveData := intent == ai.IntentDataQuery ||
		intent == ai.IntentServiceInquiry ||
		intent == ai.IntentCourseInquiry

	useAgent := p.agentEnabled && p.agentLoop != nil &&
		(intent == ai.IntentProductQA || intentNeedsTools || intentNeedsLiveData) &&
		(needsLiveInfo || topSim < 0.55 || intentNeedsTools || intentNeedsLiveData)

	if input.PublicMode {
		if !intentNeedsTools && !intentNeedsLiveData {
			qLower := strings.ToLower(input.Question)
			needsToolsKW := strings.Contains(qLower, "join") ||
				strings.Contains(qLower, "sign up") ||
				strings.Contains(qLower, "link") ||
				strings.Contains(qLower, "book") ||
				strings.Contains(qLower, "meeting") ||
				strings.Contains(qLower, "schedule") ||
				strings.Contains(qLower, "call") ||
				strings.Contains(qLower, "shop") ||
				strings.Contains(qLower, "buy") ||
				strings.Contains(qLower, "price") ||
				strings.Contains(qLower, "whatsapp") ||
				strings.Contains(qLower, "recruit") ||
				strings.Contains(qLower, "demo") ||
				strings.Contains(qLower, "started")
			if !needsToolsKW {
				useAgent = useAgent && topSim < 0.3
			}
		}
	}

	if useAgent {
		withTools := input
		withTools.toolRun = true
		sys := p.agentPrompt(ctx, input, intent) + questionKnowledge(contextChunks) +
			salesBrief(input.Sales) + ownerBrief(input.Owner) + closing(withTools) + p.voiceRule(ctx, withTools)
		agentInput := agent.Input{
			TenantID:     input.TenantID,
			SystemPrompt: sys,
			History:      input.History,
			Question:     input.Question,
			// Force the model to call a tool on iter 1 so it cannot skip
			// straight to generating ad copy / plain text answers.
			ForceToolUse: intentNeedsTools || intentNeedsLiveData,
			PublicMode:   input.PublicMode,
		}
		// task_execute needs more iterations for full tool chains
		// (check_integrations → kb_search → search_images → calculate_ad_cost → create_campaign).
		if intent == ai.IntentTaskExecute {
			agentInput.MaxIters = 8
		}
		if input.PublicMode {
			agentInput.SystemPrompt += publicToolRule(p.agentLoop.ToolNames(agentInput))
		}
		ares, aerr := p.agentLoop.Run(ctx, agentInput)
		// A run that ran out of tokens or steps without an answer gets the single-shot answer
		// below, never its canned "let me summarise" line (22 December 2026, a widget visitor).
		if aerr == nil && ares != nil && ares.Answer != "" && !ares.Placeholder() {
			tools := ares.ToolResults()
			ares.Answer = guardrail.ScreenOutput(ares.Answer)
			// A blocked answer, or one with a price or commitment the business never gave, gets one
			// rewrite with the broken rules (rewrite.go) before the filter.
			answerMsgs := rewriteMessages(sys, input, tools)
			ares.Answer = p.rewriteIfBlocked(ctx, input, answerMsgs, ares.Answer,
				allowedFigures(input, sys, tools))
			ares.Answer = guardrail.SafeMarkdown(ares.Answer, tools)
			ares.Answer = withHelpLink(ares.Answer, contextChunks) // cite the help article (C4)
			// Only a public answer that read no outside text may be reused; a signed-in answer can
			// carry the business's own records (owner decision G8). A run that stopped early wrote
			// its answer from partial results, so it is never reused either.
			filtered := p.filterAndCache(ctx, input, ares.Answer, embedding, input.PublicMode && !ares.Tainted && !ares.StoppedEarly)
			p.logger.Info("agentic chat completed",
				zap.Int("iterations", ares.Iterations),
				zap.Int("tool_calls", ares.ToolCallsN),
				zap.Int("tokens", ares.TotalTokens),
				zap.Duration("latency", time.Since(started)),
			)
			return &ChatResult{
				Response: filtered, RawResponse: ares.Answer,
				Intent: string(intent), Confidence: confidence,
				Sources: len(contextChunks) + ares.ToolCallsN, Model: ares.Model,
				ReviewNotes: reviewNotes(input, answerMsgs, ares.Answer),
			}, nil
		}
		stop := ""
		if ares != nil {
			stop = ares.StopReason
		}
		p.logger.Warn("agent loop failed, falling back to single-shot", zap.String("stop_reason", stop), zap.Error(aerr))
	}

	// ── Single-shot LLM with KB context ─────────────────────────────────
	systemPrompt := p.answerPrompt(ctx, input, intent, contextChunks) + salesBrief(input.Sales) + ownerBrief(input.Owner) +
		handoffRule(input) + closing(input) + p.applicantRule(ctx, input) + p.voiceRule(ctx, input)
	messages := ai.Conversation(systemPrompt, input.History, ai.DefaultReplayMessages, input.Question)

	// Provider fallback, breakers and metering live in the model router. When
	// every model fails (or answers with nothing) the knowledge base answers.
	resp, call, err := p.llm.Complete(ctx, answerClass(input), ai.ChatRequest{
		Messages: messages, Temperature: 0.7, MaxTokens: 2048, CacheSystem: true,
	})
	if err == nil && (len(resp.Choices) == 0 || strings.TrimSpace(resp.Choices[0].Message.Content) == "") {
		err = fmt.Errorf("%s answered without text", call.Model)
	}
	if err != nil {
		p.logger.Warn("all models failed; answering from the knowledge base", zap.Error(err))
		fb := withHelpLink(kbFallback(input, contextChunks), contextChunks)
		return &ChatResult{
			Response: p.applyFilter(fb, input), RawResponse: fb,
			Intent: string(intent), Confidence: confidence, Sources: len(contextChunks), Model: ModelKBFallback,
		}, nil
	}
	model := call.Model

	raw := guardrail.ScreenOutput(resp.Choices[0].Message.Content)
	// A blocked answer gets one rewrite with the broken rules (rewrite.go) before the filter.
	raw = p.rewriteIfBlocked(ctx, input, messages, raw, allowedFigures(input, systemPrompt, nil))
	raw = guardrail.SafeMarkdown(raw, nil)
	raw = withHelpLink(raw, contextChunks) // cite the help article (C4)
	filtered := p.filterAndCache(ctx, input, raw, embedding, true)
	p.logger.Debug("single-shot completed", zap.Duration("latency", time.Since(started)))
	return &ChatResult{
		Response: filtered, RawResponse: raw,
		Intent: string(intent), Confidence: confidence,
		Sources: len(contextChunks), Model: model,
		ReviewNotes: reviewNotes(input, messages, raw),
	}, nil
}
