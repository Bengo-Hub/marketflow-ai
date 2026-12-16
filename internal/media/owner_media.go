package media

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Scenes made from the owner's own media (owner, 2026-12-03: "optimise the script to generate
// quality scenes using those clips or images, not use them as is"). With AdRequest.Enhance a
// template ad no longer shows the owner's photo as a still with a slow zoom, or the clip as shot:
//   - product_clip: the owner's photo is animated by the clip routes with the camera move the
//     writer chose (Move), the pack, label and logo kept exactly as photographed;
//   - product_scene: a new picture puts the real product from the owner's photo into the setting
//     its visual line describes (the storyboard draws it on an edit route with the photo as the
//     reference), then it is animated like any b-roll scene;
//   - b_roll: the storyboard still is animated, so cutaways move as well;
//   - owner_footage: the clip's best moment is taken (motion without a hard cut, the shaky first
//     moments skipped), it is cropped to fill the frame, and a clip with footage to
//     spare speeds up towards the cut;
//   - the voice-over, captions and end card are as before (the owner likes the voice).
// The paid scenes are priced in the plan like a presenter ad's clips. Without Enhance (the owner's
// choice, or a balance that does not cover it) the ad is made as before.

// ShotProductScene is the real product, from one of the owner's photos, placed in a new setting.
const ShotProductScene = "product_scene"

// defaultMoves are the camera moves given in turn to owner photo scenes without one.
var defaultMoves = []string{
	"slow push-in towards the product with gentle parallax",
	"slow orbit half way around the product",
	"low angle slow tilt up revealing the product",
	"slow dolly past the product from left to right",
}

// moveFor is the scene's camera move, or a default one chosen by the scene's place in the ad.
func moveFor(s ScriptScene, i int) string {
	if m := strings.TrimSpace(s.Move); m != "" {
		return trimWords(m, 80)
	}
	return defaultMoves[i%len(defaultMoves)]
}

func trimWords(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ownerPhotoScene reports whether a planned scene starts from the owner's own photo of the product.
func ownerPhotoScene(sp ScenePlan) bool {
	return sp.Frame == FramePhoto && sp.Origin == OriginOffering
}

// ownerMotionText is the motion line for a clip made from the owner's photo or a product_scene
// still: what is seen, the camera move, and the rule that the product stays as photographed.
func ownerMotionText(s ScriptScene, i int) string {
	what := sceneText(s)
	if what == "" {
		what = "the product"
	}
	return what + ". Camera: " + moveFor(s, i) + ", smooth and cinematic, soft natural light. " +
		"The product, its pack, label, logo and every letter on it stay exactly as in the first frame: never redrawn, renamed, recoloured or reshaped"
}

// productScenePrompt is the still prompt for a product_scene: the product in the reference photo,
// unchanged, placed in the scene's setting.
func productScenePrompt(format, delivery, visual string, palette [][3]int, who Who) string {
	base := "Place the exact product shown in the reference photo, unchanged (same pack, shape, colours, label and logo, every letter as in the photo), into this scene: " + visual
	return StillPrompt(format, delivery, withStillCues(base, palette, who))
}

// enhanceScene turns a planned template scene into a paid clip when the ad makes scenes from the
// owner's media. Presenter ads already animate their product and b-roll scenes.
func enhanceScene(req AdRequest, s ScriptScene, sp *ScenePlan, static bool) {
	if !req.Enhance || isPresenterKind(req.Kind) || static || sp.source == "" || slices.Contains(req.PlainScenes, s.ID) {
		return
	}
	switch s.Shot {
	case ShotProduct:
		if ownerPhotoScene(*sp) {
			sp.Work, sp.AvoidText = WorkClip, true // a label is writing: routes with a negative prompt first
		}
	case ShotProductScene:
		sp.Work, sp.AvoidText = WorkClip, true
	case ShotBRoll:
		sp.Work, sp.AvoidText = WorkClip, showsWriting(s.Visual)
	}
}

// ownerClipPrompt is the clip prompt of a scene, the owner-media motion line for owner photo and
// product_scene clips; i is the scene's index.
func ownerClipPrompt(s ScriptScene, sp ScenePlan, i int) (string, bool) {
	if sp.Work != WorkClip || !(ownerPhotoScene(sp) || s.Shot == ShotProductScene) {
		return "", false
	}
	return ownerMotionText(s, i), true
}

// Footage moments.
const (
	// footageSkip is the start of a phone clip left out (the hand settling after the tap).
	footageSkip = 0.4
	// cutScore is a scene-change score that counts as a hard cut inside the clip.
	cutScore = 0.35
	// rampSpeed is how much faster the last part of a clip with footage to spare plays.
	rampSpeed = 1.5
	// rampFrom is where in the scene the speed-up starts (a share of the scene).
	rampFrom = 0.6
)

// FootageCut is where and how an owner's clip is cut into its scene (it is always cropped to
// fill the frame, frame_fill.go).
type FootageCut struct {
	StartAt   float64
	RampAt    float64 // seconds into the scene where the speed-up starts (0: none)
	RampSpeed float64
}

var (
	ptsTimeRe = regexp.MustCompile(`pts_time:([0-9.]+)`)
	sceneRe   = regexp.MustCompile(`lavfi\.scene_score=([0-9.]+)`)
)

// sceneScores samples a clip at 5 frames a second and returns each sample's time and its
// scene-change score (how different it is from the sample before), with the clip's length.
func (a *Assembler) sceneScores(ctx context.Context, path string) (times, scores []float64, err error) {
	cmd := exec.CommandContext(ctx, a.ffmpeg, "-hide_banner", "-nostats", "-i", path, "-an",
		"-vf", "fps=5,scale=160:-2,select='gte(scene,0)',metadata=print", "-f", "null", "-")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return nil, nil, fmt.Errorf("media: read the clip: %w", err)
	}
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if m := ptsTimeRe.FindStringSubmatch(line); m != nil {
			t, _ := strconv.ParseFloat(m[1], 64)
			times = append(times, t)
			scores = append(scores, 0)
		} else if m := sceneRe.FindStringSubmatch(line); m != nil && len(scores) > 0 {
			scores[len(scores)-1], _ = strconv.ParseFloat(m[1], 64)
		}
	}
	return times, scores, nil
}

// bestWindow picks the start of a window of length d in a clip of length total: no hard cut inside
// it and as much motion as possible, after the first footageSkip. Samples are (times, scores).
func bestWindow(times, scores []float64, total, d float64) float64 {
	if total <= d+footageSkip || len(times) == 0 {
		return 0
	}
	best, bestScore := footageSkip, -1.0
	for _, start := range times {
		if start < footageSkip || start+d > total {
			continue
		}
		motion, cut := 0.0, false
		for i, t := range times {
			if t <= start || t > start+d {
				continue
			}
			if scores[i] >= cutScore {
				cut = true
				break
			}
			motion += scores[i]
		}
		if cut {
			continue
		}
		if motion > bestScore+1e-9 {
			best, bestScore = start, motion
		}
	}
	return math.Round(best*100) / 100
}

// planCut is the cut for a clip of length total in a scene of seconds.
func planCut(times, scores []float64, total, seconds float64) FootageCut {
	cut := FootageCut{}
	// With footage to spare, the scene takes 1.5x its length after the ramp starts, so the
	// window it needs is longer than the scene.
	need := seconds
	ramped := seconds*rampFrom + seconds*(1-rampFrom)*rampSpeed
	if total >= ramped+footageSkip && seconds >= 2.5 {
		need = ramped
		cut.RampAt, cut.RampSpeed = math.Round(seconds*rampFrom*100)/100, rampSpeed
	}
	cut.StartAt = bestWindow(times, scores, total, need)
	return cut
}

// FootageCut reads an owner's clip and plans its scene of the given length: the best moment and
// the speed-up. A clip that cannot be read keeps the plain cut (from the start), so the ad is
// still made.
func (a *Assembler) FootageCut(ctx context.Context, url, format string, seconds float64, dir string) FootageCut {
	if a == nil || !a.Ready() || url == "" {
		return FootageCut{}
	}
	if _, ok := Formats[format]; !ok {
		return FootageCut{}
	}
	f, err := os.CreateTemp(dir, "footage-*")
	if err != nil {
		return FootageCut{}
	}
	path := f.Name()
	f.Close()
	defer os.Remove(path)
	if err := downloadTo(ctx, a.fetch, url, path, maxSceneBytes, "clip"); err != nil {
		return FootageCut{}
	}
	total, err := a.probeSeconds(ctx, path)
	if err != nil || total <= 0 {
		return FootageCut{}
	}
	times, scores, err := a.sceneScores(ctx, path)
	if err != nil {
		return FootageCut{}
	}
	return planCut(times, scores, total, seconds)
}

// rampFilter is the filter that plays a scene's clip at 1x up to at, then speed times faster.
// in and out are the filter graph labels.
func rampFilter(in, out string, at, speed float64) string {
	a := strconv.FormatFloat(at, 'f', 3, 64)
	sp := strconv.FormatFloat(speed, 'f', 3, 64)
	return fmt.Sprintf("[%s]split[r1][r2];[r1]trim=0:%s,setpts=PTS-STARTPTS[ra];[r2]trim=start=%s,setpts=(PTS-STARTPTS)/%s[rb];[ra][rb]concat=n=2:v=1:a=0[%s]",
		in, a, a, sp, out)
}

// ClipFrames takes n evenly spaced frames of a short clip as JPEG data URLs, with the clip's
// length and how many hard cuts it has: what a remix reads from an owner's own clip.
func (a *Assembler) ClipFrames(ctx context.Context, url string, n int) (frames []string, seconds float64, cuts int, err error) {
	if a == nil || !a.Ready() {
		return nil, 0, 0, ErrNoFFmpeg
	}
	dir, err := os.MkdirTemp("", "remix-*")
	if err != nil {
		return nil, 0, 0, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "clip")
	if err := downloadTo(ctx, a.fetch, url, path, maxSceneBytes, "clip"); err != nil {
		return nil, 0, 0, err
	}
	if seconds, err = a.probeSeconds(ctx, path); err != nil {
		return nil, 0, 0, err
	}
	if _, scores, err := a.sceneScores(ctx, path); err == nil {
		for _, s := range scores {
			if s >= cutScore {
				cuts++
			}
		}
	}
	n = min(max(n, 1), 8)
	for i := 0; i < n; i++ {
		at := seconds * (float64(i) + 0.5) / float64(n)
		out := filepath.Join(dir, fmt.Sprintf("f%d.jpg", i))
		if err := a.run(ctx, "-ss", strconv.FormatFloat(at, 'f', 2, 64), "-i", path, "-frames:v", "1",
			"-vf", "scale=512:-2", "-q:v", "5", out); err != nil {
			continue
		}
		b, err := os.ReadFile(out)
		if err != nil || len(b) == 0 {
			continue
		}
		frames = append(frames, "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(b))
	}
	if len(frames) == 0 {
		return nil, seconds, cuts, fmt.Errorf("media: no frame could be read from the clip")
	}
	return frames, seconds, cuts, nil
}

// refStill draws a product_scene still on an edit route with the owner's photo as the reference,
// so the product is the real one. With no edit route usable the photo itself is the still (the
// scene then shows the product as photographed, as a product_clip would).
func (s *Storyboards) refStill(ctx context.Context, req StoryboardRequest, name, prompt, ref string) (url, key, route string, cost float64, err error) {
	routes := s.editRoutes(ctx, req.Tier)
	url, key, route, cost, err = s.draw(ctx, req, name, routes, func(ctx context.Context, rt Route) (string, error) {
		return s.generateFrom(ctx, rt, req.Format, prompt, ref)
	})
	if err == nil {
		return url, key, route, cost, nil
	}
	s.logger.Warn("product scene still not drawn; the owner's photo is used", zap.Error(err))
	return s.draw(ctx, req, name, []Route{{Key: "owner/photo", Provider: "owner", Timeout: time.Minute}},
		func(context.Context, Route) (string, error) { return ref, nil })
}

// editRoutes are the routes a product scene's still may be drawn on at this tier: the platform's
// edit_routes the tier allows, with a key, in the platform's order.
func (s *Storyboards) editRoutes(ctx context.Context, tier string) []Route {
	if tier != TierPremium {
		tier = TierStandard
	}
	allowed := slices.DeleteFunc(slices.Clone(Policy(ctx).EditRoutes), func(k string) bool {
		return k != "fal/seedream-v5-lite" && k != "fal/nano-banana-pro" // the edits generateFrom can run
	})
	return s.router.OrderPreferred(CapTextStill, tier, 0, func(rt Route) bool {
		return slices.Contains(allowed, rt.Key) && usable(ctx, s.keys, rt, rt.Cost(0))
	}, allowed)
}

// generateFrom runs one edit route with a reference picture.
func (s *Storyboards) generateFrom(ctx context.Context, rt Route, format, prompt, ref string) (string, error) {
	key := s.keys(ctx, rt.Provider)
	var (
		job   queueJob
		input map[string]any
	)
	switch rt.Key {
	case "fal/seedream-v5-lite":
		job = falJob(key, s.endpoints.SeedreamEdit)
		input = map[string]any{"prompt": prompt, "image_size": seedreamSize(s.endpoints.SeedreamEdit, format), "num_images": 1, "image_urls": []string{ref}}
	case "fal/nano-banana-pro":
		job = falJob(key, s.endpoints.NanoBananaProEdit)
		input = map[string]any{"prompt": prompt, "aspect_ratio": aspectFor(format), "resolution": "2K", "output_format": "jpeg", "num_images": 1, "image_urls": []string{ref}}
	default:
		return "", fmt.Errorf("media: no reference builder for route %s", rt.Key)
	}
	return s.runImage(ctx, rt, job, input)
}

// ClipFrames reads frames of a tenant's own stored clip (its link must be under the tenant's
// storage path) for a remix: n frames as data URLs, the length and the hard cuts.
func (a *Ads) ClipFrames(ctx context.Context, tenantID uuid.UUID, url string, n int) ([]string, float64, int, error) {
	if a == nil || a.asm == nil {
		return nil, 0, 0, ErrNoFFmpeg
	}
	if err := reframeSourceOK(tenantID, url); err != nil {
		return nil, 0, 0, err
	}
	return a.asm.ClipFrames(ctx, url, n)
}

// AskVision asks the vision model of the self-review one question about pictures (data URLs or
// https links). ok is false when no vision model is wired.
func AskVision(ctx context.Context, system, user string, images []string) (reply string, costUSD float64, ok bool, err error) {
	r := activeReviewer()
	if r == nil || r.call == nil {
		return "", 0, false, nil
	}
	reply, _, costUSD, err = r.call(ctx, system, user, images)
	return reply, costUSD, true, err
}

type uploadLimitKey struct{}

// WithUploadLimit lowers the longest uploaded video accepted for this call (a short clip for a
// scene or a remix, marketflow-api creative.clip_uploads); 0 or less keeps the server's limit.
func WithUploadLimit(ctx context.Context, seconds int) context.Context {
	if seconds <= 0 {
		return ctx
	}
	return context.WithValue(ctx, uploadLimitKey{}, seconds)
}

func uploadLimitFrom(ctx context.Context) int {
	n, _ := ctx.Value(uploadLimitKey{}).(int)
	return n
}

// FitShots turns the scenes that need media the ad does not have into generated scenes, before
// the storyboard and the render (owner, 2026-12-05: a Team-made script put a POS System "in a
// scene" with no product photo, and the quote refused the whole ad). A product_scene needs one of
// the offering's own photos and a footage scene needs a clip; without them the scene keeps its
// visual and becomes a b_roll scene drawn from the storyboard still. A nil footage list means the
// caller does not know the clips (the storyboard), so footage scenes are left as they are.
func FitShots(scenes []ScriptScene, photos, footage []string, info []PhotoInfo) []ScriptScene {
	frames := newFrameChooser(photos, footage, info)
	noProduct, noFootage := len(frames.offering()) == 0, footage != nil && len(footage) == 0
	if !noProduct && !noFootage {
		return scenes
	}
	out := slices.Clone(scenes)
	for i := range out {
		if (out[i].Shot == ShotProductScene && noProduct) || (out[i].Shot == ShotFootage && noFootage) {
			out[i].Shot, out[i].Asset = ShotBRoll, 0
		}
	}
	return out
}
