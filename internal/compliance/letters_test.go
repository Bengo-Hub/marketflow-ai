package compliance

import (
	"strings"
	"testing"
)

// A banned word written in look-alike letters is a banned word. The text itself is never rewritten.
func TestLookAlikeLettersHideNothing(t *testing.T) {
	f := NewFilter()
	bold := func(s string) string { // mathematical bold, as "fancy text" pages make it
		return strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' {
				return 0x1D41A + r - 'a'
			}
			return r
		}, s)
	}
	for _, words := range []string{"It " + bold("cures") + " diabetes", "It cu\u200bres diabetes", "It \uff43\uff55\uff52\uff45\uff53 diabetes"} {
		for _, business := range []string{TypeFLP, TypeGeneric} {
			if _, blocked, _ := f.CheckForTenant(words, business); !blocked {
				t.Errorf("%s: %q passed", business, words)
			}
			if b := f.Breaches(words, business); len(b) == 0 || !strings.Contains(b[0].Quote, "cure") {
				t.Errorf("%s: breaches of %q: %+v", business, words, b)
			}
		}
	}
	const fine = "Ready for today… ✅ Same-day delivery, ½ price on " + "\U0001D41B\U0001D42B\U0001D41E\U0001D41A\U0001D41D"
	if got, blocked, why := f.CheckForTenant(fine, TypeGeneric); blocked || got != fine {
		t.Errorf("an honest text: %q %v %s", got, blocked, why)
	}
}
