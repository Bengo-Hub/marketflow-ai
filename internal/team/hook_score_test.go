package team

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/decide"
)

func TestHeuristicHookScore(t *testing.T) {
	facts := "Shea Butter Body Lotion, KES 850"
	strong := heuristicHookScore("Why does your skin crack every July?", "Shea Butter Body Lotion", facts, 45)
	stock := heuristicHookScore("Introducing our amazing new lotion for everyone who wants better skin this season and beyond.", "Shea Butter Body Lotion", facts, 45)
	fake := heuristicHookScore("Only 3 left: why does your skin crack?", "Shea Butter Body Lotion", facts, 45)
	backed := heuristicHookScore("Only 3 left: why does your skin crack?", "Shea Butter Body Lotion", facts+"\nStock: 3 left", 45)

	if strong.Source != HookSourceHeuristic || strong.Score <= stock.Score {
		t.Fatalf("a short question beats a long stock opener: %+v vs %+v", strong, stock)
	}
	if strong.Curiosity <= stock.Curiosity || strong.Stop <= stock.Stop || strong.Clarity <= stock.Clarity {
		t.Fatalf("each part ranks the stock opener lower: %+v vs %+v", strong, stock)
	}
	if fake.Honesty != 0 || fake.Score >= strong.Score {
		t.Fatalf("invented stock is dishonest and never wins: %+v", fake)
	}
	if backed.Honesty != 1 {
		t.Fatalf("stock the facts give is honest: %+v", backed)
	}
	for _, h := range []HookScore{strong, stock, fake, backed} {
		for _, p := range []float64{h.Stop, h.Curiosity, h.Clarity, h.Honesty, h.Score} {
			if p < 0 || p > 1 {
				t.Fatalf("parts stay within 0 and 1: %+v", h)
			}
		}
	}
}

// hookDecider answers every hook question with a fixed score per hook, or fails.
type hookDecider struct {
	scores map[string]float64 // hook id -> score 0..2
	err    error
	calls  int
	wait   time.Duration
}

func (d *hookDecider) Decide(ctx context.Context, name, _ string, qs map[string]decide.Question) (decide.Answers, decide.Usage, error) {
	d.calls++
	if d.wait > 0 {
		select {
		case <-time.After(d.wait):
		case <-ctx.Done():
			return nil, decide.Usage{}, ctx.Err()
		}
	}
	if d.err != nil {
		return nil, decide.Usage{}, d.err
	}
	out := decide.Answers{}
	for id := range qs {
		hook := id[:strings.Index(id, "_")]
		out[id] = decide.Answer{Type: decide.KindScore, Score: d.scores[hook], Confidence: 1}
	}
	return out, decide.Usage{Adapter: "jev"}, nil
}

func hookRuntime(d *hookDecider, budget time.Duration) *Runtime {
	r := &Runtime{logger: zap.NewNop(), hookCfg: HookScoreConfig{Budget: budget, Margin: 0.15}}
	if d != nil {
		r.decider = d
	}
	return r
}

func TestScoreHooksUsesTheModel(t *testing.T) {
	d := &hookDecider{scores: map[string]float64{"h1": 0, "h2": 2}}
	r := hookRuntime(d, time.Second)
	got := r.scoreHooks(context.Background(), []string{"Why does your skin crack?", "Dry skin after work?", " "}, "Lotion", "", 45)
	if len(got) != 2 || d.calls != 1 {
		t.Fatalf("one call for the two real hooks: %d calls, %+v", d.calls, got)
	}
	if got[0].Source != HookSourceModel || got[1].Score != 1 || got[0].Score >= got[1].Score {
		t.Fatalf("model scores: %+v", got)
	}
	// The model never makes a dishonest hook honest.
	d.scores["h1"] = 2
	got = r.scoreHooks(context.Background(), []string{"Only 2 left, hurry!"}, "Lotion", "Lotion KES 850", 45)
	if got[0].Honesty != 0 {
		t.Fatalf("the deterministic honesty check caps the model: %+v", got[0])
	}
}

func TestScoreHooksFallsBackToTheHeuristic(t *testing.T) {
	hooks := []string{"Why does your skin crack?", "Introducing our lotion."}
	want := []HookScore{heuristicHookScore(hooks[0], "Lotion", "", 45), heuristicHookScore(hooks[1], "Lotion", "", 45)}
	cases := []struct {
		name   string
		d      *hookDecider
		budget time.Duration
		ctx    func() (context.Context, context.CancelFunc)
		calls  int
	}{
		{"no decider", nil, time.Second, nil, 0},
		{"scoring off", &hookDecider{}, 0, nil, 0},
		{"model down", &hookDecider{err: errors.New("jev 503")}, time.Second, nil, 1},
		{"model too slow", &hookDecider{wait: time.Second}, 50 * time.Millisecond, nil, 1},
		{"no time left in the script", &hookDecider{}, time.Second, func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), time.Second)
		}, 0},
	}
	for _, c := range cases {
		ctx, cancel := context.Background(), context.CancelFunc(func() {})
		if c.ctx != nil {
			ctx, cancel = c.ctx()
		}
		start := time.Now()
		got := hookRuntime(c.d, c.budget).scoreHooks(ctx, hooks, "Lotion", "", 45)
		cancel()
		if time.Since(start) > 500*time.Millisecond {
			t.Errorf("%s: the fallback starts inside the budget, took %s", c.name, time.Since(start))
		}
		if c.d != nil && c.d.calls != c.calls {
			t.Errorf("%s: %d decide calls, want %d", c.name, c.d.calls, c.calls)
		}
		if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("%s: heuristic scores, marked as such: %+v", c.name, got)
		}
	}
	// A fallback is never kept: the next script asks the model again and gets its answer.
	d := &hookDecider{err: errors.New("down")}
	r := hookRuntime(d, time.Second)
	if got := r.scoreHooks(context.Background(), hooks, "Lotion", "", 45); got[0].Source != HookSourceHeuristic {
		t.Fatalf("first: %+v", got)
	}
	d.err, d.scores = nil, map[string]float64{"h1": 2, "h2": 0}
	if got := r.scoreHooks(context.Background(), hooks, "Lotion", "", 45); got[0].Source != HookSourceModel {
		t.Fatalf("the model is asked again after a fallback: %+v", got)
	}
}

func TestApplyBestHook(t *testing.T) {
	script := func() *VideoScript {
		return &VideoScript{Scenes: []Scene{{ID: "s1", Voiceover: "[warm] Dry skin after work? Shea lotion, KES 850."}}}
	}
	cases := []struct {
		name     string
		scores   []float64
		wantOpen string
		chosen   int
		note     bool
	}{
		{"best clearly higher replaces the opening", []float64{0.4, 0.8}, "[warm] Why does your skin crack in July? Shea lotion, KES 850.", 1, true},
		{"best only slightly higher keeps the writer's pick", []float64{0.7, 0.8}, "[warm] Dry skin after work? Shea lotion, KES 850.", 0, false},
		{"writer's pick is best", []float64{0.9, 0.5}, "[warm] Dry skin after work? Shea lotion, KES 850.", 0, false},
	}
	for _, c := range cases {
		v := script()
		scores := []HookScore{{Hook: "Dry skin after work?", Score: c.scores[0]}, {Hook: "Why does your skin crack in July?", Score: c.scores[1]}}
		f := applyBestHook(v, scores, 0.15)
		if v.Scenes[0].Voiceover != c.wantOpen {
			t.Errorf("%s: opening %q, want %q", c.name, v.Scenes[0].Voiceover, c.wantOpen)
		}
		if (f != nil) != c.note {
			t.Errorf("%s: note %+v", c.name, f)
		}
		for i, s := range scores {
			if s.Chosen != (i == c.chosen) {
				t.Errorf("%s: chosen %+v, want hook %d", c.name, scores, c.chosen)
			}
		}
	}
	// The writer's pick is the hook the opening already uses, not always the first.
	v := &VideoScript{Scenes: []Scene{{Voiceover: "Why does your skin crack in July? Shea lotion."}}}
	scores := []HookScore{{Hook: "Dry skin after work?", Score: 0.9}, {Hook: "Why does your skin crack in July?", Score: 0.5}}
	if f := applyBestHook(v, scores, 0.15); f == nil || !strings.HasPrefix(v.Scenes[0].Voiceover, "Dry skin after work?") || !scores[0].Chosen {
		t.Fatalf("the second hook was the pick and is replaced: %q %+v", v.Scenes[0].Voiceover, scores)
	}
	if applyBestHook(&VideoScript{}, scores, 0.15) != nil {
		t.Fatal("a script without scenes is left alone")
	}
}

func TestHookScoreConfigFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if cfg, err := HookScoreConfigFromEnv(env(nil)); err != nil || cfg != DefaultHookScoreConfig() {
		t.Fatalf("defaults: %+v %v", cfg, err)
	}
	cfg, err := HookScoreConfigFromEnv(env(map[string]string{"MF_HOOK_SCORE_BUDGET": "1m", "MF_HOOK_SWAP_MARGIN": "0.3"}))
	if err != nil || cfg.Budget != maxHookBudget || cfg.Margin != 0.3 {
		t.Fatalf("capped budget and margin: %+v %v", cfg, err)
	}
	if cfg, _ := HookScoreConfigFromEnv(env(map[string]string{"MF_HOOK_SCORE_BUDGET": "off"})); cfg.Budget != 0 {
		t.Fatalf("off: %+v", cfg)
	}
	cfg, err = HookScoreConfigFromEnv(env(map[string]string{"MF_HOOK_SCORE_BUDGET": "soon", "MF_HOOK_SWAP_MARGIN": "2"}))
	if err == nil || cfg != DefaultHookScoreConfig() {
		t.Fatalf("bad values keep the defaults and report: %+v %v", cfg, err)
	}
}

func TestScoreHeadlinesPicksTheBest(t *testing.T) {
	d := &hookDecider{scores: map[string]float64{"h1": 0, "h2": 2, "h3": 1}}
	r := hookRuntime(d, time.Second)
	scores, best := r.ScoreHeadlines(context.Background(), []string{"Episode 2", "Why did Amina lock the shop?", "The shop story"}, "Shop", "")
	if best != 1 || !scores[1].Chosen || scores[0].Chosen {
		t.Fatalf("best=%d scores=%+v", best, scores)
	}
	// Model down: the heuristic scores the variants, never failing.
	d.err = errors.New("down")
	scores, best = r.ScoreHeadlines(context.Background(), []string{"Introducing our shop.", "Why did Amina lock the shop?"}, "Shop", "")
	if best != 1 || scores[best].Source != HookSourceHeuristic {
		t.Fatalf("heuristic best=%d scores=%+v", best, scores)
	}
	if _, best := r.ScoreHeadlines(context.Background(), nil, "Shop", ""); best != -1 {
		t.Fatal("nothing to score gives -1")
	}
	var nilRuntime *Runtime
	if _, best := nilRuntime.ScoreHeadlines(context.Background(), []string{"a b c"}, "", ""); best != -1 {
		t.Fatal("a nil runtime scores nothing")
	}
}
