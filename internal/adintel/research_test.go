package adintel

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/ai"
	"github.com/bengobox/marketflow-ai/internal/llm"
)

type failingCompleter struct{}

func (failingCompleter) Complete(context.Context, llm.Class, ai.ChatRequest) (*ai.ChatResponse, llm.Call, error) {
	return nil, llm.Call{}, errors.New("no model")
}

func TestNewFactsKeepsOnlyNumberedNewOnes(t *testing.T) {
	f := &fakeCompleter{reply: "Here you go: {\"new\": [2, 2, 9, 0]}"}
	keep, ok := NewFacts(context.Background(), f, llm.Nano, []string{"Video ads run longest"}, []string{"Video is the main format", "Customers complain about late delivery"})
	if !ok || len(keep) != 1 || keep[0] != 1 {
		t.Fatalf("keep %v ok %v", keep, ok)
	}
	if f.class != llm.Nano || !strings.Contains(f.req.Messages[1].Content, "1. Video ads run longest") {
		t.Fatalf("class %q prompt %q", f.class, f.req.Messages[1].Content)
	}
}

func TestNewFactsNoModelIsNotChecked(t *testing.T) {
	if _, ok := NewFacts(context.Background(), failingCompleter{}, llm.Nano, []string{"a"}, []string{"b"}); ok {
		t.Fatal("a failed model call must report unchecked")
	}
	if _, ok := NewFacts(context.Background(), &fakeCompleter{reply: "no json"}, llm.Nano, []string{"a"}, []string{"b"}); ok {
		t.Fatal("an unreadable reply must report unchecked")
	}
	if keep, ok := NewFacts(context.Background(), nil, llm.Nano, nil, nil); !ok || len(keep) != 0 {
		t.Fatal("nothing to check is checked")
	}
}

func TestSuggestBrandFiltersFields(t *testing.T) {
	f := &fakeCompleter{reply: `{"suggestions":[{"field":"Offers","text":"  Free  delivery in town ","reason":"complaints: slow delivery"},{"field":"voice","text":"x"},{"field":"proof","text":""}]}`}
	got, ok := SuggestBrand(context.Background(), f, llm.Nano, map[string]any{"positioning": "Cakes in Nakuru"}, []string{"Customers complain about slow delivery"}, []string{"Show photos"}, 3)
	if !ok || len(got) != 1 || got[0].Field != "offers" || got[0].Text != "Free delivery in town" {
		t.Fatalf("got %+v ok %v", got, ok)
	}
	if !strings.Contains(f.req.Messages[1].Content, "Show photos") || !strings.Contains(f.req.Messages[0].Content, "at most 3") {
		t.Fatal("earlier suggestions and the cap reach the prompt")
	}
	if _, ok := SuggestBrand(context.Background(), failingCompleter{}, llm.Nano, nil, []string{"x"}, nil, 3); ok {
		t.Fatal("no model, no suggestions")
	}
}
