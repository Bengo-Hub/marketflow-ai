package handlers

import (
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/registry"
)

// A template ad's scenes made from the owner's photos add their provider cost to the template
// price, with no second surcharge; a plan without them costs as before.
func TestTemplateOwnerSceneClipsArePriced(t *testing.T) {
	reg := registry.Defaults()
	reg.Settings.FixedSurcharge = 5
	base := media.AdPlan{Kind: media.AdTemplate, VoiceChars: 300}
	enhanced := base
	enhanced.ClipUSD, enhanced.Enhanced = 0.50, true
	b, _ := adCredits(reg, base)
	e, _ := adCredits(reg, enhanced)
	if e-b != reg.CostCredits(0.50) || e <= b {
		t.Fatalf("owner scenes added %d credits, want %d", e-b, reg.CostCredits(0.50))
	}
}

// The remix of an owner's clip tells the model the clip's length, cuts and frames.
func TestRemixClipUser(t *testing.T) {
	u := remixClipUser(24, 3, 6, "fast cuts")
	for _, want := range []string{"24 seconds", "3 hard cuts", "6 pictures", "fast cuts", "TACTICS:"} {
		if !strings.Contains(u, want) {
			t.Errorf("missing %q in %q", want, u)
		}
	}
}
