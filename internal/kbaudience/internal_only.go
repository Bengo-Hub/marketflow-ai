package kbaudience

import (
	"context"
	"fmt"
)

// InternalSources are knowledge entry sources (metadata.source) written for the business itself,
// never for its visitors. "market_research" is the weekly entry marketflow-api builds from the
// competitor scan and complaint report (api 4b4cea6): what customers of similar businesses complain
// about is market intelligence for the owner's Marketing team and Studio writers, not an answer for
// the public assistant on /p, /f, the widget or a lead reply.
var InternalSources = []string{"market_research"}

type publicKey struct{}

// WithPublic marks a context as serving a public visitor, so the knowledge tools leave internal
// entries out. The agent loop sets it for every PublicMode run.
func WithPublic(ctx context.Context) context.Context {
	return context.WithValue(ctx, publicKey{}, true)
}

// Public reports whether the context serves a public visitor (WithPublic).
func Public(ctx context.Context) bool {
	v, _ := ctx.Value(publicKey{}).(bool)
	return v
}

// PublicClause returns a SQL condition, to AND into a knowledge_base_entries query, that drops the
// internal entries when public is true and is always true otherwise. alias is the entries table
// alias ("" for none).
func PublicClause(alias string, public bool) string {
	if !public {
		return "TRUE"
	}
	col := "metadata"
	if alias != "" {
		col = alias + ".metadata"
	}
	list := ""
	for i, s := range InternalSources {
		if i > 0 {
			list += ", "
		}
		list += "'" + s + "'"
	}
	// An entry flagged metadata.internal = true is internal whatever its source: the shared FLP
	// market research seed (api seed_sets.go) carries the flag and no source, and was readable by
	// the public assistant on every FLP /p page (2026-12-03, six entries on prod).
	return fmt.Sprintf("(COALESCE(%s->>'source', '') NOT IN (%s) AND COALESCE(%s->>'internal', '') <> 'true')", col, list, col)
}
