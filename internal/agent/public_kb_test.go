package agent

import (
	"context"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/kbaudience"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ctxTool records whether the loop marked its context as public.
type ctxTool struct{ public []bool }

func (*ctxTool) Name() string           { return "kb_search" }
func (*ctxTool) Description() string    { return "Search the knowledge base" }
func (*ctxTool) Schema() map[string]any { return map[string]any{"type": "object"} }
func (c *ctxTool) Invoke(ctx context.Context, _ uuid.UUID, _ string) (string, error) {
	c.public = append(c.public, kbaudience.Public(ctx))
	return `{"results":[]}`, nil
}

func kbCallScript() []ai.ChatResponse {
	return []ai.ChatResponse{
		{Choices: []struct {
			Index   int        `json:"index"`
			Message ai.Message `json:"message"`
			Finish  string     `json:"finish_reason"`
		}{{Message: ai.Message{Role: "assistant", ToolCalls: []ai.ToolCall{{ID: "c1", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{Name: "kb_search", Arguments: `{"query":"delivery"}`}}}}, Finish: "tool_calls"}}},
		{Choices: []struct {
			Index   int        `json:"index"`
			Message ai.Message `json:"message"`
			Finish  string     `json:"finish_reason"`
		}{{Message: ai.Message{Role: "assistant", Content: "We deliver in Nairobi."}, Finish: "stop"}}},
	}
}

// A public run (widget, /p, /f, lead reply) hands the knowledge tools a public context, so the
// owner's market research entry is left out; a signed-in run does not.
func TestLoopMarksPublicToolContext(t *testing.T) {
	for _, public := range []bool{true, false} {
		srv := mockGroqServer(t, kbCallScript())
		tool := &ctxTool{}
		loop := New(Config{Client: ai.NewClient(srv.URL, "k", zap.NewNop()), Model: "m", Tools: []Tool{tool},
			MaxIters: 3, TokenCap: 6000, Logger: zap.NewNop()})
		if _, err := loop.Run(context.Background(), Input{TenantID: uuid.New(), Question: "Do you deliver?", PublicMode: public}); err != nil {
			t.Fatalf("public=%v: %v", public, err)
		}
		srv.Close()
		if len(tool.public) != 1 || tool.public[0] != public {
			t.Fatalf("public=%v: tool saw %v", public, tool.public)
		}
	}
}
