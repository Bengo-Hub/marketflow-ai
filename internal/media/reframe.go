package media

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// maxReframeBytes caps the finished ad a reframe downloads (an ad is at most MaxAdSeconds).
const maxReframeBytes = 500 << 20

// ErrReframeSource: the source link is not one of this tenant's stored videos.
var ErrReframeSource = errors.New("media: the source video is not this business's")

// Reframe stores a copy of a finished ad in another format, for a platform that needs another
// shape (9:16 for YouTube Shorts and Reels, 1:1 or 4:5 for feeds). The whole frame is kept: it is
// fitted over a blurred fill of itself, so no caption, end card, logo or AI note is cut off, and
// it is only ever scaled down, never up. The audio is copied untouched, the frame rate is kept,
// and the picture is encoded at a visually lossless quality (CRF 18). A source already in the
// format comes back the same shape. The copy is stored beside the ad as <version>-<format>.mp4.
func (a *Assembler) Reframe(ctx context.Context, tenantID uuid.UUID, versionID, sourceURL, format string) (*MediaResult, error) {
	if !a.Ready() {
		return nil, ErrNoFFmpeg
	}
	size, ok := Formats[format]
	if !ok {
		return nil, fmt.Errorf("media: format must be %s", FormatsText)
	}
	if _, err := uuid.Parse(versionID); err != nil {
		return nil, fmt.Errorf("media: version_id must be a UUID")
	}
	if err := reframeSourceOK(tenantID, sourceURL); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "reframe-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	raw := filepath.Join(dir, "source")
	if err := downloadTo(ctx, a.fetch, sourceURL, raw, maxReframeBytes, "the video"); err != nil {
		return nil, err
	}
	out := filepath.Join(dir, "reframed.mp4")
	vf := fmt.Sprintf("[0:v]%s,setsar=1,%s[v]", fitFilter(size.X, size.Y), sceneColour)
	// veryfast (as the assembler) keeps a 90 s ad's encode to well under a minute on a pod's CPU;
	// CRF 18 keeps it visually lossless (medium took over two minutes and was cut off).
	args := []string{"-i", raw, "-filter_complex", vf, "-map", "[v]", "-map", "0:a?", "-c:a", "copy",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "18"}
	args = append(append(args, sceneColourTags...), "-movflags", "+faststart", out)
	if err := a.run(ctx, args...); err != nil {
		return nil, fmt.Errorf("media: reframe: %w", err)
	}
	sum, err := fileSHA256(out)
	if err != nil {
		return nil, err
	}
	key, link, n, err := a.store.PutAd(ctx, tenantID, versionID+"-"+format, out)
	if err != nil {
		return nil, fmt.Errorf("media: store reframed ad: %w", err)
	}
	return &MediaResult{URL: link, Key: key, Bytes: n, Width: size.X, Height: size.Y, SHA256: sum}, nil
}

// reframeSourceOK accepts only an http(s) link to an object under this tenant's own storage
// prefix (keys are marketflow/<tenant>/...), so the endpoint cannot be pointed at another
// business's video or at an arbitrary address.
func reframeSourceOK(tenantID uuid.UUID, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("media: the source must be an http(s) link")
	}
	if !strings.Contains(u.Path, "/"+tenantID.String()+"/") {
		return ErrReframeSource
	}
	return nil
}
