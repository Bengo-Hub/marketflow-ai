package ai

import (
	"encoding/json"
	"testing"

	"go.uber.org/zap"
)

func sentFields(t *testing.T, baseURL string, req ChatRequest) map[string]any {
	t.Helper()
	b, err := json.Marshal(NewClient(baseURL, "", zap.NewNop()).forEndpoint(req))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOpenAIReasoningModelParameters(t *testing.T) {
	const openAI = "https://api.openai.com/v1"
	req := ChatRequest{Model: "gpt-6-luna", MaxTokens: 500, Temperature: 0.3, ReasoningEffort: "low"}

	got := sentFields(t, openAI, req)
	if got["max_completion_tokens"] != float64(500) || got["max_tokens"] != nil || got["temperature"] != nil || got["reasoning_effort"] != "low" {
		t.Fatalf("plain chat = %v", got)
	}

	req.Tools = []ToolDef{{Type: "function"}}
	if got = sentFields(t, openAI, req); got["reasoning_effort"] != "none" {
		t.Fatalf("tools need effort none on Chat Completions: %v", got)
	}

	req.Model = "gpt-4o-mini"
	if got = sentFields(t, openAI, req); got["max_tokens"] != float64(500) || got["temperature"] != 0.3 || got["max_completion_tokens"] != nil {
		t.Fatalf("older models keep their parameters: %v", got)
	}

	req.Model = "openai/gpt-oss-120b"
	if got = sentFields(t, "https://api.groq.com/openai/v1", req); got["max_tokens"] != float64(500) || got["reasoning_effort"] != "low" {
		t.Fatalf("other providers are unchanged: %v", got)
	}
}

func TestIsOpenAIReasoning(t *testing.T) {
	for model, want := range map[string]bool{
		"gpt-5.4-mini": true, "gpt-6-luna": true, "gpt-6.2-sol": true, "gpt-10": true, "o3-mini": true,
		"gpt-4o-mini": false, "gpt-4.1": false, "openai/gpt-oss-20b": false,
	} {
		if IsOpenAIReasoning(model) != want {
			t.Errorf("%s: want %v", model, want)
		}
	}
}
