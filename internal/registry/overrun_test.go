package registry

import "testing"

// The cost floor charges what the real provider cost needs on top of the price already taken,
// priced with the same CostCredits formula every path uses.
func TestOverrunTopsUpToTheRealCost(t *testing.T) {
	r := Defaults()
	cases := []struct {
		name    string
		charged int
		usd     float64
		want    int
	}{
		{"covered", 1, 0.0093, 0},              // hadia's storyboard on Soul v2: 1 credit covers it
		{"fallback stills", 1, 0.245, 7},       // seven stills on the fal fallback: 8 credits of cost
		{"nothing charged stays free", 0, 1, 0}, // free or exempt work is never topped up
		{"no cost", 3, 0, 0},
	}
	for _, c := range cases {
		got := r.Overrun(c.charged, c.usd)
		if got != c.want {
			t.Errorf("%s: Overrun(%d, %v) = %d, want %d", c.name, c.charged, c.usd, got, c.want)
		}
		if c.charged > 0 && got > 0 && c.charged+got != r.CostCredits(c.usd) {
			t.Errorf("%s: charged plus top-up %d is not CostCredits %d", c.name, c.charged+got, r.CostCredits(c.usd))
		}
	}
}

func TestCostFloorCanBeSwitchedOff(t *testing.T) {
	r, err := Merge(Defaults(), `{"settings":{"cost_floor":false}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Overrun(1, 5); got != 0 {
		t.Fatalf("cost floor off: Overrun = %d, want 0", got)
	}
	// An override that only touches other settings keeps the floor on.
	r, err = Merge(Defaults(), `{"settings":{"fx_rate":130}}`)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Settings.CostFloor {
		t.Fatal("cost floor dropped by an unrelated override")
	}
}

func TestPriceFallsBackForAMissingOutput(t *testing.T) {
	r := Defaults()
	if got := r.Price(AgentRun, 9); got != 1 {
		t.Fatalf("agent run price = %d, want 1", got)
	}
	if got := r.Price("no_such_output", 1); got != 1 {
		t.Fatalf("missing output price = %d, want the fallback 1", got)
	}
}
