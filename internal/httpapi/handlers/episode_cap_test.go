package handlers

import "testing"

func TestCapUSD(t *testing.T) {
	for _, c := range []struct{ platform, episode, want float64 }{{2, 0, 2}, {2, 4, 2}, {6, 4, 4}, {0, 4, 4}, {0, 0, 0}} {
		if got := capUSD(c.platform, c.episode); got != c.want {
			t.Errorf("capUSD(%v, %v) = %v, want %v", c.platform, c.episode, got, c.want)
		}
	}
}

// The owner's raise lifts one video's ceiling, never past the hard bound.
func TestWithBudget(t *testing.T) {
	for _, c := range []struct{ ceiling, budget, want float64 }{{2, 0, 2}, {2, 4.5, 4.5}, {2, 1, 2}, {2, 100, maxRaisedBudgetUSD}} {
		if got := withBudget(c.ceiling, c.budget); got != c.want {
			t.Errorf("withBudget(%v, %v) = %v, want %v", c.ceiling, c.budget, got, c.want)
		}
	}
}
