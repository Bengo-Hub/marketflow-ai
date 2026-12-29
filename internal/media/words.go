package media

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Words in a picture or video (owner, 2026-12-26): a file the owner uploads was made outside
// MarketFlow, so nobody has read what it says. The self-review's vision model copies the words it
// shows and the compliance review checks them like any other text. Only what is seen is read: a
// video's spoken words are not.

// Bounds of one reading.
const (
	wordFrames     = 8
	maxWordLines   = 40
	pictureTimeout = 20 * time.Second
)

const wordsPrompt = `Copy every word printed in these pictures exactly as written, one line of print per item, in any language. Leave out words on ordinary objects in the background and tiny print you cannot read. The pictures may be frames of one video: list a repeated line once.
Then say in one short sentence what is shown and sold.
Reply with JSON only: {"lines":["..."],"shows":"..."}. With no words answer {"lines":[],"shows":"..."}.`

// ErrNoVision is a reading without a vision model.
var ErrNoVision = errors.New("media: no vision model is configured")

// MediaWords is what a file says and shows.
type MediaWords struct {
	Lines []string `json:"lines"`
	Shows string   `json:"shows"`
}

// ReadWords reads one of the tenant's own stored files: a picture, or a video by its frames.
func ReadWords(ctx context.Context, posters *Posters, ads *Ads, tenantID uuid.UUID, link string, video bool) (MediaWords, error) {
	var images []string
	if video {
		frames, _, _, err := ads.ClipFrames(ctx, tenantID, link, wordFrames)
		if err != nil {
			return MediaWords{}, err
		}
		images = frames
	} else {
		if err := reframeSourceOK(tenantID, link); err != nil {
			return MediaWords{}, err
		}
		if posters == nil {
			return MediaWords{}, ErrNoVision
		}
		dctx, cancel := context.WithTimeout(ctx, pictureTimeout)
		defer cancel()
		img, err := posters.download(dctx, link)
		if err != nil {
			return MediaWords{}, err
		}
		b, err := reviewJPEG(img)
		if err != nil {
			return MediaWords{}, err
		}
		images = []string{"data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)}
	}
	reply, _, ok, err := AskVision(ctx, wordsPrompt, "Copy the words.", images)
	if !ok {
		return MediaWords{}, ErrNoVision
	}
	if err != nil {
		return MediaWords{}, err
	}
	return parseWords(reply)
}

func parseWords(reply string) (MediaWords, error) {
	start, end := strings.Index(reply, "{"), strings.LastIndex(reply, "}")
	var raw struct {
		Lines *[]string `json:"lines"`
		Shows string    `json:"shows"`
	}
	if start < 0 || end <= start || json.Unmarshal([]byte(reply[start:end+1]), &raw) != nil || raw.Lines == nil {
		return MediaWords{}, fmt.Errorf("media: the words could not be read")
	}
	out := MediaWords{Lines: []string{}, Shows: truncate(strings.TrimSpace(raw.Shows), 300)}
	seen := map[string]bool{}
	for _, l := range *raw.Lines {
		l = truncate(strings.Join(strings.Fields(l), " "), 300)
		if k := strings.ToLower(l); l != "" && !seen[k] && len(out.Lines) < maxWordLines {
			seen[k] = true
			out.Lines = append(out.Lines, l)
		}
	}
	return out, nil
}
