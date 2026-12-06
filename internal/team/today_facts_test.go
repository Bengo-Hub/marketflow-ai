package team

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

// An idea may use only prices, offers and deadlines the business gave. On 2026-12-06 one came with
// "price KES 2,500", "free delivery" and "Order before Dec 15", none of them real.
func TestTodayPromptsDropInventedPricesOffersAndDeadlines(t *testing.T) {
	base := strings.Replace(longPrompt, "Tech Explorers", "Shea Butter Body Lotion", 1)
	r, _ := newRuntime(promptopt.TaskSpec{}, func(_, _ string) string {
		return ideasJSON(
			idea("Invented price", "poster", "Shea Butter Body Lotion", "price", base+" Show the price KES 2,500."),
			idea("Invented delivery", "poster", "Shea Butter Body Lotion", "delivery", base+" Mention free delivery."),
			idea("Invented deadline", "poster", "Shea Butter Body Lotion", "deadline", base+" Order before Dec 15."),
			idea("Real price", "video", "Shea Butter Body Lotion", "real", base+" Show the price KES 850."),
		)
	}, nil)
	res, err := r.TodayPrompts(context.Background(), TodayRequest{TenantID: uuid.New(), Date: "2026-12-04", Count: 4,
		Offerings: []TodayOffering{{Name: "Shea Butter Body Lotion", Price: "KES 850"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Prompts) != 1 || res.Prompts[0].Title != "Real price" {
		t.Fatalf("kept %+v, want only the idea with the real price", res.Prompts)
	}
}

func TestInventedOffer(t *testing.T) {
	facts := "POS System | 14-day free trial. Intake closes: register by 20 January."
	for s, want := range map[string]bool{
		"Start your 14-day free trial.":          false,
		"Register by 20 January.":                false,
		"Order before Dec 15.":                   true,
		"Book until 3rd March":                   true,
		"Get 20% off today.":                     true,
		"Only KES 999 a month.":                  true,
		"Filmed before Christmas in the shop.":   false,
		"Show a shop owner before opening time.": false,
	} {
		if got := inventedOffer(s, facts) != ""; got != want {
			t.Errorf("inventedOffer(%q) = %v, want %v", s, got, want)
		}
	}
}
