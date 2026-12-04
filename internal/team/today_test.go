package team

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

func TestSeasonNotesDecemberHoliday(t *testing.T) {
	notes := strings.Join(SeasonNotes(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)), "\n")
	for _, want := range []string{"Friday 4 December 2026", "end-of-year holiday", "festive season", "Jamhuri Day is in 8 days", "Christmas Day is in 21 days"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes miss %q:\n%s", want, notes)
		}
	}
	if strings.Contains(notes, "Valentine") {
		t.Errorf("an event more than three weeks away was listed:\n%s", notes)
	}
}

func TestSeasonNotesAcrossYearEndAndMovingDays(t *testing.T) {
	notes := strings.Join(SeasonNotes(time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)), "\n")
	if !strings.Contains(notes, "New Year's Day is in 4 days") || !strings.Contains(notes, "month end") {
		t.Errorf("year end notes wrong:\n%s", notes)
	}
	if got := easterSunday(2026).Format("2006-01-02"); got != "2026-04-05" {
		t.Errorf("Easter 2026 = %s", got)
	}
	if got := lastWeekday(2026, time.November, time.Friday).Format("2006-01-02"); got != "2026-11-27" {
		t.Errorf("Black Friday 2026 = %s", got)
	}
	if got := nthWeekday(2026, time.May, time.Sunday, 2).Format("2006-01-02"); got != "2026-05-10" {
		t.Errorf("Mother's Day 2026 = %s", got)
	}
	if strings.Contains(strings.Join(SeasonNotes(time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)), " "), "holiday (") {
		t.Error("a school holiday was listed in March")
	}
}

func idea(title, format, offering, angle, prompt string) TodayPrompt {
	return TodayPrompt{Title: title, Format: format, Offering: offering, Angle: angle, Audience: "parents", WhyToday: "Schools are closed.", Prompt: prompt}
}

func ideasJSON(list ...TodayPrompt) string {
	b, _ := json.Marshal(map[string]any{"ideas": list})
	return string(b)
}

var longPrompt = "Make a 20 second vertical video ad for Tech Explorers for parents whose children are at home for the school holiday, open on a child bored at home, show them building a game, and end with Book a seat on WhatsApp."

func TestCleanTodayIdeas(t *testing.T) {
	allowed := []string{"Tech Explorers: Digital Creativity & Coding (Ages 6-10)", "POS System"}
	raw := "Sure: " + ideasJSON(
		idea("Holiday coding", "Video ad", "tech explorers", "bored at home", longPrompt+" — today."),
		idea("", "image poster", "POS System", "festive rush", strings.Replace(longPrompt, "Tech Explorers", "POS System", 1)),
		idea("Unknown", "video", "Aloe gel", "x", longPrompt),
		idea("Too short", "video", "POS System", "short", "Make a video."),
		idea("Same again", "video", "Tech Explorers: Digital Creativity & Coding (Ages 6-10)", "bored at home", longPrompt+" again"),
		idea("Blocked", "video", "POS System", "claims", longPrompt+" guaranteed"),
	)
	out := cleanTodayIdeas(raw, allowed, 5, false, func(s string) bool { return !strings.Contains(s, "guaranteed") })
	if len(out) != 2 {
		t.Fatalf("kept %d ideas, want 2: %+v", len(out), out)
	}
	if out[0].Offering != allowed[0] || out[0].Format != "video" || strings.Contains(out[0].Prompt, "—") {
		t.Errorf("first idea = %+v", out[0])
	}
	if out[1].Format != "poster" || out[1].Title != "Poster: POS System" {
		t.Errorf("second idea = %+v", out[1])
	}
	if got := cleanTodayIdeas(ideasJSON(idea("t", "video", "POS System", "a", longPrompt+" "+sharedBusiness)), allowed, 3, false, nil); len(got) != 0 {
		t.Errorf("a placeholder reached a business's own idea: %+v", got)
	}
	if got := cleanTodayIdeas(ideasJSON(idea("t", "video", "POS System", "a", strings.Repeat("word ", 200))), allowed, 3, false, nil); len([]rune(got[0].Prompt)) > MaxTodayPromptChars {
		t.Errorf("prompt not clipped: %d", len([]rune(got[0].Prompt)))
	}
}

func TestTodayPromptsOneCallWithSeasonAndOfferings(t *testing.T) {
	var user string
	calls := 0
	r, _ := newRuntime(promptopt.TaskSpec{}, func(sys, u string) string {
		calls++
		user = u
		if !strings.Contains(sys, "Marketing Manager") || !strings.Contains(sys, "Mix the formats") {
			t.Errorf("system prompt misses the team framing:\n%s", sys)
		}
		return ideasJSON(
			idea("Lotion gift", "video", "Shea Butter Body Lotion", "gift idea", strings.Replace(longPrompt, "Tech Explorers", "Shea Butter Body Lotion", 1)),
			idea("Lotion poster", "poster", "Shea Butter Body Lotion", "proof", strings.Replace(longPrompt, "Tech Explorers", "Shea Butter Body Lotion poster", 1)),
		)
	}, nil)
	res, err := r.TodayPrompts(context.Background(), TodayRequest{TenantID: uuid.New(), Date: "2026-12-04", Count: 3,
		Offerings: []TodayOffering{{Name: "Shea Butter Body Lotion", Price: "KES 850", BestSeller: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(res.Prompts) != 2 {
		t.Fatalf("calls %d, prompts %d", calls, len(res.Prompts))
	}
	for _, want := range []string{"[best seller]", "KES 850", "end-of-year holiday", "Shea butter lotion made in Kisumu"} {
		if !strings.Contains(user, want) {
			t.Errorf("facts miss %q", want)
		}
	}
}

func TestTodayPromptsNameOnlyTheBusinessesOwnTown(t *testing.T) {
	r, _ := newRuntime(promptopt.TaskSpec{}, func(sys, u string) string {
		if !strings.Contains(u, "PLACE (the business's own town): Kisumu") || !strings.Contains(sys, "only if it is PLACE") {
			t.Errorf("the town rule or PLACE is missing")
		}
		return ideasJSON(
			idea("Nairobi", "video", "Shea Butter Body Lotion", "wrong town", strings.Replace(longPrompt, "for parents", "for parents in Nairobi", 1)),
			idea("Kisumu", "poster", "Shea Butter Body Lotion", "own town", strings.Replace(longPrompt, "for parents", "for parents in Kisumu", 1)),
		)
	}, nil)
	res, err := r.TodayPrompts(context.Background(), TodayRequest{TenantID: uuid.New(), Date: "2026-12-04", Count: 3, Place: "Kisumu",
		Offerings: []TodayOffering{{Name: "Shea Butter Body Lotion"}}})
	if err != nil || len(res.Prompts) != 1 || res.Prompts[0].Title != "Kisumu" {
		t.Fatalf("got %+v, %v; want only the Kisumu idea", res, err)
	}
	if namesNoOtherTown("Parents in Nairobi CBD", "") || !namesNoOtherTown("Meeting room at Kisumu hub", "Kisumu") || !namesNoOtherTown("a numeric meridian", "") {
		t.Error("town check wrong")
	}
}

func TestTodayPromptsSharedSkipsTenantContextAndRetriesOnce(t *testing.T) {
	calls := 0
	r, _ := newRuntime(promptopt.TaskSpec{}, func(sys, u string) string {
		calls++
		if strings.Contains(u, "Kisumu") {
			t.Error("the shared set read one distributor's brand context")
		}
		if !strings.Contains(sys, sharedBusiness) {
			t.Error("the shared rule is missing")
		}
		return "not json"
	}, nil)
	_, err := r.TodayPrompts(context.Background(), TodayRequest{Shared: true, BusinessType: "flp", Count: 3,
		Offerings: []TodayOffering{{Name: "Forever Aloe Vera Gel"}}})
	if err == nil || calls != 2 {
		t.Fatalf("err %v after %d calls, want ErrNoTodayIdeas after 2", err, calls)
	}
}
