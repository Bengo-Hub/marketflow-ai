package llm

import (
	"context"
	"time"
)

type callTimeoutKey struct{}

// WithCallTimeout caps every model call made with ctx at d (each target's own timeout still applies
// when it is shorter). A step that must leave time for the next one uses it, so one slow provider
// fails over quickly instead of waiting out a long class timeout (the video script's setting brief,
// owner 2026-12-03).
func WithCallTimeout(ctx context.Context, d time.Duration) context.Context {
	if d <= 0 {
		return ctx
	}
	return context.WithValue(ctx, callTimeoutKey{}, d)
}

// callTimeout is the target's timeout under the context's cap.
func callTimeout(ctx context.Context, d time.Duration) time.Duration {
	if c, ok := ctx.Value(callTimeoutKey{}).(time.Duration); ok && c > 0 && c < d {
		return c
	}
	return d
}
