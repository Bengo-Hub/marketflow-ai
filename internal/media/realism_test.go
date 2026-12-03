package media

import (
	"strings"
	"testing"
)

func TestRealismAddsStreetLineOnlyWithVehicles(t *testing.T) {
	rules := &CueRules{
		Street:  &StreetRules{Match: []string{"matatu", "road"}, Line: "Kenyan roads with registration plates partly hidden."},
		Realism: "Real photo look.",
	}
	street := realismFor(ScriptScene{Visual: "A matatu stops by the shop", Setting: "Kisumu town"}, rules)
	if !strings.Contains(street.Setting, "Kenyan roads") || !strings.Contains(street.Setting, "Real photo look.") {
		t.Fatalf("a scene with vehicles gets both lines: %q", street.Setting)
	}
	inside := realismFor(ScriptScene{Visual: "A woman pours aloe gel in her kitchen"}, rules)
	if strings.Contains(inside.Setting, "Kenyan roads") || inside.Setting != "Real photo look." {
		t.Fatalf("an indoor scene gets the realism line only: %q", inside.Setting)
	}
	again := realismFor(street, rules)
	if again.Setting != street.Setting {
		t.Fatal("applying twice adds nothing")
	}
	// The lines survive the overlay filter that every still and clip prompt runs.
	if got := withSetting("A road", street.Setting); !strings.Contains(got, "registration plates") {
		t.Fatalf("the plate line must not be filtered out: %q", got)
	}
}
