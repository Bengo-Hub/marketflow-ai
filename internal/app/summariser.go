package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/sessions"
)

// summaryMaxTokens keeps a conversation's summary short: it is sent before every later reply.
const summaryMaxTokens = 600

const summaryPrompt = `You keep the running memory of one conversation between a business owner (or a visitor) and MarketFlow's assistant.
Rewrite the memory so far and the older messages below into one short memory, at most 250 words, in plain sentences.
Keep: facts about the business and the person, what they asked for, decisions and approvals, numbers, names and dates exactly as said, work promised or left unfinished, and preferences.
Drop greetings, small talk and anything already done that no longer matters. Never add anything that was not said.
Write only the memory.`

// conversationSummariser is the sessions.Compactor on the nano class (the router's fallbacks and
// breaker apply; its 20 s class budget bounds the call).
func conversationSummariser(router *llm.Router) sessions.Compactor {
	if router == nil {
		return nil
	}
	return func(ctx context.Context, prev string, older []ai.Message) (string, error) {
		var b strings.Builder
		if prev = strings.TrimSpace(prev); prev != "" {
			b.WriteString("Memory so far:\n")
			b.WriteString(prev)
			b.WriteString("\n\n")
		}
		b.WriteString("Older messages:\n")
		for _, m := range older {
			who := "Assistant"
			if m.Role == "user" {
				who = "Person"
			}
			fmt.Fprintf(&b, "%s: %s\n", who, m.Content)
		}
		resp, _, err := router.Complete(ctx, llm.Nano, ai.ChatRequest{
			Messages: []ai.Message{
				{Role: "system", Content: summaryPrompt},
				{Role: "user", Content: b.String()},
			},
			Temperature: 0.2, MaxTokens: summaryMaxTokens, CacheSystem: true,
		})
		if err != nil {
			return "", err
		}
		if resp == nil || len(resp.Choices) == 0 {
			return "", fmt.Errorf("empty summary")
		}
		return strings.TrimSpace(resp.Choices[0].Message.Content), nil
	}
}
