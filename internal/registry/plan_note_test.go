package registry

import (
	"strings"
	"testing"
)

// The below-minimum note shows the sum with the days the owner chose (owner, 2026-12-03:
// KES 2,500 for 2 days on TikTok read as if the plan had used 7 days).
func TestBudgetNoteShowsTheSum(t *testing.T) {
	p, err := Defaults().Plan(PlanInput{AdBudgetKES: 2500, Days: 2, Platforms: []string{"tiktok"}, CreditsAvailable: 100, HasPlan: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Days != 2 || p.MaxLiveAds != 0 || len(p.Notes) == 0 {
		t.Fatalf("plan = %+v", p)
	}
	note := p.Notes[0]
	for _, want := range []string{"KES 2,500 over 2 days", "about KES 1,250 a day", "KES 2,600 a day", "at least KES 5,200 for 2 days", "drop tiktok"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note %q misses %q", note, want)
		}
	}
	if kesAmount(999.6) != "1,000" || dayWord(1) != "day" {
		t.Fatal("helpers")
	}
}
