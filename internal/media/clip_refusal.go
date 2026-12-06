package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// Clip input refusals (2026-12-06). Codevertex's video 749a0f79 lost about 25 minutes in its
// self-review: four clip redos each went to fal/hailuo-2.3-fast first and each came back
// "Unexpected status code: 422". fal's request history gave the reason, which our log had
// dropped: "prompt: String should have at most 2000 characters". The scene prompts were 2,106
// and 2,217 characters (the visual, the setting brief, the road rule and the realism and people
// lines). Three things now stop that:
//   - each route's prompt limit is kept before submitting (clipPromptLimits, fitClipPrompt);
//   - fal's validation detail reaches the error and the log (falErrorDetail);
//   - a route that refuses a job's input is skipped for the rest of that job (WithRefusalMemory),
//     and the refusal counts as bad input, never as an outage of the route.

// clipPromptLimits are the providers' prompt caps in characters, from their schemas. A route not
// listed has no cap known to us.
var clipPromptLimits = map[string]int{
	"fal/hailuo-2.3-fast":       2000,
	"higgsfield/hailuo-2.3-std": 2000,
	"fal/kling-v3-pro":          2500,
	"higgsfield/kling-v3-turbo": 2500,
	"higgsfield/kling-v3-std":   2500,
}

// fitClipPrompt keeps a prompt within limit characters. The scene's own words come first and the
// cue lines are added after them, so whole sentences are dropped from the end first; a single
// sentence still too long is cut at a word.
func fitClipPrompt(prompt string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(prompt) <= limit {
		return prompt
	}
	sentences := splitSentences(prompt)
	for len(sentences) > 1 {
		sentences = sentences[:len(sentences)-1]
		if out := strings.TrimSpace(strings.Join(sentences, "")); utf8.RuneCountInString(out) <= limit {
			return out
		}
	}
	r := []rune(strings.TrimSpace(prompt))[:limit]
	if i := strings.LastIndexByte(string(r), ' '); i > limit/2 {
		return strings.TrimSpace(string(r)[:i])
	}
	return string(r)
}

// splitSentences splits text after each ". ", "; ", "! " or "? ", keeping the marks.
func splitSentences(s string) []string {
	var out []string
	start := 0
	rs := []rune(s)
	for i := 0; i < len(rs)-1; i++ {
		if strings.ContainsRune(".;!?", rs[i]) && rs[i+1] == ' ' {
			out = append(out, string(rs[start:i+1]))
			start = i + 1
		}
	}
	return append(out, string(rs[start:]))
}

// falErrorDetail is fal's validation detail from a failed job's payload, such as
// "prompt: String should have at most 2000 characters". "" when there is none.
func falErrorDetail(payload json.RawMessage) string {
	var p struct {
		Detail json.RawMessage `json:"detail"`
	}
	if len(payload) == 0 || json.Unmarshal(payload, &p) != nil || len(p.Detail) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(p.Detail, &text) == nil {
		return text
	}
	var items []struct {
		Loc []any  `json:"loc"`
		Msg string `json:"msg"`
	}
	if json.Unmarshal(p.Detail, &items) != nil {
		return ""
	}
	parts := make([]string, 0, len(items))
	for _, it := range items {
		field := ""
		if n := len(it.Loc); n > 0 {
			field = fmt.Sprint(it.Loc[n-1]) + ": "
		}
		parts = append(parts, field+it.Msg)
	}
	return strings.Join(parts, "; ")
}

// isInputRefusal reports whether a fal failure says the input was refused (a 422 with a
// validation detail) rather than the provider failing.
func isInputRefusal(errMsg, detail string) bool {
	return detail != "" || strings.Contains(errMsg, "status code: 422")
}

// inputRefused reports whether err is a provider refusing the input, and why: a refused job
// (ErrInputRefused) or a 422 answer to the submit or the result read.
func inputRefused(err error) (bool, string) {
	var se *ai.StatusError
	switch {
	case errors.Is(err, ErrContentRefused):
		return false, "" // a safety refusal is about this scene's picture, not the route
	case errors.Is(err, ErrInputRefused):
		return true, err.Error()
	case errors.As(err, &se) && se.Code == http.StatusUnprocessableEntity:
		why := se.Body
		if d := falErrorDetail(json.RawMessage(se.Body)); d != "" {
			why = d
		}
		return true, why
	}
	return false, ""
}

// refusalMemory is one render job's list of routes that refused its input.
type refusalMemory struct {
	mu      sync.Mutex
	refused map[string]string
}

type refusalKey struct{}

// WithRefusalMemory gives a render job its own memory of refused routes; every clip of the job,
// the review's redos included, shares it.
func WithRefusalMemory(ctx context.Context) context.Context {
	if _, ok := ctx.Value(refusalKey{}).(*refusalMemory); ok {
		return ctx
	}
	return context.WithValue(ctx, refusalKey{}, &refusalMemory{refused: map[string]string{}})
}

// refusedInJob returns why route refused this job's input, "" when it did not.
func refusedInJob(ctx context.Context, route string) string {
	m, ok := ctx.Value(refusalKey{}).(*refusalMemory)
	if !ok {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refused[route]
}

// rememberRefusal records that route refused this job's input.
func rememberRefusal(ctx context.Context, route, why string) {
	if m, ok := ctx.Value(refusalKey{}).(*refusalMemory); ok {
		m.mu.Lock()
		m.refused[route] = why
		m.mu.Unlock()
	}
}
