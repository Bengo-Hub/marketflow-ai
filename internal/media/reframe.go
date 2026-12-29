package media

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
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
// and the picture is encoded once with the delivery profile (encodeprofile.go; the old CRF 18
// made a copy bigger than the ad it came from). A source already in the format comes back the
// same shape. The copy is stored beside the ad as <version>-<format>.mp4.
//
// maxBytes above 0 asks for a copy that fits a platform's file limit (WhatsApp's 16 MB): when
// the delivery encode is bigger, it is encoded again at the bitrate the limit allows
// (fitUnder), and the copy is stored as <version>-<format>-<n>mb.mp4.
func (a *Assembler) Reframe(ctx context.Context, tenantID uuid.UUID, versionID, sourceURL, format string, encode *EncodeProfile, maxBytes int64) (*MediaResult, error) {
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
	enc := DefaultEncodeProfile().With(encode)
	args := []string{"-i", raw, "-filter_complex", vf, "-map", "[v]", "-map", "0:a?", "-c:a", "copy"}
	args = append(args, enc.VideoArgs(size.X, size.Y, adFPS, a.threads)...)
	args = append(append(args, sceneColourTags...), "-movflags", "+faststart", out)
	if err := a.run(ctx, args...); err != nil {
		return nil, fmt.Errorf("media: reframe: %w", err)
	}
	if maxBytes > 0 {
		if err := a.fitUnder(ctx, raw, vf, out, size.X, size.Y, maxBytes); err != nil {
			return nil, err
		}
	}
	sum, err := fileSHA256(out)
	if err != nil {
		return nil, err
	}
	key, link, n, err := a.store.PutAd(ctx, tenantID, versionID+"-"+VariantName(format, maxBytes), out)
	if err != nil {
		return nil, fmt.Errorf("media: store reframed ad: %w", err)
	}
	return &MediaResult{URL: link, Key: key, Bytes: n, Width: size.X, Height: size.Y, SHA256: sum}, nil
}

// VariantName is a reframed copy's name: the format, with the size limit in MB when one is set.
func VariantName(format string, maxBytes int64) string {
	if maxBytes <= 0 {
		return format
	}
	return fmt.Sprintf("%s-%dmb", format, maxBytes>>20)
}

const (
	minVariantBytes = 1 << 20
	// variantAudioKbps is the audio of a size-limited copy: speech and music stay clear at 96k.
	variantAudioKbps = 96
	// variantTries bounds the size fit: a second try at 85% of the rate catches an overshoot.
	variantTries = 2
)

var durationRe = regexp.MustCompile(`Duration: (\d+):(\d+):(\d+(?:\.\d+)?)`)

// runReport is ffmpeg's header report of a file (ffmpeg -i with no output), which lists its
// length, streams, sizes and rotation; no ffprobe needed. ffmpeg exits non-zero without an
// output file, so only the text matters.
func runReport(ctx context.Context, ffmpeg, path string) ([]byte, error) {
	return exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-i", path).CombinedOutput()
}

// probeSeconds reads a file's length from ffmpeg's own header report.
func (a *Assembler) probeSeconds(ctx context.Context, path string) (float64, error) {
	b, _ := runReport(ctx, a.ffmpeg, path)
	m := durationRe.FindSubmatch(b)
	if m == nil {
		return 0, fmt.Errorf("media: the video length could not be read")
	}
	h, _ := strconv.Atoi(string(m[1]))
	mi, _ := strconv.Atoi(string(m[2]))
	s, _ := strconv.ParseFloat(string(m[3]), 64)
	sec := float64(h*3600+mi*60) + s
	if sec <= 0 {
		return 0, fmt.Errorf("media: the video has no length")
	}
	return sec, nil
}

// variantKbps is the video bitrate that keeps a seconds-long file under maxBytes with the audio
// and 8% container headroom; 0 when the limit is too small for the length.
func variantKbps(maxBytes int64, seconds float64) int {
	total := float64(maxBytes) * 0.92 * 8 / 1000 / seconds
	v := int(total) - variantAudioKbps
	if v < 150 {
		return 0
	}
	return v
}

// fitUnder encodes out again under maxBytes when it is bigger, at most variantTries times.
func (a *Assembler) fitUnder(ctx context.Context, raw, vf, out string, w, h int, maxBytes int64) error {
	if maxBytes < minVariantBytes {
		return fmt.Errorf("media: a size limit must be at least 1 MB")
	}
	st, err := os.Stat(out)
	if err != nil {
		return err
	}
	if st.Size() <= maxBytes {
		return nil
	}
	seconds, err := a.probeSeconds(ctx, out)
	if err != nil {
		return err
	}
	kbps := variantKbps(maxBytes, seconds)
	if kbps == 0 {
		return fmt.Errorf("media: a %.0f s video cannot fit in %d MB", seconds, maxBytes>>20)
	}
	for try := 0; try < variantTries; try++ {
		args := []string{"-i", raw, "-filter_complex", vf, "-map", "[v]", "-map", "0:a?",
			"-c:a", "aac", "-b:a", fmt.Sprintf("%dk", variantAudioKbps),
			"-c:v", "libx264", "-preset", DefaultEncodeProfile().Preset, "-b:v", fmt.Sprintf("%dk", kbps),
			"-maxrate", fmt.Sprintf("%dk", kbps*12/10), "-bufsize", fmt.Sprintf("%dk", kbps*2),
			"-profile:v", "high", "-pix_fmt", "yuv420p"}
		args = append(args, threadArgs(a.threads)...)
		args = append(append(args, sceneColourTags...), "-movflags", "+faststart", out)
		if err := a.run(ctx, args...); err != nil {
			return fmt.Errorf("media: fit under the size limit: %w", err)
		}
		if st, err = os.Stat(out); err != nil {
			return err
		}
		if st.Size() <= maxBytes {
			return nil
		}
		kbps = kbps * 85 / 100
	}
	return fmt.Errorf("media: the video is still over %d MB after %d tries", maxBytes>>20, variantTries)
}

// reframeSourceOK accepts only an http(s) link to an object under this tenant's own storage
// prefix (keys are marketflow/<tenant>/...), so the endpoint cannot be pointed at another
// business's video or at an arbitrary address.
func reframeSourceOK(tenantID uuid.UUID, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("%w: the source must be an http(s) link", ErrReframeSource)
	}
	if !strings.Contains(u.Path, "/"+tenantID.String()+"/") {
		return ErrReframeSource
	}
	return nil
}
