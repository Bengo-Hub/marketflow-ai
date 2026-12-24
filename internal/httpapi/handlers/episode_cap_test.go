package handlers

import "testing"

func TestCapUSD(t *testing.T) {
	for _, c := range []struct{ platform, episode, want float64 }{{2, 0, 2}, {2, 4, 2}, {6, 4, 4}, {0, 4, 4}, {0, 0, 0}} {
		if got := capUSD(c.platform, c.episode); got != c.want {
			t.Errorf("capUSD(%v, %v) = %v, want %v", c.platform, c.episode, got, c.want)
		}
	}
}

// The owner's raise lifts one video's ceiling, never past the platform's maximum.
func TestWithBudget(t *testing.T) {
	for _, c := range []struct{ ceiling, budget, most, want float64 }{{2, 0, 25, 2}, {2, 4.5, 25, 4.5}, {2, 1, 25, 2}, {2, 100, 25, 25}, {2, 30, 40, 30}, {2, 60, 40, 40}} {
		if got := withBudget(c.ceiling, c.budget, c.most); got != c.want {
			t.Errorf("withBudget(%v, %v, %v) = %v, want %v", c.ceiling, c.budget, c.most, got, c.want)
		}
	}
}
