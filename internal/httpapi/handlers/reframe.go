package handlers

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// reframeSlots caps the reframes encoding at once on this pod: each is a full 1080p x264 encode,
// so a burst of posts cannot starve the pod's other work. A caller over the cap gets 429 and
// retries with its own backoff (marketflow-api's publish runner).
var reframeSlots = make(chan struct{}, 2)

type reframeRequest struct {
	TenantID  string `json:"tenant_id"`
	VersionID string `json:"version_id"`
	SourceURL string `json:"source_url"`
	Format    string `json:"format"`
}

// Reframe handles POST /api/v1/internal/creative/reframe (service key): a finished ad copied into
// another format for a platform that needs another shape (media.Assembler.Reframe). No AI is
// used and nothing is charged; it is local ffmpeg. Answers 200 with the stored file.
func (h *OSHandler) Reframe(w http.ResponseWriter, r *http.Request) {
	if h.ads == nil {
		writeError(w, http.StatusServiceUnavailable, "video is not available on this server yet")
		return
	}
	var req reframeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	tid, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	if _, ok := media.Formats[req.Format]; !ok {
		writeError(w, http.StatusBadRequest, "format must be "+media.FormatsText)
		return
	}
	select {
	case reframeSlots <- struct{}{}:
		defer func() { <-reframeSlots }()
	default:
		writeError(w, http.StatusTooManyRequests, "busy reframing other videos; try again shortly")
		return
	}
	res, err := h.ads.Reframe(r.Context(), tid, req.VersionID, req.SourceURL, req.Format)
	switch {
	case errors.Is(err, media.ErrNoFFmpeg):
		writeError(w, http.StatusServiceUnavailable, "video is not available on this server yet")
		return
	case errors.Is(err, media.ErrReframeSource):
		writeError(w, http.StatusForbidden, err.Error())
		return
	case err != nil:
		h.logger.Warn("reframe failed", zap.String("version", req.VersionID), zap.String("format", req.Format), zap.Error(err))
		writeError(w, http.StatusBadGateway, "the video could not be reframed")
		return
	}
	writeJSON(w, http.StatusOK, res)
}
