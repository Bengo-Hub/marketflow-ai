package llm

import "regexp"

// PriceListed reports whether a model family of the provider's price list matches the model, so a
// caller can tell a known price from the provider's "*" estimate that PriceFor falls back to.
func (p Policy) PriceListed(provider, model string) bool {
	for k := range p.Prices[provider] {
		if k == "*" {
			continue
		}
		if re, err := regexp.Compile("(?i)" + k); err == nil && re.MatchString(model) {
			return true
		}
	}
	return false
}
