package handlers

import (
	"context"
	"time"

	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/team"
)

// keepTurnBudget bounds the one call that keeps a finished turn.
const keepTurnBudget = 5 * time.Second

// keepTurn has marketflow-api keep a finished team turn, beside the answer: the owner never waits for
// it. It is asked once; a turn that could not be kept is missing from the list and nothing else.
func (h *OSHandler) keepTurn(ctx context.Context, t team.Turn, ok bool, started time.Time) {
	keeper, can := h.source.(team.TurnKeeper)
	if !ok || !can {
		return
	}
	t.StartedAt = started.UTC()
	go func() {
		defer func() {
			if p := recover(); p != nil {
				h.logger.Error("team turn not kept", zap.String("run_id", t.RunID), zap.Any("panic", p))
			}
		}()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keepTurnBudget)
		defer cancel()
		if err := keeper.KeepTurn(ctx, t); err != nil {
			h.logger.Warn("team turn not kept", zap.String("run_id", t.RunID), zap.Error(err))
		}
	}()
}
