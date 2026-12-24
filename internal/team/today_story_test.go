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
	out := cleanStoryIdeas(raw, allowed, 5, false, func(s string) bool { return !strings.Contains(s, "guaranteed") })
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
	if got := cleanStoryIdeas("not json", allowed, 2, false, nil); got != nil {
		t.Errorf("bad json kept %+v", got)
	}
}

// A business's own story ideas never carry the shared set's marks; the shared Forever set's do.
func TestCleanStoryIdeasSharedMarks(t *testing.T) {
	allowed := []string{"Aloe Vera Gel"}
	marked := storyRaw("The gel at {{business}}", "Aloe Vera Gel", "drama",
		"A mother in {{place}} finds the burn gel her own mother used, at {{business}}, the week her son burns his hand.", 4, achieng)
	raw := storiesJSON(marked)
	if got := cleanStoryIdeas(raw, allowed, 2, false, nil); len(got) != 0 {
		t.Fatalf("a business's own set kept a marked idea: %+v", got)
	}
	got := cleanStoryIdeas(raw, allowed, 2, true, nil)
	if len(got) != 1 || !strings.Contains(got[0].Story.Premise, "{{business}}") || !strings.Contains(got[0].Title, "{{business}}") {
		t.Fatalf("the shared set lost its marked idea: %+v", got)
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
	// The shared Forever set gets story ideas too (owner, 2026-12-24), told to leave the
	// distributor's name and town as marks.
	calls = 0
	sharedRule := false
	r, _ = newRuntime(promptopt.TaskSpec{}, func(sys, u string) string {
		calls++
		if strings.Contains(sys, "STORY SERIES") {
			sharedRule = strings.Contains(sys, "{{business}}") && strings.Contains(sys, "{{place}}")
			return storiesJSON(storyRaw("Glow at {{business}}", "Shea Butter Body Lotion", "romance",
				"A bride's skin flares the week of her wedding, and the lotion from {{business}} saves the day.", 3, achieng))
		}
		return ideasJSON(idea("Lotion gift", "video", "Shea Butter Body Lotion", "gift idea", strings.Replace(longPrompt, "Tech Explorers", "Shea Butter Body Lotion", 1)))
	}, nil)
	req.StoryCount, req.Shared, req.BusinessType = 2, true, "flp"
	res, err = r.TodayPrompts(context.Background(), req)
	if err != nil || calls != 2 || !sharedRule || len(res.Prompts) != 2 || res.Prompts[1].Format != FormatStory {
		t.Fatalf("shared set: calls %d, shared rule %v, prompts %+v, %v", calls, sharedRule, res, err)
	}
	if !strings.Contains(res.Prompts[1].Story.Premise, "{{business}}") {
		t.Errorf("the shared story idea lost its mark: %+v", res.Prompts[1].Story)
	}
}
