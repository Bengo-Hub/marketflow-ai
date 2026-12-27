package team

import (
	"go.uber.org/zap"
)

// dropTally counts why the day's ideas were left out, so a set that comes back short says why in
// one log line (a shared Forever set came back with 4 ideas and no story idea on 2026-12-26 with
// nothing in the logs). A nil tally counts nothing.
type dropTally map[string]int

// Reasons an idea or story idea is left out.
const (
	dropNotJSON   = "not_json"
	dropOffering  = "unknown_offering"
	dropShort     = "too_short"
	dropParts     = "part_missing_or_vague"
	dropMarks     = "shared_marks"
	dropDuplicate = "duplicate"
	dropNoCast    = "no_cast"
	dropChecks    = "failed_checks"
	dropModel     = "model_failed"
	dropNoTime    = "no_time"
)

func (d dropTally) add(reason string) {
	if d != nil {
		d[reason]++
	}
}

// logShort writes one line when fewer than asked were kept.
func (r *Runtime) logShort(what string, kept, asked int, shared bool, d dropTally) {
	if kept >= asked {
		return
	}
	r.logger.Info("today's "+what+": fewer kept than asked",
		zap.Int("kept", kept), zap.Int("asked", asked), zap.Bool("shared", shared), zap.Any("dropped", map[string]int(d)))
}
