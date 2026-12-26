package media

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Foley for clip scenes (owner, 2026-12-24, drama engine plan Phase 2): a video to audio model
// watches the clip and makes the sounds of what is on screen (steps, a door, a till, a street).
// It runs on every generated clip scene of a paid ad from the sound
// cue level up, after the clip exists, and is charged after the render with the other sound
// extras. The order is Mirelo SFX 2.1 mono, then Sonilo v1.1, both config routes
// (media.route.foley and media.route.foley_sonilo). A scene whose foley fails keeps what it had:
// its own cue and the shared transition sounds, so the render never waits on it or fails.
//
// Foley belongs to the picture: it is kept with the scene's clip in the scene cache and reused
// with it, and a new clip gets new foley. Presenter scenes (a talking face) and the owner's own
// footage get none.

// Foley routes and their default fal endpoints (fal model search, 2026-12-24).
const (
	foleyMireloRoute     = "fal/mirelo-foley"
	foleySoniloRoute     = "fal/sonilo-foley"
	defaultFoleyMirelo   = "mirelo-ai/sfx2.1/video-to-audio/mono"
	defaultFoleySonilo   = "sonilo/v1.1/video-to-sound-effects"
	defaultFoleyGain     = 0.3
	minFoleySeconds      = 1.0
	foleyParallel        = 3
	foleyBudget          = 3 * time.Minute
	foleyNegativePrompt  = "music, singing, speech, voice, narration"
	foleyOutputFormatMP3 = "mp3"
)

// FoleyRequest is one clip scene's foley.
type FoleyRequest struct {
	TenantID  uuid.UUID
	VersionID string
	Name      string // names the file within the version
	VideoURL  string // the clip, a link fal can fetch
	Seconds   float64
	Tier      string
}

// foleySeconds is the length foley is made and priced at: the scene's length, within what one
// clip holds (a longer scene holds the clip's last frame, which makes no new sound).
func foleySeconds(sceneSeconds float64) float64 {
	return math.Min(math.Max(sceneSeconds, minFoleySeconds), float64(MaxClipSeconds))
}

// foleyScene reports whether a scene gets foley: a generated or library clip only.
func foleyScene(sp ScenePlan) bool { return sp.Work == WorkClip }

// foleyOn reports whether the request's ad gets foley at all: from the sound cue level up, unless
// the owner switched it off for this video (or the platform's gain is 0).
func (a *Ads) foleyOn(req AdRequest) bool {
	return a.sounds != nil && !req.NoFoley && a.audio.FoleyGain > 0 && audioAtLeast(req.Audio, AudioSFX)
}

// cachedFoley reports whether a reused clip already has its own foley, with the file still there.
func (a *Ads) cachedFoley(ctx context.Context, c *SceneCache) bool {
	return c != nil && hasOwnFoley(*c) && a.files != nil && a.files.Exists(ctx, c.FoleyKey)
}

// hasOwnFoley reports whether an entry's foley was made from the clip it holds.
func hasOwnFoley(c SceneCache) bool {
	return c.FoleyKey != "" && c.VideoKey != "" && c.FoleyFor == c.VideoKey
}

// dropFoley clears an entry's foley.
func dropFoley(c *SceneCache) {
	c.FoleyURL, c.FoleyKey, c.FoleyFor, c.FoleyCostUSD = "", "", "", 0
}

// foleyCue is a scene's foley in the mix, at the scene's start, cut to the scene, at the foley
// gain; it names the clip it belongs to so a remade clip drops it (foleyCuesFor).
func foleyCue(c SceneCache, scene int, at, seconds, gain float64, videoURL string) SFXCue {
	return SFXCue{URL: c.FoleyURL, At: at, Gain: gain, Seconds: seconds, scene: scene, video: videoURL}
}

// foleyCuesFor keeps the cues that still fit the scenes: every ordinary cue, and a scene's foley
// only while the scene shows the clip it was made from (the review may remake a clip or show
// the still instead).
func foleyCuesFor(cues []SFXCue, scenes []AdScene) []SFXCue {
	out := make([]SFXCue, 0, len(cues))
	for _, c := range cues {
		if c.video != "" && (c.scene < 0 || c.scene >= len(scenes) || scenes[c.scene].VideoURL != c.video) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// QuoteFoley prices one scene's foley on the first route a render would use, without a provider
// call; no route prices it at 0 (nothing would be made).
func (s *Sounds) QuoteFoley(ctx context.Context, tier string, seconds float64) (float64, string) {
	if s == nil {
		return 0, ""
	}
	routes := s.router.OrderFor(CapFoley, tierOr(tier), seconds, func(rt Route) bool { return s.key(ctx, rt.Provider) != "" })
	if len(routes) == 0 {
		return 0, ""
	}
	return routes[0].Cost(seconds), routes[0].Key
}

// Foley makes one clip scene's foley on the first route that works and stores it with the version.
func (s *Sounds) Foley(ctx context.Context, req FoleyRequest) (*SoundResult, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("media: sounds are not configured")
	}
	if req.VideoURL == "" {
		return nil, fmt.Errorf("media: foley needs the clip")
	}
	req.Seconds = foleySeconds(req.Seconds)
	routes := s.router.OrderFor(CapFoley, tierOr(req.Tier), req.Seconds, func(rt Route) bool { return s.eligible(ctx, rt, req.Seconds) })
	var lastErr error
	for _, rt := range routes {
		if ctx.Err() != nil {
			break
		}
		actx, cancel := context.WithTimeout(ctx, rt.Timeout)
		audio, err := s.runFoley(actx, rt, req)
		cancel()
		if err != nil {
			lastErr = err
			s.router.Failed(rt.Key, err, ctx.Err() != nil)
			s.logger.Warn("foley route failed, trying the next", zap.String("route", rt.Key), zap.Error(err))
			continue
		}
		s.router.Succeeded(rt.Key)
		key, url, err := s.store.PutAudio(ctx, req.TenantID, req.VersionID, req.Name, audio)
		if err != nil {
			return nil, fmt.Errorf("media: store foley: %w", err)
		}
		return &SoundResult{URL: url, Key: key, Route: rt.Key, CostUSD: rt.Cost(req.Seconds)}, nil
	}
	if lastErr == nil {
		return nil, ErrNoRoute
	}
	return nil, fmt.Errorf("%w: %w", ErrNoRoute, lastErr)
}

// runFoley makes the foley on one route (input schemas read from fal's OpenAPI on 2026-12-24).
func (s *Sounds) runFoley(ctx context.Context, rt Route, req FoleyRequest) ([]byte, error) {
	key := s.key(ctx, rt.Provider)
	models := currentRouteModels(ctx)
	video := req.VideoURL
	if rt.FalCopy {
		u, err := s.falCopy(ctx, key, req.VideoURL, req.Name)
		if err != nil {
			return nil, fmt.Errorf("fal copy of the clip: %w", err)
		}
		video = u
	}
	var endpoint string
	var input map[string]any
	var url func() string
	switch rt.Key {
	case foleyMireloRoute:
		// One sample (fal bills each one), sound effects only: the ad's own voice and music are
		// mixed in later, so speech and music are kept out.
		endpoint = firstNonEmptyModel(models.Foley, defaultFoleyMirelo)
		input = map[string]any{"video_url": video, "duration": req.Seconds, "num_samples": 1,
			"preserve_speech": false, "negative_prompt": foleyNegativePrompt, "upload_audio_format": foleyOutputFormatMP3}
		var out struct {
			Audio []struct {
				URL string `json:"url"`
			} `json:"audio"`
		}
		if err := s.queue.run(ctx, falJob(key, endpoint), input, &out); err != nil {
			return nil, err
		}
		url = func() string {
			if len(out.Audio) == 0 {
				return ""
			}
			return out.Audio[0].URL
		}
	case foleySoniloRoute:
		endpoint = firstNonEmptyModel(models.FoleySonilo, defaultFoleySonilo)
		input = map[string]any{"video_url": video, "audio_format": foleyOutputFormatMP3, "keep_speech_vocal": false}
		var out struct {
			Audio struct {
				URL string `json:"url"`
			} `json:"audio"`
		}
		if err := s.queue.run(ctx, falJob(key, endpoint), input, &out); err != nil {
			return nil, err
		}
		url = func() string { return out.Audio.URL }
	default:
		return nil, fmt.Errorf("media: no builder for route %s", rt.Key)
	}
	if u := url(); u != "" {
		return fetchAudio(ctx, s.http, u, "foley")
	}
	return nil, &errJobFailed{provider: "fal", status: "completed", detail: "no audio in the foley result"}
}

// makeFoley makes the foley of every clip scene still without it, a few at a time within
// foleyBudget, and returns what was made per scene. A scene whose foley fails is left without it.
func (a *Ads) makeFoley(ctx context.Context, req AdRequest, plan AdPlan, outs []sceneOut) []*SoundResult {
	made := make([]*SoundResult, len(outs))
	if !a.foleyOn(req) {
		return made
	}
	ctx, cancel := context.WithTimeout(ctx, foleyBudget)
	defer cancel()
	sem := make(chan struct{}, foleyParallel)
	var wg sync.WaitGroup
	for i := range outs {
		if i >= len(plan.Scenes) || !foleyScene(plan.Scenes[i]) || outs[i].cache.VideoURL == "" || hasOwnFoley(outs[i].cache) {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			sp := plan.Scenes[i]
			r, err := a.sounds.Foley(ctx, FoleyRequest{TenantID: req.TenantID, VersionID: req.VersionID,
				Name: sceneName(sp) + "-foley", VideoURL: outs[i].cache.VideoURL, Seconds: outs[i].seconds, Tier: tierOf(req)})
			if err != nil {
				a.logger.Info("scene keeps its cues without foley", zap.String("scene", sp.SceneID), zap.Error(err))
				return
			}
			made[i] = r
		}(i)
	}
	wg.Wait()
	return made
}
