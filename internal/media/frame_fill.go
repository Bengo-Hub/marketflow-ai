package media

import (
	"context"
	"fmt"
	"image"
	"math"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// No blurred side bars (owner, 2026-12-04: "not use the asset as is and blur background ... so
// disgusting to have some parts of the video blurred in a different orientation"). A picture or
// clip whose shape differs from the ad's is never fitted over a blurred fill of itself:
//   - when cropping it to fill the frame keeps most of it (cropKeep), it is cropped from the centre;
//   - otherwise a new frame is made from it at the ad's shape on an image edit route, the picture
//     kept unchanged and the scene continued around it (about USD 0.035 to 0.08 a frame);
//   - when no edit route can make it, it is cropped, never padded.
// Owner footage is cropped to fill the frame. This replaces the 2026-11-19 rule that fitted every
// scene whole over a blurred fill.

// cropKeep is the least share of a picture a centre crop may keep; below it a frame is made.
const cropKeep = 0.7

// cropShare is the share of a w x h picture a centre crop to the format's shape keeps.
func cropShare(w, h int, size image.Point) float64 {
	if w <= 0 || h <= 0 || size.X <= 0 || size.Y <= 0 {
		return 1
	}
	a, b := float64(w)/float64(h), float64(size.X)/float64(size.Y)
	return math.Min(a, b) / math.Max(a, b)
}

// CoverFrame crops the picture from its centre to fill the format: no bars and no fill.
func CoverFrame(src image.Image, size image.Point) *image.RGBA {
	canvas := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	cover(canvas, src)
	return canvas
}

// extendPrompt asks an edit route for the same picture in another shape.
const extendPrompt = "Recompose this exact photo for a %s frame. Keep the product, its pack, label, logo, every letter, " +
	"the people and the place exactly as they are, at the same angle; continue the same scene naturally into the new space " +
	"with the same light and style. Do not add text, logos, borders, frames, bars or blur."

// extendRoutes are the edit routes a frame is made on, cheapest first.
var extendRoutes = []string{"fal/seedream-v5-lite", "fal/nano-banana-2"}

// extend makes the picture at link again at the format's shape; it returns the new picture's
// provider link and what it cost.
func (p *Posters) extend(ctx context.Context, link, format string) (string, float64, error) {
	shape := map[string]string{"1920x1080": "landscape 16:9", "1080x1920": "vertical 9:16", "1080x1350": "4:5 portrait", "1080x1080": "square"}[format]
	return p.edit(ctx, link, format, fmt.Sprintf(extendPrompt, shape))
}

// edit runs prompt on the picture at link on the given edit routes (all of them when none is given),
// at the format's shape; it returns the new picture's provider link and what it cost.
func (p *Posters) edit(ctx context.Context, link, format, prompt string, routes ...string) (string, float64, error) {
	if p == nil || p.queue == nil {
		return "", 0, ErrNoRoute
	}
	if len(routes) == 0 {
		routes = extendRoutes
	}
	var lastErr error = ErrNoRoute
	for _, key := range routes {
		rt, ok := posterRoute(key)
		if !ok || !usable(ctx, p.keys, rt, rt.PriceUSD) {
			continue
		}
		var (
			job   queueJob
			input map[string]any
		)
		k := p.keys(ctx, rt.Provider)
		switch key {
		case "fal/seedream-v5-lite":
			edit := p.endpoints.orDefault().SeedreamEdit
			job = falJob(k, edit)
			input = map[string]any{"prompt": prompt, "image_size": seedreamSize(edit, format), "num_images": 1, "image_urls": []string{link}}
		case "fal/nano-banana-2":
			job = falJob(k, p.endpoints.orDefault().NanoBanana2Edit)
			input = map[string]any{"prompt": prompt, "aspect_ratio": aspectFor(format), "resolution": "2K", "output_format": "jpeg", "num_images": 1, "image_urls": []string{link}}
		}
		actx, cancel := context.WithTimeout(ctx, rt.Timeout)
		var out imagesOut
		err := p.queue.run(actx, job, input, &out)
		cancel()
		if err == nil && (len(out.Images) == 0 || out.Images[0].URL == "") {
			err = fmt.Errorf("media: no image in the result")
		}
		if err != nil {
			lastErr = err
			p.logger.Warn("frame not remade at the ad's shape, trying the next route", zap.String("route", key), zap.Error(err))
			continue
		}
		return out.Images[0].URL, rt.PriceUSD, nil
	}
	return "", 0, lastErr
}

// posterRoute is a poster route by key.
func posterRoute(key string) (Route, bool) {
	for _, rt := range PosterRoutes {
		if rt.Key == key {
			if rt.Timeout <= 0 {
				rt.Timeout = 90 * time.Second
			}
			return rt, true
		}
	}
	return Route{}, false
}

// fitShape returns a link to the picture in the format's shape and what making it cost: the
// link itself when it already has the shape, a centre crop when that keeps most of it, else a
// frame made at the shape (cropped when none can be made). Nothing is padded or blurred.
func (f *frameFitter) fitShape(ctx context.Context, tenantID uuid.UUID, versionID, name, link, format string) (string, float64, error) {
	size, ok := Formats[format]
	if !ok || f == nil || f.store == nil || f.posts == nil {
		return link, 0, nil
	}
	img, err := f.posts.download(ctx, link)
	if err != nil {
		return "", 0, fmt.Errorf("media: start frame: %w", err)
	}
	b := img.Bounds()
	if aspectClose(b.Dx(), b.Dy(), size) {
		return link, 0, nil
	}
	cost := 0.0
	if cropShare(b.Dx(), b.Dy(), size) < cropKeep {
		if made, usd, err := f.posts.extend(ctx, link, format); err == nil {
			if again, derr := f.posts.download(ctx, made); derr == nil {
				img, cost = again, usd
			}
		}
	}
	data, err := EncodeJPEG(CoverFrame(img, size))
	if err != nil {
		return "", cost, err
	}
	_, url, err := f.store.PutPoster(ctx, tenantID, versionID+"-"+name, data)
	if err != nil {
		return "", cost, fmt.Errorf("media: store start frame: %w", err)
	}
	return url, cost, nil
}
