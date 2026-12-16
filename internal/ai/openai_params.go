package ai

import (
	"net/url"
	"regexp"
)

// openAIReasoning matches OpenAI's models that think before answering: the o-series and every
// GPT from 5 on (gpt-5.4-mini, gpt-6-luna, gpt-6.2-sol).
var openAIReasoning = regexp.MustCompile(`(?i)^(gpt-([5-9]|\d{2,})|o\d)`)

// IsOpenAIReasoning reports an OpenAI model that takes reasoning_effort.
func IsOpenAIReasoning(model string) bool { return openAIReasoning.MatchString(model) }

// forEndpoint is req as this client's endpoint accepts it. OpenAI's reasoning models take
// max_completion_tokens in place of the deprecated max_tokens, only the default temperature, and
// function tools on Chat Completions only with reasoning effort "none"
// (developers.openai.com/api/docs/models/gpt-6-luna, read 2026-12-16). Other providers keep the
// request unchanged.
func (c *Client) forEndpoint(req ChatRequest) ChatRequest {
	if !c.isOpenAI() || !IsOpenAIReasoning(req.Model) {
		return req
	}
	req.MaxCompletionTokens, req.MaxTokens = req.MaxTokens, 0
	req.Temperature = 0 // omitted, so the model's default applies
	if len(req.Tools) > 0 {
		req.ReasoningEffort = "none"
	}
	return req
}

func (c *Client) isOpenAI() bool {
	u, err := url.Parse(c.baseURL)
	return err == nil && u.Hostname() == "api.openai.com"
}
