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

// PublicClause returns a SQL condition, to AND into a knowledge_base_entries query, that keeps what
// a business's visitors may read when public is true, and is always true otherwise. alias is the
// entries table alias ("" for none) and tenantParam the placeholder holding the tenant UUID.
//
// Two kinds of entries never reach a visitor: the internal ones, and Codevertex's own texts about
// its products (scope platform). Those are for Codevertex's visitors and for signed-in owners who
// use the platform. On 28 December 2026 a visitor who asked a Forever distributor how to pay was
// told about "our Treasury system, PayHero, Paystack" and a business ledger: a Codevertex POS entry.
// The shared Forever sets stay, for Forever businesses only (Clause).
func PublicClause(alias, tenantParam string, public bool) string {
	if !public {
		return "TRUE"
	}
	col := func(c string) string {
		if alias == "" {
			return c
		}
		return alias + "." + c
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
	return fmt.Sprintf(`(COALESCE(%[1]s->>'source', '') NOT IN (%[2]s) AND COALESCE(%[1]s->>'internal', '') <> 'true'
		AND (%[3]s <> 'platform' OR %[4]s = %[5]s
			OR left(COALESCE(%[1]s->>'source_kind', ''), 4) = 'flp_' OR COALESCE(%[1]s->>'business_type', '') = 'flp'))`,
		col("metadata"), list, col("scope"), col("tenant_id"), tenantParam)
}
