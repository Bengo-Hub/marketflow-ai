package library

import "testing"

// The teaser series templates are chosen by key only: words such as "coming soon" in a normal
// ad's request never pick a clue that hides the product.
func TestTeaserTemplatesSeriesOnly(t *testing.T) {
	lib := MustLoad()
	if got, ok := lib.MatchAdTemplate("a teaser, coming soon, the big reveal"); ok && got.SeriesOnly {
		t.Fatalf("keywords picked the series template %q", got.Key)
	}
	for _, key := range []string{"teaser-clue", "teaser-reveal"} {
		tpl, ok := lib.AdTemplate(key)
		if !ok || !tpl.SeriesOnly {
			t.Fatalf("%s missing or not series only", key)
		}
		got, note := lib.SelectAdTemplate(AdCriteria{Key: key, Kind: AdKindTemplate})
		if got.Key != key || note != "" {
			t.Fatalf("by key %s: %q %q", key, got.Key, note)
		}
	}
}
