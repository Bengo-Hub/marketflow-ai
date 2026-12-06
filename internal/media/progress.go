package media

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Render progress (owner 2026-11-30, J6): a video ad's job reports its real steps (voice-over per
// scene, scene pictures and clips, sound, assembly, the check, the upload) instead of one
// spinner, with the provider's own error on the step that failed. The steps live in the job's
// Redis state (written with the heartbeat) and go to marketflow-api in a small push when a step
// starts, finishes or fails, throttled, so the Studio card shows them without any new polling:
// fal.ai and ElevenLabs results already arrive by webhook or in the call, and each one ticks its
// step here.

// Step states.
const (
	StepPending = "pending"
	StepRunning = "running"
	StepDone    = "done"
	StepFailed  = "failed"
	StepSkipped = "skipped"
)

// Step keys of a video ad render, in order.
const (
	StepVoice    = "voice"
	StepVisuals  = "visuals"
	StepSounds   = "sounds"
	StepAssemble = "assemble"
	StepReview   = "review"
	StepUpload   = "upload"
)

// JobStep is one step of a job as the Studio shows it. Done and Total count the scenes of a
// per-scene step; Error is the provider's own message on a failed step (no links, no keys).
type JobStep struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Status string `json:"status"`
	Done   int    `json:"done,omitempty"`
	Total  int    `json:"total,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Progress tracks a job's steps. Every method is safe on a nil *Progress and from many goroutines.
type Progress struct {
	mu       sync.Mutex
	steps    []JobStep
	onChange func(steps []JobStep, urgent bool)
}

type progressCtxKey struct{}

// WithProgress puts p in ctx for the work below it.
func WithProgress(ctx context.Context, p *Progress) context.Context {
	return context.WithValue(ctx, progressCtxKey{}, p)
}

// ProgressFrom returns the job's tracker, nil when the work is not a tracked job.
func ProgressFrom(ctx context.Context) *Progress {
	p, _ := ctx.Value(progressCtxKey{}).(*Progress)
	return p
}

// NewProgress starts a tracker with the steps in order, all pending. onChange gets a copy of the
// steps after each change; urgent marks a step finishing or failing (worth sending at once).
func NewProgress(onChange func(steps []JobStep, urgent bool), steps ...JobStep) *Progress {
	p := &Progress{onChange: onChange}
	for _, s := range steps {
		if s.Status == "" {
			s.Status = StepPending
		}
		p.steps = append(p.steps, s)
	}
	return p
}

// Plan replaces the planned steps (the ad's own steps, once its plan is known); steps already
// under way keep their state.
func (p *Progress) Plan(steps ...JobStep) {
	if p == nil {
		return
	}
	p.update(false, func() {
		old := map[string]JobStep{}
		for _, s := range p.steps {
			old[s.Key] = s
		}
		p.steps = p.steps[:0]
		for _, s := range steps {
			if o, ok := old[s.Key]; ok && o.Status != StepPending {
				o.Label, o.Total = s.Label, max(s.Total, o.Total)
				s = o
			} else if s.Status == "" {
				s.Status = StepPending
			}
			p.steps = append(p.steps, s)
		}
	})
}

// Start marks a step running with total items (0 for a single action). It is sent at once: a
// long single step (the scene check, up to 75 s) showed "Waiting" while it ran, which read as
// skipped (owner, 2026-12-07).
func (p *Progress) Start(key string, total int) {
	p.set(key, true, func(s *JobStep) {
		if s.Status == StepPending || s.Status == StepSkipped {
			s.Status = StepRunning
		}
		if total > 0 {
			s.Total = total
		}
	})
}

// Tick counts one item of a step done (a scene voiced, a clip made).
func (p *Progress) Tick(key string) {
	p.set(key, false, func(s *JobStep) {
		if s.Status == StepPending {
			s.Status = StepRunning
		}
		s.Done++
		if s.Total > 0 && s.Done > s.Total {
			s.Total = s.Done
		}
	})
}

// Done marks a step finished.
func (p *Progress) Done(key string) {
	p.set(key, true, func(s *JobStep) {
		if s.Status != StepFailed {
			s.Status = StepDone
			if s.Total > 0 {
				s.Done = s.Total
			}
		}
	})
}

// Skip marks a step not needed for this ad (no paid scenes, no music).
func (p *Progress) Skip(key string) {
	p.set(key, false, func(s *JobStep) {
		if s.Status == StepPending {
			s.Status = StepSkipped
		}
	})
}

// Fail marks a step failed with the provider's message.
func (p *Progress) Fail(key string, err error) {
	if err == nil {
		return
	}
	p.set(key, true, func(s *JobStep) {
		s.Status = StepFailed
		if s.Error == "" {
			s.Error = ProviderMessage(err)
		}
	})
}

// FailRunning marks the step under way failed (the job failed somewhere no step caught it). It
// reports whether a step carries an error now.
func (p *Progress) FailRunning(err error) bool {
	if p == nil || err == nil {
		return false
	}
	failed := false
	p.update(true, func() {
		for i := range p.steps {
			if p.steps[i].Status == StepFailed {
				failed = true
				return
			}
		}
		for i := range p.steps {
			if p.steps[i].Status == StepRunning {
				p.steps[i].Status, p.steps[i].Error = StepFailed, ProviderMessage(err)
				failed = true
				return
			}
		}
	})
	return failed
}

// Steps returns a copy of the steps.
func (p *Progress) Steps() []JobStep {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]JobStep(nil), p.steps...)
}

func (p *Progress) set(key string, urgent bool, fn func(s *JobStep)) {
	if p == nil {
		return
	}
	p.update(urgent, func() {
		for i := range p.steps {
			if p.steps[i].Key == key {
				fn(&p.steps[i])
				return
			}
		}
	})
}

func (p *Progress) update(urgent bool, fn func()) {
	p.mu.Lock()
	fn()
	cp := append([]JobStep(nil), p.steps...)
	cb := p.onChange
	p.mu.Unlock()
	if cb != nil {
		cb(cp, urgent)
	}
}

// Track helpers for code that holds a ctx.
func stepStart(ctx context.Context, key string, total int) { ProgressFrom(ctx).Start(key, total) }
func stepTick(ctx context.Context, key string)             { ProgressFrom(ctx).Tick(key) }
func stepDone(ctx context.Context, key string)             { ProgressFrom(ctx).Done(key) }
func stepSkip(ctx context.Context, key string)             { ProgressFrom(ctx).Skip(key) }
func stepFail(ctx context.Context, key string, err error)  { ProgressFrom(ctx).Fail(key, err) }

// AdSteps are a video ad render's steps.
func AdSteps(voiced, visuals int, sounds bool) []JobStep {
	s := []JobStep{
		{Key: StepVoice, Label: "Voice-over for each scene", Total: voiced},
		{Key: StepVisuals, Label: "Presenter and scene clips", Total: visuals},
		{Key: StepSounds, Label: "Sound effects and music"},
		{Key: StepAssemble, Label: "Putting the ad together"},
		// Saving happens with the assembly; the scene check reads the saved video, so it comes after.
		{Key: StepUpload, Label: "Saving the finished video"},
		{Key: StepReview, Label: "Checking every scene"},
	}
	if !sounds {
		s[2].Status = StepSkipped
	}
	if voiced == 0 {
		s[0].Status = StepSkipped
	}
	if visuals == 0 {
		s[1].Status = StepSkipped
	}
	return s
}

var (
	reURL    = regexp.MustCompile(`https?://\S+`)
	reSecret = regexp.MustCompile(`(?i)(key|token|secret|authorization|bearer)[=: ]+\S+`)
	reSpace  = regexp.MustCompile(`\s+`)
)

// maxProviderMessage keeps a step's error short enough for a card and the push.
const maxProviderMessage = 240

// ProviderMessage is an error as the owner may read it: the provider's own words, without links
// (signed URLs carry tokens) or anything that looks like a key, shortened.
func ProviderMessage(err error) string {
	if err == nil {
		return ""
	}
	var ue *UserError
	if errors.As(err, &ue) {
		return ue.Msg
	}
	msg := strings.TrimPrefix(err.Error(), "media: ")
	msg = reURL.ReplaceAllString(msg, "[link]")
	msg = reSecret.ReplaceAllString(msg, "$1 [hidden]")
	msg = strings.TrimSpace(reSpace.ReplaceAllString(msg, " "))
	if r := []rune(msg); len(r) > maxProviderMessage {
		msg = string(r[:maxProviderMessage-3]) + "..."
	}
	return msg
}

// progressPushEvery is the least time between two progress pushes of one job; a step finishing
// or failing is sent at once.
const progressPushEvery = 5 * time.Second
