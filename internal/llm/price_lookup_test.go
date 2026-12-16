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
