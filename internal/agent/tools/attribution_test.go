package tools

import (
	"context"
	"strings"
	"testing"
)

// Only the known tags pass, empty ones are dropped and each is cut to 256 characters.
func TestAttributionKeepsOnlyKnownTags(t *testing.T) {
	ctx := WithAttribution(context.Background(), map[string]string{
		"utm_source": " facebook ", "gclid": strings.Repeat("g", 300), "utm_term": "", "evil": "x",
	})
	a := AttributionFrom(ctx)
	if a["utm_source"] != "facebook" || len(a["gclid"]) != 256 || a["evil"] != "" || len(a) != 2 {
		t.Fatalf("attribution = %v", a)
	}
	if AttributionFrom(WithAttribution(context.Background(), map[string]string{"evil": "x"})) != nil {
		t.Fatal("nothing known, nothing kept")
	}
}
