package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// A motion poster or a video ad takes minutes, longer than an HTTP request may
// stay open here (the server's write timeout is 120 s). So it runs as a job:
// Start records it in Redis and does the work in the background, and when it
// settles the notifier pushes the state to the caller (marketflow-api's job
// callback). Get is the caller's fallback for a push that never arrived. The
// state outlives this pod; a job lost with its pod stays "running" until
// staleness, and the caller starts it again under the same version id, whose
// charge key stops a second charge.

// Job states.
const (
	JobRunning = "running"
	JobDone    = "done"
	JobFailed  = "failed"
)

// MediaResult is a stored video: a motion poster clip or an assembled ad.
type MediaResult struct {
	URL          string  `json:"url"`
	Key          string  `json:"key"`
	Bytes        int64   `json:"bytes"`
	Seconds      float64 `json:"seconds"`
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	SHA256       string  `json:"sha256"` // of the stored file: the approval evidence names it
	Route        string  `json:"route,omitempty"`
	CostUSD      float64 `json:"cost_usd"`
	SourceURL    string  `json:"source_url,omitempty"` // a provider's link (expires)
	Attempts     int     `json:"attempts,omitempty"`
	CaptionLines int     `json:"caption_lines,omitempty"`
	// Voice is the voice a video ad was read in; Scenes are its scenes for the scene cache.
	Voice  string       `json:"voice,omitempty"`
	Scenes []SceneCache `json:"scenes,omitempty"`
	// VoiceSubstitution names the chosen voice when a premade voice read the ad instead
	// (only fal could read it, and fal cannot use library voices).
	VoiceSubstitution string `json:"voice_substitution,omitempty"`
	// AudioLevel is the soundtrack level; AudioUSD what the cues and music made here cost
	// (failed ones cost nothing); MusicRoute the route of generated music, "" for none.
	AudioLevel string  `json:"audio_level,omitempty"`
	AudioUSD   float64 `json:"audio_cost_usd,omitempty"`
	MusicRoute string  `json:"music_route,omitempty"`
	// Music is the generated music, kept for the ad's revisions (Reused when it was the
	// earlier version's track).
	Music *MusicCache `json:"music,omitempty"`
	// AudioCredits are the credits charged after the render for the cues and music made; the
	// job's CreditsCharged includes them.
	AudioCredits int `json:"audio_credits,omitempty"`
	// Storyboard is a storyboard job's stills and actor.
	Storyboard *StoryboardResult `json:"storyboard,omitempty"`
	// Voices are a two-voice ad's voices by speaker ("male", "female"), VoiceTimeline the
	// order they speak in, and TwoVoiceNote why an ad written for two voices was read by one.
	Voices        map[string]string `json:"voices,omitempty"`
	VoiceTimeline []VoiceSpan       `json:"voice_timeline,omitempty"`
	TwoVoiceNote  string            `json:"two_voice_note,omitempty"`
	// Review is what the self-review found and redid before the result was returned (review.go).
	Review *ReviewReport `json:"review,omitempty"`
}

// Job is a job's state as callers see it.
type Job struct {
	// Kind is "render" for a motion poster or a video ad, "storyboard" for a storyboard.
	Kind           string       `json:"kind,omitempty"`
	Status         string       `json:"status"`
	Result         *MediaResult `json:"result,omitempty"`
	CreditsCharged int          `json:"credits_charged"`
	Error          string       `json:"error,omitempty"`
	StartedAt      time.Time    `json:"started_at"`
	// Attempt numbers the charges for this version. A failed job is refunded,
	// so its retry is a new attempt with a new charge key; a job lost with its
	// pod was not refunded, so its retry reuses the key and is not charged twice.
	Attempt   int    `json:"attempt"`
	Refunded  bool   `json:"refunded"`
	ChargeKey string `json:"-"`
	// Steps are a render's real steps as they happen (progress.go); empty for other jobs.
	Steps []JobStep `json:"steps,omitempty"`
}

type storedJob struct {
	Job
	ChargeKey string `json:"charge_key"`
	// Beat is the last heartbeat of a running job (every jobBeatEvery). A job whose pod stopped
	// (a deploy, an OOM kill) stops beating, so it is known lost in minutes, not at jobStaleness.
	Beat time.Time `json:"beat,omitempty"`
}

// lost reports a running job whose pod stopped: no heartbeat for jobBeatStale, or, for a job
// saved before heartbeats existed, older than jobStaleness.
func (s storedJob) lost(now time.Time) bool {
	if s.Status != JobRunning {
		return false
	}
	if !s.Beat.IsZero() {
		return now.Sub(s.Beat) > jobBeatStale
	}
	return now.Sub(s.StartedAt) > jobStaleness
}

// NextCharge returns the attempt and charge key a new start of this version
// must use, given its previous state (ok=false when there was none).
func NextCharge(versionID string, prev Job, ok bool) (int, string) {
	attempt := 1
	if ok {
		attempt = max(prev.Attempt, 1)
		if prev.Refunded {
			attempt++
		}
	}
	return attempt, fmt.Sprintf("render:%s:%d", versionID, attempt)
}

// ErrJobsBusy means this pod is already running as many media jobs as it may.
var ErrJobsBusy = errors.New("media: too many videos in progress, try again shortly")

const (
	jobTTL = 48 * time.Hour
	// A presenter ad runs its scenes in parallel, each up to about 6 minutes, with a
	// fallback route behind each one.
	jobBudget    = 30 * time.Minute
	jobStaleness = 35 * time.Minute // a "running" job older than this was lost
	jobBeatEvery = 30 * time.Second
	// DrainTimeout bounds the wait for running jobs on shutdown: the job budget and a minute.
	DrainTimeout = jobBudget + time.Minute
	jobBeatStale = 2 * time.Minute // four missed heartbeats: the pod stopped
	maxJobs      = 3               // per pod: each holds a temp dir and an ffmpeg run
)

// Jobs runs media jobs in the background with their state in Redis.
type Jobs struct {
	redis *redis.Client
	ns    string
	slots chan struct{}
	// draining is set on shutdown: no new job starts here (marketflow-api re-queues it to
	// another pod) while the running ones finish.
	draining atomic.Bool
	notify   func(versionID string, job Job)
	// push sends a running render's steps to marketflow-api, one try, throttled (progress.go).
	push   func(versionID string, job Job)
	logger *zap.Logger
	nowFn  func() time.Time
}

// NewJobs builds the job runner.
func NewJobs(rdb *redis.Client, namespace string, logger *zap.Logger) *Jobs {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Jobs{redis: rdb, ns: namespace, slots: make(chan struct{}, maxJobs),
		logger: logger.Named("media.jobs"), nowFn: time.Now}
}

// WithNotify sets who is told when a job is done or failed; nil leaves callers
// to poll Get.
func (j *Jobs) WithNotify(fn func(versionID string, job Job)) *Jobs {
	j.notify = fn
	return j
}

// WithProgressPush sets who gets a running render's steps (nil: they stay in Redis only).
func (j *Jobs) WithProgressPush(fn func(versionID string, job Job)) *Jobs {
	j.push = fn
	return j
}

// Ready reports whether jobs can run here.
func (j *Jobs) Ready() bool { return j != nil && j.redis != nil }

func (j *Jobs) key(versionID string) string { return j.ns + ":mediajob:" + versionID }

// Job ids: a version's render job is its version id; its storyboard job is
// StoryboardJobID(version id), so the two never share a state or a charge key.
const storyboardSuffix = ":storyboard"

// StoryboardJobID is the job id of a version's storyboard.
func StoryboardJobID(versionID string) string { return versionID + storyboardSuffix }

// reframeInfix marks a version's reframe job: <version>:reframe:<format>.
const reframeInfix = ":reframe:"

// ReframeJobID is the job of a finished ad's copy in another format.
func ReframeJobID(versionID, format string) string { return versionID + reframeInfix + format }

// JobVersion splits a job id into its version id and kind.
func JobVersion(jobID string) (versionID, kind string) {
	if v, ok := strings.CutSuffix(jobID, storyboardSuffix); ok {
		return v, "storyboard"
	}
	if v, _, ok := strings.Cut(jobID, reframeInfix); ok {
		return v, "reframe"
	}
	return jobID, "render"
}

// Get returns a job's state; ok=false when there is none. A running job past
// its staleness is reported as failed (its pod stopped), so the caller retries.
func (j *Jobs) Get(ctx context.Context, versionID string) (Job, bool, error) {
	raw, err := j.redis.Get(ctx, j.key(versionID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, err
	}
	var s storedJob
	if err := json.Unmarshal(raw, &s); err != nil {
		return Job{}, false, err
	}
	s.Job.ChargeKey = s.ChargeKey
	if s.lost(j.nowFn()) {
		s.Status, s.Error = JobFailed, "the video job stopped; it will be retried"
	}
	return s.Job, true, nil
}

// Reserve claims a slot before the caller charges, so a busy pod refuses
// without taking credits. Release it with the returned func if Start is not called.
func (j *Jobs) Reserve() (release func(), err error) {
	if j.draining.Load() {
		return nil, ErrJobsBusy
	}
	select {
	case j.slots <- struct{}{}:
		return func() { <-j.slots }, nil
	default:
		return nil, ErrJobsBusy
	}
}

// Start records the job and runs work in the background, in the slot the
// caller reserved. onFail runs when work fails (the caller refunds there).
func (j *Jobs) Start(versionID string, credits, attempt int, chargeKey string, release func(), onFail func(chargeKey string),
	work func(ctx context.Context) (*MediaResult, error)) error {
	_, kind := JobVersion(versionID)
	now := j.nowFn().UTC()
	state := storedJob{Job: Job{Kind: kind, Status: JobRunning, CreditsCharged: credits, StartedAt: now, Attempt: attempt}, ChargeKey: chargeKey, Beat: now}
	if err := j.put(context.Background(), versionID, state); err != nil {
		release()
		return err
	}
	go func() {
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), jobBudget)
		defer cancel()
		// mu guards state between the work's progress, the heartbeat and the final save.
		var mu sync.Mutex
		var lastPush time.Time
		prog := NewProgress(func(steps []JobStep, urgent bool) {
			mu.Lock()
			defer mu.Unlock()
			state.Steps = steps
			now := j.nowFn().UTC()
			// A step finishing or failing goes out at once; a scene ticked at most every
			// progressPushEvery (the heartbeat saves the rest).
			if !urgent && now.Sub(lastPush) < progressPushEvery {
				return
			}
			lastPush = now
			snap := state
			snap.Beat = now
			if err := j.put(context.Background(), versionID, snap); err != nil {
				j.logger.Debug("media job progress not saved", zap.String("version_id", versionID), zap.Error(err))
			}
			if j.push != nil && kind == "render" {
				job := snap.Job
				job.ChargeKey = ""
				go j.push(versionID, job)
			}
		})
		ctx = WithProgress(ctx, prog)
		// The heartbeat stops before the final state is saved, so it never overwrites it.
		beatDone := make(chan struct{})
		beatStopped := make(chan struct{})
		go func() {
			defer close(beatStopped)
			t := time.NewTicker(jobBeatEvery)
			defer t.Stop()
			for {
				select {
				case <-beatDone:
					return
				case <-t.C:
					mu.Lock()
					beat := state
					beat.Beat = j.nowFn().UTC()
					err := j.put(context.Background(), versionID, beat)
					mu.Unlock()
					if err != nil {
						j.logger.Warn("media job heartbeat not saved", zap.String("version_id", versionID), zap.Error(err))
					}
				}
			}
		}()
		res, err := work(ctx)
		if err != nil {
			prog.FailRunning(err)
		}
		close(beatDone)
		<-beatStopped
		mu.Lock()
		defer mu.Unlock()
		state.Steps = prog.Steps()
		if err == nil {
			for i := range state.Steps {
				if state.Steps[i].Status == StepRunning || state.Steps[i].Status == StepPending {
					state.Steps[i].Status = StepDone
				}
			}
		}
		if err != nil {
			j.logger.Warn("media job failed", zap.String("version_id", versionID), zap.Error(err))
			if onFail != nil && chargeKey != "" {
				onFail(chargeKey)
			}
			state.Status, state.Error, state.CreditsCharged, state.Refunded = JobFailed, jobFailure(err), 0, true
		} else {
			state.Status, state.Result = JobDone, res
			if res != nil {
				state.CreditsCharged += res.AudioCredits
			}
		}
		if perr := j.put(context.Background(), versionID, state); perr != nil {
			j.logger.Error("media job state not saved", zap.String("version_id", versionID), zap.Error(perr))
		}
		// A reframe is read back by its caller (the publish runner); only renders and storyboards
		// are pushed to marketflow-api's version callback.
		if j.notify != nil && kind != "reframe" {
			// Its own goroutine: the retries must not hold this job's slot.
			job := state.Job
			job.ChargeKey = ""
			go j.notify(versionID, job)
		}
	}()
	return nil
}

// RefundLost returns the charge of a job that will not be retried: one lost with its pod
// (still "running" past its staleness, or failed without a refund). marketflow-api calls it
// when it gives up on the version. A finished, refunded or uncharged job is left as it is,
// and a job still within its time is refused (ok=false) so a live render is never refunded.
func (j *Jobs) RefundLost(ctx context.Context, jobID string, refund func(chargeKey string) error) (Job, bool, error) {
	raw, err := j.redis.Get(ctx, j.key(jobID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, err
	}
	var s storedJob
	if err := json.Unmarshal(raw, &s); err != nil {
		return Job{}, false, err
	}
	switch {
	case s.Status == JobDone, s.Refunded, s.ChargeKey == "":
		return s.Job, true, nil
	case s.Status == JobRunning && !s.lost(j.nowFn()):
		return s.Job, false, nil
	}
	if err := refund(s.ChargeKey); err != nil {
		return s.Job, false, err
	}
	// A job lost after its cues and music were charged returns them too. Usually nothing was
	// charged under that key, so a failure here is only logged.
	if err := refund(AudioChargeKey(s.ChargeKey)); err != nil {
		j.logger.Info("no sound and music charge to refund", zap.String("job_id", jobID), zap.Error(err))
	}
	// And the top-up to the real provider cost, if it was taken.
	if err := refund(CostChargeKey(s.ChargeKey)); err != nil {
		j.logger.Info("no provider cost top-up to refund", zap.String("job_id", jobID), zap.Error(err))
	}
	s.Status, s.Refunded, s.CreditsCharged = JobFailed, true, 0
	if s.Error == "" {
		s.Error = "the video job stopped; nothing was charged"
	}
	if err := j.put(ctx, jobID, s); err != nil {
		return s.Job, false, err
	}
	return s.Job, true, nil
}

// jobFailure is the message the owner sees; the charge was refunded.
func jobFailure(err error) string {
	var ue *UserError
	switch {
	case errors.As(err, &ue):
		return ue.Msg + "; nothing was charged"
	case errors.Is(err, ErrNoFFmpeg):
		return "video is not available on this server yet; nothing was charged"
	case errors.Is(err, ErrContentRefused):
		return "the video provider's safety check refused this scene; change the photo or the wording and try again; nothing was charged"
	case errors.Is(err, ErrJobCanceled):
		return "the video provider canceled the job; try again; nothing was charged"
	}
	// The provider's own words (J6): the owner sees what really went wrong, not only "try again".
	if msg := ProviderMessage(err); msg != "" {
		return "the video could not be made right now (" + msg + "); nothing was charged"
	}
	return "the video could not be made right now; nothing was charged"
}

// UserError is a failure the owner can act on (a missing photo, a scene that
// needs a presenter); its message is shown as is.
type UserError struct {
	Msg string
	// OverLimit marks a plan over the per-video cost limit (Ads.Plan falls back to plain scenes).
	OverLimit bool
}

func (e *UserError) Error() string { return "media: " + e.Msg }

func (j *Jobs) put(ctx context.Context, versionID string, s storedJob) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return j.redis.Set(ctx, j.key(versionID), b, jobTTL).Err()
}

// Drain stops new jobs on this pod and waits until its running jobs finish or ctx ends. A deploy
// sends SIGTERM; with the pod's grace period above the job budget, an owner's render completes
// instead of dying with the old pod (2026-11-24). It reports how many jobs were still running.
func (j *Jobs) Drain(ctx context.Context) int {
	if j == nil {
		return 0
	}
	j.draining.Store(true)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		n := len(j.slots)
		if n == 0 {
			return 0
		}
		select {
		case <-ctx.Done():
			return n
		case <-t.C:
		}
	}
}
