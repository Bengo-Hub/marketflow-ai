package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/guardrail"
	"github.com/bengobox/marketflow-ai/internal/kbaudience"
	"go.uber.org/zap"
)

// maxToolCallsPerTurn is the hard limit on tool invocations within a single
// LLM response. Prevents prompt-injection from triggering unbounded tool chains.
const maxToolCallsPerTurn = 5

// publicTools are the only tools the public widget (PublicMode=true) may call.
// It is an allowlist: anonymous visitors must never reach tenant CRM data or
// writes, and a new tool stays private until it is added here on purpose. (The
// earlier blocklist missed query_service_data, get_contact_360, analyze_deal,
// meeting_prep, score_lead and request_integration.)
var publicTools = map[string]bool{
	"kb_search":            true,
	"get_product":          true,
	"get_faq":              true,
	"get_compliance_rules": true,
	"web_search":           true,
	"search_images":        true,
	"generate_links":       true,
	"get_fbo_profile":      true, // the tenant's own public profile links
	"book_meeting":         true, // public booking is the widget's purpose; slots are checked server-side
	"check_availability":   true, // read only: the business's own booking reasons and free times
}

// agentRunOnly are the proposal tools (Sprint 20 #83): only a custom agent run whose
// allowed_tools name them may call them, never the portal chat or WhatsApp, which have no
// AllowedTools of their own.
var agentRunOnly = map[string]bool{
	"generate_ad_brief": true, "generate_script": true, "render_creative": true,
	"schedule_publish": true, "launch_campaign": true, "pause_campaign": true,
}

// PublicTool reports whether the public widget may call a tool.
func PublicTool(name string) bool { return publicTools[name] }

// ToolNames lists, sorted, the tools a run with this input is offered: what the system prompt
// may name. The agent prompts are written for the signed-in owner and name private tools too; a
// public run that called one was refused by the provider (Groq 400 "tool call validation failed",
// 22 December 2026, query_service_data from the widget).
func (l *Loop) ToolNames(in Input) []string {
	if l == nil {
		return nil
	}
	names := make([]string, 0, len(l.tools))
	for name := range l.allowedFor(in) {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// allowedFor returns the tool names a run may use: the public allowlist in
// public mode, intersected with the run's AllowedTools when given.
func (l *Loop) allowedFor(in Input) map[string]bool {
	if in.NoTools {
		return map[string]bool{}
	}
	var restrict map[string]bool
	if len(in.AllowedTools) > 0 {
		restrict = make(map[string]bool, len(in.AllowedTools))
		for _, n := range in.AllowedTools {
			restrict[n] = true
		}
	}
	out := make(map[string]bool, len(l.tools))
	for name := range l.tools {
		if in.PublicMode && !publicTools[name] {
			continue
		}
		if restrict != nil && !restrict[name] {
			continue
		}
		if restrict == nil && agentRunOnly[name] {
			continue
		}
		out[name] = true
	}
	return out
}

// Loop drives the tool-calling agentic RAG conversation.
type Loop struct {
	client    ai.ChatClient
	model     string
	tools     map[string]Tool
	toolDefs  []ai.ToolDef
	maxIters  int
	tokenCap  int
	logger    *zap.Logger
}

// Config configures a Loop.
type Config struct {
	Client    ai.ChatClient
	Model     string
	Tools     []Tool
	MaxIters  int
	TokenCap  int
	Logger    *zap.Logger
}

// New constructs a Loop and pre-builds the tool definition list.
func New(cfg Config) *Loop {
	if cfg.MaxIters <= 0 {
		cfg.MaxIters = 5
	}
	if cfg.TokenCap <= 0 {
		cfg.TokenCap = 6000
	}
	tools := make(map[string]Tool, len(cfg.Tools))
	defs := make([]ai.ToolDef, 0, len(cfg.Tools))
	for _, t := range cfg.Tools {
		tools[t.Name()] = t
		var d ai.ToolDef
		d.Type = "function"
		d.Function.Name = t.Name()
		d.Function.Description = t.Description()
		d.Function.Parameters = t.Schema()
		defs = append(defs, d)
	}
	return &Loop{
		client:   cfg.Client,
		model:    cfg.Model,
		tools:    tools,
		toolDefs: defs,
		maxIters: cfg.MaxIters,
		tokenCap: cfg.TokenCap,
		logger:   cfg.Logger.Named("agent"),
	}
}

// Run executes the agent loop until a terminal assistant message is produced,
// max iterations are reached, or the token budget is exhausted.
func (l *Loop) Run(ctx context.Context, in Input) (*Result, error) {
	if l.client == nil {
		return nil, fmt.Errorf("agent: client not configured")
	}

	// The system prompt, the conversation's summary and its last turns (ai.Conversation).
	messages := ai.Conversation(in.SystemPrompt, in.History, ai.DefaultReplayMessages, in.Question)

	maxIters := l.maxIters
	if in.MaxIters > 0 {
		maxIters = in.MaxIters
	}

	result := &Result{Model: l.model, Trace: make([]TraceEntry, 0, maxIters), Tainted: in.Tainted}

	allowed := l.allowedFor(in)
	toolDefs := func() []ai.ToolDef {
		defs := make([]ai.ToolDef, 0, len(allowed))
		for _, d := range l.toolDefs {
			if !allowed[d.Function.Name] {
				continue
			}
			if result.Tainted && writingTools[d.Function.Name] {
				continue
			}
			defs = append(defs, d)
		}
		return defs
	}

	for iter := 1; iter <= maxIters; iter++ {
		defs := toolDefs()
		// On the first iteration of action/data intents, require a tool call
		// so the model cannot skip straight to generating text. After iter 1
		// revert to "auto" so it can synthesise and stop when ready.
		toolChoice := "auto"
		if in.ForceToolUse && iter == 1 && len(defs) > 0 {
			toolChoice = "required"
		}
		req := ai.ChatRequest{
			Model:       l.model,
			Messages:    messages,
			Temperature: 0.4,
			MaxTokens:   2048,
			Tools:       defs,
			ToolChoice:  toolChoice,
			// Tools and the system prompt are the same on every iteration: cache them.
			CacheSystem: true,
		}
		if len(defs) == 0 {
			req.ToolChoice = ""
		}
		resp, err := l.client.Chat(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("agent: llm call iter %d: %w", iter, err)
		}
		if len(resp.Choices) == 0 {
			return nil, fmt.Errorf("agent: empty response iter %d", iter)
		}

		choice := resp.Choices[0]
		result.TotalTokens += resp.Usage.TotalTokens
		entry := TraceEntry{
			Iteration:  iter,
			AssistMsg:  choice.Message.Content,
			PromptTok:  resp.Usage.PromptTokens,
			CompletTok: resp.Usage.CompletionTokens,
			Finish:     choice.Finish,
		}

		// Terminal: no tool calls -> answer is final.
		if len(choice.Message.ToolCalls) == 0 {
			result.Trace = append(result.Trace, entry)
			result.Answer = choice.Message.Content
			result.Iterations = iter
			return result, nil
		}

		// Append assistant's tool-calling message to history.
		messages = append(messages, choice.Message)

		// Dispatch each tool call sequentially, subject to per-turn limits.
		turnToolCalls := 0
		for _, tc := range choice.Message.ToolCalls {
			if turnToolCalls >= maxToolCallsPerTurn {
				l.logger.Warn("per-turn tool call limit reached; truncating",
					zap.Int("limit", maxToolCallsPerTurn),
					zap.String("dropped_tool", tc.Function.Name))
				break
			}

			// Only the run's allowed tools execute (public allowlist, AllowedTools).
			if _, registered := l.tools[tc.Function.Name]; registered && !allowed[tc.Function.Name] {
				toolResult := `{"error":"this action is not available here"}`
				reason := "not in allowed_tools"
				if in.PublicMode {
					toolResult = `{"error":"this action is not available from the public widget"}`
					reason = "blocked in public mode"
				}
				entry.ToolCalls = append(entry.ToolCalls, TraceToolCall{
					Name: tc.Function.Name, Args: tc.Function.Arguments,
					Error: reason,
				})
				messages = append(messages, ai.Message{
					Role: "tool", Content: toolResult, ToolCallID: tc.ID, Name: tc.Function.Name,
				})
				continue
			}

			// A tainted turn never writes, whatever the model asks (taint.go).
			if result.Tainted && writingTools[tc.Function.Name] {
				entry.ToolCalls = append(entry.ToolCalls, TraceToolCall{
					Name: tc.Function.Name, Args: tc.Function.Arguments, Error: "blocked: tainted turn",
				})
				messages = append(messages, ai.Message{
					Role: "tool", Content: taintedToolResult, ToolCallID: tc.ID, Name: tc.Function.Name,
				})
				continue
			}

			tool, ok := l.tools[tc.Function.Name]
			if !ok {
				toolResult := fmt.Sprintf(`{"error":"unknown tool: %s"}`, tc.Function.Name)
				entry.ToolCalls = append(entry.ToolCalls, TraceToolCall{
					Name: tc.Function.Name, Args: tc.Function.Arguments, Error: "unknown tool",
				})
				messages = append(messages, ai.Message{
					Role: "tool", Content: toolResult, ToolCallID: tc.ID, Name: tc.Function.Name,
				})
				continue
			}
			started := time.Now()
			toolCtx := ctx
			if in.PublicMode {
				// The knowledge tools leave the owner's internal entries (market research) out.
				toolCtx = kbaudience.WithPublic(ctx)
			}
			out, err := tool.Invoke(toolCtx, in.TenantID, tc.Function.Arguments)
			latency := time.Since(started).Milliseconds()
			rec := TraceToolCall{Name: tc.Function.Name, Args: tc.Function.Arguments, LatencyMs: latency}
			if err != nil {
				// Error text can wrap a request URL with its key (Google search).
				msg := guardrail.RedactSecrets(err.Error())
				rec.Error = msg
				out = fmt.Sprintf(`{"error":%q}`, msg)
			} else {
				out = guardrail.RedactSecrets(out)
				rec.Result = out
			}
			entry.ToolCalls = append(entry.ToolCalls, rec)
			result.ToolCallsN++
			turnToolCalls++
			if !result.Tainted && taints(tc.Function.Name, out) {
				result.Tainted = true
				l.logger.Info("turn tainted; writing tools withdrawn", zap.String("tool", tc.Function.Name))
			}
			// Tool output can carry third-party text (web pages, CRM notes); it is
			// fenced as data so it cannot pass as instructions.
			messages = append(messages, ai.Message{
				Role: "tool", Content: guardrail.Quote("tool_"+tc.Function.Name, out), ToolCallID: tc.ID, Name: tc.Function.Name,
			})
		}

		result.Trace = append(result.Trace, entry)

		// Token budget guard.
		if result.TotalTokens >= l.tokenCap {
			result.StoppedEarly = true
			result.StopReason = "token_cap_reached"
			result.Iterations = iter
			result.Answer = choice.Message.Content
			if result.Answer == "" {
				// The cap came in the middle of tool calls: one last call without tools writes the
				// answer from what the tools returned (22 December 2026: a widget visitor got the
				// canned line below as her answer).
				if text, ok := l.synthesise(ctx, messages); ok {
					result.Answer, result.StopReason = text, "token_cap_synthesised"
				} else {
					result.Answer = tokenCapAnswer
				}
			}
			l.logger.Warn("agent token cap reached", zap.Int("tokens", result.TotalTokens))
			return result, nil
		}
	}

	// Max iterations reached: one last call without tools to force a synthesis.
	result.StoppedEarly = true
	result.Iterations = maxIters
	if text, ok := l.synthesise(ctx, messages); ok {
		result.Answer, result.StopReason = text, "max_iterations_synthesised"
		return result, nil
	}
	result.StopReason = "max_iterations"
	result.Answer = maxItersAnswer
	return result, nil
}

// The canned answers of a run that ended without an answer of its own (Result.Placeholder).
const (
	tokenCapAnswer = "I've gathered enough information; let me summarise. If you need more detail, please ask a follow-up."
	maxItersAnswer = "I gathered partial information but ran out of reasoning steps. Please try rephrasing your question."
)

// synthesise is one last call without tools that answers from what the run gathered.
func (l *Loop) synthesise(ctx context.Context, messages []ai.Message) (string, bool) {
	final, err := l.client.Chat(ctx, ai.ChatRequest{
		Model:       l.model,
		Messages:    append(messages, ai.Message{Role: "user", Content: "Please provide your final answer now based on the information gathered."}),
		Temperature: 0.3,
		MaxTokens:   1024,
	})
	if err != nil || len(final.Choices) == 0 || strings.TrimSpace(final.Choices[0].Message.Content) == "" {
		return "", false
	}
	return final.Choices[0].Message.Content, true
}

// TraceJSON serialises the trace slice for storage on ChatMessage.metadata.
func (r *Result) TraceJSON() string {
	b, err := json.Marshal(r.Trace)
	if err != nil {
		return "[]"
	}
	return string(b)
}
