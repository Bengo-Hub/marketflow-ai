package breaker

import (
	"errors"
	"testing"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

func limited(wait time.Duration) error {
	return &ai.StatusError{Provider: "groq", Code: 429, Body: "Rate limit reached", RetryAfter: wait}
}

// The provider says when it is back: no try before then, every caller after it.
func TestARateLimitPausesForTheNamedWait(t *testing.T) {
	s, now := clocked()
	s.Failed("a", limited(7*time.Second), false)
	s.Failed("a", limited(2*time.Second), false) // a call refused at the same time
	*now = now.Add(6 * time.Second)
	if s.Admit("a") {
		t.Fatal("tried again before the named wait was over")
	}
	*now = now.Add(2 * time.Second)
	if !s.Admit("a") || !s.Admit("a") || s.Tripped("a") {
		t.Fatal("after the wait the provider is open to everyone, with no single probe")
	}
	// A day's limit names hours; the pause stays within the longest cooldown.
	s.Failed("a", limited(5*time.Hour), false)
	*now = now.Add(s.AuthCooldown + time.Second)
	if !s.Admit("a") {
		t.Fatal("a pause outlasted the longest cooldown")
	}
}

func TestARateLimitWithoutAWaitCountsAsAFailure(t *testing.T) {
	s, _ := clocked()
	s.Failed("a", limited(0), false)
	if !s.Admit("a") {
		t.Fatal("one refusal without a wait opened the breaker")
	}
	s.Failed("a", limited(0), false)
	s.Failed("a", limited(0), false)
	if s.Admit("a") {
		t.Fatal("three refusals must open it")
	}
}

// An outage right after a pause is an outage: one probe, a full cooldown.
func TestAnOutageAfterAPauseIsAnOutage(t *testing.T) {
	s, now := clocked()
	s.Failed("a", limited(time.Second), false)
	*now = now.Add(2 * time.Second)
	if !s.Admit("a") {
		t.Fatal("the pause is over")
	}
	for i := 0; i < 3; i++ {
		s.Failed("a", errors.New("503"), false)
	}
	*now = now.Add(30 * time.Second)
	if s.Admit("a") {
		t.Fatal("an outage must hold for the cooldown")
	}
}
