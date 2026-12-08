package media

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// Captions are drawn by our compositor, like poster text, so every word on
// screen is exactly the script's (most viewers watch muted).

// CaptionLine is one caption shown from Start to End.
type CaptionLine struct {
	Text  string  `json:"text"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// Caption pacing: short lines that a viewer reads at a glance.
const (
	captionMaxWords   = 4
	captionMaxSeconds = 1.8
	captionMinSeconds = 0.6
)

// CaptionLines groups word timings into lines of up to captionMaxWords words
// or captionMaxSeconds, breaking after a sentence end. Each line stays on
// screen until the next starts (short gaps are bridged), so captions never
// flicker between words.
func CaptionLines(words []WordTiming) []CaptionLine {
	var lines []CaptionLine
	var cur []WordTiming
	flush := func() {
		if len(cur) == 0 {
			return
		}
		texts := make([]string, len(cur))
		for i, w := range cur {
			texts[i] = w.Text
		}
		lines = append(lines, CaptionLine{Text: strings.Join(texts, " "), Start: cur[0].Start, End: cur[len(cur)-1].End})
		cur = cur[:0]
	}
	for _, w := range words {
		if strings.TrimSpace(w.Text) == "" {
			continue
		}
		if len(cur) > 0 && (len(cur) >= captionMaxWords || w.End-cur[0].Start > captionMaxSeconds) {
			flush()
		}
		cur = append(cur, w)
		if strings.HasSuffix(w.Text, ".") || strings.HasSuffix(w.Text, "!") || strings.HasSuffix(w.Text, "?") {
			flush()
		}
	}
	flush()
	// A short line is held for captionMinSeconds and a short gap is bridged, but a
	// line never runs into the next: two captions are never on screen at once.
	for i := range lines {
		if lines[i].End-lines[i].Start < captionMinSeconds {
			lines[i].End = lines[i].Start + captionMinSeconds
		}
		if i+1 < len(lines) {
			if next := lines[i+1].Start; lines[i].End > next || next-lines[i].End < 0.4 {
				lines[i].End = next
			}
		}
	}
	return lines
}

// Caption placement, as fractions of the frame. Every caption sits inside the safe band:
// two thirds of the width and the middle 62.5% of the height (a 720x1200 window in
// 1080x1920, 1280x675 in 1920x1080), clear of the feed's own buttons and the end card's
// band. Type is sized from the short side, so landscape captions match portrait ones.
// Owner 2026-11-30 (J7): all words sit low and small, never over a presenter's face: the
// spoken words end at 72% of the height (TikTok's own captions and buttons take the bottom sixth,
// Reels ads ask for about a third, so 28% stays clear), and a scene's on-screen caption sits just
// above them in the lower third (introBottom), where the intro also goes.
// Owner 2026-12-08: a 9:16 video now follows Meta's Reels safe zone instead (safe_zone.go); these
// fractions stay the layout of square and landscape videos.
const (
	safeBandWidth  = 2.0 / 3
	safeBandTop    = 0.1875
	captionBottomY = 0.72 // spoken-word captions end here
	// Type sizes: the short side divided by these (was 16 for both before J7).
	captionDivisor      = 20
	sceneCaptionDivisor = 22
)

// ComposeCaption draws one spoken-word caption on a transparent canvas of the format:
// bold white text with a black outline, at most 2 lines, centred low in the safe band.
//
// Captions sit at the bottom left on a translucent dark box, the way YouTube shows its own
// captions (owner, 2026-12-05): centred outlined words read as a title over the picture, and the
// box keeps them readable over any scene.
func ComposeCaption(format, text string) (*image.RGBA, error) {
	return composeCaption(format, text, nil)
}

// composeCaption is ComposeCaption under the safe zone z (nil: the default).
func composeCaption(format, text string, z *SafeZone) (*image.RGBA, error) {
	lay, err := layoutFor(format, z)
	if err != nil {
		return nil, err
	}
	return composeTextStyled(lay, text, lay.CaptionBottom, false, captionDivisor, captionBoxStyle)
}

// textStyle is how a text overlay is laid out: centred with an outline, or left with a box.
type textStyle struct {
	left bool
	box  bool
}

var (
	centredOutline  = textStyle{}
	captionBoxStyle = textStyle{left: true, box: true}
)

// captionBoxAlpha is the box's opacity (YouTube's default caption window is about 75% black).
const captionBoxAlpha = 0xBF

// ComposeSceneCaption draws a scene's on-screen caption (the script's caption field) in the same
// style, a little smaller, in the lower third just above the spoken words, so it covers neither
// them nor a presenter's face.
func ComposeSceneCaption(format, text string) (*image.RGBA, error) {
	return composeSceneCaption(format, text, nil)
}

// composeSceneCaption is ComposeSceneCaption under the safe zone z (nil: the default).
func composeSceneCaption(format, text string, z *SafeZone) (*image.RGBA, error) {
	lay, err := layoutFor(format, z)
	if err != nil {
		return nil, err
	}
	return composeTextStyled(lay, text, lay.SceneBottom, false, sceneCaptionDivisor, captionBoxStyle)
}

// noteTop places the AI disclosure of a square or landscape video between the spoken captions
// (which end at captionBottomY) and the bottom of the safe band, so it stays readable without
// covering anything. A vertical video has it at the bottom of its safe zone (layoutFor).
const noteTop = 0.765

// ComposeNote draws the AI disclosure: one short line, smaller than a caption, in the same white
// outlined style so it reads on any background.
func ComposeNote(format, text string) (*image.RGBA, error) {
	return composeNote(format, text, nil)
}

// composeNote is ComposeNote under the safe zone z (nil: the default).
func composeNote(format, text string, z *SafeZone) (*image.RGBA, error) {
	lay, err := layoutFor(format, z)
	if err != nil {
		return nil, err
	}
	return composeTextStyled(lay, text, lay.NoteY, lay.NoteFromTop, noteDivisor, centredOutline)
}

// composeTextStyled draws text at width/divisor points, shrinking to fit two lines in the layout's
// width, with its block ending at y (or starting there when fromTop), never above the safe top.
func composeTextStyled(lay textLayout, text string, y int, fromTop bool, divisor float64, st textStyle) (*image.RGBA, error) {
	bold, _, err := fonts()
	if err != nil {
		return nil, fmt.Errorf("media: fonts: %w", err)
	}
	W, H := lay.W, lay.H
	canvas := image.NewRGBA(image.Rect(0, 0, W, H))
	text = strings.TrimSpace(text)
	if text == "" {
		return canvas, nil
	}
	maxW := lay.MaxW
	// The floor keeps small text readable on narrow formats and above the loop's lower bound.
	fontSize := textFont(W, H, divisor)
	var lines []string
	var fc font.Face
	for ; fontSize >= 20; fontSize *= 0.92 {
		fc, _ = face(bold, fontSize)
		lines = wrap(fc, text, maxW)
		if len(lines) <= 2 {
			break
		}
	}
	if len(lines) > 2 {
		lines = lines[:2]
		lines[1] = ellipsize(fc, lines[1], maxW)
	}
	lineH := int(fontSize * 1.2)
	blockH := lineH * len(lines)
	// A block that ends at y leaves room under its last line for descenders and the outline ring,
	// so nothing is drawn past y (a safe zone's edge).
	top := y - blockH - int(fontSize*0.1) - 2
	if fromTop {
		top = y
	}
	if top < lay.Safe.Min.Y {
		top = lay.Safe.Min.Y
	}
	outline := max(2, int(fontSize*0.09))
	black := image.NewUniform(color.Black)
	white := image.NewUniform(color.White)
	leftX := (W - maxW) / 2
	if st.box {
		// One box per line, hugging its words, like a caption window.
		padX, padY := int(fontSize*0.35), int(fontSize*0.12)
		box := image.NewUniform(color.NRGBA{R: 8, G: 8, B: 8, A: captionBoxAlpha})
		for i, l := range lines {
			tw := font.MeasureString(fc, l).Ceil()
			x0 := (W - tw) / 2
			if st.left {
				x0 = leftX
			}
			r := image.Rect(x0-padX, top+lineH*i-padY, x0+tw+padX, top+lineH*(i+1)+padY).Intersect(canvas.Bounds())
			draw.Draw(canvas, r, box, image.Point{}, draw.Over)
		}
		outline = 0 // the box carries the contrast
	}
	for i, l := range lines {
		tw := font.MeasureString(fc, l).Ceil()
		x := (W - tw) / 2
		if st.left {
			x = leftX
		}
		base := fixed.P(x, top+lineH*(i+1)-int(fontSize*0.25))
		// The outline: the line drawn in black around a ring, then white on top.
		for dy := -outline; dy <= outline; dy++ {
			for dx := -outline; dx <= outline; dx++ {
				if dx*dx+dy*dy > outline*outline {
					continue
				}
				d := &font.Drawer{Dst: canvas, Src: black, Face: fc, Dot: base.Add(fixed.P(dx, dy))}
				d.DrawString(l)
			}
		}
		d := &font.Drawer{Dst: canvas, Src: white, Face: fc, Dot: base}
		d.DrawString(l)
	}
	return canvas, nil
}
