package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// fal storage, for a route whose provider cannot fetch our media itself. Sonilo's fetcher got
// HTTP 403 from media.codevertexafrica.com on every try (26 December 2026), while Mirelo and every
// platform we publish to read the same clip, so that route gets a short-lived copy on fal's CDN
// instead (owner, 26 December 2026). The contract is fal-js storage.ts: POST
// {rest}/storage/upload/initiate?storage_type=fal-cdn-v3 with content_type and file_name answers
// upload_url and file_url, the bytes are PUT to upload_url, and file_url is what a job reads.

// falRestBase is fal's REST API (tests point it at a fake server).
var falRestBase = "https://rest.fal.ai"

const (
	// falCopyTTL keeps a copy for an hour; the job reads it within minutes.
	falCopyTTL = time.Hour
	// maxFalCopyBytes stays under fal-js's single-request limit (90 MiB; above it fal splits
	// the upload into parts).
	maxFalCopyBytes = 90 << 20
)

// falUpload puts data on fal's CDN for ttl and returns the URL a fal job can read. The signed
// upload URL is never logged or put in an error.
func falUpload(ctx context.Context, client *http.Client, key, fileName, contentType string, data []byte, ttl time.Duration) (string, error) {
	if key == "" {
		return "", fmt.Errorf("fal upload: no key configured")
	}
	if len(data) == 0 || len(data) > maxFalCopyBytes {
		return "", fmt.Errorf("fal upload: file is 1 byte to %d MB", maxFalCopyBytes>>20)
	}
	body, _ := json.Marshal(map[string]string{"content_type": contentType, "file_name": fileName})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, falRestBase+"/storage/upload/initiate?storage_type=fal-cdn-v3", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Key "+key)
	life, _ := json.Marshal(map[string]int{"expiration_duration_seconds": int(ttl.Seconds())})
	req.Header.Set("X-Fal-Object-Lifecycle", string(life))
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fal upload initiate: %w", err)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", &ai.StatusError{Provider: "fal", Code: resp.StatusCode, Body: truncate(string(b), 300)}
	}
	var slot struct {
		UploadURL string `json:"upload_url"`
		FileURL   string `json:"file_url"`
	}
	if err := json.Unmarshal(b, &slot); err != nil || slot.UploadURL == "" || slot.FileURL == "" {
		return "", fmt.Errorf("fal upload initiate: incomplete reply")
	}

	put, err := http.NewRequestWithContext(ctx, http.MethodPut, slot.UploadURL, bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("fal upload: bad upload url")
	}
	put.Header.Set("Content-Type", contentType)
	put.ContentLength = int64(len(data))
	presp, err := client.Do(put)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drop the signed URL from the message
		}
		return "", fmt.Errorf("fal upload put: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(presp.Body, 64<<10))
	presp.Body.Close()
	if presp.StatusCode < 200 || presp.StatusCode > 299 {
		return "", fmt.Errorf("fal upload put: status %d", presp.StatusCode)
	}
	return slot.FileURL, nil
}

// falCopy downloads one of our media files and returns a fal-hosted copy that lives falCopyTTL.
func (s *Sounds) falCopy(ctx context.Context, key, src, name string) (string, error) {
	data, contentType, err := fetchBytes(ctx, s.http, src, "clip", maxFalCopyBytes)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(contentType, "video/") {
		contentType = "video/mp4"
	}
	return falUpload(ctx, s.http, key, name+".mp4", contentType, data, falCopyTTL)
}
