package media

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// On-screen text, transitions and the intro (owner 2026-11-30, J7; research in the plan, section
// L). Words sit small in the lower part of the frame, above the platforms' own buttons and
// captions and below a presenter's face; each ad's delivery picks how its words come in and how
// its scenes change, so ads do not all move alike; and the first second and a half says what the
// ad is about and whose it is (Google's ABCD: brand early for recall; TikTok: keep that branding
// light so it does not spoil the hook). All motion is done with overlay position expressions and
// the fades of the scene encode that already runs, so it adds no extra encode pass.

// Text entrances.
const (
	TextRise  = "rise"  // up from a little below
	TextSlide = "slide" // in from the left
	TextDrop  = "drop"  // down from a little above, settling with a small bounce
	TextNone  = "none"
)

// Scene transitions, done as short fades at each scene's ends (the first scene opens on its
// first frame and the last runs into the end card untouched).
const (
	TransitionCut   = "cut"
	TransitionDip   = "dip"   // through black
	TransitionFlash = "flash" // through white
)

// MotionStyle is how an ad's words and scenes move.
type MotionStyle struct {
	CaptionIn  string  // the spoken-word captions
	OnScreenIn string  // the scene captions and the intro
	Transition string  // between scenes
	FadeSec    float64 // each side of a dip or flash
}

// motionStyles by delivery: a sales ad is crisp, UGC stays raw (cuts, little motion), kids'
// ads bounce, a story breathes, an explainer slides like slides.
var motionStyles = map[string]MotionStyle{
	DeliveryAd:    {CaptionIn: TextRise, OnScreenIn: TextSlide, Transition: TransitionDip, FadeSec: 0.10},
	DeliveryUGC:   {CaptionIn: TextNone, OnScreenIn: TextRise, Transition: TransitionCut},
	DeliveryKids:  {CaptionIn: TextDrop, OnScreenIn: TextDrop, Transition: TransitionFlash, FadeSec: 0.08},
	DeliveryStory: {CaptionIn: TextRise, OnScreenIn: TextRise, Transition: TransitionDip, FadeSec: 0.18},
	DeliveryInfo:  {CaptionIn: TextSlide, OnScreenIn: TextSlide, Transition: TransitionCut},
}

// StyleFor is the motion style of a delivery; an unknown one gets the sales ad's.
func StyleFor(delivery string) MotionStyle {
	if s, ok := motionStyles[delivery]; ok {
		return s
	}
	return motionStyles[DeliveryAd]
}

// textInSec is how long a text entrance lasts.
const textInSec = 0.25

// overlayPosition is the overlay's x:y for a layer shown from start, entering as in says. The
// layers are full-frame canvases drawn at 0:0, so the entrance only offsets them a little.
func overlayPosition(in string, start float64) string {
	p := fmt.Sprintf("(t-%.3f)/%.3f", start, textInSec) // 0..1 through the entrance
	ease := "pow(1-" + p + ",2)"
	during := fmt.Sprintf("lt(t,%.3f)", start+textInSec)
	switch in {
	case TextRise:
		return fmt.Sprintf("x=0:y='if(%s,H*0.035*%s,0)'", during, ease)
	case TextSlide:
		return fmt.Sprintf("x='if(%s,-W*0.08*%s,0)':y=0", during, ease)
	case TextDrop:
		// Down from above, with one small overshoot before it settles.
		return fmt.Sprintf("x=0:y='if(%s,-H*0.03*cos(%s*PI*1.5)*%s,0)'", during, p, ease)
	}
	return "x=0:y=0"
}

// fadeFilters are a scene's transition fades: in at its start, out at its end.
func fadeFilters(s AdScene) string {
	var parts []string
	colour := "black"
	if s.FadeColour != "" {
		colour = s.FadeColour
	}
	if s.FadeIn > 0 {
		parts = append(parts, fmt.Sprintf("fade=t=in:st=0:d=%.3f:color=%s", s.FadeIn, colour))
	}
	if s.FadeOut > 0 && s.Seconds > s.FadeOut*2 {
		parts = append(parts, fmt.Sprintf("fade=t=out:st=%.3f:d=%.3f:color=%s", s.Seconds-s.FadeOut, s.FadeOut, colour))
	}
	return strings.Join(parts, ",")
}

// applyTransitions sets each scene's fades from the style: none at the very start (the hook shows
// at once) and none into the last scene's end card.
func applyTransitions(scenes []AdScene, st MotionStyle) {
	if st.Transition == TransitionCut || st.FadeSec <= 0 || len(scenes) < 2 {
		return
	}
	colour := "black"
	if st.Transition == TransitionFlash {
		colour = "white"
	}
	for i := range scenes {
		scenes[i].FadeColour = colour
		if i > 0 {
			scenes[i].FadeIn = st.FadeSec
		}
		if i < len(scenes)-1 {
			scenes[i].FadeOut = st.FadeSec
		}
	}
}

// IntroCard is the ad's opening line: whose ad it is and what it is about.
type IntroCard struct {
	Brand  string
	Theme  string
	Accent color.RGBA
}

// Intro timing and place.
const (
	introSeconds = 1.8
	// introBottom is the lower edge of the intro and of the scene captions: above the spoken
	// captions (which end at captionBottomY) and below a presenter's face.
	introBottom = 0.615
)

// ComposeIntro draws the intro: the brand as a small chip in its accent colour and the theme in
// bold white under it, in the lower part of the frame, at most two lines of theme.
func ComposeIntro(format string, in IntroCard) (*image.RGBA, error) {
	size, ok := Formats[format]
	if !ok {
		return nil, fmt.Errorf("media: unknown format %q", format)
	}
	bold, _, err := fonts()
	if err != nil {
		return nil, fmt.Errorf("media: fonts: %w", err)
	}
	W, H := size.X, size.Y
	canvas := image.NewRGBA(image.Rect(0, 0, W, H))
	brand, theme := strings.TrimSpace(in.Brand), strings.TrimSpace(in.Theme)
	if brand == "" && theme == "" {
		return canvas, nil
	}
	unit := float64(layoutUnit(W, H))
	maxW := int(float64(W) * safeBandWidth)
	themeSize := math.Max(unit/17, 22)
	var lines []string
	var tf font.Face
	for ; themeSize >= 20; themeSize *= 0.92 {
		tf, _ = face(bold, themeSize)
		lines = wrap(tf, theme, maxW)
		if len(lines) <= 2 {
			break
		}
	}
	if len(lines) > 2 {
		lines = lines[:2]
		lines[1] = ellipsize(tf, lines[1], maxW)
	}
	chipSize := math.Max(unit/36, 18)
	cf, _ := face(bold, chipSize)
	brand = strings.ToUpper(brand)
	if brand != "" {
		brand = ellipsize(cf, brand, maxW)
	}
	lineH := int(themeSize * 1.2)
	chipH, gap := 0, 0
	if brand != "" {
		chipH, gap = int(chipSize*1.9), int(themeSize*0.35)
	}
	blockH := chipH + gap + lineH*len(lines)
	top := int(float64(H)*introBottom) - blockH
	if minTop := int(float64(H) * safeBandTop); top < minTop {
		top = minTop
	}
	accent := in.Accent
	if accent.A == 0 {
		accent = color.RGBA{0x1f, 0x7a, 0x4d, 0xff}
	}
	if brand != "" {
		tw := font.MeasureString(cf, brand).Ceil()
		padX := int(chipSize * 0.8)
		x0 := (W - tw) / 2
		chip := image.Rect(x0-padX, top, x0+tw+padX, top+chipH)
		draw.Draw(canvas, chip, image.NewUniform(accent), image.Point{}, draw.Src)
		d := &font.Drawer{Dst: canvas, Src: image.NewUniform(color.White), Face: cf,
			Dot: fixed.P(x0, top+chipH/2+int(chipSize*0.36))}
		d.DrawString(brand)
	}
	outline := max(2, int(themeSize*0.09))
	black, white := image.NewUniform(color.Black), image.NewUniform(color.White)
	base0 := top + chipH + gap
	for i, l := range lines {
		tw := font.MeasureString(tf, l).Ceil()
		base := fixed.P((W-tw)/2, base0+lineH*(i+1)-int(themeSize*0.25))
		for dy := -outline; dy <= outline; dy++ {
			for dx := -outline; dx <= outline; dx++ {
				if dx*dx+dy*dy > outline*outline {
					continue
				}
				(&font.Drawer{Dst: canvas, Src: black, Face: tf, Dot: base.Add(fixed.P(dx, dy))}).DrawString(l)
			}
		}
		(&font.Drawer{Dst: canvas, Src: white, Face: tf, Dot: base}).DrawString(l)
	}
	return canvas, nil
}

// introTheme is what the intro says the ad is about: the first scene's on-screen caption (the
// script writer makes it the ad's theme), else the end card's headline.
func introTheme(scenes []ScriptScene, card Overlay) string {
	if len(scenes) > 0 {
		if c := strings.TrimSpace(scenes[0].Caption); c != "" {
			return c
		}
	}
	return strings.TrimSpace(card.Headline)
}
