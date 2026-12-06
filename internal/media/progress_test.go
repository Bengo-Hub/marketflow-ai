package media

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// A render's job carries its real steps (J6): the failed step names the provider's own message,
// without links or keys, and a step finishing or failing is pushed to marketflow-api at once.
func TestRenderJobReportsItsSteps(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	var mu sync.Mutex
	var pushed []Job
	notified := make(chan Job, 1)
	j := NewJobs(rdb, "test", zap.NewNop()).
		WithProgressPush(func(_ string, job Job) { mu.Lock(); pushed = append(pushed, job); mu.Unlock() }).
		WithNotify(func(_ string, job Job) { notified <- job })
	release, err := j.Reserve()
	if err != nil {
		t.Fatal(err)
	}
	providerErr := errors.New("fal: 422 face not detected in https://v3.fal.media/files/abc?token=secret123")
	if err := j.Start("v-steps", 0, 1, "", release, nil, func(ctx context.Context) (*MediaResult, error) {
		ProgressFrom(ctx).Plan(AdSteps(2, 1, true)...)
		stepStart(ctx, StepVoice, 2)
		stepTick(ctx, StepVoice)
		stepTick(ctx, StepVoice)
		stepDone(ctx, StepVoice)
		stepStart(ctx, StepVisuals, 1)
		return nil, providerErr
	}); err != nil {
		t.Fatal(err)
	}
	var job Job
	select {
	case job = <-notified:
	case <-time.After(5 * time.Second):
		t.Fatal("no settled callback")
	}
	if job.Status != JobFailed || len(job.Steps) != 6 {
		t.Fatalf("job %+v", job)
	}
	voice, visuals := job.Steps[0], job.Steps[1]
	if voice.Status != StepDone || voice.Done != 2 || voice.Total != 2 {
		t.Fatalf("voice step %+v", voice)
	}
	if visuals.Status != StepFailed || !strings.Contains(visuals.Error, "face not detected") {
		t.Fatalf("visuals step %+v", visuals)
	}
	if strings.Contains(visuals.Error, "secret123") || strings.Contains(visuals.Error, "https://") {
		t.Fatalf("a link or token leaked: %q", visuals.Error)
	}
	if !strings.Contains(job.Error, "face not detected") {
		t.Fatalf("the job error should carry the provider's words: %q", job.Error)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(pushed) == 0 || pushed[0].Status != JobRunning {
		t.Fatalf("no running push: %+v", pushed)
	}
	// The stored state has the steps too (the fallback poll reads it).
	if got, ok, _ := j.Get(context.Background(), "v-steps"); !ok || len(got.Steps) != 6 {
		t.Fatalf("stored job %+v", got)
	}
}

func TestProviderMessageIsShortAndClean(t *testing.T) {
	long := strings.Repeat("x", 400)
	if m := ProviderMessage(errors.New("media: elevenlabs 401 api_key=sk_abc invalid " + long)); len([]rune(m)) > maxProviderMessage || strings.Contains(m, "sk_abc") {
		t.Fatalf("message %q", m)
	}
	if m := ProviderMessage(&UserError{Msg: "add a product photo"}); m != "add a product photo" {
		t.Fatalf("user error %q", m)
	}
	var p *Progress
	p.Start(StepVoice, 1) // a nil tracker is a no-op
	p.Fail(StepVoice, errors.New("x"))
}

// A step that starts is sent at once (a running scene check showed "Waiting"), and the check is
// listed after saving, the order it runs in.
func TestStepStartIsUrgentAndReviewComesLast(t *testing.T) {
	var urgent []bool
	p := NewProgress(func(_ []JobStep, u bool) { urgent = append(urgent, u) }, AdSteps(1, 1, true)...)
	p.Start(StepReview, 0)
	if len(urgent) != 1 || !urgent[0] {
		t.Fatalf("a started step was not sent at once: %v", urgent)
	}
	s := AdSteps(1, 1, true)
	if s[len(s)-1].Key != StepReview || s[len(s)-2].Key != StepUpload {
		t.Fatalf("order %v", s)
	}
}
