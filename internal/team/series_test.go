package team

import (
	"strings"
	"testing"
)

func TestSeriesTaskHidesTheOffer(t *testing.T) {
	clue := &SeriesPart{Index: 1, Total: 4, Stage: StageClue, Clue: "a covered basket with a question mark", Next: "Clue 2 on Friday", Teaser: "Something is coming"}
	task := seriesTask(clue, "Hadia gift registry")
	for _, want := range []string{"ad 1 of 4", "never say, show or spell \"Hadia gift registry\"", "Clue 2 on Friday", "no purchase", `end card reads "Something is coming"`} {
		if !strings.Contains(task, want) {
			t.Fatalf("clue task misses %q:\n%s", want, task)
		}
	}
	reveal := seriesTask(&SeriesPart{Index: 4, Total: 4, Stage: StageReveal, Launch: "12 December", CTA: "Join the waitlist"}, "Hadia")
	if !strings.Contains(reveal, "reveal") || !strings.Contains(reveal, "12 December") || strings.Contains(reveal, "never say") {
		t.Fatalf("reveal task:\n%s", reveal)
	}
	if seriesTask(nil, "x") != "" {
		t.Fatal("a single ad has no series task")
	}
}

func TestHideOffering(t *testing.T) {
	v := &VideoScript{Hooks: []string{"What is under the cloth?"}, CTA: "Meet the Hadia Registry soon",
		Scenes: []Scene{{Voiceover: "The hadia registry is coming", Caption: "Guess"}}}
	clue := &SeriesPart{Index: 2, Total: 4, Stage: StageClue}
	if !HideOffering(clue, "Hadia Registry", v) {
		t.Fatal("the leak was not found")
	}
	if strings.Contains(strings.ToLower(v.CTA+v.Scenes[0].Voiceover), "hadia registry") {
		t.Fatalf("name left in %q / %q", v.CTA, v.Scenes[0].Voiceover)
	}
	if HideOffering(&SeriesPart{Stage: StageReveal}, "Hadia Registry", &VideoScript{CTA: "Hadia Registry"}) {
		t.Fatal("the reveal names the product")
	}
}

func TestSeriesSecondsAndApproach(t *testing.T) {
	if seriesSeconds(30) != 10 || seriesSeconds(8) != 8 || seriesSeconds(15) != 15 {
		t.Fatal("series seconds")
	}
	if seriesApproach(&SeriesPart{Stage: StageReveal}) != "teaser-reveal" || seriesApproach(&SeriesPart{Stage: StageClue}) != "teaser-clue" {
		t.Fatal("series approach")
	}
}

func TestAudienceLine(t *testing.T) {
	if got := audienceLine("New mothers"); got != "Audience: New mothers.\n" {
		t.Fatalf("%q", got)
	}
	got := audienceLine("Brides to be; Corporate HR; ")
	if !strings.HasPrefix(got, "Audiences: Brides to be; Corporate HR.") || !strings.Contains(got, "share") {
		t.Fatalf("%q", got)
	}
	if audienceLine(" ") != "" {
		t.Fatal("empty")
	}
}

func TestHashtag(t *testing.T) {
	for in, want := range map[string]string{"#Gift Registry": "#GiftRegistry", "nairobi": "#nairobi", "#2026": "", "#zawadi_KE!": "#zawadi_KE"} {
		if got := Hashtag(in); got != want {
			t.Errorf("Hashtag(%q) = %q, want %q", in, got, want)
		}
	}
}
