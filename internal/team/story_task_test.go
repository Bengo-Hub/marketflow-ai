package team

import (
	"strings"
	"testing"
)

// A story episode keeps the cast, builds to a cliffhanger and never sells; the finale resolves
// with the offering and the next step.
func TestStoryTask(t *testing.T) {
	bible := &StoryBible{Premise: "A Kisumu shop owner loses sales when the internet drops", Genre: "drama",
		Cast: []StoryCast{{Name: "Achieng", Role: "the shop owner", Look: "Kenyan woman in her forties", Voice: "female"}}}
	ep := &SeriesPart{Index: 1, Total: 3, Kind: SeriesKindStory, Clue: "The internet drops in the December rush", Next: "Episode 2 on Sat 6 Dec 18:00", Story: bible}
	in := VideoScriptRequest{Series: ep, Seconds: 90, Approach: "story-episode"}
	normalizeStory(&in)
	if ep.Stage != StageEpisode || in.Seconds != 30 || in.Approach != "" {
		t.Fatalf("normalised = %+v %+v", in, ep)
	}
	task := seriesTask(ep, "POS System")
	for _, want := range []string{"episode 1 of 3", "Achieng (the shop owner", "inside two seconds", "cliffhanger", "Episode 2 on Sat 6 Dec", "nothing is sold", "no invented deadline"} {
		if !strings.Contains(task, want) {
			t.Errorf("episode task misses %q:\n%s", want, task)
		}
	}
	if strings.Contains(task, "never say, show or spell") {
		t.Error("a story episode is not a teaser clue")
	}
	fin := &SeriesPart{Index: 3, Total: 3, Kind: SeriesKindStory, CTA: "Book a demo on WhatsApp", Story: bible}
	normalizeStory(&VideoScriptRequest{Series: fin})
	task = seriesTask(fin, "POS System")
	if fin.Stage != StageFinale || !strings.Contains(task, "finale") || !strings.Contains(task, "Book a demo on WhatsApp") || strings.Contains(task, "cliffhanger") {
		t.Fatalf("finale task:\n%s", task)
	}
}
