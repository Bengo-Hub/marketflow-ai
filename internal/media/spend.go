package media

import (
	"errors"
	"fmt"
)

// Spend of failed renders (2026-12-07 cost audit). A video ad that fails after its voices or clips
// were made is refunded to the tenant (owner rule: failed work is never paid for), but the
// providers were paid. Before this the failure carried no cost, so the spend reached neither the
// cost ledger nor any log. SpentError carries it to the job runner, which records it as the
// platform's own cost.

// SpentError is a failed render with what it had already spent at the providers.
type SpentError struct {
	Err     error
	CostUSD float64
}

// Error is the cause alone: the owner's failure message is built from it, and the amount spent is
// ours to log, not theirs to read.
func (e *SpentError) Error() string { return e.Err.Error() }

// Spent describes the error with what was spent, for the logs.
func (e *SpentError) Spent() string {
	return fmt.Sprintf("%v (USD %.3f already spent at the providers)", e.Err, e.CostUSD)
}

func (e *SpentError) Unwrap() error { return e.Err }

// SpentOn reports what a failed render spent, 0 when nothing.
func SpentOn(err error) float64 {
	var se *SpentError
	if errors.As(err, &se) {
		return se.CostUSD
	}
	return 0
}

// madeCost is what the scenes made in this render cost: voices, clips, presenters and their cues.
// Scenes reused from the cache cost nothing here.
func madeCost(outs []sceneOut) float64 {
	total := 0.0
	for _, o := range outs {
		if !o.cache.Reused {
			total += o.cache.CostUSD
		}
		total += o.cache.SFXCostUSD
	}
	return total
}

// withSpend wraps a render's error with what it spent, unless it spent nothing or is wrapped
// already. A user error (a script too long) is left as it is: it costs nothing.
func withSpend(err error, outs []sceneOut) error {
	if err == nil || SpentOn(err) > 0 {
		return err
	}
	var ue *UserError
	if errors.As(err, &ue) {
		return err
	}
	if c := madeCost(outs); c > 0 {
		return &SpentError{Err: err, CostUSD: c}
	}
	return err
}
