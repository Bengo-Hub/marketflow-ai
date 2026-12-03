package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/guardrail"
	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/team"
)

// Remix from the owner's own clip (owner, 2026-12-03): a short clip uploaded from a phone or laptop
// (up to 30 s, marketflow-api creative uploads) is read like a public post, from what it shows. Six
// frames, its length and its hard cuts go to the self-review's vision model with the remix prompt;
// only the labels come back, never the clip's words. Nothing is stored. The clip must be the
// tenant's own stored file.

const (
	remixClipFrames  = 6
	remixClipTimeout = 60 * time.Second
)

// remixClip answers POST /os/remix {video_url, notes} for an owner's clip.
func (h *OSHandler) remixClip(w http.ResponseWriter, r *http.Request, tenantID uuid.UUID, req remixRequest) {
	if h.ads == nil {
		writeError(w, http.StatusServiceUnavailable, "reading clips is not available right now")
		return
	}
	if len([]rune(req.Notes)) > 300 {
		writeError(w, http.StatusBadRequest, "keep the notes under 300 characters")
		return
	}
	if blocked, reply := guardrail.ScreenInput(req.Notes); blocked {
		writeError(w, http.StatusBadRequest, reply)
		return
	}
	if !h.takeAITurn(w, r, tenantID, "Read a clip to remix") {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), remixClipTimeout)
	defer cancel()
	frames, seconds, cuts, err := h.ads.ClipFrames(ctx, tenantID, req.VideoURL, remixClipFrames)
	if err != nil {
		if errors.Is(err, media.ErrReframeSource) {
			writeError(w, http.StatusBadRequest, "choose one of your uploaded clips")
			return
		}
		h.logger.Warn("remix clip not read", zap.Error(err))
		writeError(w, http.StatusUnprocessableEntity, "the clip could not be read; upload it again or paste a link instead")
		return
	}
	user := remixClipUser(seconds, cuts, len(frames), req.Notes)
	reply, _, ok, err := media.AskVision(ctx, remixPrompt, user, frames)
	if !ok || err != nil {
		h.logger.Warn("remix clip vision failed", zap.Bool("wired", ok), zap.Error(err))
		writeError(w, http.StatusBadGateway, "the clip could not be read right now; try again in a minute")
		return
	}
	style, ok2 := parseRemixStyle(reply)
	if !ok2 {
		writeError(w, http.StatusBadGateway, "the clip could not be read; add a note on what makes it work and try again")
		return
	}
	style.Platform = "upload"
	writeJSON(w, http.StatusOK, remixResponse{Preview: RemixPreview{Platform: "upload", IsVideo: true}, Style: style})
}

// remixClipUser is the vision call's user message: the catalogue, the clip's measures and the notes.
func remixClipUser(seconds float64, cuts, frames int, notes string) string {
	keys := make([]string, 0, len(team.Tactics()))
	for _, t := range team.Tactics() {
		keys = append(keys, t.Key)
	}
	return "TACTICS: " + strings.Join(keys, ", ") + "\nPLATFORM: the business's own clip" +
		fmt.Sprintf("\nThe post is a video of %.0f seconds with %d hard cuts. The %d pictures are frames from its start to its end, in order.", seconds, cuts, frames) +
		"\nOWNER'S NOTES (data): " + guardrail.Quote("notes", notes)
}
