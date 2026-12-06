package media

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
)

// The voice key follows the words and the voice settings only; the picture key follows the
// picture only (a presenter's also its voice), and neither follows the prompt-only inputs.
func TestSceneKeysSplitVoiceAndPicture(t *testing.T) {
	req := AdRequest{Kind: AdPresenter, Format: "1080x1920", ActorURL: "https://x/a.jpg", Language: "en", Delivery: DeliveryUGC, Seed: 3}
	s := ScriptScene{ID: "s2", Shot: ShotBRoll, Visual: "a couple at a table", Voiceover: "Set a fund"}
	clip := ScenePlan{Work: WorkClip, source: "https://cdn/x/sb-s2.jpg?X-Amz-Signature=a&X-Amz-Date=1"}
	v, p := voiceKey(req, s, "", "", req.Voice), visualKey(req, s, clip, "")
	// Prompt-only inputs and the mix: neither key moves.
	same := []func(*AdRequest, *ScriptScene, *ScenePlan){
		func(_ *AdRequest, s *ScriptScene, _ *ScenePlan) { s.Extra = "no AI tells" },
		func(_ *AdRequest, s *ScriptScene, _ *ScenePlan) {
			s.SFX, s.Mood, s.Caption = "whoosh", "warm", "new caption"
		},
		func(r *AdRequest, _ *ScriptScene, _ *ScenePlan) {
			r.MusicURL, r.Audio, r.AudioMode = "https://m.mp3", AudioScore, AudioModeMusic
		},
		func(_ *AdRequest, _ *ScriptScene, sp *ScenePlan) {
			sp.source = "https://cdn/x/sb-s2.jpg?X-Amz-Signature=b&X-Amz-Date=2"
		},
		func(_ *AdRequest, s *ScriptScene, _ *ScenePlan) { s.DurationS = 4 }, // music only gives silent scenes a length
	}
	for i, change := range same {
		r, sc, sp := req, s, clip
		change(&r, &sc, &sp)
		if voiceKey(r, sc, "", "", r.Voice) != v || visualKey(r, sc, sp, "") != p {
			t.Errorf("change %d moved a key", i)
		}
	}
	// The voice settings move the voice key only; the picture moves the picture key only.
	r := req
	r.Prefs.Accent = "kenyan"
	if voiceKey(r, s, "", "", r.Voice) == v || visualKey(r, s, clip, "") != p {
		t.Error("an accent change must remake the voice and keep the clip")
	}
	sc := s
	sc.Visual = "a matatu at dusk"
	if voiceKey(req, sc, "", "", req.Voice) != v || visualKey(req, sc, clip, "") == p {
		t.Error("a new visual must remake the clip and keep the voice")
	}
	sc = s
	sc.Voiceover = "Set a honeymoon fund"
	if voiceKey(req, sc, "", "", req.Voice) == v || visualKey(req, sc, clip, "") != p {
		t.Error("new words must remake the voice and keep the clip")
	}
	// A presenter's lip-sync follows its voice.
	pres := ScenePlan{Work: WorkPresenter, source: req.ActorURL}
	if visualKey(req, s, pres, "a") == visualKey(req, s, pres, "b") {
		t.Error("a presenter's picture must follow its voice")
	}
	// A site's image proxy keeps its query: two pictures, two keys.
	a, b := clip, clip
	a.source, b.source = "https://site/_next/image?url=%2Fa.webp&w=1600", "https://site/_next/image?url=%2Fb.webp&w=1600"
	if visualKey(req, s, a, "") == visualKey(req, s, b, "") {
		t.Error("two proxied pictures share a key")
	}
}

// adRun is a presenter ad on fakes that counts the provider calls each version makes.
type adRun struct {
	t     *testing.T
	ads   *Ads
	f     *fakeProviders
	el    *fakeEleven
	files *sceneFiles
}

func newAdRun(t *testing.T) *adRun {
	ff := ffmpegOrSkip(t)
	dir := t.TempDir()
	voice, _ := os.ReadFile(makeMedia(t, ff, dir, "voice.mp3", "-f", "lavfi", "-i", "sine=frequency=330:duration=1.5", "-c:a", "libmp3lame"))
	files := newSceneFiles(t)
	for _, n := range []string{"photo1.jpg", "photo2.jpg", "photo3.jpg"} {
		files.put(n, mustRead(t, makeMedia(t, ff, dir, n, "-f", "lavfi", "-i", "testsrc=size=720x1280:duration=1", "-frames:v", "1")))
	}
	f := newFakeProviders(t)
	f.clip = mustRead(t, makeMedia(t, ff, dir, "clip.mp4", "-f", "lavfi", "-i", "testsrc=size=720x1280:rate=30:duration=4", "-c:v", "libx264", "-pix_fmt", "yuv420p"))
	el := newFakeEleven(t, "creator")
	el.collection, el.audio, el.seconds = ownerCollection(), voice, 1.5
	keys := keysFor("elevenlabs", "higgsfield")
	clips := NewClips(keys, files, NewPosters(keys, &memStore{}, nil), nil)
	ads := NewAds(NewVoices(keys, files, nil), NewAssembler(files, nil, nil)).WithPresenters(NewPresenters(keys, nil)).WithClips(clips, files)
	return &adRun{t: t, ads: ads, f: f, el: el, files: files}
}

// calls is the voice, presenter and clip calls so far.
func (r *adRun) calls() (voices, presenters, clips int) {
	for k, n := range r.f.calls {
		switch {
		case k == "minimax/hailuo-2.3/standard/image-to-video":
			clips += n
		case k == "bytedance/seedance-2.5/reference-to-video":
			presenters += n
		}
	}
	return r.el.calls, presenters, clips
}

// make renders req and returns the cache the next version is given, with the provider calls it
// made and its cost.
func (r *adRun) make(req AdRequest) (map[string]SceneCache, [3]int, float64) {
	r.t.Helper()
	v0, p0, c0 := r.calls()
	res, err := r.ads.Make(context.Background(), req)
	if err != nil {
		r.t.Fatalf("%s: %v", req.VersionID, err)
	}
	v1, p1, c1 := r.calls()
	cache := map[string]SceneCache{}
	for _, c := range res.Scenes {
		cache[c.Hash] = c
	}
	return cache, [3]int{v1 - v0, p1 - p0, c1 - c0}, res.CostUSD
}

func sixScenes(files *sceneFiles) AdRequest {
	u := files.srv.URL
	return AdRequest{TenantID: uuid.New(), VersionID: "v1", Format: "1080x1920", Kind: AdPresenter, ActorURL: u + "/photo1.jpg",
		Photos: []string{u + "/photo1.jpg", u + "/photo2.jpg", u + "/photo3.jpg"}, Language: "en", Seed: 7,
		Scenes: []ScriptScene{
			{ID: "s1", Shot: ShotPresenter, Voiceover: "Planning a wedding?"},
			{ID: "s2", Shot: ShotProduct, Asset: 1, Visual: "a couple at a table", Voiceover: "Set a fund."},
			{ID: "s3", Shot: ShotProduct, Asset: 2, Visual: "a guest at home", Voiceover: "Guests see the total."},
			{ID: "s4", Shot: ShotProduct, Asset: 3, Visual: "a phone in a hand", Voiceover: "Give by M-Pesa."},
			{ID: "s5", Shot: ShotProduct, Asset: 2, Visual: "a safe on a desk", Voiceover: "Money stays safe."},
			{ID: "s6", Shot: ShotEndCard, Asset: 1, Voiceover: "Start today."},
		},
		EndCard: Overlay{Headline: "Hadia", CTA: "Start today"}}
}

// A revision remakes only what changed: one scene's visual is one clip; a presenter's words are
// one voice and one lip-sync; an accent change is every voice and the lip-sync, never a clip; a
// switch to music only remakes no clip.
func TestRevisionRemakesOnlyWhatChanged(t *testing.T) {
	r := newAdRun(t)
	req := sixScenes(r.files)
	cache, n, _ := r.make(req)
	if n != [3]int{6, 1, 4} {
		t.Fatalf("first version calls (voices, presenters, clips) = %v", n)
	}

	// Change one scene: only s4's visual.
	rev := req
	rev.VersionID, rev.Cache = "v2", cache
	rev.Scenes = append([]ScriptScene(nil), req.Scenes...)
	rev.Scenes[3].Visual = "friends at a party, a phone in a hand"
	plan, err := r.ads.Plan(context.Background(), rev)
	if err != nil || plan.Cached != 5 || plan.VoiceChars != 0 {
		t.Fatalf("one changed visual: %d cached, %d chars to voice %v", plan.Cached, plan.VoiceChars, err)
	}
	for i, sp := range plan.Scenes {
		if i != 3 && sp.CostUSD != 0 {
			t.Errorf("scene %s is priced again: %.2f", sp.SceneID, sp.CostUSD)
		}
	}
	cache2, n, _ := r.make(rev)
	if n != [3]int{0, 0, 1} {
		t.Fatalf("one changed visual made %v (voices, presenters, clips), want one clip", n)
	}

	// New words on the presenter: its voice and lip-sync only.
	rev2 := rev
	rev2.VersionID, rev2.Cache = "v3", cache2
	rev2.Scenes = append([]ScriptScene(nil), rev.Scenes...)
	rev2.Scenes[0].Voiceover = "Planning a harusi?"
	cache3, n, _ := r.make(rev2)
	if n != [3]int{1, 1, 0} {
		t.Fatalf("a presenter wording change made %v, want one voice and one lip-sync", n)
	}

	// A new accent: every voice and the lip-sync, no clip.
	rev3 := rev2
	rev3.VersionID, rev3.Cache = "v4", cache3
	rev3.Prefs.Accent = "kenyan"
	cache4, n, _ := r.make(rev3)
	if n != [3]int{6, 1, 0} {
		t.Fatalf("an accent change made %v, want six voices, one lip-sync and no clip", n)
	}

	// Music only: the narrator goes, the clips stay.
	rev4 := rev3
	rev4.VersionID, rev4.Cache, rev4.AudioMode = "v5", cache4, AudioModeMusic
	cache5, n, _ := r.make(rev4)
	if n[2] != 0 || n[1] != 0 {
		t.Fatalf("music only remade pictures: %v", n)
	}
	// And back to music and voice from v5: the narrator's voices are made again, never a clip.
	rev5 := rev4
	rev5.VersionID, rev5.Cache, rev5.AudioMode = "v6", cache5, AudioModeMusicVoice
	if _, n, _ = r.make(rev5); n[2] != 0 {
		t.Fatalf("music and voice again remade clips: %v", n)
	}
}

// A cache written before the keys were split still serves a revision whole, also when the
// revision names the voice the earlier render picked.
func TestOldSceneCacheStillMatches(t *testing.T) {
	r := newAdRun(t)
	req := sixScenes(r.files)
	res, err := r.ads.Make(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	old := map[string]SceneCache{}
	for _, c := range res.Scenes {
		c.VoiceHash, c.VisualHash = "", ""
		old[c.Hash] = c
	}
	rev := req
	rev.VersionID, rev.Cache = "v2", old
	plan, err := r.ads.Plan(context.Background(), rev)
	if err != nil || plan.Cached != 6 {
		t.Fatalf("old cache: %d of 6 kept %v", plan.Cached, err)
	}
	rev.Voice = res.Voice // what ReviseVideoAd used to copy from voice_used
	plan, err = r.ads.Plan(context.Background(), rev)
	if err != nil || plan.Cached != 6 || plan.CostUSD != 0 {
		t.Fatalf("old cache with the used voice named: %d of 6 kept, USD %.2f %v", plan.Cached, plan.CostUSD, err)
	}
	if _, n, _ := r.make(rev); n != [3]int{0, 0, 0} {
		t.Fatalf("old cache revision called providers: %v", n)
	}
}
