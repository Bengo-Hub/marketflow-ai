package tools

import (
	"context"
	"strings"
)

// The visit's attribution (utm_* tags and ad click ids) the public chat widget sends with each
// message, so a meeting the assistant books keeps where the visitor came from, like a funnel or
// booking-page lead (owner decision 2026-11-30 #4).

// attributionKeys are the only keys kept; each value is cut to 256 characters, as marketflow-api
// keeps them.
var attributionKeys = []string{"utm_source", "utm_medium", "utm_campaign", "utm_content", "utm_term",
	"fbclid", "gclid", "wbraid", "gbraid", "ttclid"}

type attributionKey struct{}

// WithAttribution keeps the allowed, non-empty attribution values on ctx; anything else is
// dropped.
func WithAttribution(ctx context.Context, in map[string]string) context.Context {
	out := map[string]string{}
	for _, k := range attributionKeys {
		v := strings.TrimSpace(in[k])
		if v == "" {
			continue
		}
		if r := []rune(v); len(r) > 256 {
			v = string(r[:256])
		}
		out[k] = v
	}
	if len(out) == 0 {
		return ctx
	}
	return context.WithValue(ctx, attributionKey{}, out)
}

// AttributionFrom returns the visit's attribution, or nil.
func AttributionFrom(ctx context.Context) map[string]string {
	m, _ := ctx.Value(attributionKey{}).(map[string]string)
	return m
}
