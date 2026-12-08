package media

import (
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"math"
	"strconv"
	"strings"
)

// The safe zone of a vertical video ad (owner, 2026-12-08). Meta warned on a boost that "text on
// your video may be covered by your profile icon or call-to-action button": in Reels and Stories
// the profile name and icon sit over the top of the frame and the caption, buttons and call to
// action over the bottom. Meta's Reels ads guidance keeps text out of the top 14%, the bottom 35%
// and 6% on each side of a 9:16 frame, so every word the template ad draws (the intro, the scene
// captions, the spoken captions, the AI note and the end card) stays inside that rectangle.
//
// The margins are settings, not code: marketflow-api sends its service_config media.safe_zone
// with the render (route field safe_zone) and a field that is missing or out of range keeps
// DefaultSafeZone. Square and landscape formats are not covered by the Reels buttons and keep the
// layout they had before.

// SafeZone is the share of the frame kept clear of text on each edge, from 0 to 1.
type SafeZone struct {
	Top    float64 `json:"top,omitempty"`
	Bottom float64 `json:"bottom,omitempty"`
	Side   float64 `json:"side,omitempty"`
}

// DefaultSafeZone is Meta's Reels safe zone for 9:16.
var DefaultSafeZone = SafeZone{Top: 0.14, Bottom: 0.35, Side: 0.06}

// Bounds a configured margin must sit in; outside them the default is kept, so a typo can never
// squeeze the words into a sliver or push them under the buttons.
const (
	maxSafeTop    = 0.30
	maxSafeBottom = 0.50
	maxSafeSide   = 0.15
)

// UnmarshalJSON reads each margin as a number or a numeric string and leaves anything else at
// zero (the default), so a badly typed setting never fails the render it rides on.
func (z *SafeZone) UnmarshalJSON(b []byte) error {
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		*z = SafeZone{}
		return nil
	}
	num := func(k string) float64 {
		switch v := raw[k].(type) {
		case float64:
			return v
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				return f
			}
		}
		return 0
	}
	*z = SafeZone{Top: num("top"), Bottom: num("bottom"), Side: num("side")}
	return nil
}

// Resolve is the zone in force: each field from z when it is in range, else the default.
func (z *SafeZone) Resolve() SafeZone {
	out := DefaultSafeZone
	if z == nil {
		return out
	}
	pick := func(v, hi float64, dst *float64) {
		if v > 0 && v <= hi && !math.IsNaN(v) {
			*dst = v
		}
	}
	pick(z.Top, maxSafeTop, &out.Top)
	pick(z.Bottom, maxSafeBottom, &out.Bottom)
	pick(z.Side, maxSafeSide, &out.Side)
	return out
}

// textLayout is where a video's words go in one frame, in pixels.
type textLayout struct {
	W, H int
	// Safe is the rectangle every word stays in.
	Safe image.Rectangle
	// MaxW is the widest a caption line may be, centred in the frame.
	MaxW int
	// CaptionBottom is where the spoken captions end; SceneBottom where the intro and the scene
	// captions end, above the spoken words.
	CaptionBottom, SceneBottom int
	// NoteY places the AI note: its top when NoteFromTop, else its bottom.
	NoteY       int
	NoteFromTop bool
	// EndCard is the rectangle the end card's words are laid out in.
	EndCard image.Rectangle
}

// Type sizes shared by the layout and the drawing: the short side divided by these.
const noteDivisor = 40

// textFont is the size composeTextStyled starts from for a divisor.
func textFont(W, H int, divisor float64) float64 {
	return math.Max(float64(layoutUnit(W, H))/divisor, 22)
}

// vertical reports whether a format is a 9:16 video, the one Reels and Stories cover with buttons.
func vertical(size image.Point) bool { return size.Y*9 >= size.X*16 }

// layoutFor is the text layout of a format under the zone z (nil: the default).
func layoutFor(format string, z *SafeZone) (textLayout, error) {
	size, ok := Formats[format]
	if !ok {
		return textLayout{}, fmt.Errorf("media: unknown format %q", format)
	}
	W, H := size.X, size.Y
	l := textLayout{W: W, H: H, MaxW: int(float64(W) * safeBandWidth)}
	if !vertical(size) {
		// Square and landscape: the band they always had (two thirds of the width, from 18.75%
		// of the height, spoken words ending at 72%, the AI note under them).
		l.Safe = image.Rect(0, int(float64(H)*safeBandTop), W, H)
		l.CaptionBottom, l.SceneBottom = int(float64(H)*captionBottomY), int(float64(H)*introBottom)
		l.NoteY, l.NoteFromTop = int(float64(H)*noteTop), true
		l.EndCard = image.Rect(0, 0, W, H)
		return l, nil
	}
	s := z.Resolve()
	l.Safe = image.Rect(int(math.Ceil(float64(W)*s.Side)), int(math.Ceil(float64(H)*s.Top)),
		W-int(math.Ceil(float64(W)*s.Side)), H-int(math.Ceil(float64(H)*s.Bottom)))
	// A caption box reaches about a third of its type size past its words on each side.
	capFont := textFont(W, H, captionDivisor)
	if room := l.Safe.Dx() - 2*int(capFont*0.4); room < l.MaxW {
		l.MaxW = room
	}
	// From the bottom of the safe zone up: the AI note's line, the spoken captions (two lines and
	// their box), then the intro and scene captions above them.
	noteFont := textFont(W, H, noteDivisor)
	l.NoteY = l.Safe.Max.Y
	l.CaptionBottom = l.NoteY - int(noteFont*1.2) - int(noteFont*0.5)
	l.SceneBottom = l.CaptionBottom - 2*int(capFont*1.2) - int(capFont*0.5)
	// The end card's words stay above the note, which is drawn over it.
	l.EndCard = image.Rect(l.Safe.Min.X, l.Safe.Min.Y, l.Safe.Max.X, l.NoteY-int(noteFont*1.2)-int(noteFont*0.3))
	return l, nil
}

// composeEndCard draws the end card for a video. In a vertical video its band, logo and words are
// laid out inside the safe zone and placed there; other formats get the full-frame overlay.
func composeEndCard(format string, o Overlay, z *SafeZone) (*image.RGBA, error) {
	lay, err := layoutFor(format, z)
	if err != nil {
		return nil, err
	}
	if lay.EndCard == image.Rect(0, 0, lay.W, lay.H) {
		return ComposeOverlay(format, o)
	}
	inner := image.NewRGBA(image.Rect(0, 0, lay.EndCard.Dx(), lay.EndCard.Dy()))
	if err := drawOverlay(inner, o); err != nil {
		return nil, err
	}
	canvas := image.NewRGBA(image.Rect(0, 0, lay.W, lay.H))
	draw.Draw(canvas, lay.EndCard, inner, image.Point{}, draw.Src)
	return canvas, nil
}
