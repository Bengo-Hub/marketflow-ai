package media

import (
	"strings"
	"testing"
)

// Every generated advertising still, clip and poster scene carries the look rules (look.go); a UGC
// still keeps its own candid phone look.
func TestLookRulesReachEveryGeneratedPicture(t *testing.T) {
	if p := StillPrompt("1080x1920", "", "a mother pours juice at a kitchen table"); !strings.Contains(p, "Warm natural light from one side") {
		t.Errorf("advertising still lacks the light rule: %s", p)
	}
	if p := StillPrompt("1080x1920", DeliveryUGC, "a mother pours juice"); strings.Contains(p, adLook) {
		t.Errorf("a UGC still keeps its phone look: %s", p)
	}
	if p := clipPrompt("slow push-in on the bottle"); !strings.Contains(p, "label towards the camera") {
		t.Errorf("clip lacks product handling: %s", p)
	}
	if p := posterScenePrompt(PosterRequest{Prompt: "A bottle of aloe juice on a kitchen counter"}); !strings.Contains(p, "Premium key-visual styling") ||
		!strings.Contains(p, "real ingredients") {
		t.Errorf("poster scene lacks the key-visual styling: %s", p)
	}
}
