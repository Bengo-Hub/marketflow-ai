package media

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	epHailuo = "fal-ai/minimax/hailuo-2.3-fast/standard/image-to-video"
	epH3     = "minimax/h3/image-to-video"
	epTurbo  = "minimax/h3-max-turbo/image-to-video"
	epFlash  = "bytedance/seedance-2.5/flash/image-to-video"
)

func newTestTrials(t *testing.T, f *fakeProviders, maxUSD float64) *ClipTrials {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	clips := NewClips(keysFor("fal"), &trialStore{}, nil, nil)
	return NewClipTrials(clips, NewJobs(rdb, "t", nil), rdb, "t", maxUSD, nil)
}

// trialStore keeps nothing and answers a link, safe for clips stored at the same time.
type trialStore struct{}

func (trialStore) PutClip(_ context.Context, _ uuid.UUID, versionID, _ string) (string, string, int64, error) {
	return versionID, "https://media.example/" + versionID + ".mp4", 1, nil
}

func waitTrial(t *testing.T, tr *ClipTrials) ClipTrial {
	t.Helper()
	for range 300 {
		list, err := tr.List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(list) == 1 && list[0].Status != JobRunning {
			return list[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the comparison did not finish")
	return ClipTrial{}
}

// Each chosen model gets its own request body once, and the finished cost is the models' own.
func TestClipTrialRunsEachModel(t *testing.T) {
	f := newFakeProviders(t)
	f.clip = []byte("clip")
	tr := newTestTrials(t, f, 1)
	paid := make(chan float64, 1)
	started, err := tr.Start(context.Background(), ClipTrialRequest{TenantID: uuid.New(), SceneURL: "https://x/s.jpg", Prompt: "steam rises",
		Endpoints: []string{epH3, epTurbo, epHailuo}}, func(usd float64) { paid <- usd })
	if err != nil {
		t.Fatal(err)
	}
	if started.Status != JobRunning || len(started.Runs) != 3 {
		t.Fatalf("started = %+v", started)
	}
	got := waitTrial(t, tr)
	want := 0.06*5 + 0.04*5 + 0.19
	if got.Status != JobDone || got.CostUSD < want-0.001 || got.CostUSD > want+0.001 {
		t.Fatalf("finished = %+v, want cost %.2f", got, want)
	}
	if usd := <-paid; usd != got.CostUSD {
		t.Fatalf("recorded %.2f, want %.2f", usd, got.CostUSD)
	}
	for _, r := range got.Runs {
		if r.Status != JobDone || !strings.HasPrefix(r.URL, "https://media.example/trial-") {
			t.Errorf("run %+v", r)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.inputs[epH3]["resolution"] != "768P" || f.inputs[epHailuo]["duration"] != "6" || f.calls[epH3] != 1 {
		t.Fatalf("inputs %v calls %v", f.inputs, f.calls)
	}
}

// A model that fails costs nothing and the others still finish.
func TestClipTrialKeepsTheOthersWhenOneFails(t *testing.T) {
	f := newFakeProviders(t)
	f.clip = []byte("clip")
	f.refuseFalPath = "h3-max-turbo"
	tr := newTestTrials(t, f, 1)
	if _, err := tr.Start(context.Background(), ClipTrialRequest{TenantID: uuid.New(), SceneURL: "https://x/s.jpg", Prompt: "p",
		Endpoints: []string{epTurbo, epHailuo}}, nil); err != nil {
		t.Fatal(err)
	}
	got := waitTrial(t, tr)
	if got.Status != JobDone || got.CostUSD != 0.19 || got.Runs[0].Status != JobFailed || got.Runs[0].Error == "" || got.Runs[0].CostUSD != 0 {
		t.Fatalf("finished = %+v", got)
	}
}

// Nothing is sent to a provider when the request is refused.
func TestClipTrialRefusals(t *testing.T) {
	f := newFakeProviders(t)
	tr := newTestTrials(t, f, 1)
	for name, c := range map[string]struct {
		eps  []string
		want error
	}{
		"one model":     {[]string{epH3}, ErrTrialModels},
		"same twice":    {[]string{epH3, epH3}, ErrTrialModels},
		"unknown model": {[]string{epH3, "some/other-model"}, ErrTrialModels},
		"over the cap":  {[]string{epH3, epFlash}, ErrTrialCost},
	} {
		if _, err := tr.Start(context.Background(), ClipTrialRequest{TenantID: uuid.New(), SceneURL: "https://x/s.jpg", Prompt: "p", Endpoints: c.eps}, nil); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("a provider was called: %v", f.calls)
	}
}

func TestLostTrialIsNotRunningForEver(t *testing.T) {
	now := time.Now()
	c := ClipTrial{Status: JobRunning, StartedAt: now.Add(-time.Hour), Runs: []ClipRun{{Status: JobDone}, {Status: JobRunning}}}
	if got := lostTrial(c, now); got.Status != JobDone || got.Runs[1].Status != JobFailed {
		t.Fatalf("%+v", got)
	}
	c.StartedAt, c.Runs = now, []ClipRun{{Status: JobRunning}}
	if got := lostTrial(c, now); got.Status != JobRunning {
		t.Fatalf("a fresh comparison is running: %+v", got)
	}
}

// A clip tier saved with another known model sends that model's body and costs its price.
func TestConfiguredClipTierRunsAsItsModel(t *testing.T) {
	withRouteModels(t, RouteModels{VideoStandard: epH3}, nil)
	f := newFakeProviders(t)
	f.clip = []byte("clip")
	c := NewClips(keysFor("fal"), &trialStore{}, nil, nil)
	src, rt, _, err := c.Animate(context.Background(), ClipRequest{SceneURL: "https://x/s.jpg", Prompt: "steam", Seconds: 5}, t.TempDir()+"/c.mp4")
	if err != nil || src == "" {
		t.Fatal(err)
	}
	if rt.Key != "fal/minimax-h3" || rt.Cost(5) != 0.06*5 || rt.Fallback {
		t.Fatalf("route %+v", rt)
	}
	if in := f.inputs[epH3]; in["resolution"] != "768P" || in["prompt_optimizer"] != nil {
		t.Fatalf("H3 was sent %v", in)
	}
	usd, key, _ := c.QuoteFor(context.Background(), TierStandard, 5, false)
	if key != "fal/minimax-h3" || usd != 0.06*5 {
		t.Fatalf("quote %s %.2f", key, usd)
	}
	// The same model does not appear a second time as a fallback.
	n := 0
	for _, r := range c.order(context.Background(), ScenarioAdClip, TierStandard, 5, false) {
		if r.Key == "fal/minimax-h3" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("H3 is tried %d times", n)
	}
}
