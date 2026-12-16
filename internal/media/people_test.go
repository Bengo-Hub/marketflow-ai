package media

import (
	"strings"
	"testing"
)

// The market's people reach every prompt with people in it (owner, 2026-12-05: a Kenyan brand's
// storyboard came back with white people because no prompt named the market).
func TestPeopleLineReachesEveryPrompt(t *testing.T) {
	who := Who{Audience: "shop owners", People: "Black Kenyan"}
	want := "Everyone in view is Black Kenyan"
	if p := StillPrompt("1080x1920", "", withStillCues("a cashier at the till", nil, who)); !strings.Contains(p, want) {
		t.Fatalf("still: %s", p)
	}
	if p := StillPrompt("1080x1920", DeliveryUGC, withStillCues("a cashier at the till", nil, who)); !strings.Contains(p, want) || strings.Contains(p, "East African") {
		t.Fatalf("ugc still: %s", p)
	}
	if p := clipPrompt(withBrandCues("slow push in on the cashier", nil, who)); !strings.Contains(p, want) {
		t.Fatalf("clip: %s", p)
	}
	if p := posterScenePrompt(PosterRequest{Prompt: "a busy shop", People: "Black Kenyan"}); !strings.Contains(p, want) {
		t.Fatalf("poster: %s", p)
	}
	if p := productScenePrompt("1080x1080", "", "on a counter", nil, who); !strings.Contains(p, want) {
		t.Fatalf("product scene: %s", p)
	}
}

func TestPeopleLineEmptyAddsNothing(t *testing.T) {
	if got := withStillCues("a till", nil, Who{People: "  "}); got != "a till" {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(posterScenePrompt(PosterRequest{Prompt: "a shop"}), "Everyone in view") {
		t.Fatal("poster names people with none given")
	}
}

func TestActorFor(t *testing.T) {
	cases := []struct{ desc, people, want string }{
		{"", "", DefaultActor},
		{"a pharmacist in a white coat", "", "a pharmacist in a white coat"},
		{"", "Black Kenyan", "a friendly Black Kenyan presenter in their thirties, smart casual clothes"},
		{"a Black Kenyan nurse", "Black Kenyan", "a Black Kenyan nurse"},
		{"a pharmacist in a white coat", "Black Kenyan", "a pharmacist in a white coat, Black Kenyan in appearance"},
	}
	for _, c := range cases {
		if got := actorFor(c.desc, c.people); got != c.want {
			t.Errorf("actorFor(%q, %q) = %q, want %q", c.desc, c.people, got, c.want)
		}
	}
}
