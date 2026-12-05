package team

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

func storiesJSON(list ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"stories": list})
	return string(b)
}

var achieng = map[string]any{"name": "Achieng", "role": "the shop owner", "look": "Kenyan woman in her forties, kitenge apron", "voice": "Female"}

func storyRaw(title, offering, genre, premise string, episodes int, cast ...map[string]any) map[string]any {
	return map[string]any{"title": title, "offering": offering, "genre": genre, "premise": premise, "episodes": episodes,
		"cast": cast, "beats": []string{"The internet drops in the December rush", "A rival opens next door", "Sales come back", "x", "y", "z"},
		"cta": "Book a demo on WhatsApp", "audience": "shop owners", "why_today": "The festive rush is here."}
}

const premise = "A shop owner loses sales every time the internet drops, until her till keeps selling offline."

func TestCleanStoryIdeas(t *testing.T) {
	allowed := []string{"POS System", "Tech Explorers"}
	raw := "Here: " + storiesJSON(
		storyRaw("The shop that never closes", "pos system", "Thriller", premise+" — for real.", 4, achieng,
			map[string]any{"name": "", "role": "nobody"}, map[string]any{"name": "Otieno", "role": "her rival", "voice": "robot"}),
		storyRaw("Unknown offering", "Aloe gel", "drama", premise, 4, achieng),
		storyRaw("No cast", "POS System", "comedy", premise+" Again.", 4),
		storyRaw("Short premise", "POS System", "comedy", "Too short.", 4, achieng),
		storyRaw("Same premise", "POS System", "comedy", premise+" — for real.", 4, achieng),
		storyRaw("", "Tech Explorers", "comedy", "A bored ten year old turns the school holiday into a game he builds himself.", 12, achieng),
		storyRaw("Blocked", "POS System", "drama", "A guaranteed cure for slow sales, told over four weeks in one shop.", 4, achieng),
	)
	out := cleanStoryIdeas(raw, allowed, 5, func(s string) bool { return !strings.Contains(s, "guaranteed") })
	if len(out) != 2 {
		t.Fatalf("kept %d story ideas, want 2: %+v", len(out), out)
	}
	first := out[0]
	if first.Format != FormatStory || first.Offering != "POS System" || first.Story == nil || first.Prompt != first.Story.Premise {
		t.Fatalf("first idea = %+v", first)
	}
	s := first.Story
	if s.Genre != "drama" || s.Episodes != 4 || strings.Contains(s.Premise, "—") {
		t.Errorf("genre, episodes or dash not fitted: %+v", s)
	}
	if len(s.Cast) != 2 || s.Cast[0].Voice != "female" || s.Cast[1].Voice != "" {
		t.Errorf("cast not fitted: %+v", s.Cast)
	}
	if len(s.Beats) != 4 || s.CTA != "Book a demo on WhatsApp" {
		t.Errorf("beats or cta not fitted: %+v", s)
	}
	if out[1].Title != "Story: Tech Explorers" || out[1].Story.Episodes != 4 || out[1].Story.Genre != "comedy" {
		t.Errorf("second idea = %+v", out[1])
	}
	if got := cleanStoryIdeas("not json", allowed, 2, nil); got != nil {
		t.Errorf("bad json kept %+v", got)
	}
}

func TestTodayPromptsAddsStoryIdeasWhenAsked(t *testing.T) {
	calls := 0
	r, _ := newRuntime(promptopt.TaskSpec{}, func(sys, u string) string {
		calls++
		if strings.Contains(sys, "STORY SERIES") {
			if !strings.Contains(u, "Shea Butter Body Lotion") || !strings.Contains(u, "SEASON:") {
				t.Errorf("story ideas miss the day's facts:\n%s", u)
			}
			return storiesJSON(storyRaw("The lotion that saved the wedding", "Shea Butter Body Lotion", "romance",
				"A bride's skin flares the week of her wedding, and her sister's homemade shea lotion saves the day.", 3, achieng))
		}
		return ideasJSON(idea("Lotion gift", "video", "Shea Butter Body Lotion", "gift idea", strings.Replace(longPrompt, "Tech Explorers", "Shea Butter Body Lotion", 1)))
	}, nil)
	req := TodayRequest{TenantID: uuid.New(), Date: "2026-12-04", Count: 3, StoryCount: 2,
		Offerings: []TodayOffering{{Name: "Shea Butter Body Lotion", BestSeller: true}}}
	res, err := r.TodayPrompts(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(res.Prompts) != 2 || res.Prompts[1].Format != FormatStory || res.Prompts[1].Story.Genre != "romance" {
		t.Fatalf("calls %d, prompts %+v", calls, res.Prompts)
	}

	calls = 0
	req.StoryCount = 0
	if res, err := r.TodayPrompts(context.Background(), req); err != nil || calls != 1 || len(res.Prompts) != 1 {
		t.Errorf("without story_count: calls %d, %+v, %v", calls, res, err)
	}
	calls = 0
	req.StoryCount, req.Shared, req.BusinessType = 2, true, "flp"
	if _, err := r.TodayPrompts(context.Background(), req); calls != 1 {
		t.Errorf("a shared set asked for story ideas: calls %d, %v", calls, err)
	}
}
