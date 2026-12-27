package tools

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// ErrNoWebSearch means no web search provider has a key right now.
var ErrNoWebSearch = errors.New("web search is not set up: add Tavily or Vertex AI Search on Platform > Providers")

// LiveSearcher is the web_search tool over whichever provider is set up when it is used. The tool
// is always there, so a key saved later, or settings that could not be read at startup, need no
// restart.
type LiveSearcher struct {
	// Source returns the provider to use, or nil when none is set up.
	Source func(ctx context.Context) Searcher
}

func (LiveSearcher) Name() string { return (*VertexSearcher)(nil).Name() }

func (LiveSearcher) Description() string { return (*VertexSearcher)(nil).Description() }

func (LiveSearcher) Schema() map[string]any { return (*VertexSearcher)(nil).Schema() }

func (l LiveSearcher) Invoke(ctx context.Context, tenantID uuid.UUID, argsJSON string) (string, error) {
	s := l.Source(ctx)
	if s == nil {
		return "", ErrNoWebSearch
	}
	return s.Invoke(ctx, tenantID, argsJSON)
}
