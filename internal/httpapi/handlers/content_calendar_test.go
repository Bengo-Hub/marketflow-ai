package handlers

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/team"
)

func TestPlannerTextNamesWeekOfferingsAndResults(t *testing.T) {
	got := plannerText(contentCalendarRequest{WeekStart: "2026-12-07", Platforms: []string{"facebook", "tiktok"},
		Learnings: []string{"Presenter videos brought leads at KES 90 each"}, Notes: "No discounts", Ideas: []string{"Coding at 8: a parent sees the first app"}},
		[]string{"Python for kids", "Robotics club"})
	for _, want := range []string{"Monday 2026-12-07", "Python for kids; Robotics club", "facebook, tiktok",
		"Presenter videos brought leads", "No discounts", "ad candidates", "Ideas already suggested", "Coding at 8"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

func TestCalendarOfTakesTheCalendarStep(t *testing.T) {
	cal, _ := json.Marshal(team.ContentCalendar{Items: []team.CalendarItem{{Day: "Mon", Hook: "h", Offering: "Python for kids", AdCandidate: true}}})
	res := &team.Result{Route: team.RouteDone, Steps: []team.Step{
		{Contract: "answer", Text: "x"},
		{Contract: "content_calendar", Output: cal},
	}}
	got, ok := calendarOf(res)
	if !ok || len(got.Items) != 1 || got.Items[0].Offering != "Python for kids" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	if _, ok := calendarOf(&team.Result{Route: team.RouteClarify}); ok {
		t.Fatal("a clarifying question is not a calendar")
	}
}

func TestCleanNames(t *testing.T) {
	got := cleanNames([]string{" A ", "a", "", "B", "C"}, 2)
	if len(got) != 2 || got[0] != "A" || got[1] != "B" {
		t.Fatalf("got %v", got)
	}
}
