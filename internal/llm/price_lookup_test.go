package llm

import "testing"

func TestPriceListed(t *testing.T) {
	p := Policy{Prices: DefaultPrices()}
	for _, c := range []struct {
		provider, model string
		want            bool
	}{
		{"openai", "gpt-6-luna", true},
		{"openai", "gpt-9-new", false},
		{"anthropic", "claude-haiku-5-5", true},
		{"gemini", "gemini-9", false},
	} {
		if got := p.PriceListed(c.provider, c.model); got != c.want {
			t.Errorf("%s %s = %v", c.provider, c.model, got)
		}
	}
}

func TestAnthropicPricesByVersion(t *testing.T) {
	p := Policy{Prices: DefaultPrices()}
	for model, want := range map[string]Price{
		"claude-haiku-5-5":          {0.10, 0.50},
		"claude-haiku-4-5-20251001": {1, 5},
		"claude-sonnet-5-5":         {2, 10},
		"claude-sonnet-4-6":         {3, 15},
		"claude-opus-5-5":           {4, 20},
		"claude-opus-5":             {5, 25},
		"claude-fable-5-2":          {8, 40},
		"claude-unknown":            {10, 50},
	} {
		if got := p.PriceFor("anthropic", model); got != want {
			t.Errorf("%s = %v, want %v", model, got, want)
		}
	}
}
