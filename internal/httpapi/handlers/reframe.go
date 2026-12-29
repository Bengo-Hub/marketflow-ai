package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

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
	// Panel asks for a designed panel beside the video in place of a blurred fill (ads, where the
	// owner wants neither blurred sides nor empty bars).
	Panel *panelRequest `json:"panel,omitempty"`
}

// panelRequest is what the panel shows: the end card's own fields and the offering's picture.
type panelRequest struct {
	Headline  string           `json:"headline"`
	Subline   string           `json:"subline"`
	Price     string           `json:"price"`
	CTA       string           `json:"cta"`
	Contacts  []media.Contact  `json:"contacts"`
	Accent    string           `json:"accent"`
	LogoURL   string           `json:"logo_url"`
	LogoPlate media.PlateStyle `json:"logo_plate"`
	PhotoURL  string           `json:"photo_url"`
}

// panel is the request as media draws it; ok is false for one without a headline or with a colour
// that is none.
func (p panelRequest) panel() (media.Panel, bool) {
	accent, err := parseHexColor(p.Accent)
	if err != nil || strings.TrimSpace(p.Headline) == "" {
		return media.Panel{}, false
	}
	return media.Panel{LogoURL: p.LogoURL, PhotoURL: p.PhotoURL, Overlay: media.Overlay{Headline: p.Headline, Subline: p.Subline,
		Price: p.Price, CTA: p.CTA, Contacts: p.Contacts, Accent: accent, Plate: p.LogoPlate}}, true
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
// ffmpeg; nothing is charged. With "panel" the copy is a job of its own and carries a designed panel
// (media.Assembler.ReframeWithPanel).
func (h *OSHandler) Reframe(w http.ResponseWriter, r *http.Request) {
	if h.ads == nil || !h.jobs.Ready() {
		writeError(w, http.StatusServiceUnavailable, "video is not available on this server yet")
		return
	}
	var req reframeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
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
	if req.Panel != nil {
		p, ok := req.Panel.panel()
		if !ok || req.MaxBytes > 0 {
			writeError(w, http.StatusBadRequest, "a panel needs a headline and an accent #rrggbb, and takes no max_bytes")
			return
		}
		h.startJob(w, r, tid, media.ReframeJobID(req.VersionID, media.PanelVariant(req.Format)), false, nil, "reframe",
			func(ctx context.Context) (*media.MediaResult, error) {
				return h.ads.ReframeWithPanel(ctx, tid, req.VersionID, req.SourceURL, req.Format, req.Encode, p)
			})
		return
	}
	h.startJob(w, r, tid, media.ReframeJobID(req.VersionID, media.VariantName(req.Format, req.MaxBytes)), false, nil, "reframe",
		func(ctx context.Context) (*media.MediaResult, error) {
			return h.ads.Reframe(ctx, tid, req.VersionID, req.SourceURL, req.Format, req.Encode, req.MaxBytes)
		})
}
