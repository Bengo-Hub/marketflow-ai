package media

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // decoders for provider outputs and logos
	_ "image/png"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	_ "golang.org/x/image/webp"
)

// PosterRoutes are the poster scene routes, confirmed 2026-10-24
// (docs/integrations/video-generation-providers.md, routes 1 and 2). Quality
// scores are provisional until the golden-brief eval sets them.
var PosterRoutes = []Route{
	// Timeouts follow measured fal times (2026-12-04): a Seedream edit spent 65 s in
	// inference alone, so a 60 s cap paid for every scene and then threw it away.
	{Key: "fal/seedream-v5-lite", Provider: "fal", Capability: CapPosterImage, PriceUSD: 0.035, Quality: 4, PAYG: true, Timeout: 150 * time.Second},
	{Key: "fal/nano-banana-2", Provider: "fal", Capability: CapPosterImage, PriceUSD: 0.08, Quality: 4.5, PAYG: true, Timeout: 120 * time.Second},
	// Cross-provider fallback: a clean graphic model that takes the brand palette.
	// It is text to image only, so it ignores the owner's photos: tried only after
	// every route that uses them. Its price is not published per model; the
	// estimate is checked by the first paid render.
	{Key: "higgsfield/recraft-v4.1", Provider: "higgsfield", Capability: CapPosterImage, PriceUSD: 0.04, Quality: 3.5, PAYG: true, Timeout: 90 * time.Second, Fallback: true},
	{Key: "fal/nano-banana-pro", Provider: "fal", Capability: CapPosterImage, PriceUSD: 0.15, Quality: 5, PAYG: true, Timeout: 180 * time.Second, MinTier: TierPremium},
}

// PosterRequest is one poster to make.
type PosterRequest struct {
	TenantID  uuid.UUID
	VersionID string   // the creative version; names the stored file
	Prompt    string   // the scene, in plain words (the copywriter's visual line)
	PhotoURLs []string // the owner's product photos (public URLs), optional
	Format    string   // a key of Formats
	Tier      string   // TierStandard or TierPremium
	Palette   [][3]int // brand colours, optional
	Overlay   Overlay
	LogoURL   string // optional; downloaded and drawn in the calmer top corner
	// Brand and Place tell the self-review whose poster it is and where the business is.
	Brand string
	Place string
	// Audience is who the offering is for; the scene shows them (decisions log 164).
	Audience string
	// People is the brand market's people (Who).
	People string
	// plainPhoto asks for a picture with no room kept for words (picture.go).
	plainPhoto bool
}

// PosterResult is the stored poster.
type PosterResult struct {
	URL       string  `json:"url"`
	Key       string  `json:"key"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	Bytes     int     `json:"bytes"`
	SHA256    string  `json:"sha256"`
	Route     string  `json:"route"`
	CostUSD   float64 `json:"cost_usd"`
	SourceURL string  `json:"source_url"` // the provider's scene link (may expire)
	// SceneKey and SceneURL are our stored copy of the scene without text, so a
	// text-only revision re-composes from it with no new generation. Empty when
	// the copy could not be stored (the poster itself is still fine).
	SceneKey string `json:"scene_key,omitempty"`
	SceneURL string `json:"scene_url,omitempty"`
	Attempts int    `json:"attempts"`
	// Review is what the self-review found and redid before the poster was returned.
	Review *ReviewReport `json:"review,omitempty"`
}

// RouteRecompose names a text-only revision: our compositor over a stored scene.
const RouteRecompose = "recompose"

// Store is where finished posters go: httpware/objectstore's Store satisfies it.
type Store interface {
	PutPoster(ctx context.Context, tenantID uuid.UUID, versionID string, jpeg []byte) (key, url string, err error)
}

// KeySource returns a provider's API key ("" when not configured).
type KeySource func(ctx context.Context, provider string) string

// Posters makes posters.
type Posters struct {
	router *Router
	keys   KeySource
	store  Store
	queue  *queueClient
	fetch  *http.Client
	logger *zap.Logger
	budget time.Duration
	// endpoints are the provider endpoint ids (image_endpoints.go).
	endpoints ImageEndpoints
}

// NewPosters builds the poster pipeline.
func NewPosters(keys KeySource, store Store, logger *zap.Logger) *Posters {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Posters{router: NewRouter(PosterRoutes), keys: keys, store: store, queue: newQueueClient(),
		fetch: fetchClient(20 * time.Second), logger: logger.Named("media.posters"), budget: 240 * time.Second,
		endpoints: DefaultImageEndpoints()}
}

// ErrNoRoute means no poster route could run (no keys, or every route failed).
var ErrNoRoute = errors.New("media: no poster route could make the image")

// maxDownload caps a downloaded scene or logo.
const maxDownload = 25 << 20

// Make generates the scene on the best route (falling back down the order),
// draws the exact overlay and stores the JPEG.
func (p *Posters) Make(ctx context.Context, req PosterRequest) (*PosterResult, error) {
	if _, ok := Formats[req.Format]; !ok {
		return nil, fmt.Errorf("media: unknown poster format %q", req.Format)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, fmt.Errorf("media: a poster needs a scene prompt")
	}
	if req.Tier == "" {
		req.Tier = TierStandard
	}
	ctx, cancel := context.WithTimeout(ctx, p.budget)
	defer cancel()

	if req.LogoURL != "" && req.Overlay.Logo == nil {
		if logo, err := p.download(ctx, req.LogoURL); err == nil {
			req.Overlay.Logo = logo
		} else {
			p.logger.Info("logo not drawn", zap.Error(err)) // a poster without the logo beats no poster
		}
	}

	routes := p.router.OrderPreferred(CapPosterImage, req.Tier, 0, func(rt Route) bool { return usable(ctx, p.keys, rt, rt.Cost(0)) }, prefer(ctx, ScenarioPoster, req.Tier))
	var lastErr error
	for i, rt := range routes {
		if ctx.Err() != nil {
			break
		}
		start := time.Now()
		actx, acancel := context.WithTimeout(ctx, rt.Timeout)
		sceneURL, err := p.scene(actx, rt, req)
		var scene image.Image
		if err == nil {
			scene, err = p.download(actx, sceneURL)
		}
		acancel()
		observeAttempt(ctx, rt, time.Since(start), err, ctx.Err() != nil)
		if err != nil {
			lastErr = err
			p.router.Failed(rt.Key, err, ctx.Err() != nil)
			p.logger.Warn("poster route failed, trying the next", zap.String("route", rt.Key), zap.Error(err))
			continue
		}
		p.router.Succeeded(rt.Key)

		// The self-review looks at the finished poster and redoes a failing part within budget.
		var (
			report *ReviewReport
			extra  float64
		)
		scene, sceneURL, req, report, extra = p.reviewPoster(ctx, rt, req, scene, sceneURL)
		res, err := p.finish(ctx, scene, req)
		if err != nil {
			return nil, err
		}
		res.Route, res.CostUSD, res.SourceURL, res.Attempts = rt.Key, rt.PriceUSD+extra, sceneURL, i+1
		res.Review = report
		// Keep the clean scene so text edits never pay for a new image.
		if data, err := EncodeJPEG(scene); err == nil {
			if key, url, err := p.store.PutPoster(ctx, req.TenantID, req.VersionID+"-scene", data); err == nil {
				res.SceneKey, res.SceneURL = key, url
			} else {
				p.logger.Info("scene not kept; text edits will need a new render", zap.Error(err))
			}
		}
		return res, nil
	}
	if lastErr == nil {
		return nil, ErrNoRoute
	}
	return nil, fmt.Errorf("%w: %w", ErrNoRoute, lastErr)
}

// Recompose makes a text-only revision: the same scene (our stored copy) with
// new headline, subline, price, CTA or brand colour. No provider is called.
func (p *Posters) Recompose(ctx context.Context, req PosterRequest, sceneURL string) (*PosterResult, error) {
	if _, ok := Formats[req.Format]; !ok {
		return nil, fmt.Errorf("media: unknown poster format %q", req.Format)
	}
	if !strings.HasPrefix(sceneURL, "https://") && !strings.HasPrefix(sceneURL, "http://") {
		return nil, fmt.Errorf("media: scene_url must be an http(s) link")
	}
	ctx, cancel := context.WithTimeout(ctx, p.budget)
	defer cancel()
	if req.LogoURL != "" && req.Overlay.Logo == nil {
		if logo, err := p.download(ctx, req.LogoURL); err == nil {
			req.Overlay.Logo = logo
		}
	}
	scene, err := p.download(ctx, sceneURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSceneGone, err)
	}
	res, err := p.finish(ctx, scene, req)
	if err != nil {
		return nil, err
	}
	res.Route, res.SceneURL, res.Attempts = RouteRecompose, sceneURL, 1
	return res, nil
}

// ErrSceneGone means the stored scene could not be read (purged with its draft).
var ErrSceneGone = errors.New("media: the original scene is no longer available")

// finish composes the text over the scene and stores the poster.
func (p *Posters) finish(ctx context.Context, scene image.Image, req PosterRequest) (*PosterResult, error) {
	img, err := ComposePoster(scene, req.Format, req.Overlay)
	if err != nil {
		return nil, err
	}
	data, err := EncodeJPEG(img)
	if err != nil {
		return nil, err
	}
	key, url, err := p.store.PutPoster(ctx, req.TenantID, req.VersionID, data)
	if err != nil {
		return nil, fmt.Errorf("media: store poster: %w", err)
	}
	sum := sha256.Sum256(data)
	b := img.Bounds()
	return &PosterResult{URL: url, Key: key, Width: b.Dx(), Height: b.Dy(), Bytes: len(data), SHA256: hex.EncodeToString(sum[:])}, nil
}

// scenePrompt keeps text out of the generated image: our overlay draws it.
func scenePrompt(prompt string) string {
	return strings.TrimSpace(prompt) + ". Advertising photo, no text, no letters, no words, no logos, no watermark. Keep the lower third calm and uncluttered for a text overlay."
}

// aspectFor maps a poster format to the providers' aspect-ratio values.
func aspectFor(format string) string {
	switch format {
	case "1080x1350":
		return "4:5"
	case "1080x1920":
		return "9:16"
	case "1920x1080":
		return "16:9"
	default:
		return "1:1"
	}
}

type imagesOut struct {
	Images []struct {
		URL string `json:"url"`
	} `json:"images"`
}

// scene runs one route and returns the generated image's URL.
func (p *Posters) scene(ctx context.Context, rt Route, req PosterRequest) (string, error) {
	key := p.keys(ctx, rt.Provider)
	prompt := posterScenePrompt(req)
	if req.plainPhoto {
		prompt = picturePrompt(req.Prompt)
	}
	var (
		job   queueJob
		input map[string]any
	)
	switch rt.Key {
	case "fal/seedream-v5-lite":
		// The standard poster model follows media/routes (route_models.go) over the endpoints.
		text, edit := posterEndpoints(currentRouteModels(ctx).PosterStandard, p.endpoints.SeedreamText, p.endpoints.SeedreamEdit)
		endpoint := text
		if len(req.PhotoURLs) > 0 {
			endpoint = edit
		}
		input = map[string]any{"prompt": prompt, "image_size": seedreamSize(endpoint, req.Format), "num_images": 1}
		if len(req.PhotoURLs) > 0 {
			input["image_urls"] = firstN(req.PhotoURLs, 10)
		}
		job = falJob(key, endpoint)
	case "fal/nano-banana-2":
		input = map[string]any{"prompt": prompt, "aspect_ratio": aspectFor(req.Format), "resolution": "2K", "output_format": "jpeg", "num_images": 1}
		endpoint := p.endpoints.NanoBanana2
		if len(req.PhotoURLs) > 0 {
			endpoint = p.endpoints.NanoBanana2Edit
			input["image_urls"] = firstN(req.PhotoURLs, 10)
		}
		job = falJob(key, endpoint)
	case "fal/nano-banana-pro":
		input = map[string]any{"prompt": prompt, "aspect_ratio": aspectFor(req.Format), "resolution": "2K", "output_format": "jpeg", "num_images": 1}
		// The premium poster model follows media/routes (route_models.go) over the endpoints.
		text, edit := posterEndpoints(currentRouteModels(ctx).PosterPremium, p.endpoints.NanoBananaPro, p.endpoints.NanoBananaProEdit)
		endpoint := text
		if len(req.PhotoURLs) > 0 {
			endpoint = edit
			input["image_urls"] = firstN(req.PhotoURLs, 10)
		}
		job = falJob(key, endpoint)
	case "higgsfield/recraft-v4.1":
		// Text to image only (no photo input); the brand palette steers the colours.
		input = map[string]any{"prompt": prompt, "aspect_ratio": aspectFor(req.Format), "output_format": "jpg"}
		if colors := paletteRGB(req.Palette); len(colors) > 0 {
			input["colors"] = colors
		}
		job = higgsfieldJob(key, p.endpoints.RecraftText)
	default:
		return "", fmt.Errorf("media: no builder for route %s", rt.Key)
	}
	var out imagesOut
	if err := p.queue.run(ctx, job, input, &out); err != nil {
		return "", err
	}
	if len(out.Images) == 0 || out.Images[0].URL == "" {
		return "", &errJobFailed{provider: rt.Provider, status: "completed", detail: "no image in the result"}
	}
	return out.Images[0].URL, nil
}

// seedreamSize is the picture size asked of a Seedream endpoint; the compositor scales it to the
// poster. v5 lite needs at least 2560x1440 pixels in total and costs the same at any size. v5.5
// costs USD 0.03 up to 2,601,123 pixels and USD 0.0525 or more above (fal, 2026-12-16), so it is
// asked for the largest size inside the first band.
func seedreamSize(endpoint, format string) map[string]int {
	if strings.Contains(endpoint, "/v5.5/") {
		switch format {
		case "1080x1350":
			return map[string]int{"width": 1440, "height": 1800}
		case "1080x1920":
			return map[string]int{"width": 1206, "height": 2144}
		case "1920x1080":
			return map[string]int{"width": 2144, "height": 1206}
		default:
			return map[string]int{"width": 1600, "height": 1600}
		}
	}
	switch format {
	case "1080x1350":
		return map[string]int{"width": 2160, "height": 2700}
	case "1080x1920":
		return map[string]int{"width": 2160, "height": 3840}
	case "1920x1080":
		return map[string]int{"width": 3840, "height": 2160}
	default:
		return map[string]int{"width": 2048, "height": 2048}
	}
}

func paletteRGB(p [][3]int) []map[string][]int {
	var out []map[string][]int
	for _, c := range p {
		if len(out) == 5 {
			break
		}
		out = append(out, map[string][]int{"rgb": {clamp(c[0]), clamp(c[1]), clamp(c[2])}})
	}
	return out
}

func clamp(v int) int {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// download fetches and decodes an image, capped at maxDownload.
func (p *Posters) download(ctx context.Context, url string) (image.Image, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.fetch.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download image: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download image: status %d", resp.StatusCode)
	}
	body := bufio.NewReader(io.LimitReader(resp.Body, maxDownload))
	// An SVG (a logo, mostly) is drawn to a PNG first: Go decodes no SVG (svg_logo.go).
	if head, _ := body.Peek(1024); isSVG(resp.Header.Get("Content-Type"), head) {
		data, err := io.ReadAll(body)
		if err != nil {
			return nil, fmt.Errorf("download image: %w", err)
		}
		return decodeSVG(ctx, data)
	}
	img, _, err := image.Decode(body)
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	return img, nil
}
