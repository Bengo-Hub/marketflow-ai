package media

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"path/filepath"
	"strings"

	xdraw "golang.org/x/image/draw"

	"github.com/google/uuid"
)

// A finished video in another shape with a designed side (owner, 2026-12-04: never blurred side bars
// or empty padding; 2026-12-28: ad platforms want the same video wide, square and tall). The whole
// video keeps its own shape on one side of the frame, and the rest is a panel in the brand's colour
// with the logo, the product's picture, the headline, the call to action and the contacts, drawn with
// the same code as posters and end cards. Nothing is generated and no word is cut off.

// Panel is what the designed side shows.
type Panel struct {
	Overlay  Overlay
	LogoURL  string
	PhotoURL string // the offering's picture, "" for none
}

// ErrPanelShape: the video already has the shape asked for, so there is no room for a panel.
var ErrPanelShape = errors.New("media: the video already has this shape")

// minPanelShare is the least part of the frame a panel may take: less is no room for words.
const minPanelShare = 0.25

// panelLayout places a video of size src in a frame of size dst: beside the panel in a wider frame
// (panel first, as people read), above it in a taller one.
func panelLayout(src, dst image.Point) (video, panel image.Rectangle, err error) {
	if src.X <= 0 || src.Y <= 0 {
		return video, panel, errors.New("media: the video has no size")
	}
	if src.X*dst.Y < src.Y*dst.X {
		vw := (dst.Y*src.X/src.Y + 1) / 2 * 2
		video, panel = image.Rect(dst.X-vw, 0, dst.X, dst.Y), image.Rect(0, 0, dst.X-vw, dst.Y)
	} else {
		vh := (dst.X*src.Y/src.X + 1) / 2 * 2
		video, panel = image.Rect(0, 0, dst.X, vh), image.Rect(0, vh, dst.X, dst.Y)
	}
	if float64(panel.Dx()*panel.Dy()) < minPanelShare*float64(dst.X*dst.Y) {
		return video, panel, ErrPanelShape
	}
	return video, panel, nil
}

// panelColour is the brand colour darkened until white words on it are easy to read.
func panelColour(accent color.RGBA) color.RGBA {
	if accent.A == 0 {
		accent = defaultAccent
	}
	c := color.RGBA{accent.R, accent.G, accent.B, 0xff}
	if muddy(c) {
		c = color.RGBA{0x12 + c.R/16, 0x12 + c.G/16, 0x12 + c.B/16, 0xff}
	}
	for 1.05/(relLuminance(c)+0.05) < 8 {
		c.R, c.G, c.B = uint8(float64(c.R)*0.92), uint8(float64(c.G)*0.92), uint8(float64(c.B)*0.92)
	}
	return c
}

// muddy reports a yellow, gold or orange: darkened it turns brown, so the panel takes a near black
// with a touch of it instead, and the marks keep the colour itself.
func muddy(c color.RGBA) bool { return c.R >= c.G && int(c.G)-int(c.B) > 60 }

// composePanel draws the panel: the logo on top, the product's picture on a white card in the middle
// when there is room for it, the words at the bottom. Without a picture the words stand in the middle
// of the free room.
func composePanel(size image.Point, o Overlay, photo image.Image) (*image.RGBA, error) {
	bold, reg, err := fonts()
	if err != nil {
		return nil, fmt.Errorf("media: fonts: %w", err)
	}
	if o.Accent.A == 0 {
		o.Accent = defaultAccent
	}
	canvas := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	ground := panelColour(o.Accent)
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(ground), image.Point{}, draw.Src)
	U := layoutUnit(size.X, size.Y)
	margin := U * 6 / 100
	o = shortHeadline(o)
	if pageOf(o.Contacts) != "" && !pageFits(size.X, size.Y, o) {
		o = o.withoutPage()
	}
	o = fitLayout(size.X, size.Y, o)
	// The accent marks sit on their own colour here: lighter, so they stay visible.
	o.Accent = lighter(o.Accent, ground)

	top := margin
	if o.Logo != nil {
		info := analyseLogo(o.Logo)
		o.Logo = info.img
		placeLogo(canvas, info, LogoTopLeft, margin, U, o.Plate)
		top = logoRect(o.Logo, LogoTopLeft, size.X, size.Y, margin, U).Max.Y + margin
	}
	layer := image.NewRGBA(canvas.Bounds())
	words := drawWords(layer, bold, reg, o)
	up := max(0, (words-top)/2)
	if zone := image.Rect(margin, top, size.X-margin, words-margin); photo != nil && zone.Dy() >= size.Y/4 && zone.Dx() >= size.X/3 {
		drawCard(canvas, zone, photo, U)
		up = 0
	}
	draw.Draw(canvas, canvas.Bounds(), layer, image.Pt(0, up), draw.Over)
	return canvas, nil
}

// lighter mixes a colour with white until it stands out from the ground it is drawn on (3:1, WCAG
// for marks and large text).
func lighter(c, ground color.RGBA) color.RGBA {
	g := relLuminance(ground) + 0.05
	for i := 0; i < 20 && (relLuminance(c)+0.05)/g < 3; i++ {
		c.R += (255 - c.R) / 6
		c.G += (255 - c.G) / 6
		c.B += (255 - c.B) / 6
	}
	return c
}

// drawCard puts a picture, whole, on a white card with round corners in the middle of the zone.
func drawCard(canvas *image.RGBA, zone image.Rectangle, photo image.Image, unit int) {
	b := photo.Bounds()
	if b.Empty() {
		return
	}
	pad := unit * 3 / 100
	scale := min(float64(zone.Dx()-2*pad)/float64(b.Dx()), float64(zone.Dy()-2*pad)/float64(b.Dy()))
	w, h := int(float64(b.Dx())*scale), int(float64(b.Dy())*scale)
	x, y := zone.Min.X, zone.Min.Y+(zone.Dy()-h-2*pad)/2
	card := image.Rect(x, y, x+w+2*pad, y+h+2*pad)
	fillRounded(canvas, card, unit*3/100, color.RGBA{0xff, 0xff, 0xff, 0xff})
	xdraw.CatmullRom.Scale(canvas, image.Rect(x+pad, y+pad, x+pad+w, y+pad+h), photo, b, draw.Over, nil)
}

// ReframeWithPanel stores a copy of a finished video in another format with a designed panel, as
// <version>-<format>-panel.mp4. Like Reframe it keeps the whole picture and copies the sound.
func (a *Assembler) ReframeWithPanel(ctx context.Context, tenantID uuid.UUID, versionID, sourceURL, format string, encode *EncodeProfile, p Panel) (*MediaResult, error) {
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
	if strings.TrimSpace(p.Overlay.Headline) == "" {
		return nil, fmt.Errorf("media: a panel needs a headline")
	}
	dir, err := os.MkdirTemp("", "panel-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	raw := filepath.Join(dir, "source")
	if err := downloadTo(ctx, a.fetch, sourceURL, raw, maxReframeBytes, "the video"); err != nil {
		return nil, err
	}
	w, h, err := a.probeSize(ctx, raw)
	if err != nil {
		return nil, err
	}
	video, side, err := panelLayout(image.Pt(w, h), size)
	if err != nil {
		return nil, err
	}
	// A logo or picture that cannot be read is left out: the video still gets its shape.
	var photo image.Image
	if a.posts != nil {
		if p.LogoURL != "" && p.Overlay.Logo == nil {
			if l, err := a.posts.download(ctx, p.LogoURL); err == nil {
				p.Overlay.Logo = l
			}
		}
		if p.PhotoURL != "" {
			if ph, err := a.posts.download(ctx, p.PhotoURL); err == nil {
				photo = ph
			}
		}
	}
	drawn, err := composePanel(side.Size(), p.Overlay, photo)
	if err != nil {
		return nil, err
	}
	frame := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	draw.Draw(frame, side, drawn, image.Point{}, draw.Src)
	still := filepath.Join(dir, "panel.png")
	if err := writePNG(still, frame); err != nil {
		return nil, err
	}

	out := filepath.Join(dir, "out.mp4")
	vf := fmt.Sprintf("[1:v]scale=%d:%d:flags=lanczos,setsar=1[clip];[0:v][clip]overlay=%d:%d:shortest=1,setsar=1,%s[v]",
		video.Dx(), video.Dy(), video.Min.X, video.Min.Y, sceneColour)
	enc := DefaultEncodeProfile().With(encode)
	args := []string{"-loop", "1", "-framerate", fmt.Sprint(adFPS), "-i", still, "-i", raw, "-filter_complex", vf,
		"-map", "[v]", "-map", "1:a?", "-c:a", "copy"}
	args = append(args, enc.VideoArgs(size.X, size.Y, adFPS, a.threads)...)
	args = append(append(args, sceneColourTags...), "-movflags", "+faststart", out)
	if err := a.run(ctx, args...); err != nil {
		return nil, fmt.Errorf("media: video with a panel: %w", err)
	}
	sum, err := fileSHA256(out)
	if err != nil {
		return nil, err
	}
	key, link, n, err := a.store.PutAd(ctx, tenantID, versionID+"-"+PanelVariant(format), out)
	if err != nil {
		return nil, fmt.Errorf("media: store video with a panel: %w", err)
	}
	return &MediaResult{URL: link, Key: key, Bytes: n, Width: size.X, Height: size.Y, SHA256: sum}, nil
}

// PanelVariant is the name of a copy with a panel.
func PanelVariant(format string) string { return format + "-panel" }
