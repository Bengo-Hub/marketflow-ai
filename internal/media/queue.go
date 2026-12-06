// Package media generates ad media (posters first, video next) through paid
// providers, chosen by a weighted router with fallbacks (Sprint 15). Routes,
// prices and the fallback order are in
// docs/integrations/video-generation-providers.md.
package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// Both fal.ai and Higgsfield run jobs on a queue: submit, poll a status URL,
// then read the result. queueJob holds what differs between them.
type queueJob struct {
	provider string
	auth     string // full Authorization header value
	submit   string // URL to POST the input to
	// done reports the job finished (ok) or failed (err); resultURL is where
	// the output is read, empty to use the status body itself.
	done func(status []byte) (finished bool, resultURL string, err error)
}

// Provider API bases (tests point them at fake servers; SetBases overrides them
// from configuration, for a proxy or a regional endpoint).
var (
	falQueueBase   = "https://queue.fal.run"
	higgsfieldBase = "https://api.higgsfield.ai"
)

// SetBases overrides the provider API bases; empty values keep the defaults.
// Call it once at startup.
func SetBases(falQueue, higgsfield string) {
	if v := strings.TrimRight(strings.TrimSpace(falQueue), "/"); v != "" {
		falQueueBase = v
	}
	if v := strings.TrimRight(strings.TrimSpace(higgsfield), "/"); v != "" {
		higgsfieldBase = v
	}
}

// pollStart and pollMax pace status polling: quick at first, slower later.
var (
	pollStart = 500 * time.Millisecond
	pollMax   = 3 * time.Second
)

// Retry limits for one queue job. A submit is retried only when the provider surely did
// not start a job (fal: 429, 503) or when an Idempotency-Key makes a resend safe
// (Higgsfield: 429, 5xx, network errors). A status poll tolerates a few transient
// failures in a row, because the provider is already running (and billing) the job.
var (
	submitAttempts  = 3
	submitBackoff   = 400 * time.Millisecond
	submitBackoffMx = 3 * time.Second
	pollFailMax     = 5
	// queueHardCap ends a job whose caller gave no deadline, so polling never runs forever.
	queueHardCap = 30 * time.Minute
	// cancelTimeout bounds the best-effort cancel sent when a job is abandoned.
	cancelTimeout = 5 * time.Second
)

// jittered returns d scaled by a random factor in [0.8, 1.2).
func jittered(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
}

// transient reports an error worth retrying: a network failure, 429 or a 5xx.
func transient(err error) bool {
	var se *ai.StatusError
	if errors.As(err, &se) {
		return se.Code == http.StatusTooManyRequests || se.Code >= 500
	}
	return err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// submitRetryable reports whether a failed submit may be sent again. fal ignores
// Idempotency-Key, so only replies that prove no job started are retried there.
func submitRetryable(provider string, err error) bool {
	if provider != "fal" {
		return transient(err)
	}
	var se *ai.StatusError
	return errors.As(err, &se) && (se.Code == http.StatusTooManyRequests || se.Code == http.StatusServiceUnavailable)
}

// sleepCtx waits d or until ctx ends; false when ctx ended.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

type queueClient struct {
	http *http.Client
}

func newQueueClient() *queueClient {
	return &queueClient{http: &http.Client{Timeout: 30 * time.Second}}
}

// run submits input, polls until the job ends or ctx ends, and decodes the
// output into out.
func (c *queueClient) run(ctx context.Context, j queueJob, input, out any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, queueHardCap)
		defer cancel()
	}
	submit := j.submit
	push := pushing(ctx, j.provider)
	if push {
		submit = withWebhook(submit, j.provider)
	}
	// One key for every resend of this submit: Higgsfield documents Idempotency-Key, so a
	// resend after an ambiguous failure never starts (and bills) a second job.
	idemKey := uuid.NewString()
	var sub []byte
	backoff := submitBackoff
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, submit, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", j.auth)
		req.Header.Set("Idempotency-Key", idemKey)
		if sub, err = c.do(req, j.provider); err == nil {
			break
		}
		if attempt >= submitAttempts || !submitRetryable(j.provider, err) || !sleepCtx(ctx, jittered(backoff)) {
			return err
		}
		if backoff *= 2; backoff > submitBackoffMx {
			backoff = submitBackoffMx
		}
	}
	var accepted struct {
		RequestID string `json:"request_id"`
		StatusURL string `json:"status_url"`
		CancelURL string `json:"cancel_url"`
	}
	if err := json.Unmarshal(sub, &accepted); err != nil || accepted.StatusURL == "" {
		return fmt.Errorf("%s: submit returned no status_url", j.provider)
	}

	wait := pollStart
	nextPoll := time.Now()
	if push {
		// The push normally comes first; the provider is asked only now and then.
		wait, nextPoll = pushCheck, time.Now().Add(pushPollSlow)
	}
	pollFails := 0
	for {
		if !sleepCtx(ctx, jittered(wait)) {
			return fmt.Errorf("%s: job %s did not finish in time%s: %w", j.provider, accepted.RequestID, c.cancel(accepted.CancelURL, j), ctx.Err())
		}
		var status []byte
		if pushed, ok := pushedStatus(ctx, push, accepted.RequestID); ok && j.provider == "fal" {
			// A verified fal delivery carries the model output itself (falpush.go).
			_, good, payload, msg := parseFalDelivery(pushed)
			if !good {
				status := "failed"
				if isInputRefusal(msg, "") {
					status = "refused" // the input was refused, the route works (clip_refusal.go)
				}
				return &errJobFailed{provider: j.provider, status: status, detail: msg}
			}
			if err := json.Unmarshal(payload, out); err != nil {
				return fmt.Errorf("%s: decode result: %w", j.provider, err)
			}
			return nil
		} else if ok {
			status = pushed
		} else {
			if push && time.Now().Before(nextPoll) {
				continue
			}
			if push {
				nextPoll = time.Now().Add(pushPollSlow)
			} else if wait *= 2; wait > pollMax {
				wait = pollMax
			}
			sreq, err := http.NewRequestWithContext(ctx, http.MethodGet, accepted.StatusURL, nil)
			if err != nil {
				return err
			}
			sreq.Header.Set("Authorization", j.auth)
			if status, err = c.do(sreq, j.provider); err != nil {
				// The job is running at the provider; one blip must not throw it away.
				if pollFails++; pollFails < pollFailMax && transient(err) {
					if wait < pollMax {
						wait = pollMax
					}
					continue
				}
				return fmt.Errorf("%s: status of job %s failed %d times%s: %w", j.provider, accepted.RequestID, pollFails, c.cancel(accepted.CancelURL, j), err)
			}
			pollFails = 0
		}
		finished, resultURL, jerr := j.done(status)
		if jerr != nil {
			return jerr
		}
		if !finished {
			continue
		}
		result := status
		if resultURL != "" {
			rreq, err := http.NewRequestWithContext(ctx, http.MethodGet, resultURL, nil)
			if err != nil {
				return err
			}
			rreq.Header.Set("Authorization", j.auth)
			if result, err = c.do(rreq, j.provider); err != nil {
				return err
			}
		}
		if err := json.Unmarshal(result, out); err != nil {
			return fmt.Errorf("%s: decode result: %w", j.provider, err)
		}
		return nil
	}
}

// cancel asks the provider to stop an abandoned job (fal returns cancel_url), so a job we
// gave up on stops billing. Best effort, bounded by cancelTimeout; it returns a note for
// the job's error ("" when nothing to cancel, " (canceled)" or " (cancel failed: ...)").
func (c *queueClient) cancel(cancelURL string, j queueJob) string {
	if cancelURL == "" {
		return ""
	}
	ctx, done := context.WithTimeout(context.Background(), cancelTimeout)
	defer done()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, cancelURL, nil)
	if err == nil {
		req.Header.Set("Authorization", j.auth)
		_, err = c.do(req, j.provider)
	}
	if err != nil {
		return fmt.Sprintf(" (cancel failed: %v)", err)
	}
	return " (canceled)"
}

// pushedStatus reads a pushed result for the request, when a push is expected.
func pushedStatus(ctx context.Context, push bool, requestID string) ([]byte, bool) {
	if !push || requestID == "" {
		return nil, false
	}
	return hfPushBox.Take(ctx, requestID)
}

// do sends a request and returns the body of a 2xx reply; anything else is an
// ai.StatusError so the breaker can tell our bad requests from outages.
func (c *queueClient) do(req *http.Request, provider string) ([]byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", provider, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &ai.StatusError{Provider: provider, Code: resp.StatusCode, Body: truncate(string(b), 400)}
	}
	return b, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// errJobFailed is a provider-side job failure; it counts against the route.
type errJobFailed struct {
	provider, status, detail string
}

func (e *errJobFailed) Error() string {
	return fmt.Sprintf("%s: job %s: %s", e.provider, e.status, e.detail)
}

// Final job outcomes other than a plain failure. Each is terminal: the job is never polled
// again, the next route is tried, and a job that ends with no route charges nothing (the
// media job runner refunds it).
var (
	// ErrContentRefused is a provider's safety check rejecting the input or the output
	// (Higgsfield "nsfw"). The provider is up, so it does not count against the route.
	ErrContentRefused = errors.New("media: the provider's safety check refused this content")
	// ErrJobCanceled is a job the provider canceled before it finished.
	ErrJobCanceled = errors.New("media: the provider canceled the job")
	// ErrInputRefused is a provider refusing the request's input (a 422: a prompt too long, an
	// image it cannot take). The route works, so it is skipped for the rest of the job only.
	ErrInputRefused = errors.New("media: the provider refused this input")
)

// Unwrap exposes the outcome sentinels, and for a refusal a 422 so the breaker reads it as
// a bad input rather than an outage.
func (e *errJobFailed) Unwrap() []error {
	switch e.status {
	case "nsfw":
		return []error{ErrContentRefused, &ai.StatusError{Provider: e.provider, Code: http.StatusUnprocessableEntity, Body: "content refused"}}
	case "canceled":
		return []error{ErrJobCanceled}
	case "refused":
		return []error{ErrInputRefused, &ai.StatusError{Provider: e.provider, Code: http.StatusUnprocessableEntity, Body: e.detail}}
	}
	return nil
}

// falJob is a fal.ai queue job (https://queue.fal.run). Status values are
// IN_QUEUE, IN_PROGRESS and COMPLETED; the output is at response_url.
func falJob(key, endpoint string) queueJob {
	return queueJob{
		provider: "fal",
		auth:     "Key " + key,
		submit:   falQueueBase + "/" + strings.TrimPrefix(endpoint, "/"),
		done: func(b []byte) (bool, string, error) {
			var s struct {
				Status      string `json:"status"`
				ResponseURL string `json:"response_url"`
			}
			if err := json.Unmarshal(b, &s); err != nil {
				return false, "", fmt.Errorf("fal: decode status: %w", err)
			}
			if s.Status != "COMPLETED" {
				return false, "", nil
			}
			if s.ResponseURL == "" {
				return false, "", fmt.Errorf("fal: completed without response_url")
			}
			return true, s.ResponseURL, nil
		},
	}
}

// higgsfieldJob is a Higgsfield job (https://api.higgsfield.ai/<model path>).
// Terminal statuses are completed, failed, nsfw and canceled; the completed
// status body carries the output (images[].url, video.url, audio.url).
func higgsfieldJob(key, path string) queueJob {
	return queueJob{
		provider: "higgsfield",
		auth:     "Key " + key,
		submit:   higgsfieldBase + "/" + strings.TrimPrefix(path, "/"),
		done: func(b []byte) (bool, string, error) {
			var s struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			}
			if err := json.Unmarshal(b, &s); err != nil {
				return false, "", fmt.Errorf("higgsfield: decode status: %w", err)
			}
			switch s.Status {
			case "completed":
				return true, "", nil
			case "failed", "nsfw", "canceled":
				detail := s.Error
				if detail == "" {
					detail = map[string]string{"failed": "the job failed", "nsfw": "content refused by the safety check", "canceled": "the job was canceled"}[s.Status]
				}
				return false, "", &errJobFailed{provider: "higgsfield", status: s.Status, detail: detail}
			default: // queued, in_progress
				return false, "", nil
			}
		},
	}
}
