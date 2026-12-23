// Package agent implements an agentic RAG loop using OpenAI-compatible tool-calling.
//
// The loop feeds the conversation (plus tool schemas) to the model; when the
// assistant response contains tool_calls the agent dispatches each call to the
// registered Tool, appends a "tool" role message with the result, and re-invokes
// the model. It terminates when the assistant returns a plain content message,
// when max iterations is reached, or when the token budget is exhausted.
package agent

import (
	"context"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/google/uuid"
)

// Tool is invoked by the agent when the model chooses it.
type Tool interface {
	Name() string
	Description() string
	// Schema returns a JSON-schema object for the tool's arguments.
	Schema() map[string]any
	Invoke(ctx context.Context, tenantID uuid.UUID, argsJSON string) (string, error)
}

// TraceEntry records one iteration of the loop for telemetry / audit.
type TraceEntry struct {
	Iteration  int               `json:"iteration"`
	ToolCalls  []TraceToolCall   `json:"tool_calls,omitempty"`
	AssistMsg  string            `json:"assistant_message,omitempty"`
	PromptTok  int               `json:"prompt_tokens"`
	CompletTok int               `json:"completion_tokens"`
	Finish     string            `json:"finish_reason,omitempty"`
}

// TraceToolCall is a per-tool record inside a TraceEntry.
type TraceToolCall struct {
	Name      string `json:"name"`
	Args      string `json:"args"`
	Result    string `json:"result,omitempty"`
	Error     string `json:"error,omitempty"`
	LatencyMs int64  `json:"latency_ms"`
}

// Result is the final agent output.
type Result struct {
	Answer       string       `json:"answer"`
	Iterations   int          `json:"iterations"`
	TotalTokens  int          `json:"total_tokens"`
	ToolCallsN   int          `json:"tool_calls"`
	Trace        []TraceEntry `json:"trace"`
	Model        string       `json:"model"`
	StoppedEarly bool         `json:"stopped_early,omitempty"`
	StopReason   string       `json:"stop_reason,omitempty"`
	// Tainted is true when the turn read third-party text, so writing tools were withdrawn
	// (taint.go). Callers also use it to keep the answer out of shared caches.
	Tainted bool `json:"tainted,omitempty"`
}

// Placeholder reports a run that ended without an answer of its own: the canned line a custom
// agent run shows. A visitor's chat answers another way instead (rag falls back to single-shot).
func (r *Result) Placeholder() bool {
	return r.Answer == tokenCapAnswer || r.Answer == maxItersAnswer
}

// ToolResults returns every tool output of the run, for the output checks that compare an
// answer's prices and images with what the tools actually returned.
func (r *Result) ToolResults() []string {
	if r == nil {
		return nil
	}
	var out []string
	for _, e := range r.Trace {
		for _, c := range e.ToolCalls {
			if c.Result != "" {
				out = append(out, c.Result)
			}
		}
	}
	return out
}

// Input is the per-conversation input to the loop.
type Input struct {
	TenantID     uuid.UUID
	SystemPrompt string
	History      []ai.Message
	Question     string
	MaxIters     int  // optional per-request override; 0 means use Loop default
	ForceToolUse bool // set true for task_execute / data_query — forces ToolChoice:"required" on iter 1
	PublicMode   bool // true for /public/chat: only the public tool allowlist runs
	// AllowedTools limits the run to these tool names (a custom agent's
	// allowed_tools). Empty means every registered tool the mode permits.
	AllowedTools []string
	// NoTools runs the turn with no tools at all, whatever AllowedTools says: a plain completion
	// (summaries, reply drafts) that still gets the loop's fencing and metering.
	NoTools bool
	// Tainted starts the turn with writing tools withdrawn: the question itself is third-party
	// text (a lead's WhatsApp message, an event's trigger data). See taint.go.
	Tainted bool
}
