package handlers

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/google/uuid"
)

type reframeRequest struct {
	TenantID  string `json:"tenant_id"`
	VersionID string `json:"version_id"`
	SourceURL string `json:"source_url"`
	Format    string `json:"format"`
	// Encode is service_config media.encode (tenant over platform); nil keeps the defaults.
	Encode *media.EncodeProfile `json:"encode,omitempty"`
	// MaxBytes asks for a copy under a platform's file limit (WhatsApp 16 MB); 0 is none.
	MaxBytes int64 `json:"max_bytes,omitempty"`
}

type transcodeRequest struct {
	TenantID  string               `json:"tenant_id"`
	VersionID string               `json:"version_id"`
	SourceURL string               `json:"source_url"`
	SourceKey string               `json:"source_key"`
	Encode    *media.EncodeProfile `json:"encode,omitempty"`
	// MaxSeconds is the longest clip accepted for this upload (a short clip for a scene or a remix);
	// 0 keeps the server's limit.
	MaxSeconds int `json:"max_seconds,omitempty"`
}

// Transcode handles POST /api/v1/internal/creative/transcode (service key): an owner's uploaded
// video encoded for delivery as a media job of its version (media.Assembler.Transcode). The job
// is the version's own, so marketflow-api's job callback and poll settle it like any render.
// Local ffmpeg; nothing is charged. The original is deleted once the copy is stored.
func (h *OSHandler) Transcode(w http.ResponseWriter, r *http.Request) {
	if h.ads == nil || !h.jobs.Ready() {
		writeError(w, http.StatusServiceUnavailable, "video is not available on this server yet")
		return
	}
	var req transcodeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	tid, err := uuid.Parse(req.TenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "tenant_id must be a UUID")
		return
	}
	if _, err := uuid.Parse(req.VersionID); err != nil {
		writeError(w, http.StatusBadRequest, "version_id must be a UUID")
		return
	}
	h.startJob(w, r, tid, req.VersionID, false, nil, "upload",
		func(ctx context.Context) (*media.MediaResult, error) {
			return h.ads.Transcode(media.WithUploadLimit(ctx, req.MaxSeconds), tid, req.VersionID, req.SourceURL, req.SourceKey, req.Encode)
		})
}

// Reframe handles POST /api/v1/internal/creative/reframe (service key): a finished ad copied into
// another format for a platform that needs another shape (media.Assembler.Reframe). It runs as a
// media job (owner 2026-11-29: heavy media never on a held request): the first call starts it and
// answers 202 with the running job, a later call answers 200 with the stored file once it is done
// (the same job, never a second encode), and a failed or lost job starts again. Jobs share the
// pod's job slots, so a burst cannot starve renders (429 when full; the caller backs off). Local
// ffmpeg; nothing is charged.
func (h *OSHandler) Reframe(w http.ResponseWriter, r *http.Request) {
	if h.ads == nil || !h.jobs.Ready() {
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
	if _, err := uuid.Parse(req.VersionID); err != nil {
		writeError(w, http.StatusBadRequest, "version_id must be a UUID")
		return
	}
	if _, ok := media.Formats[req.Format]; !ok {
		writeError(w, http.StatusBadRequest, "format must be "+media.FormatsText)
		return
	}
	if req.MaxBytes < 0 || (req.MaxBytes > 0 && req.MaxBytes < 1<<20) {
		writeError(w, http.StatusBadRequest, "max_bytes must be 0 or at least 1 MB")
		return
	}
	h.startJob(w, r, tid, media.ReframeJobID(req.VersionID, media.VariantName(req.Format, req.MaxBytes)), false, nil, "reframe",
		func(ctx context.Context) (*media.MediaResult, error) {
			return h.ads.Reframe(ctx, tid, req.VersionID, req.SourceURL, req.Format, req.Encode, req.MaxBytes)
		})
}
