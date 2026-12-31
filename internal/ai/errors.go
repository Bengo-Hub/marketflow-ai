package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// StatusError is a non-200 reply from a model provider. Callers use the code to
// tell our own bad requests (4xx) from provider trouble (429, 5xx).
type StatusError struct {
	Provider string
	Code     int
	Body     string
	// RetryAfter is how long the provider asked callers to stay away (its retry-after header);
	// zero when it did not say.
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: API error %d: %s", e.Provider, e.Code, e.Body)
}

// statusError reads a refused reply into a StatusError. The caller closes the body.
func statusError(provider string, resp *http.Response) *StatusError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return &StatusError{Provider: provider, Code: resp.StatusCode, Body: truncate(string(body), 500),
		RetryAfter: retryAfter(resp.Header.Get("Retry-After"), time.Now())}
}

// retryAfter reads a retry-after header, which holds seconds (Groq: "In seconds", sent only with a
// 429, https://console.groq.com/docs/rate-limits) or a date (RFC 9110, 10.2.3).
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if s, err := strconv.ParseFloat(v, 64); err == nil {
		if !(s > 0) { // zero, negative or not a number
			return 0
		}
		return time.Duration(min(s, 86400) * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return min(t.Sub(now), 24*time.Hour)
	}
	return 0
}

// RetryAfter is the wait a rate-limited provider asked for, or zero.
func RetryAfter(err error) time.Duration {
	var se *StatusError
	if errors.As(err, &se) && se.Code == http.StatusTooManyRequests {
		return se.RetryAfter
	}
	return 0
}

// StatusCode returns the provider status code wrapped in err, or 0.
func StatusCode(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code
	}
	return 0
}

// Retryable reports whether another provider might succeed where this one
// failed: timeouts, transport errors, rate limits and server errors. Plain 4xx
// replies (bad request, unknown model) are not provider outages.
func Retryable(err error) bool {
	switch c := StatusCode(err); {
	case c == 0, NoCredits(err):
		return true
	case c == http.StatusTooManyRequests, c == http.StatusRequestTimeout, c >= 500:
		return true
	case c == http.StatusUnauthorized, c == http.StatusForbidden, c == http.StatusPaymentRequired:
		return true // this key is unusable; another provider may still work
	default:
		return false
	}
}

// AuthFailure reports a rejected or unpaid key: retrying the same provider soon
// cannot help.
func AuthFailure(err error) bool {
	c := StatusCode(err)
	return c == http.StatusUnauthorized || c == http.StatusForbidden || NoCredits(err)
}

// noCreditsWords are how the text providers say the account's prepaid credits are used up. OpenAI
// answers 429 like a rate limit and Anthropic 400 like a bad request, so the code alone is not enough.
var noCreditsWords = []string{"insufficient_quota", "no credits remaining", "exceeded your current quota", "credit balance is too low"}

// NoCredits reports a refusal because the provider account has no credits left.
func NoCredits(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	if se.Code == http.StatusPaymentRequired {
		return true
	}
	if se.Code < 400 || se.Code >= 500 {
		return false
	}
	body := strings.ToLower(se.Body)
	for _, w := range noCreditsWords {
		if strings.Contains(body, w) {
			return true
		}
	}
	return false
}

type failFastKey struct{}

// WithFailFast tells a client not to wait and retry inside one call (for example
// on a 429), because the caller has another provider to try next.
func WithFailFast(ctx context.Context) context.Context {
	return context.WithValue(ctx, failFastKey{}, true)
}

// FailFast reports whether the caller asked for no in-call retries.
func FailFast(ctx context.Context) bool {
	v, _ := ctx.Value(failFastKey{}).(bool)
	return v
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
