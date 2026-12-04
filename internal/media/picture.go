package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"strings"
	"time"

	"go.uber.org/zap"
)

// Pictures made with AI for the Studio's picture picker (owner, 2026-12-03, plan item 35): when the
// business's website has no picture that fits the ad's offering, plain photo-style pictures of it
// are made on the poster scene routes, with no words drawn on them. They are returned as JPEG bytes
// and marketflow-api keeps them as the business's brand pictures, marked Made with AI.

// PictureRequest is one picture to make.
type PictureRequest struct {
	Prompt string // the scene in plain words, already through NeutralPrompt
	Format string // a key of Formats
	Tier   string // TierStandard or TierPremium
}

// PictureResult is one made picture, scaled to the format.
type PictureResult struct {
	JPEG    []byte
	Width   int
	Height  int
	SHA256  string
	Route   string
	CostUSD float64
}

// picturePrompt asks for a plain, realistic photo: no text at all, nothing kept free for words.
func picturePrompt(prompt string) string {
	return strings.TrimRight(strings.TrimSpace(prompt), ". ") +
		". Realistic everyday photograph taken on a good phone camera, natural light. No text, no letters, no words, no signs with writing, no logos, no watermark, no borders."
}

// Picture makes one picture on the best poster route, falling back down the order like Make.
func (p *Posters) Picture(ctx context.Context, req PictureRequest) (*PictureResult, error) {
	size, ok := Formats[req.Format]
	if !ok {
		return nil, fmt.Errorf("media: unknown picture format %q", req.Format)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, fmt.Errorf("media: a picture needs a prompt")
	}
	if req.Tier == "" {
		req.Tier = TierStandard
	}
	ctx, cancel := context.WithTimeout(ctx, p.budget)
	defer cancel()
	scene := PosterRequest{Prompt: req.Prompt, Format: req.Format, Tier: req.Tier, plainPhoto: true}
	routes := p.router.OrderPreferred(CapPosterImage, req.Tier, 0, func(rt Route) bool { return usable(ctx, p.keys, rt, rt.Cost(0)) }, prefer(ctx, ScenarioPoster, req.Tier))
	var lastErr error
	for _, rt := range routes {
		if ctx.Err() != nil {
			break
		}
		start := time.Now()
		actx, acancel := context.WithTimeout(ctx, rt.Timeout)
		link, err := p.scene(actx, rt, scene)
		var img image.Image
		if err == nil {
			img, err = p.download(actx, link)
		}
		acancel()
		observeAttempt(ctx, rt, time.Since(start), err, ctx.Err() != nil)
		if err != nil {
			lastErr = err
			p.router.Failed(rt.Key, err, ctx.Err() != nil)
			p.logger.Warn("picture route failed, trying the next", zap.String("route", rt.Key), zap.Error(err))
			continue
		}
		p.router.Succeeded(rt.Key)
		canvas := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		cover(canvas, img)
		data, err := EncodeJPEG(canvas)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		return &PictureResult{JPEG: data, Width: size.X, Height: size.Y, SHA256: hex.EncodeToString(sum[:]),
			Route: rt.Key, CostUSD: rt.PriceUSD}, nil
	}
	if lastErr == nil {
		return nil, ErrNoRoute
	}
	return nil, fmt.Errorf("%w: %w", ErrNoRoute, lastErr)
}
