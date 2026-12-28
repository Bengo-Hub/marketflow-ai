package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/bengobox/marketflow-ai/internal/guardrail"
)

// CapImageToVideo animates a still (a poster's clean scene) into a short clip.
const CapImageToVideo Capability = "image_to_video"

// ClipRoutes are the image-to-video routes. Higgsfield bills per generation
// (measured 2026-11-03 through /models/usage and /estimate, see
// docs/integrations/ugc-provider-bakeoff.md); the fal fallbacks bill per second at
// their docs prices. The standard tier starts on Hailuo 2.3 std, the least costly
// route, then Kling 3.0 std and Kling 3.0 Turbo; premium is Seedance 2.0 at 720p.
var ClipRoutes = []Route{
	// Owner, 2026-11-11 (paid bake-off): Hailuo 2.3 Fast on fal is the default, USD 0.19 per
	// 6 s (USD 0.32 per 10 s); it makes 6 or 10 s, cut to the asked length.
	{Key: "fal/hailuo-2.3-fast", Provider: "fal", Capability: CapImageToVideo, PriceUSD: 0.19, BaseSeconds: 6, MaxSeconds: 10, Quality: 3.5, PAYG: true, Timeout: 6 * time.Minute},
	// USD 0.28 per 6 s clip; it makes 6 or 10 s, cut to the asked length.
	{Key: "higgsfield/hailuo-2.3-std", Provider: "higgsfield", Capability: CapImageToVideo, PriceUSD: 0.28, BaseSeconds: 6, MaxSeconds: 10, Quality: 3.5, PAYG: true, Timeout: 6 * time.Minute},
	// USD 0.476 a clip, billed the same for 5 and 7 s.
	{Key: "higgsfield/kling-v3-std", Provider: "higgsfield", Capability: CapImageToVideo, PriceUSD: 0.476, BaseSeconds: 7, Quality: 4, PAYG: true, Timeout: 6 * time.Minute},
	// USD 0.56 for 5 s at 720p (/estimate).
	{Key: "higgsfield/kling-v3-turbo", Provider: "higgsfield", Capability: CapImageToVideo, PriceUSD: 0.56, BaseSeconds: 5, Quality: 4, PAYG: true, Timeout: 5 * time.Minute},
	// MiniMax H3 (Hailuo's successor) on fal, 2026-12-16: 768p, USD 0.04/s for Max Turbo and
	// USD 0.06/s for H3, from 5 s. Voters on Artificial Analysis' image to video board put H3 well
	// above Kling 3.0 Pro at under half the price. They back up the routes paid tests chose.
	{Key: "fal/minimax-h3-max-turbo", Provider: "fal", Capability: CapImageToVideo, PriceUSD: 0.04, PerSecond: true, MaxSeconds: 15, Quality: 3.9, PAYG: true, Timeout: 6 * time.Minute, Fallback: true},
	{Key: "fal/minimax-h3", Provider: "fal", Capability: CapImageToVideo, PriceUSD: 0.06, PerSecond: true, MaxSeconds: 15, Quality: 4.4, PAYG: true, Timeout: 8 * time.Minute, Fallback: true},
	{Key: "fal/grok-imagine-video", Provider: "fal", Capability: CapImageToVideo, PriceUSD: 0.05, PerSecond: true, Quality: 3, PAYG: true, Timeout: 6 * time.Minute, Fallback: true},
	{Key: "fal/kling-v3-pro", Provider: "fal", Capability: CapImageToVideo, PriceUSD: 0.14, PerSecond: true, Quality: 4, PAYG: true, Timeout: 6 * time.Minute, Fallback: true, NegativePrompt: true},
	// Token metered: 1280x720 x 24 fps / 1024 tokens a second at USD 0.014 per 1,000, about USD 0.30/s.
	{Key: "higgsfield/seedance-2.0", Provider: "higgsfield", Capability: CapImageToVideo, PriceUSD: 0.3024, PerSecond: true, Quality: 5, PAYG: true, Timeout: 8 * time.Minute, MinTier: TierPremium},
	// Seedance 2.5 Flash on fal, the premium motion poster default since 2026-12-11: the same
	// USD 0.014 per 1,000 tokens as Seedance 2.0 (about USD 0.30/s at 720p), and in a side by side
	// on one photo it kept the scene truer than 2.0. It refuses photos that may show real people,
	// so Seedance 2.0 stays the next route.
	{Key: "fal/seedance-2.5-flash", Provider: "fal", Capability: CapImageToVideo, PriceUSD: 0.3024, PerSecond: true, Quality: 4.9, PAYG: true, Timeout: 8 * time.Minute, MinTier: TierPremium},
}

// Clip limits.
const (
	MinClipSeconds = 4  // Seedance's minimum; Kling allows 3
	MaxClipSeconds = 10 // a motion poster, not a film
	maxClipBytes   = 300 << 20
)

// ErrNoFFmpeg means the text overlay cannot be drawn here, so no clip is made
// (and nothing is paid for): a clip without its exact words is not an ad.
var ErrNoFFmpeg = errors.New("media: ffmpeg is not installed")

// ClipRequest is one motion poster: the clean scene animated, the poster's
// words laid over it.
type ClipRequest struct {
	TenantID  uuid.UUID
	VersionID string // names the stored file
	SceneURL  string // the poster's stored scene without text
	Prompt    string // the motion, in plain words
	Format    string // a key of Formats
	Seconds   int
	Tier      string
	Overlay   Overlay
	LogoURL   string
	// AvoidText puts routes that take a negative prompt first: the scene shows screens or signs,
	// which image-to-video models fill with invented writing.
	AvoidText bool
	// Scenario names the job for the routing policy: ScenarioAdClip for a video ad's scenes, else a
	// motion poster.
	Scenario string
	// Encode is service_config media.encode; nil keeps the defaults (encodeprofile.go).
	Encode *EncodeProfile
	// Palette and Audience are named in the clip prompt (withBrandCues); optional.
	Palette  [][3]int
	Audience string
	// People is the brand market's people (Who).
	People string
	// Finished: SceneURL is a finished poster with its own words in the picture (an upload), not a
	// clean scene. Nothing is drawn on top; Keep (its words, logo and products) stays as printed.
	Finished bool
	Keep     []KeepBox
}

// VideoStore keeps finished clips (httpware/objectstore's video-drafts type).
type VideoStore interface {
	PutClip(ctx context.Context, tenantID uuid.UUID, versionID, path string) (key, url string, size int64, err error)
}

// Clips makes motion posters.
type Clips struct {
	router *Router
	keys   KeySource
	store  VideoStore
	queue  *queueClient
	fetch  *http.Client
	ffmpeg string
	logger *zap.Logger
	posts  *Posters // logo download and the shared fetch rules
	// threads is MF_MEDIA_FFMPEG_THREADS (0: ffmpeg's choice).
	threads int
	// estimate quotes Higgsfield routes (cached, short timeout).
	estimate *Estimator
	// reader finds a finished poster's print (finished.go); nil when no vision model is wired.
	reader VisionCall
}

// WithReader sets the vision call that reads a finished poster.
func (c *Clips) WithReader(call VisionCall) *Clips {
	c.reader = call
	return c
}

// Read is ReadPoster for the poster at link, on this pipeline's reader.
func (c *Clips) Read(ctx context.Context, link string, brief PosterBrief) (*PosterRead, error) {
	if c == nil || c.reader == nil || c.posts == nil {
		return nil, ErrPosterUnread
	}
	img, err := c.posts.download(ctx, link)
	if err != nil {
		return nil, err
	}
	return ReadPoster(ctx, c.reader, img, brief)
}

// NewClips builds the clip pipeline; ffmpeg is looked up on PATH once.
// WithThreads caps the encoder threads of the text overlay (0 keeps ffmpeg's choice).
func (c *Clips) WithThreads(n int) *Clips {
	if n >= 0 {
		c.threads = n
	}
	return c
}

func NewClips(keys KeySource, store VideoStore, posters *Posters, logger *zap.Logger) *Clips {
	if logger == nil {
		logger = zap.NewNop()
	}
	path, _ := exec.LookPath("ffmpeg")
	return &Clips{router: NewRouter(ClipRoutes), keys: keys, store: store, queue: newQueueClient(),
		fetch: fetchClient(3 * time.Minute), ffmpeg: path, logger: logger.Named("media.clips"), posts: posters, estimate: NewEstimator()}
}

// Ready reports whether clips can be made here (ffmpeg and storage present).
func (c *Clips) Ready() bool { return c != nil && c.ffmpeg != "" && c.store != nil }

// Make animates the scene on the best route with fallbacks, lays the exact
// words over it and stores the clip. ctx should allow several minutes.
func (c *Clips) Make(ctx context.Context, req ClipRequest) (*MediaResult, error) {
	if !c.Ready() {
		return nil, ErrNoFFmpeg
	}
	size, ok := Formats[req.Format]
	if !ok {
		return nil, fmt.Errorf("media: unknown format %q", req.Format)
	}
	if req.Seconds < MinClipSeconds || req.Seconds > MaxClipSeconds {
		return nil, fmt.Errorf("media: a clip is %d to %d seconds", MinClipSeconds, MaxClipSeconds)
	}
	if req.Tier == "" {
		req.Tier = TierStandard
	}
	if req.Finished {
		return c.makeFinished(ctx, req, size)
	}
	// The overlay is drawn before any provider is paid, so a layout failure costs nothing.
	if req.LogoURL != "" && req.Overlay.Logo == nil && c.posts != nil {
		if logo, err := c.posts.download(ctx, req.LogoURL); err == nil {
			req.Overlay.Logo = logo
		}
	}
	layer, err := ComposeOverlay(req.Format, req.Overlay)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "clip-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	overlayPath := filepath.Join(dir, "overlay.png")
	if err := writePNG(overlayPath, layer); err != nil {
		return nil, err
	}

	raw := filepath.Join(dir, "raw.mp4")
	src, rt, attempts, err := c.Animate(ctx, req, raw)
	if err != nil {
		return nil, err
	}
	out := filepath.Join(dir, "clip.mp4")
	if err := c.overlay(ctx, raw, overlayPath, out, size.X, size.Y, req.Seconds, DefaultEncodeProfile().With(req.Encode)); err != nil {
		return nil, fmt.Errorf("media: text overlay: %w", err)
	}
	sum, err := fileSHA256(out)
	if err != nil {
		return nil, fmt.Errorf("media: hash clip: %w", err)
	}
	key, url, n, err := c.store.PutClip(ctx, req.TenantID, req.VersionID, out)
	if err != nil {
		return nil, fmt.Errorf("media: store clip: %w", err)
	}
	secs := float64(req.Seconds)
	return &MediaResult{URL: url, Key: key, Bytes: n, Seconds: secs, Width: size.X, Height: size.Y, SHA256: sum,
		Route: rt.Key, CostUSD: rt.Cost(secs), SourceURL: src, Attempts: attempts}, nil
}

// Animate animates req.SceneURL on the best route with fallbacks and saves the clip to
// path, without any text: the motion poster lays its words on top, a video ad uses it as
// a scene. It returns the provider's link, the route and how many routes were tried.
func (c *Clips) Animate(ctx context.Context, req ClipRequest, path string) (string, Route, int, error) {
	if req.Tier == "" {
		req.Tier = TierStandard
	}
	secs := float64(req.Seconds)
	routes := c.order(ctx, req.scenario(), req.Tier, secs, req.AvoidText)
	var lastErr error
	for i, rt := range routes {
		if ctx.Err() != nil {
			break
		}
		// A route that refused this job's input once refuses the next scene's too.
		if why := refusedInJob(ctx, rt.Key); why != "" {
			c.logger.Info("clip route skipped: it refused this job's input", zap.String("route", rt.Key), zap.String("why", why))
			continue
		}
		start := time.Now()
		actx, cancel := context.WithTimeout(ctx, rt.Timeout)
		src, err := c.animate(actx, rt, req)
		if err == nil {
			err = c.save(actx, src, path)
		}
		cancel()
		observeAttempt(ctx, rt, time.Since(start), err, ctx.Err() != nil)
		if err != nil {
			lastErr = err
			if refused, why := inputRefused(err); refused {
				rememberRefusal(ctx, rt.Key, why)
			}
			c.router.Failed(rt.healthKey(), err, ctx.Err() != nil)
			c.logger.Warn("clip route failed, trying the next", zap.String("route", rt.Key), zap.Error(err))
			continue
		}
		c.router.Succeeded(rt.healthKey())
		return src, rt, i + 1, nil
	}
	if lastErr == nil {
		return "", Route{}, 0, ErrNoRoute
	}
	return "", Route{}, 0, fmt.Errorf("%w: %w", ErrNoRoute, lastErr)
}

type videoOut struct {
	Video struct {
		URL string `json:"url"`
	} `json:"video"`
}

// animate runs one route and returns the provider's clip URL.
func (c *Clips) animate(ctx context.Context, rt Route, req ClipRequest) (string, error) {
	endpoint, input, err := clipInput(rt, req)
	if err != nil {
		return "", err
	}
	key := c.keys(ctx, rt.Provider)
	job := higgsfieldJob(key, endpoint)
	if rt.Provider == "fal" {
		// The fal clip tiers follow media/routes (route_models.go); the input shape stays the route's.
		job = falJob(key, routeEndpoint(ctx, rt.Key, endpoint))
	}
	var out videoOut
	if err := c.queue.run(ctx, job, input, &out); err != nil {
		return "", err
	}
	if out.Video.URL == "" {
		return "", &errJobFailed{provider: rt.Provider, status: "completed", detail: "no video in the result"}
	}
	return out.Video.URL, nil
}

// clipInput is each route's endpoint and request body. Higgsfield shapes are from its
// OpenAPI (Hailuo 2.3, Kling turbo), its CLI schemas and /estimate validation; fal shapes
// from its published schemas.
func clipInput(rt Route, req ClipRequest) (string, map[string]any, error) {
	prompt, negative := clipPrompt(withBrandCues(req.Prompt, req.Palette, Who{req.Audience, req.People})), clipNegativePrompt
	if req.Finished {
		prompt, negative = finishedPrompt(req.Prompt), finishedNegativePrompt
	}
	prompt = fitClipPrompt(prompt, clipPromptLimits[rt.Key])
	switch rt.Key {
	case "fal/hailuo-2.3-fast":
		d := "6"
		if req.Seconds > 6 {
			d = "10"
		}
		return "fal-ai/minimax/hailuo-2.3-fast/standard/image-to-video", map[string]any{"image_url": req.SceneURL, "prompt": prompt, "duration": d, "prompt_optimizer": false}, nil
	case "higgsfield/hailuo-2.3-std":
		// Hailuo makes 6 or 10 s; the overlay step cuts the clip to the asked length.
		d := 6
		if req.Seconds > 6 {
			d = 10
		}
		return "minimax/hailuo-2.3/standard/image-to-video", map[string]any{"image_url": req.SceneURL, "prompt": prompt, "duration": d, "prompt_optimizer": false}, nil
	case "higgsfield/kling-v3-turbo":
		return "kling-video/v3.0-turbo/image-to-video", map[string]any{"image_url": req.SceneURL, "prompt": prompt, "duration": req.Seconds, "resolution": "720p"}, nil
	case "higgsfield/kling-v3-std":
		return "kling-video/v3.0/std/image-to-video", map[string]any{"image_url": req.SceneURL, "prompt": prompt, "duration": req.Seconds, "sound": "off"}, nil
	case "higgsfield/seedance-2.0":
		return "bytedance/seedance-2.0/image-to-video", map[string]any{"image_url": req.SceneURL, "prompt": prompt, "duration": req.Seconds, "resolution": "720p", "generate_audio": false}, nil
	case "fal/seedance-2.5-flash":
		// fal takes the duration as a string, from "4".
		return "bytedance/seedance-2.5/flash/image-to-video", map[string]any{"image_url": req.SceneURL, "prompt": prompt,
			"duration": strconv.Itoa(max(req.Seconds, MinClipSeconds)), "resolution": "720p", "generate_audio": false}, nil
	case "fal/minimax-h3-max-turbo":
		return "minimax/h3-max-turbo/image-to-video", h3Input(req, prompt), nil
	case "fal/minimax-h3":
		return "minimax/h3/image-to-video", h3Input(req, prompt), nil
	case "fal/grok-imagine-video":
		return "xai/grok-imagine-video/image-to-video", map[string]any{"image_url": req.SceneURL, "prompt": prompt, "duration": req.Seconds, "resolution": "720p"}, nil
	case "fal/kling-v3-pro":
		return "fal-ai/kling-video/v3/pro/image-to-video", map[string]any{"start_image_url": req.SceneURL, "prompt": prompt, "duration": strconv.Itoa(req.Seconds),
			"generate_audio": false, "negative_prompt": negative}, nil
	}
	return "", nil, fmt.Errorf("media: no builder for route %s", rt.Key)
}

// minH3Seconds is the shortest clip H3 makes; the overlay step cuts it to the asked length.
const minH3Seconds = 5

// h3Input is both MiniMax H3 routes' body. The resolution is always named, because H3's own
// default (2K) costs more, and our prompt is sent as written.
func h3Input(req ClipRequest, prompt string) map[string]any {
	return map[string]any{"image_url": req.SceneURL, "prompt": prompt, "duration": max(req.Seconds, minH3Seconds),
		"resolution": "768P", "prompt_expansion_mode": "disabled"}
}

// quoteImage stands in for the scene in an estimate request; /estimate prices the shape
// and never fetches it.
const quoteImage = "https://example.com/scene.png"

// Quote is the provider cost of a clip on the route a render would use first: Higgsfield's
// /estimate when it answers in time, the route's price otherwise. It never stalls a quote.
func (c *Clips) Quote(ctx context.Context, tier string, seconds int) (usd float64, route string, estimated bool) {
	return c.QuoteFor(ctx, tier, seconds, false)
}

// QuoteFor is Quote for a scene that may need a negative prompt (ClipRequest.AvoidText).
func (c *Clips) QuoteFor(ctx context.Context, tier string, seconds int, avoidText bool) (usd float64, route string, estimated bool) {
	if tier == "" {
		tier = TierStandard
	}
	secs := float64(seconds)
	routes := c.order(ctx, ScenarioAdClip, tier, secs, avoidText)
	if len(routes) == 0 {
		return 0, "", false
	}
	rt := routes[0]
	if rt.Provider != "higgsfield" {
		return rt.Cost(secs), rt.Key, false
	}
	endpoint, input, err := clipInput(rt, ClipRequest{SceneURL: quoteImage, Seconds: seconds})
	if err != nil {
		return rt.Cost(secs), rt.Key, false
	}
	usd, estimated = c.estimate.USD(ctx, c.keys(ctx, rt.Provider), endpoint, input, rt.Cost(secs))
	return usd, rt.Key, estimated
}

// order is the routes to try for a clip, best first. With avoidText the routes that take a
// negative prompt come first (still in score order among themselves), whatever their price.
func (c *Clips) order(ctx context.Context, scenario, tier string, secs float64, avoidText bool) []Route {
	ok := func(rt Route) bool { return usable(ctx, c.keys, rt, rt.Cost(secs)) }
	routes := c.router.OrderPreferred(CapImageToVideo, tier, secs, ok, prefer(ctx, scenario, tier))
	if len(routes) == 0 && tier == TierPremium {
		// No premium clip route can take it (offline, unpaid or low): the standard ones do.
		routes = c.router.OrderPreferred(CapImageToVideo, TierStandard, secs, ok, prefer(ctx, scenario, TierStandard))
	}
	routes = configuredClipRoutes(ctx, routes)
	if !avoidText {
		return routes
	}
	out := make([]Route, 0, len(routes))
	for _, rt := range routes {
		if rt.NegativePrompt {
			out = append(out, rt)
		}
	}
	for _, rt := range routes {
		if !rt.NegativePrompt {
			out = append(out, rt)
		}
	}
	return out
}

// clipRoute is the registry's clip route with this key.
func clipRoute(key string) (Route, bool) {
	for _, rt := range ClipRoutes {
		if rt.Key == key {
			return rt, true
		}
	}
	return Route{}, false
}

// clipNegativePrompt is sent to every clip route that takes one.
const clipNegativePrompt = "text, letters, words, subtitles, captions, signs, signage, writing on screens, logos, watermark, blur, distortion, low quality, extra fingers, missing fingers, deformed hands, upside-down phone, dark phone screen, vintage cars"

// writingWords are things in a scene that carry writing: screens, signs and printed matter.
var writingWords = []string{"screen", "monitor", "laptop", "computer", "tablet", "phone", "smartphone", "dashboard",
	"display", "sign", "signage", "signboard", "billboard", "banner", "poster", "menu", "receipt", "invoice", "label",
	"whiteboard", "blackboard", "chalkboard", "book", "newspaper", "storefront", "shopfront", "till", "pos", "keyboard", "code"}

// showsWriting reports whether a scene's visual names something that carries writing.
func showsWriting(visual string) bool {
	return namesAny(visual, writingWords)
}

// silentPeople is the rule for people in every picture and clip that is not a lip-synced presenter.
const silentPeople = "Anyone in view is busy with what they are doing, looking at their work or each other, mouth closed, not talking and not looking at the camera."

// reactingPeople replaces silentPeople in an ad's opening scene (owner, 2026-12-05: "Three
// toasters again?" opened on people who did not react). The hook's person shows the moment on
// their face and hands, still without speaking, since only a presenter scene is lip-synced.
const reactingPeople = "The main person reacts visibly to the moment the voice-over names: a clear facial expression " +
	"(raised eyebrows, a tired sigh, a surprised laugh) and a natural gesture with their hands, lips together or only " +
	"slightly parted, never speaking or mouthing words, not looking at the camera."

// noNewPeople replaces silentPeople in a clip whose scene names nobody. A clip model draws what the
// prompt speaks of: on 2026-12-16 Hailuo added three people and a bottle to an empty data centre
// because every clip prompt spoke of people and a product. People already in the picture are still
// kept from talking.
const noNewPeople = "Nobody new comes into view and no object is added; anyone already there keeps their mouth closed and does not look at the camera."

// keepShape ends the prompt of a clip whose scene names no product.
const keepShape = "Everything in the picture keeps its shape, colour and place."

// peopleWords are words of a scene that say a person is in it.
var peopleWords = []string{"person", "people", "man", "men", "woman", "women", "boy", "girl", "child", "children", "kid", "baby",
	"family", "families", "mother", "mum", "mom", "father", "dad", "parent", "friend", "couple", "bride", "groom", "guest",
	"customer", "client", "shopper", "buyer", "shopkeeper", "owner", "cashier", "attendant", "assistant", "seller", "vendor",
	"trader", "hawker", "waiter", "waitress", "chef", "cook", "barista", "barber", "hairdresser", "tailor", "student", "pupil",
	"teacher", "lecturer", "nurse", "doctor", "patient", "pharmacist", "farmer", "driver", "rider", "passenger", "pedestrian",
	"worker", "staff", "team", "crew", "technician", "engineer", "manager", "founder", "director", "employee", "colleague",
	"presenter", "crowd", "audience", "queue", "hand", "finger", "face", "he", "she", "him", "her", "they", "someone", "everyone"}

// productWords are words of a scene that say a product is shown.
var productWords = []string{"product", "pack", "packet", "package", "packaging", "bottle", "jar", "tube", "sachet", "carton", "tin",
	"label", "pouch", "box", "boxes", "bag"}

// namesAny reports whether text has one of the words, alone or with a plural s.
func namesAny(text string, words []string) bool {
	padded := " " + strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r >= 'a' && r <= 'z')
	}), " ") + " "
	for _, w := range words {
		if strings.Contains(padded, " "+w+" ") || strings.Contains(padded, " "+w+"s ") {
			return true
		}
	}
	return false
}

// hookPeople turns an opening scene's silent people into a visible reaction in both its picture
// and its clip prompt.
func hookPeople(sp *ScenePlan) {
	sp.StillPrompt = strings.Replace(sp.StillPrompt, silentPeople, reactingPeople, 1)
	sp.Prompt = strings.Replace(sp.Prompt, silentPeople, reactingPeople, 1)
}

// defaultMotion is the motion when a scene gives none.
const defaultMotion = "Slow, smooth camera push-in; subtle natural motion in the scene"

// withBrandCues adds the brand colours and the people the offering is for to a clip's motion, as
// the poster scene prompt does (decisions log 164); with neither it returns p unchanged. The people
// are named only for a scene that has people: the clip starts from a finished picture, so whoever is
// in it is already drawn, and naming people for an empty scene makes the model add them.
func withBrandCues(p string, palette [][3]int, who Who) string {
	names, where := paletteNames(palette), "set and props"
	audience, people := "", ""
	if namesAny(p, peopleWords) {
		where = "set, props and clothing"
		audience = strings.TrimRight(strings.TrimSpace(who.Audience), ". ")
		people = peopleLine(who.People)
	}
	if names == "" && audience == "" && people == "" {
		return p
	}
	if strings.TrimSpace(p) == "" {
		p = defaultMotion
	}
	p = strings.TrimRight(strings.TrimSpace(p), ". ")
	if names != "" {
		p += ". The brand's " + names + " stay in the " + where + ", natural and not overdone"
	}
	if audience != "" {
		p += ". The people in view are the ones it is for: " + truncate(audience, 160)
	}
	if people != "" {
		p += ". " + people
	}
	return p
}

// clipPrompt keeps the motion gentle and the frame free of text: our words go on top.
func clipPrompt(p string) string {
	if p == "" {
		p = defaultMotion
	}
	// Image-to-video models invent subtitles and signage even when told "no text" (2026-11-19
	// audit: garbled captions in Hailuo clips), so the ban names each kind of writing.
	// A clip is never lip-synced: a face talking or smiling at the camera under the voice-over looks
	// like a broken presenter (owner, 2026-11-24), so people in it keep to what they are doing.
	// The lines about people and a product go only to scenes that have them (noNewPeople).
	people, product, end := noNewPeople, "", keepShape
	if namesAny(p, peopleWords) {
		people = silentPeople
	}
	if namesAny(p, productWords) {
		product, end = productHandling+" ", "Keep the product unchanged."
	}
	return strings.TrimRight(p, ". ") + ". " + people + " " + product +
		"No text, no letters, no subtitles, no captions, no signs, no screen writing, no logos added. " + end
}

// save downloads the provider's clip to path (bounded).
func (c *Clips) save(ctx context.Context, url, path string) error {
	return downloadTo(ctx, c.fetch, url, path, maxClipBytes, "clip")
}

// downloadTo streams url into path, refusing more than limit bytes; what names
// the file in errors.
func downloadTo(ctx context.Context, hc *http.Client, url, path string, limit int64, what string) error {
	if err := guardrail.CheckFetchURLWith(ctx, url, allowPrivateFetch); err != nil {
		return fmt.Errorf("download %s: %w", what, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", what, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: status %d", what, resp.StatusCode)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, limit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download %s: %w", what, err)
	}
	if n > limit {
		return fmt.Errorf("download %s: larger than %d MB", what, limit>>20)
	}
	// ffmpeg reads these files. A playlist or concat list could point it at local files or
	// other hosts, so a download that is one is refused.
	if playlistFile(path) {
		_ = os.Remove(path)
		return fmt.Errorf("download %s: a playlist is not a media file", what)
	}
	return nil
}

// fetchClient is the client for downloading media from URLs that came from data: public
// addresses only (guardrail.SafeHTTPClient). Tests serving files from 127.0.0.1 set
// allowPrivateFetch.
func fetchClient(timeout time.Duration) *http.Client {
	return guardrail.SafeHTTPClient(timeout, allowPrivateFetch)
}

var allowPrivateFetch = false

// playlistFile reports whether a downloaded file is a text playlist (HLS, ffconcat, SDP) rather
// than media.
func playlistFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 64)
	n, _ := io.ReadFull(f, head)
	s := strings.TrimSpace(strings.TrimPrefix(string(head[:n]), string(rune(0xfeff))))
	for _, p := range []string{"#EXTM3U", "#EXT-X-", "ffconcat", "file '", "v=0"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// overlay scales the clip to cover the format, lays the text layer on top and
// encodes H.264 for every feed (yuv420p, fast start, no audio).
func (c *Clips) overlay(ctx context.Context, raw, layer, out string, w, h, seconds int, enc EncodeProfile) error {
	filter := fmt.Sprintf("[0:v]scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d,setsar=1[bg];[bg][1:v]overlay=0:0:format=auto,format=yuv420p[v]", w, h, w, h)
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-i", raw, "-i", layer, "-filter_complex", filter, "-map", "[v]", "-an", "-t", strconv.Itoa(seconds)}
	// The source clip's own frame rate is kept; the keyframe distance assumes the ad's 30 fps.
	args = append(append(args, enc.VideoArgs(w, h, adFPS, c.threads)...), "-movflags", "+faststart", out)
	return c.runFFmpeg(ctx, args)
}

// runFFmpeg runs ffmpeg once; its message is part of the error.
func (c *Clips) runFFmpeg(ctx context.Context, args []string) error {
	cmd := exec.CommandContext(ctx, c.ffmpeg, args...)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, truncate(string(b), 300))
	}
	return nil
}

// writePNG saves the transparent text layer for ffmpeg.
func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// fileSHA256 hashes a file without loading it whole.
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// scenario is the request's routing scenario (a motion poster unless set).
func (r ClipRequest) scenario() string {
	if r.Scenario == "" {
		return ScenarioMotion
	}
	return r.Scenario
}
