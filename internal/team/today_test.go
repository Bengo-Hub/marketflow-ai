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
	notes := strings.Join(SeasonNotes(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), false), "\n")
	for _, want := range []string{"Friday 4 December 2026", "end-of-year holiday", "festive season", "Jamhuri Day is in 8 days", "Christmas Day is in 21 days"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes miss %q:\n%s", want, notes)
		}
	}
	// Classes and courses are named only to a business that sells them (2026-12-27: they turned a
	// vitamin into a "Forever Kids Course").
	for _, word := range []string{"class", "course", "camp"} {
		if strings.Contains(notes, word) {
			t.Errorf("a business that sells no learning read %q:\n%s", word, notes)
		}
	}
	if with := strings.Join(SeasonNotes(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC), true), "\n"); !strings.Contains(with, "holiday classes, courses and camps") {
		t.Errorf("a business that sells courses lost its season note:\n%s", with)
	}
	if strings.Contains(notes, "Valentine") {
		t.Errorf("an event more than three weeks away was listed:\n%s", notes)
	}
}

func TestSeasonNotesAcrossYearEndAndMovingDays(t *testing.T) {
	notes := strings.Join(SeasonNotes(time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), false), "\n")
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
	if strings.Contains(strings.Join(SeasonNotes(time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC), true), " "), "holiday (") {
		t.Error("a school holiday was listed in March")
	}
}

// Every month says its Kenyan weather, so December is never written as winter (2026-12-28).
func TestSeasonNotesWeather(t *testing.T) {
	for m := time.January; m <= time.December; m++ {
		notes := strings.Join(SeasonNotes(time.Date(2026, m, 15, 0, 0, 0, 0, time.UTC), false), "\n")
		if kenyaWeather[m] == "" || !strings.Contains(notes, kenyaWeather[m]) || !strings.Contains(notes, "no winter") {
			t.Errorf("%s has no weather note:\n%s", m, notes)
		}
	}
}

// idea is one complete idea as the model writes it; extra goes into a shot, or a poster's picture.
func idea(title, format, offering, angle, extra string) ideaRaw {
	out := ideaRaw{TodayPrompt: TodayPrompt{Title: title, Format: format, Offering: offering, Angle: angle, Audience: "parents of young children", WhyToday: "Schools are closed."}}
	if strings.Contains(format, "poster") {
		out.MediaPlan = MediaPlan{Shape: "vertical", Picture: "a mother and two children at a kitchen table in morning light " + extra,
			Headline: "A calmer holiday morning", Line: "Made for busy homes", CTA: "Message us on WhatsApp"}
		return out
	}
	out.MediaPlan = MediaPlan{Seconds: 30, Shape: "vertical", Opening: "A mother of two at her kitchen table in the morning", Hook: "Bored children again today?",
		Shots: textList{"her hand picks it up from the table " + extra, "the children laugh in the sitting room"}, OnScreen: "Ready today", CTA: "Message us on WhatsApp"}
	return out
}

func ideasJSON(list ...ideaRaw) string {
	b, _ := json.Marshal(map[string]any{"ideas": list})
	return string(b)
}

func TestCleanTodayIdeas(t *testing.T) {
	allowed := []string{"Tech Explorers: Digital Creativity & Coding (Ages 6-10)", "POS System"}
	loose := idea("Too loose", "video", "POS System", "short", "")
	loose.MediaPlan = MediaPlan{Opening: "A shop", CTA: "Buy"}
	raw := "Sure: " + ideasJSON(
		idea("Holiday coding", "Video ad", "tech explorers", "bored at home", "— today."),
		idea("", "image poster", "POS System", "festive rush", ""),
		idea("Unknown", "video", "Aloe gel", "x", ""),
		loose,
		idea("Same again", "video", "Tech Explorers: Digital Creativity & Coding (Ages 6-10)", "bored at home", "again"),
		idea("Blocked", "video", "POS System", "claims", "guaranteed"),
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
	if got := cleanTodayIdeas(ideasJSON(idea("t", "video", "POS System", "a", sharedBusiness)), allowed, 3, false, nil); len(got) != 0 {
		t.Errorf("a placeholder reached a business's own idea: %+v", got)
	}
	// A request that cannot fit the Studio's box is left out, never cut mid-line.
	if got := cleanTodayIdeas(ideasJSON(idea("t", "video", "POS System", "a", strings.Repeat("word ", 200))), allowed, 3, false, nil); len(got) != 0 {
		t.Errorf("an idea too long for the box was kept: %d", len([]rune(got[0].Prompt)))
	}
	// One unreadable idea costs only itself.
	if got := cleanTodayIdeas(`{"ideas":["nonsense",`+strings.TrimPrefix(ideasJSON(idea("ok", "video", "POS System", "a", "")), `{"ideas":[`), allowed, 3, false, nil); len(got) != 1 {
		t.Errorf("kept %d ideas beside an unreadable one, want 1", len(got))
	}
}

// The day's Forever set on 2026-12-27 sold the vitamin Forever Kids as a course: no business is
// given a class, course or workshop it does not sell, and one that sells them keeps its ideas.
func TestTodayPromptsNeverTurnAProductIntoACourse(t *testing.T) {
	bad := idea("Forever Kids Course Promo Video", "video", "Forever Kids", "course", "")
	workshop := idea("Forever Kids moments", "video", "Forever Kids", "workshop", "during the Forever Kids workshops")
	slot := idea("Forever Kids today", "video", "Forever Kids", "slot", "")
	slot.CTA = "Book a class for your child on WhatsApp"
	good := idea("Forever Kids at breakfast", "video", "Forever Kids", "breakfast", "")
	var sys, user string
	r, _ := newRuntime(promptopt.TaskSpec{}, func(s, u string) string {
		sys, user = s, u
		return ideasJSON(bad, workshop, slot, good)
	}, nil)
	res, err := r.TodayPrompts(context.Background(), TodayRequest{Shared: true, BusinessType: "flp", Date: "2026-12-28", Count: 4,
		Offerings: []TodayOffering{{Name: "Forever Kids", Description: "Chewable phytonutrient-rich multivitamins designed for growing children."}}})
	if err != nil || len(res.Prompts) != 1 || res.Prompts[0].Title != "Forever Kids at breakfast" {
		t.Fatalf("kept %+v, %v; want only the breakfast idea", res, err)
	}
	if !strings.Contains(res.Prompts[0].Prompt, "for Forever Kids from "+sharedBusiness) {
		t.Errorf("the distributor's mark is missing: %s", res.Prompts[0].Prompt)
	}
	if !strings.Contains(user, "Chewable phytonutrient-rich") || !strings.Contains(sys, "never turn a product into a course") {
		t.Error("the writer was not told what the product is")
	}
	for _, word := range []string{"holiday classes", "courses for children"} {
		if strings.Contains(sys, word) || strings.Contains(user, word) {
			t.Errorf("the writer still reads another trade's example: %q", word)
		}
	}

	r, _ = newRuntime(promptopt.TaskSpec{}, func(_, u string) string {
		user = u
		course := idea("Coding course for the holiday", "video", "Tech Explorers", "a", "")
		course.CTA = "Book a class on WhatsApp"
		return ideasJSON(course)
	}, nil)
	res, err = r.TodayPrompts(context.Background(), TodayRequest{TenantID: uuid.New(), Date: "2026-12-28", Count: 1,
		Offerings: []TodayOffering{{Name: "Tech Explorers", Description: "A holiday coding course for children aged 6 to 10."}}})
	if err != nil || len(res.Prompts) != 1 || !strings.Contains(user, "holiday classes, courses and camps") {
		t.Fatalf("a business that sells courses lost its idea or its season note: %+v, %v", res, err)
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
			idea("Lotion gift", "video", "Shea Butter Body Lotion", "gift idea", ""),
			idea("Lotion poster", "poster", "Shea Butter Body Lotion", "proof", ""),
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
			idea("Nairobi", "video", "Shea Butter Body Lotion", "wrong town", "in Nairobi"),
			idea("Kisumu", "poster", "Shea Butter Body Lotion", "own town", "in Kisumu"),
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
