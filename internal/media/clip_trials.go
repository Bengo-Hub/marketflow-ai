package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// Clip model comparisons (owner, 2026-12-16): the same picture and motion made once on each chosen
// fal model, so a platform owner sees the clips, their cost and their speed side by side on
// Platform > Providers before switching a clip tier. Only models whose request body is known here
// are offered (the fal routes in ClipRoutes), so a comparison never pays for a request the model
// cannot read.

const (
	// ClipTrialSeconds is every comparison's length: the shortest MiniMax H3 makes.
	ClipTrialSeconds = 5
	// DefaultClipTrialMaxUSD caps one comparison's provider cost (MF_MEDIA_TRIAL_MAX_USD).
	DefaultClipTrialMaxUSD = 1.0

	maxTrialModels = 4
	maxTrialsKept  = 20
	trialTTL       = 90 * 24 * time.Hour
	trialBudget    = 15 * time.Minute
	trialStale     = trialBudget + 2*time.Minute
)

// Comparison errors the caller can fix.
var (
	ErrTrialModels = errors.New("media: pick one to four different clip models from the list")
	ErrTrialCost   = errors.New("media: this comparison costs more than the limit")
	ErrTrialFunds  = errors.New("media: the fal.ai balance does not cover this comparison")
)

// ClipCandidate is one model a comparison can run, with what its clip costs.
type ClipCandidate struct {
	Endpoint  string  `json:"endpoint"`
	Route     string  `json:"route"`
	PriceUSD  float64 `json:"price_usd"`
	PerSecond bool    `json:"per_second"`
	// CostUSD is one clip of ClipTrialSeconds.
	CostUSD float64 `json:"cost_usd"`
}

// ClipRun is one model's result in a comparison.
type ClipRun struct {
	Endpoint    string  `json:"endpoint"`
	Route       string  `json:"route"`
	Status      string  `json:"status"` // JobRunning, JobDone or JobFailed
	URL         string  `json:"url,omitempty"`
	CostUSD     float64 `json:"cost_usd"` // the estimate while running, 0 when it failed
	TookSeconds float64 `json:"took_seconds,omitempty"`
	Error       string  `json:"error,omitempty"`
}

// ClipTrial is one comparison.
type ClipTrial struct {
	ID        string    `json:"id"`
	SceneURL  string    `json:"scene_url"`
	Prompt    string    `json:"prompt"`
	Seconds   int       `json:"seconds"`
	Status    string    `json:"status"`
	StartedAt time.Time `json:"started_at"`
	CostUSD   float64   `json:"cost_usd"`
	Runs      []ClipRun `json:"runs"`
}

// ClipTrialRequest starts a comparison.
type ClipTrialRequest struct {
	TenantID  uuid.UUID // owns the stored clips
	SceneURL  string
	Prompt    string
	Endpoints []string
}

// clipEndpoint is a route's own endpoint, whatever the settings say.
func clipEndpoint(rt Route) string {
	ep, _, err := clipInput(rt, ClipRequest{SceneURL: quoteImage, Seconds: ClipTrialSeconds})
	if err != nil {
		return ""
	}
	return ep
}

// falClipRoute is the fal clip route that calls endpoint.
func falClipRoute(endpoint string) (Route, bool) {
	for _, rt := range ClipRoutes {
		if rt.Provider == "fal" && clipEndpoint(rt) == endpoint {
			return rt, true
		}
	}
	return Route{}, false
}

// ClipCandidates are the fal clip models a comparison can run, cheapest first.
func ClipCandidates() []ClipCandidate {
	var out []ClipCandidate
	for _, rt := range ClipRoutes {
		if rt.Provider != "fal" {
			continue
		}
		out = append(out, ClipCandidate{Endpoint: clipEndpoint(rt), Route: rt.Key, PriceUSD: rt.PriceUSD, PerSecond: rt.PerSecond,
			CostUSD: rt.Cost(ClipTrialSeconds)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CostUSD < out[j].CostUSD })
	return out
}

// ClipTrials runs comparisons and keeps the last ones in Redis.
type ClipTrials struct {
	clips  *Clips
	jobs   *Jobs
	redis  *redis.Client
	key    string
	maxUSD float64
	logger *zap.Logger
}

// NewClipTrials builds the comparison runner. maxUSD <= 0 uses DefaultClipTrialMaxUSD.
func NewClipTrials(clips *Clips, jobs *Jobs, rdb *redis.Client, namespace string, maxUSD float64, logger *zap.Logger) *ClipTrials {
	if logger == nil {
		logger = zap.NewNop()
	}
	if maxUSD <= 0 {
		maxUSD = DefaultClipTrialMaxUSD
	}
	return &ClipTrials{clips: clips, jobs: jobs, redis: rdb, key: namespace + ":cliptrials", maxUSD: maxUSD, logger: logger.Named("media.cliptrials")}
}

// ClipTrialMaxUSD reads MF_MEDIA_TRIAL_MAX_USD; 0 means unset or unusable (the default runs).
func ClipTrialMaxUSD(getenv func(string) string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(getenv("MF_MEDIA_TRIAL_MAX_USD")), 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

// Ready reports whether comparisons can run here.
func (t *ClipTrials) Ready() bool {
	return t != nil && t.redis != nil && t.jobs.Ready() && t.clips != nil && t.clips.store != nil
}

// MaxUSD is the cost limit of one comparison.
func (t *ClipTrials) MaxUSD() float64 { return t.maxUSD }

// plan checks a request and returns its routes and their cost. Nothing is paid before it passes.
func (t *ClipTrials) plan(endpoints []string) ([]Route, float64, error) {
	// One model is allowed: it tries a motion, or a single model, without paying for a second clip.
	if len(endpoints) == 0 || len(endpoints) > maxTrialModels {
		return nil, 0, ErrTrialModels
	}
	seen := map[string]bool{}
	var routes []Route
	total := 0.0
	for _, ep := range endpoints {
		rt, ok := falClipRoute(strings.TrimSpace(ep))
		if !ok || seen[rt.Key] {
			return nil, 0, ErrTrialModels
		}
		seen[rt.Key] = true
		routes = append(routes, rt)
		total += rt.Cost(ClipTrialSeconds)
	}
	if total > t.maxUSD+1e-9 {
		return nil, 0, fmt.Errorf("%w: USD %.2f against USD %.2f", ErrTrialCost, total, t.maxUSD)
	}
	return routes, total, nil
}

// Start checks the cost and the balance, records the comparison and renders it in the background in
// one of the media job slots. paid is told what the finished clips cost.
func (t *ClipTrials) Start(ctx context.Context, req ClipTrialRequest, paid func(usd float64)) (ClipTrial, error) {
	routes, total, err := t.plan(req.Endpoints)
	if err != nil {
		return ClipTrial{}, err
	}
	if t.clips.keys(ctx, "fal") == "" || !providerBalances.Allows("fal", total) {
		return ClipTrial{}, ErrTrialFunds
	}
	release, err := t.jobs.Reserve()
	if err != nil {
		return ClipTrial{}, err
	}
	trial := ClipTrial{ID: uuid.NewString(), SceneURL: req.SceneURL, Prompt: strings.TrimSpace(req.Prompt), Seconds: ClipTrialSeconds,
		Status: JobRunning, StartedAt: time.Now().UTC(), CostUSD: total}
	for _, rt := range routes {
		trial.Runs = append(trial.Runs, ClipRun{Endpoint: clipEndpoint(rt), Route: rt.Key, Status: JobRunning, CostUSD: rt.Cost(ClipTrialSeconds)})
	}
	if err := t.save(ctx, trial); err != nil {
		release()
		return ClipTrial{}, err
	}
	started := trial
	started.Runs = append([]ClipRun(nil), trial.Runs...)
	go func() {
		defer release()
		rctx, cancel := context.WithTimeout(context.Background(), trialBudget)
		defer cancel()
		done := t.run(rctx, req.TenantID, trial, routes)
		if paid != nil && done.CostUSD > 0 {
			paid(done.CostUSD)
		}
	}()
	return started, nil
}

// run renders every model at once and saves the comparison as each one finishes.
func (t *ClipTrials) run(ctx context.Context, tenantID uuid.UUID, trial ClipTrial, routes []Route) ClipTrial {
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i, rt := range routes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			url, err := t.one(ctx, tenantID, trial, rt)
			mu.Lock()
			defer mu.Unlock()
			r := &trial.Runs[i]
			r.TookSeconds = time.Since(start).Round(100 * time.Millisecond).Seconds()
			if err != nil {
				t.logger.Warn("comparison clip failed", zap.String("route", rt.Key), zap.Error(err))
				r.Status, r.CostUSD, r.Error = JobFailed, 0, jobFailure(err)
			} else {
				r.Status, r.URL = JobDone, url
			}
			t.keep(trial)
		}()
	}
	wg.Wait()
	trial.Status, trial.CostUSD = JobFailed, 0
	for _, r := range trial.Runs {
		trial.CostUSD += r.CostUSD
		if r.Status == JobDone {
			trial.Status = JobDone
		}
	}
	t.keep(trial)
	return trial
}

// keep saves progress with its own short budget, so a finished clip is recorded even when the
// comparison's time ran out.
func (t *ClipTrials) keep(trial ClipTrial) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := t.save(ctx, trial); err != nil {
		t.logger.Warn("comparison not saved", zap.String("trial", trial.ID), zap.Error(err))
	}
}

// one renders the clip on exactly this model: no fallback and no routing settings, since the point
// is to see this model.
func (t *ClipTrials) one(ctx context.Context, tenantID uuid.UUID, trial ClipTrial, rt Route) (string, error) {
	dir, err := os.MkdirTemp("", "trial-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	endpoint, input, err := clipInput(rt, ClipRequest{SceneURL: trial.SceneURL, Prompt: trial.Prompt, Seconds: trial.Seconds})
	if err != nil {
		return "", err
	}
	actx, cancel := context.WithTimeout(ctx, rt.Timeout)
	defer cancel()
	var out videoOut
	if err := t.clips.queue.run(actx, falJob(t.clips.keys(ctx, rt.Provider), endpoint), input, &out); err != nil {
		return "", err
	}
	if out.Video.URL == "" {
		return "", &errJobFailed{provider: rt.Provider, status: "completed", detail: "no video in the result"}
	}
	path := filepath.Join(dir, "clip.mp4")
	if err := t.clips.save(actx, out.Video.URL, path); err != nil {
		return "", err
	}
	name := "trial-" + trial.ID + "-" + strings.NewReplacer("/", "-", ".", "-").Replace(rt.Key)
	_, url, _, err := t.clips.store.PutClip(ctx, tenantID, name, path)
	return url, err
}

func (t *ClipTrials) save(ctx context.Context, trial ClipTrial) error {
	raw, err := json.Marshal(trial)
	if err != nil {
		return err
	}
	pipe := t.redis.TxPipeline()
	pipe.HSet(ctx, t.key, trial.ID, raw)
	pipe.Expire(ctx, t.key, trialTTL)
	_, err = pipe.Exec(ctx)
	return err
}

// List returns the last comparisons, newest first, and forgets older ones.
func (t *ClipTrials) List(ctx context.Context) ([]ClipTrial, error) {
	rows, err := t.redis.HGetAll(ctx, t.key).Result()
	if err != nil {
		return nil, err
	}
	out := make([]ClipTrial, 0, len(rows))
	for _, raw := range rows {
		var c ClipTrial
		if json.Unmarshal([]byte(raw), &c) == nil {
			out = append(out, lostTrial(c, time.Now()))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if len(out) > maxTrialsKept {
		var old []string
		for _, c := range out[maxTrialsKept:] {
			old = append(old, c.ID)
		}
		_ = t.redis.HDel(ctx, t.key, old...).Err()
		out = out[:maxTrialsKept]
	}
	return out, nil
}

// lostTrial reports a comparison whose pod stopped as failed instead of running for ever.
func lostTrial(c ClipTrial, now time.Time) ClipTrial {
	if c.Status != JobRunning || now.Sub(c.StartedAt) < trialStale {
		return c
	}
	c.Status = JobFailed
	for i := range c.Runs {
		if c.Runs[i].Status == JobRunning {
			c.Runs[i].Status, c.Runs[i].Error = JobFailed, "the comparison stopped before this clip was finished"
		} else if c.Runs[i].Status == JobDone {
			c.Status = JobDone
		}
	}
	return c
}

// configuredClipRoutes makes a clip tier saved with another known model run as that model: its own
// request body, price and time cap instead of the tier's built-in model's. The tier keeps its place
// in the order and its health record. Without this, MiniMax H3 saved in the Hailuo tier was sent
// Hailuo's body and costed at Hailuo's price.
func configuredClipRoutes(ctx context.Context, routes []Route) []Route {
	m := currentRouteModels(ctx)
	out := make([]Route, 0, len(routes))
	seen := map[string]bool{}
	for _, rt := range routes {
		configured := ""
		switch rt.Key {
		case "fal/kling-v3-pro":
			configured = m.VideoPremium
		case "fal/hailuo-2.3-fast":
			configured = m.VideoStandard
		}
		if next, ok := falClipRoute(configured); ok && next.Key != rt.Key {
			next.slot, next.Fallback = rt.Key, rt.Fallback
			if t, tuned := m.Tuning[rt.Key]; tuned && t.Timeout > 0 {
				next.Timeout = t.Timeout
			}
			rt = next
		}
		if seen[rt.Key] {
			continue // the same model is already tried at an earlier place
		}
		seen[rt.Key] = true
		out = append(out, rt)
	}
	return out
}
