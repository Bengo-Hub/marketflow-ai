package media

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"strings"

	"go.uber.org/zap"
)

// Text cards (owner, 2026-12-03): a post with no picture becomes a branded card. The background
// is drawn here from the brand's colours (no image model, no cost); the words, the logo and the
// legibility rules are the poster compositor's (ComposePoster), so a card reads like a poster.

// RouteTextCard names a card drawn from the brand alone.
const RouteTextCard = "text_card"

// TextCardScene is a card's background: a vertical blend from the brand's first colour to a darker
// second (the accent when there is one palette colour, a deep default when there is none), with a
// soft diagonal band of the lighter colour so the card is not flat.
func TextCardScene(format string, palette [][3]int, accent color.RGBA) (*image.RGBA, error) {
	size, ok := Formats[format]
	if !ok {
		return nil, fmt.Errorf("media: unknown poster format %q", format)
	}
	top := color.RGBA{0x1f, 0x29, 0x37, 0xff}
	if len(palette) > 0 {
		top = rgb(palette[0])
	} else if accent.A != 0 {
		top = accent
	}
	bottom := darken(top, 0.45)
	if len(palette) > 1 {
		bottom = darken(rgb(palette[1]), 0.25)
	} else if accent.A != 0 && accent != top {
		bottom = darken(accent, 0.25)
	}
	W, H := size.X, size.Y
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	for y := 0; y < H; y++ {
		t := float64(y) / float64(H-1)
		for x := 0; x < W; x++ {
			c := mix(top, bottom, t)
			// The diagonal band: a light wash across the upper half.
			d := float64(x)/float64(W) - float64(y)/float64(H)*1.4 + 0.15
			if d > 0 && d < 0.22 {
				c = mix(c, color.RGBA{0xff, 0xff, 0xff, 0xff}, 0.07*(1-absf(d-0.11)/0.11))
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img, nil
}

// TextCard draws a text card and stores it, with its background kept as the scene so a later
// text edit re-composes it for free like any poster.
func (p *Posters) TextCard(ctx context.Context, req PosterRequest) (*PosterResult, error) {
	if strings.TrimSpace(req.Overlay.Headline) == "" {
		return nil, fmt.Errorf("media: a text card needs a headline")
	}
	ctx, cancel := context.WithTimeout(ctx, p.budget)
	defer cancel()
	if req.LogoURL != "" && req.Overlay.Logo == nil {
		if logo, err := p.download(ctx, req.LogoURL); err == nil {
			req.Overlay.Logo = logo
		} else {
			p.logger.Info("logo not drawn on the text card", zap.Error(err))
		}
	}
	scene, err := TextCardScene(req.Format, req.Palette, req.Overlay.Accent)
	if err != nil {
		return nil, err
	}
	res, err := p.finish(ctx, scene, req)
	if err != nil {
		return nil, err
	}
	res.Route, res.Attempts = RouteTextCard, 1
	if data, err := EncodeJPEG(scene); err == nil {
		if key, url, err := p.store.PutPoster(ctx, req.TenantID, req.VersionID+"-scene", data); err == nil {
			res.SceneKey, res.SceneURL, res.SourceURL = key, url, url
		}
	}
	return res, nil
}

func rgb(c [3]int) color.RGBA {
	clamp := func(v int) uint8 { return uint8(max(0, min(255, v))) }
	return color.RGBA{clamp(c[0]), clamp(c[1]), clamp(c[2]), 0xff}
}

func darken(c color.RGBA, by float64) color.RGBA {
	return mix(c, color.RGBA{0, 0, 0, 0xff}, by)
}

func mix(a, b color.RGBA, t float64) color.RGBA {
	f := func(x, y uint8) uint8 { return uint8(float64(x)*(1-t) + float64(y)*t + 0.5) }
	return color.RGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), 0xff}
}

func absf(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
