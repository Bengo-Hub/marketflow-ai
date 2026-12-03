package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// An owner's own video (owner 2026-11-30): uploaded straight to the bucket (httpware video-sources,
// up to 1 GB), then encoded here once, the way video sites deliver, into a file small enough to
// post, boost, use as an ad scene or show as a testimonial. The original is deleted as soon as
// the copy is stored (owner decision 2026-11-30).
const (
	// maxSourceVideoBytes matches httpware's video-sources limit.
	maxSourceVideoBytes = 1 << 30
	// uploadLongSide and uploadShortSide bound the delivered picture (1080p either way round);
	// a smaller video is never scaled up.
	uploadLongSide  = 1920
	uploadShortSide = 1080
	// uploadMaxFPS caps the frame rate: a 60 fps phone clip plays smoothly at 30 on every feed
	// and costs half the bits.
	uploadMaxFPS = 30
)

// DefaultUploadMaxSeconds bounds an uploaded video's length so its encode fits the job budget
// on the pod's small CPU share (MF_UPLOAD_MAX_SECONDS overrides it).
const DefaultUploadMaxSeconds = 180

// ErrUploadSource: the link is not one of this tenant's uploaded originals.
var ErrUploadSource = errors.New("media: the uploaded video is not this business's")

// SourceDeleter removes a stored object; the bucket store implements it.
type SourceDeleter interface {
	DeleteKey(ctx context.Context, key string) error
}

// WithUploadMaxSeconds sets the longest uploaded video accepted (0 or less keeps the default).
func (a *Assembler) WithUploadMaxSeconds(n int) *Assembler {
	if n > 0 {
		a.uploadMax = n
	}
	return a
}

// Transcode encodes an uploaded video with the delivery profile, stores it as the version's
// video and then deletes the original (sourceKey) when the store can. The picture keeps its
// shape, is brought within 1080p and 30 fps, and is never scaled up.
func (a *Assembler) Transcode(ctx context.Context, tenantID uuid.UUID, versionID, sourceURL, sourceKey string, encode *EncodeProfile) (*MediaResult, error) {
	if !a.Ready() {
		return nil, ErrNoFFmpeg
	}
	if _, err := uuid.Parse(versionID); err != nil {
		return nil, fmt.Errorf("media: version_id must be a UUID")
	}
	if err := reframeSourceOK(tenantID, sourceURL); err != nil {
		return nil, ErrUploadSource
	}
	if sourceKey != "" && !strings.HasPrefix(sourceKey, "marketflow/"+tenantID.String()+"/video-sources/") {
		return nil, ErrUploadSource
	}
	dir, err := os.MkdirTemp("", "upload-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	raw := filepath.Join(dir, "source")
	if err := downloadTo(ctx, a.fetch, sourceURL, raw, maxSourceVideoBytes, "the video"); err != nil {
		return nil, err
	}
	seconds, err := a.probeSeconds(ctx, raw)
	if err != nil {
		return nil, err
	}
	limit := a.uploadMax
	if limit <= 0 {
		limit = DefaultUploadMaxSeconds
	}
	if n := uploadLimitFrom(ctx); n > 0 && n < limit {
		limit = n
	}
	if seconds > float64(limit) {
		return nil, fmt.Errorf("media: the video is %.0f s long; up to %d s can be used", seconds, limit)
	}
	w, h, err := a.probeSize(ctx, raw)
	if err != nil {
		return nil, err
	}
	tw, th := fitWithin(w, h)
	enc := DefaultEncodeProfile().With(encode)
	out := filepath.Join(dir, "upload.mp4")
	args := []string{"-i", raw, "-map", "0:v:0", "-map", "0:a:0?",
		"-vf", fmt.Sprintf("scale=%d:%d:flags=lanczos,setsar=1,format=yuv420p", tw, th), "-fpsmax", strconv.Itoa(uploadMaxFPS)}
	args = append(args, enc.VideoArgs(tw, th, uploadMaxFPS, a.threads)...)
	args = append(append(args, enc.AudioArgs()...), "-movflags", "+faststart", out)
	if err := a.run(ctx, args...); err != nil {
		return nil, fmt.Errorf("media: encode the video: %w", err)
	}
	sum, err := fileSHA256(out)
	if err != nil {
		return nil, err
	}
	key, link, n, err := a.store.PutAd(ctx, tenantID, versionID, out)
	if err != nil {
		return nil, fmt.Errorf("media: store the video: %w", err)
	}
	if d, ok := a.store.(SourceDeleter); ok && sourceKey != "" {
		if derr := d.DeleteKey(ctx, sourceKey); derr != nil {
			a.logger.Warn("uploaded original not deleted; the bucket lifecycle removes it")
		}
	}
	return &MediaResult{URL: link, Key: key, Bytes: n, Seconds: seconds, Width: tw, Height: th, SHA256: sum}, nil
}

// fitWithin is the delivered size of a w x h video: within 1080p either way round, the shape
// kept, both sides even, never larger than the source.
func fitWithin(w, h int) (int, int) {
	long, short := uploadLongSide, uploadShortSide
	scale := 1.0
	if w >= h {
		scale = min(1, float64(long)/float64(w), float64(short)/float64(h))
	} else {
		scale = min(1, float64(short)/float64(w), float64(long)/float64(h))
	}
	tw, th := int(float64(w)*scale), int(float64(h)*scale)
	return max(2, tw-tw%2), max(2, th-th%2)
}

var videoSizeRe = regexp.MustCompile(`Video: [^\n]*?(\d{2,5})x(\d{2,5})`)
var rotateRe = regexp.MustCompile(`rotation of (-?\d+(?:\.\d+)?) degrees|rotate\s*:\s*(-?\d+)`)

// probeSize reads the first video stream's displayed size from ffmpeg's header report; a phone
// video stored sideways (rotation 90 or 270) reports its shown size.
func (a *Assembler) probeSize(ctx context.Context, path string) (int, int, error) {
	b, _ := runReport(ctx, a.ffmpeg, path)
	m := videoSizeRe.FindSubmatch(b)
	if m == nil {
		return 0, 0, fmt.Errorf("media: the file has no video picture")
	}
	w, _ := strconv.Atoi(string(m[1]))
	h, _ := strconv.Atoi(string(m[2]))
	if r := rotateRe.FindSubmatch(b); r != nil {
		deg := string(r[1])
		if deg == "" {
			deg = string(r[2])
		}
		if d, err := strconv.ParseFloat(deg, 64); err == nil && (int(d)%180 == 90 || int(d)%180 == -90) {
			w, h = h, w
		}
	}
	if w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("media: the video size could not be read")
	}
	return w, h, nil
}
