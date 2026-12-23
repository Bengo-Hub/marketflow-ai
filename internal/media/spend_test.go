package media

import (
	"errors"
	"strings"
	"testing"
)

// A render that fails after paying for scenes reports what it spent; the owner's message is the
// cause alone.
func TestFailedRenderReportsItsSpend(t *testing.T) {
	outs := []sceneOut{
		{cache: SceneCache{CostUSD: 0.56, SFXCostUSD: 0.004}},
		{cache: SceneCache{CostUSD: 0.28, Reused: true}}, // from the cache: nothing spent now
		{cache: SceneCache{CostUSD: 0.19}},
	}
	err := withSpend(errors.New("media: clip scene s4: fal down"), outs)
	if got := SpentOn(err); got < 0.7539 || got > 0.7541 {
		t.Fatalf("spent %.4f, want 0.754", got)
	}
	if strings.Contains(err.Error(), "USD") || !strings.Contains(err.Error(), "fal down") {
		t.Fatalf("the owner reads the cause only: %q", err.Error())
	}
	if !strings.Contains(err.(*SpentError).Spent(), "USD 0.754") {
		t.Fatal("the log line names the amount")
	}
	if withSpend(err, outs) != err {
		t.Fatal("wrapped once")
	}
	// Nothing spent, or a user error (which costs nothing), stays as it is.
	plain := errors.New("x")
	if withSpend(plain, []sceneOut{{}}) != plain || SpentOn(plain) != 0 {
		t.Fatal("nothing spent: unchanged")
	}
	ue := &UserError{Msg: "shorten the script"}
	if got := withSpend(ue, outs); got != error(ue) {
		t.Fatalf("a user error is never wrapped: %v", got)
	}
	if ProviderMessage(withSpend(errors.New("media: fal down"), outs)) != "fal down" {
		t.Fatal("the provider message is unchanged")
	}
}

// 749a0f79: a USD 2.95 plan, a USD 6 ceiling, and the review asked for four clip redos
// (0.28, 0.28, 0.56, 0.56, then more). At the default share (0.5, USD 1.475) the first three
// fit (1.12) and the fourth, which would make 1.68, is refused.
func TestReviewRedosStayWithinTheirShare(t *testing.T) {
	budget := DefaultReviewRedoShare * 2.95
	spent, made := 0.0, 0
	for _, price := range []float64{0.28, 0.28, 0.56, 0.56, 0.56} {
		if redoRefused(3.0+spent, 6, spent, budget, price) == "" {
			spent += price
			made++
		}
	}
	if made != 3 || spent > budget {
		t.Fatalf("made %d redos for USD %.2f within %.3f", made, spent, budget)
	}
	if why := redoRefused(1.9, 2, 0, 5, 0.19); !strings.Contains(why, "ceiling") {
		t.Fatalf("the per-video ceiling still comes first: %q", why)
	}
	if redoRefused(0, 0, 0, 0, 0.19) == "" {
		t.Fatal("share 0 turns clip redos off")
	}
}

// The review's redos are priced at what the clip really cost, and the share setting is read with
// its bounds.
func TestReviewRedoPriceAndShare(t *testing.T) {
	if redoPrice(0.19, 0.28) != 0.28 || redoPrice(0.56, 0) != 0.56 {
		t.Fatal("a redo costs at least what the clip cost on the route that made it")
	}
	if DefaultRoutePolicy().ReviewRedoShare != 0.5 {
		t.Fatal("default share 0.5")
	}
	for in, want := range map[string]float64{"0.25": 0.25, "0": 0, "2": 2, "3": 0.5, "-1": 0.5, "x": 0.5} {
		if got := PolicyFromSettings(map[string]string{"review_redo_share": in}).ReviewRedoShare; got != want {
			t.Errorf("review_redo_share %q = %v, want %v", in, got, want)
		}
	}
}

// A clip the review cannot pay to make again is shown as its still when the motion made the
// problem (16 December POS ad: high issues kept because a new clip was over the ceiling).
func TestRefusedClipRedoShowsTheStill(t *testing.T) {
	issue := func(kinds ...string) []ReviewIssue {
		var out []ReviewIssue
		for _, k := range kinds {
			out = append(out, ReviewIssue{Kind: k, Severity: "high"})
		}
		return out
	}
	for _, c := range []struct {
		kinds []string
		want  bool
	}{
		{[]string{IssueTextArtefact}, true},
		{[]string{IssueAITell, IssueLogo}, true},
		{[]string{IssueTalkingFace}, true},
		{[]string{IssueLogo, IssueLegibility}, false}, // layout only: the end card's fix, not this one
		{[]string{IssueTextArtefact, IssueWrongBrand}, false},
		{[]string{IssueIrrelevant}, false},
		{nil, false},
	} {
		if got := stillFixes(issue(c.kinds...)); got != c.want {
			t.Errorf("stillFixes(%v) = %v, want %v", c.kinds, got, c.want)
		}
	}
	sc := AdScene{VideoURL: "https://cdn.example/clip.mp4", Seconds: 3.2, AudioURL: "https://cdn.example/v.mp3", StartAt: 1}
	if !asStill(&sc, "https://cdn.example/still.png", issue(IssueTextArtefact)) {
		t.Fatal("not shown as its still")
	}
	if sc.VideoURL != "" || sc.ImageURL != "https://cdn.example/still.png" || sc.StartAt != 0 || sc.Seconds != 3.2 || sc.AudioURL == "" {
		t.Fatalf("scene: %+v", sc)
	}
	kept := AdScene{VideoURL: "https://cdn.example/clip.mp4"}
	if asStill(&kept, "", issue(IssueTextArtefact)) || asStill(&kept, "https://cdn.example/s.png", issue(IssueOffLocation)) || kept.VideoURL == "" {
		t.Fatalf("changed without a still or for a picture problem: %+v", kept)
	}
}
