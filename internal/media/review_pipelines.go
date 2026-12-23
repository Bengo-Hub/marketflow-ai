package media

import (
	"context"
	"fmt"
	"image"
	"slices"
	"strings"
	"time"

	"go.uber.org/zap"
)

// The self-review in each pipeline (review.go): posters, storyboard stills and finished videos.

// minRetryTime is the time a redraw needs; with less left the review only reports.
const minRetryTime = 25 * time.Second

func timeFor(ctx context.Context, need time.Duration) bool {
	dl, ok := ctx.Deadline()
	return !ok || time.Until(dl) > need
}

// overlayWords are the exact words an overlay draws, for the reviewer.
func overlayWords(o Overlay) string {
	parts := append([]string{o.Headline, o.Subline, o.Price, o.CTA}, o.Points...)
	for _, c := range CleanContacts(o.Contacts) {
		parts = append(parts, c.Value)
	}
	parts = append(parts, pageOf(o.Contacts))
	return strings.Join(nonEmpty(parts), " | ")
}

func nonEmpty(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// allHigh lists every high issue of a verdict.
func allHigh(v ReviewVerdict) []ReviewIssue {
	var out []ReviewIssue
	for _, list := range highIssues(v) {
		out = append(out, list...)
	}
	return out
}

// redoable drops the issues a redraw cannot fix (a wrong name in the given words).
func redoable(issues []ReviewIssue) []ReviewIssue {
	var out []ReviewIssue
	for _, is := range issues {
		if is.Kind != IssueWrongName {
			out = append(out, is)
		}
	}
	return out
}

// relayout changes an overlay for a layout retry: the logo to the other corner when the logo was
// the problem, a stronger band when the words were hard to read.
func relayout(o *Overlay, scene image.Image, format string, issues []ReviewIssue) {
	for _, is := range issues {
		switch is.Kind {
		case IssueLogo:
			if o.LogoCorner == "" {
				o.LogoCorner = AutoLogoCorner(scene, format, *o)
			}
			o.LogoCorner = otherCorner(o.LogoCorner)
		case IssueLegibility:
			o.Strong = true
		}
	}
}

// reviewPoster reviews a composed poster and redoes what fails: the layout for free, the scene on
// the same route while the retry budget allows. It returns the scene and request to finish with.
func (p *Posters) reviewPoster(ctx context.Context, rt Route, req PosterRequest, scene image.Image, sceneURL string) (image.Image, string, PosterRequest, *ReviewReport, float64) {
	r, s, on := reviewOn(ctx)
	if !on {
		return scene, sceneURL, req, nil, 0
	}
	rep := &ReviewReport{}
	extra := 0.0
	brief := ReviewBrief{Kind: "poster", Brand: req.Brand, Place: req.Place, Words: overlayWords(req.Overlay)}
	for round := 0; ; round++ {
		img, err := ComposePoster(scene, req.Format, req.Overlay)
		if err != nil {
			break
		}
		v, err := r.Review(ctx, brief, []ReviewFrame{{Label: "poster", Image: img, Expect: posterExpect(req)}})
		rep.Rounds++
		if err != nil {
			rep.Skipped = "the reviewer did not answer"
			p.logger.Info("poster review skipped", zap.Error(err))
			break
		}
		rep.Model, rep.CostUSD, rep.Issues, rep.Passed = v.Model, rep.CostUSD+v.CostUSD, v.Issues, v.Pass
		// A wrong name is in the words we were given: a new scene or layout cannot fix it, so it is
		// reported to the owner and not redrawn.
		high := redoable(allHigh(v))
		if v.Pass || round >= s.MaxRetries || len(high) == 0 {
			break
		}
		if layoutOnly(high) {
			relayout(&req.Overlay, scene, req.Format, high)
			rep.Fixed = append(rep.Fixed, "poster: logo and words laid out again")
			continue
		}
		if extra+rt.PriceUSD > s.PosterRetryUSD+1e-9 || !timeFor(ctx, minRetryTime) {
			rep.Skipped = "the retry budget or time is used up"
			break
		}
		actx, cancel := context.WithTimeout(ctx, rt.Timeout)
		u, err := p.scene(actx, rt, req)
		var next image.Image
		if err == nil {
			next, err = p.download(actx, u)
		}
		cancel()
		if err != nil {
			rep.Skipped = "the scene could not be drawn again"
			break
		}
		extra += rt.PriceUSD
		scene, sceneURL = next, u
		relayout(&req.Overlay, scene, req.Format, high)
		rep.Fixed = append(rep.Fixed, "poster: scene drawn again")
	}
	rep.CostUSD += extra
	return scene, sceneURL, req, rep, extra
}

// reviewStills reviews the storyboard's generated stills and the actor, and redraws the failing
// ones while the retry budget allows. Photo frames are the business's own and are not redrawn.
// It reports which scenes the last round looked at and found nothing high against.
func (s *Storyboards) reviewStills(ctx context.Context, req StoryboardRequest, res *StoryboardResult) (passed func(sceneID string) bool) {
	seen, bad := map[string]bool{}, map[string][]ReviewIssue{}
	passed = func(id string) bool { return seen[id] && len(bad[id]) == 0 }
	r, set, on := reviewOn(ctx)
	if !on {
		return passed
	}
	rep := &ReviewReport{}
	res.Review = rep
	spent := 0.0
	brief := ReviewBrief{Kind: "storyboard", Brand: req.Brand, Place: req.Place}
	for round := 0; ; round++ {
		var frames []ReviewFrame
		if res.Actor != nil && res.Actor.URL != "" && res.Actor.Route != "" {
			if img, err := s.posts.download(ctx, res.Actor.URL); err == nil {
				frames = append(frames, ReviewFrame{Label: "actor", Image: img, Expect: actorExpect(res.Actor)})
			}
		}
		for i, st := range res.Stills {
			if st.Source != StillGenerated || st.Reused || st.URL == "" || len(frames) >= set.VideoFrames {
				continue
			}
			if img, err := s.posts.download(ctx, st.URL); err == nil {
				expect := reviewExpect(req.Scenes[sceneIndex(req.Scenes, st.SceneID, i)])
				if p, ok := req.brand.placement(st.SceneID); ok && p.Kind == PlaceScreen {
					// The screenshot goes on after this review (placeArt), so the screen is blank on purpose.
					expect = "a blank device screen, which is expected here. " + expect
				}
				if st.Cue != "" {
					expect = cueExpect(st.Cue) + expect
				}
				frames = append(frames, ReviewFrame{Label: st.SceneID, Image: img, Expect: expect})
			}
		}
		if len(frames) == 0 {
			return passed
		}
		clear(seen)
		v, err := r.Review(ctx, brief, frames)
		rep.Rounds++
		if err != nil {
			rep.Skipped = "the reviewer did not answer"
			s.logger.Info("storyboard review skipped", zap.Error(err))
			break
		}
		rep.Model, rep.CostUSD, rep.Issues, rep.Passed = v.Model, rep.CostUSD+v.CostUSD, v.Issues, v.Pass
		failing := highIssues(v)
		bad = failing
		for _, f := range frames {
			seen[f.Label] = true
		}
		if v.Pass || round >= set.MaxRetries || len(failing) == 0 || !timeFor(ctx, minRetryTime) {
			break
		}
		redrawn := 0
		for i := range res.Stills {
			st := &res.Stills[i]
			if st.Source != StillGenerated || st.Reused || len(failing[st.SceneID]) == 0 || st.Cue != "" {
				continue // a cue that failed is drawn without it after the review (settleCues)
			}
			if spent+st.CostUSD > set.StillRetryUSD+1e-9 {
				rep.Skipped = "the retry budget is used up"
				continue
			}
			url, key, route, cost, err := s.still(ctx, req, fmt.Sprintf("sb-%s-r%d", st.SceneID, round+1), st.Prompt)
			if err != nil {
				continue
			}
			st.URL, st.Key, st.Route = url, key, route
			st.CostUSD += cost
			spent += cost
			res.CostUSD += cost
			redrawn++
			rep.Fixed = append(rep.Fixed, "still "+st.SceneID+" drawn again")
		}
		// An actor drawn from a consented face costs more than the usual retry budget, so it is only
		// drawn again when the budget covers it.
		affordable := res.Actor == nil || res.Actor.FaceID == "" || spent+IdentityRoutes[0].PriceUSD <= set.StillRetryUSD+1e-9
		if res.Actor != nil && len(failing["actor"]) > 0 && res.Actor.Route != "" && affordable {
			setting := presenterSetting(req.Scenes)
			if url, key, route, cost, face, err := s.actorStill(ctx, req, fmt.Sprintf("actor-r%d", round+1), res.Actor.Prompt, setting, res.Actor.FaceID); err == nil && spent+cost <= set.StillRetryUSD+1e-9 {
				res.Actor.URL, res.Actor.Key, res.Actor.Route, res.Actor.FaceID = url, key, route, face
				spent += cost
				res.CostUSD += cost
				redrawn++
				rep.Fixed = append(rep.Fixed, "actor drawn again")
				for i := range res.Stills {
					if res.Stills[i].Source == StillActor {
						res.Stills[i].URL = url
					}
				}
			}
		}
		if redrawn == 0 {
			break
		}
	}
	rep.CostUSD += spent
	return passed
}

// sceneIndex finds a scene by id, else falls back to i.
func sceneIndex(scenes []ScriptScene, id string, i int) int {
	for k, sc := range scenes {
		if sc.ID == id {
			return k
		}
	}
	return min(i, len(scenes)-1)
}

// reviewVideo looks at one frame per scene and at the end card of a finished ad. It returns the
// high issues by frame label ("end_card" or a scene id) and the report; it never fails the ad.
func (a *Ads) reviewVideo(ctx context.Context, req AdRequest, res *MediaResult, outs []sceneOut) (map[string][]ReviewIssue, *ReviewReport, bool) {
	r, set, on := reviewOn(ctx)
	if !on || res == nil || res.URL == "" {
		return nil, nil, false
	}
	rep := &ReviewReport{}
	var frames []ReviewFrame
	t := 0.0
	for i, s := range req.Scenes {
		mid := t + outs[i].seconds/2
		t += outs[i].seconds
		if s.Shot == ShotFootage || len(frames) >= set.VideoFrames-1 {
			continue
		}
		if img, err := a.asm.frameAt(ctx, res.URL, mid); err == nil {
			expect := reviewExpect(s)
			if slices.Contains(req.StaticScenes, s.ID) {
				expect = "voice-over scene with " + screenExpect(firstNonEmpty(sceneDevice(s), "device")) + ": " + sceneVisual(s)
			}
			if text := req.CueWords[s.ID]; text != "" {
				expect = cueExpect(text) + reviewExpect(s)
			}
			frames = append(frames, ReviewFrame{Label: s.ID, Image: img, Expect: expect})
		}
	}
	if img, err := a.asm.frameAt(ctx, res.URL, max(0, t-1)); err == nil {
		frames = append(frames, ReviewFrame{Label: "end_card", Image: img, Expect: "the end card: the logo, the closing words and the contact details"})
	}
	card := req.EndCard
	if size, ok := Formats[req.Format]; ok && !pageFits(size.X, size.Y, card) {
		card = card.withoutPage() // it is not drawn either
	}
	v, err := r.Review(ctx, ReviewBrief{Kind: "video", Brand: req.Brand, Place: req.Place, Words: overlayWords(card)}, frames)
	rep.Rounds = 1
	if err != nil {
		rep.Skipped = "the reviewer did not answer"
		a.logger.Info("video review skipped", zap.Error(err))
		return nil, rep, false
	}
	rep.Model, rep.CostUSD, rep.Issues, rep.Passed = v.Model, v.CostUSD, v.Issues, v.Pass
	return highIssues(v), rep, set.MaxRetries > 0
}

// reviewAndRedo reviews a finished ad and redoes what fails, in place: the end card's layout, and
// clip scenes whose new clip keeps the ad under the per-video ceiling. A clip that cannot be made
// again (over the ceiling, or the new clip failed) is shown as its still when the motion caused
// the problem (asStill). scenes is updated with any new clip or still; cost gains what the new
// clips cost. It returns the report (nil when no review ran).
func (a *Ads) reviewAndRedo(ctx context.Context, req AdRequest, plan AdPlan, outs []sceneOut, scenes []AdScene,
	card *Overlay, cost *float64, extra float64, dir string, res *MediaResult) *ReviewReport {
	issues, rep, retry := a.reviewVideo(ctx, req, res, outs)
	if rep == nil || !retry || len(issues) == 0 {
		return rep
	}
	if end := issues["end_card"]; len(end) > 0 && layoutOnly(end) {
		relayout(card, nil, req.Format, end)
		rep.Fixed = append(rep.Fixed, "end card laid out again")
	}
	ceiling := req.MaxVideoUSD
	if ceiling <= 0 {
		ceiling = Policy(ctx).MaxVideoUSD
	}
	// Redos together stay within a share of the planned cost (review_redo_share), on top of the
	// per-video ceiling; what they cost is still added to the job's cost and so to the charge.
	redoBudget := Policy(ctx).ReviewRedoShare * plan.CostUSD
	redoSpent := 0.0
	for i, s := range req.Scenes {
		list := issues[s.ID]
		if len(list) == 0 || layoutOnly(list) || plan.Scenes[i].Work != WorkClip || outs[i].cache.Reused || outs[i].visualReused || !timeFor(ctx, 3*time.Minute) {
			continue
		}
		price := redoPrice(plan.Scenes[i].CostUSD, outs[i].cache.CostUSD)
		still := plan.Scenes[i].source
		if why := redoRefused(*cost+extra, ceiling, redoSpent, redoBudget, price); why != "" {
			if asStill(&scenes[i], still, list) {
				rep.Fixed = append(rep.Fixed, "scene "+s.ID+" shown as its still, because a new clip would cost too much")
				continue
			}
			rep.Skipped = why
			continue
		}
		if plain := req.PlainStills[s.ID]; plain != "" && plain != plan.Scenes[i].source {
			// The placed logo did not survive the motion: the plain still makes the new clip.
			plan.Scenes[i].source = plain
		}
		before := outs[i].cache
		if err := a.visualScene(ctx, req, plan.Scenes[i], s, dir, &outs[i]); err != nil {
			outs[i].cache = before
			a.logger.Info("clip not made again after the review", zap.String("scene", s.ID), zap.Error(err))
			if asStill(&scenes[i], still, list) {
				rep.Fixed = append(rep.Fixed, "scene "+s.ID+" shown as its still, because its new clip failed")
			}
			continue
		}
		*cost += outs[i].cache.CostUSD - before.CostUSD
		redoSpent += outs[i].cache.CostUSD - before.CostUSD
		scenes[i].VideoURL = outs[i].cache.VideoURL
		rep.Fixed = append(rep.Fixed, "clip "+s.ID+" made again")
	}
	return rep
}

// stillFixes reports whether showing a clip scene as the still it was made from fixes what the
// review found in the clip: writing the motion garbled, an AI tell, or a face that started talking.
// The still passed its own review (reviewStills) or is the business's own photo, so these came
// from the motion. What the picture itself shows (another brand, the wrong place, a scene that
// does not fit) would still be wrong, and so would a wrong name. The logo and legibility ride
// along: the still keeps the same overlays.
func stillFixes(issues []ReviewIssue) bool {
	motion := false
	for _, is := range issues {
		switch is.Kind {
		case IssueTextArtefact, IssueAITell, IssueTalkingFace:
			motion = true
		case IssueLogo, IssueLegibility:
		default:
			return false
		}
	}
	return motion
}

// asStill shows a clip scene as its still, with the push-in every still scene gets (normalize),
// when stillFixes says that fixes it and the still is a link the assembler can fetch. It costs
// nothing: the 16 December POS ad kept a clip with high issues because a new clip was over the
// ceiling. It reports whether it did.
func asStill(scene *AdScene, still string, issues []ReviewIssue) bool {
	if !stillFixes(issues) || (!strings.HasPrefix(still, "https://") && !strings.HasPrefix(still, "http://")) {
		return false
	}
	scene.VideoURL, scene.ImageURL = "", still
	scene.StartAt, scene.RampAt, scene.RampSpeed = 0, 0, 0
	return true
}

// redoPrice is what a clip redo is expected to cost: the planned route's price, or what the clip
// really cost when a dearer fallback made it (749a0f79: planned USD 0.19, made for 0.28).
func redoPrice(planned, made float64) float64 {
	return max(planned, made)
}

// redoRefused says why the review may not make a clip again ("" when it may): the ad would pass
// its per-video ceiling, or the redos together would pass their share of the planned cost.
func redoRefused(adCost, ceiling, redoSpent, redoBudget, price float64) string {
	if ceiling > 0 && adCost+price > ceiling+1e-9 {
		return "a new clip would take the ad over its cost ceiling"
	}
	if redoSpent+price > redoBudget+1e-9 {
		return "the review's budget for new clips is used up"
	}
	return ""
}

// reviewExpect is what the reviewer compares a scene with. A b-roll scene is marked as read by a
// voice-over, so a face talking to the camera in it is reported; a presenter scene and the owner's
// own photos are not.
func reviewExpect(s ScriptScene) string {
	switch s.Shot {
	case ShotBRoll:
		return "voice-over scene: " + sceneVisual(s)
	case ShotPresenter:
		return "presenter talking to the camera: " + sceneVisual(s)
	}
	return sceneVisual(s)
}
