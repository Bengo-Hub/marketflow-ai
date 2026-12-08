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
	// TransitionPunch opens each scene slightly zoomed in and settles it in a blink, on the
	// whoosh at the cut (Phase 2, owner 2026-12-05).
	TransitionPunch = "punch"
	// TransitionWhip smears the last moment of a scene and the first of the next sideways, like a
	// fast pan, on the whoosh at the cut.
	TransitionWhip = "whip"
)

// MotionStyle is how an ad's words and scenes move.
type MotionStyle struct {
	CaptionIn  string  // the spoken-word captions
	OnScreenIn string  // the scene captions and the intro
	Transition string  // between scenes
	FadeSec    float64 // each side of a dip or flash; the length of a punch or whip
}

// motionStyles by delivery: a sales ad punches in on each cut, UGC whips like a phone pan,
// kids' ads bounce and flash, a story breathes, an explainer fades plainly like slides.
var motionStyles = map[string]MotionStyle{
	DeliveryAd:    {CaptionIn: TextRise, OnScreenIn: TextSlide, Transition: TransitionPunch, FadeSec: 0.20},
	DeliveryUGC:   {CaptionIn: TextNone, OnScreenIn: TextRise, Transition: TransitionWhip, FadeSec: 0.12},
	DeliveryKids:  {CaptionIn: TextDrop, OnScreenIn: TextDrop, Transition: TransitionFlash, FadeSec: 0.08},
	DeliveryStory: {CaptionIn: TextRise, OnScreenIn: TextRise, Transition: TransitionDip, FadeSec: 0.18},
	DeliveryInfo:  {CaptionIn: TextSlide, OnScreenIn: TextSlide, Transition: TransitionDip, FadeSec: 0.12},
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

// punchZoom is how far in a punched scene starts before it settles.
const punchZoom = 0.15

// whipBlur is the sideways smear of a whip, as a share of the frame's width.
const whipBlur = 0.045

// enterFilter is a punch scene's settle-in zoom, w x h at the ad's frame rate; "" for none. It
// runs before the clean timestamps, so its own frame count starts at the scene's first frame.
func enterFilter(s AdScene, w, h int) string {
	if s.EnterFX != TransitionPunch || s.FXSec <= 0 {
		return ""
	}
	n := max(2, int(math.Round(s.FXSec*adFPS)))
	return fmt.Sprintf("zoompan=z='if(lt(on,%d),1+%g*pow(1-on/%d,2),1)':x='iw/2-(iw/zoom/2)':y='ih/2-(ih/zoom/2)':d=1:s=%dx%d:fps=%d",
		n, punchZoom, n, w, h, adFPS)
}

// whipFilter is a whip scene's sideways smear at its start, its end or both; "" for none.
func whipFilter(s AdScene, w int) string {
	if s.FXSec <= 0 {
		return ""
	}
	var when []string
	if s.EnterFX == TransitionWhip {
		when = append(when, fmt.Sprintf("lt(t,%.3f)", s.FXSec))
	}
	if s.ExitFX == TransitionWhip && s.Seconds > s.FXSec*2 {
		when = append(when, fmt.Sprintf("gt(t,%.3f)", s.Seconds-s.FXSec))
	}
	if len(when) == 0 {
		return ""
	}
	size := max(8, int(math.Round(float64(w)*whipBlur)))
	return fmt.Sprintf("avgblur=sizeX=%d:sizeY=1:enable='%s'", size, strings.Join(when, "+"))
}

// plainTransition turns a scene's punch or whip into the plain dip it falls back to when this
// ffmpeg cannot draw the effect: the ad still changes scenes softly, it never fails for it.
func plainTransition(s AdScene) AdScene {
	if s.EnterFX != "" {
		s.FadeIn = s.FXSec
	}
	if s.ExitFX != "" {
		s.FadeOut = s.FXSec
	}
	s.EnterFX, s.ExitFX, s.FadeColour = "", "", "black"
	return s
}

// applyTransitions sets each scene's fades from the style: none at the very start (the hook shows
// at once) and none into the last scene's end card. A punch settles each later scene in; a whip
// smears both sides of every cut. Both land on the cut, where the whoosh plays (transitions.go).
func applyTransitions(scenes []AdScene, st MotionStyle) {
	if st.Transition == TransitionCut || st.FadeSec <= 0 || len(scenes) < 2 {
		return
	}
	if st.Transition == TransitionPunch || st.Transition == TransitionWhip {
		for i := range scenes {
			scenes[i].FXSec = st.FadeSec
			if i > 0 {
				scenes[i].EnterFX = st.Transition
			}
			if i < len(scenes)-1 && st.Transition == TransitionWhip {
				scenes[i].ExitFX = st.Transition
			}
		}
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
	// Logo, when set, is drawn above the brand on Plate (owner, 2026-12-05: the opening brand
	// card shows the logo, as the reference ads do from their first frame).
	Logo  image.Image
	Plate PlateStyle
}

// Intro timing and place.
const (
	introSeconds = 1.8
	// introBottom is the lower edge of the intro and of the scene captions: above the spoken
	// captions (which end at captionBottomY) and below a presenter's face. A vertical video
	// takes it from its safe zone instead (layoutFor).
	introBottom = 0.615
)

// ComposeIntro draws the intro: the brand as a small chip in its accent colour and the theme in
// bold white under it, in the lower part of the frame, at most two lines of theme.
func ComposeIntro(format string, in IntroCard) (*image.RGBA, error) {
	return composeIntro(format, in, nil)
}

// composeIntro is ComposeIntro under the safe zone z (nil: the default).
func composeIntro(format string, in IntroCard, z *SafeZone) (*image.RGBA, error) {
	lay, err := layoutFor(format, z)
	if err != nil {
		return nil, err
	}
	bold, _, err := fonts()
	if err != nil {
		return nil, fmt.Errorf("media: fonts: %w", err)
	}
	W, H := lay.W, lay.H
	canvas := image.NewRGBA(image.Rect(0, 0, W, H))
	brand, theme := strings.TrimSpace(in.Brand), strings.TrimSpace(in.Theme)
	logo := analyseLogo(in.Logo)
	if brand == "" && theme == "" && logo.img == nil {
		return canvas, nil
	}
	unit := float64(layoutUnit(W, H))
	maxW := lay.MaxW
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
	// The logo sits above the brand: about a fifth of the frame wide, at most a sixth of its short
	// side tall, with its plate's padding around it.
	var logoSize image.Point
	logoH := 0
	if logo.img != nil {
		logoSize = logoBox(logo.img, W*22/100, min(W, H)/6)
		if logoSize.X > 0 && logoSize.Y > 0 {
			logoH = logoSize.Y + 2*(max(logoSize.X, logoSize.Y)/9) + int(themeSize*0.5)
		}
	}
	blockH := logoH + chipH + gap + lineH*len(lines)
	top := lay.SceneBottom - blockH
	if top < lay.Safe.Min.Y {
		top = lay.Safe.Min.Y
	}
	if logoH > 0 {
		pad := max(logoSize.X, logoSize.Y) / 9
		x0 := (W - logoSize.X) / 2
		drawLogo(canvas, logo, image.Rect(x0, top+pad, x0+logoSize.X, top+pad+logoSize.Y), in.Plate)
		top += logoH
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
