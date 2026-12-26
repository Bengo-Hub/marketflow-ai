package media

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Foley runs on Mirelo SFX 2.1 mono first, then Sonilo, priced per second of the scene.
func TestFoleyRouteOrderAndQuote(t *testing.T) {
	got := routeKeys(NewRouter(SoundRoutes).OrderFor(CapFoley, TierStandard, 5, nil))
	if len(got) != 2 || got[0] != foleyMireloRoute || got[1] != foleySoniloRoute {
		t.Fatalf("foley routes = %v", got)
	}
	s := NewSounds(keysFor("fal"), &memAudio{}, nil, nil)
	if usd, route := s.QuoteFoley(context.Background(), TierStandard, 5); route != foleyMireloRoute || math.Abs(usd-0.075) > 1e-9 {
		t.Fatalf("quote = %v %q", usd, route)
	}
	// No fal key: nothing would be made, so nothing is charged.
	if usd, route := NewSounds(keysFor(), &memAudio{}, nil, nil).QuoteFoley(context.Background(), TierStandard, 5); usd != 0 || route != "" {
		t.Fatalf("no key quote = %v %q", usd, route)
	}
	// Foley is made at the scene's length within one clip.
	if foleySeconds(0.2) != minFoleySeconds || foleySeconds(4) != 4 || foleySeconds(99) != float64(MaxClipSeconds) {
		t.Fatalf("foley seconds: %v %v %v", foleySeconds(0.2), foleySeconds(4), foleySeconds(99))
	}
}

// Mirelo is sent one sample of sound effects only, with speech and music kept out.
func TestFoleyMireloInput(t *testing.T) {
	f := newFakeProviders(t)
	f.extra = map[string]any{"audio": []map[string]any{{"url": f.srv.URL + "/voice.mp3"}}}
	store := &memAudio{}
	s := NewSounds(keysFor("fal"), store, nil, nil)
	res, err := s.Foley(context.Background(), FoleyRequest{TenantID: uuid.New(), VersionID: "v1", Name: "scene-s2-foley",
		VideoURL: "https://cdn.example/clip.mp4", Seconds: 5})
	if err != nil {
		t.Fatal(err)
	}
	in := f.inputs[defaultFoleyMirelo]
	if res.Route != foleyMireloRoute || math.Abs(res.CostUSD-0.075) > 1e-9 || len(store.puts) != 1 || !strings.Contains(res.Key, "scene-s2-foley") {
		t.Fatalf("result = %+v", res)
	}
	if in["video_url"] != "https://cdn.example/clip.mp4" || in["duration"] != 5.0 || in["num_samples"] != 1.0 ||
		in["preserve_speech"] != false || in["upload_audio_format"] != "mp3" || in["negative_prompt"] != foleyNegativePrompt {
		t.Fatalf("mirelo input = %v", in)
	}
	if f.calls[defaultFoleySonilo] != 0 {
		t.Fatalf("sonilo ran after mirelo worked: %v", f.calls)
	}
	if len(f.uploads) != 0 {
		t.Fatal("mirelo reads our clip itself; nothing goes to fal's CDN")
	}
}

// When Mirelo fails, Sonilo makes the foley from a fal-hosted copy of the clip, because our media
// host refuses its fetcher (26 December 2026); when both fail, the scene gets none.
func TestFoleyFallsBackToSonilo(t *testing.T) {
	f := newFakeProviders(t)
	f.failFalPath = "mirelo-ai"
	f.clip = []byte("clip bytes")
	s := NewSounds(keysFor("fal"), &memAudio{}, nil, nil)
	req := FoleyRequest{TenantID: uuid.New(), VersionID: "v1", Name: "scene-s2-foley", VideoURL: f.srv.URL + "/clip.mp4", Seconds: 4}
	res, err := s.Foley(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	in := f.inputs[defaultFoleySonilo]
	if res.Route != foleySoniloRoute || math.Abs(res.CostUSD-0.036) > 1e-9 {
		t.Fatalf("result = %+v", res)
	}
	if in["video_url"] != f.srv.URL+fakeFalCopy || in["audio_format"] != "mp3" || in["keep_speech_vocal"] != false {
		t.Fatalf("sonilo input = %v", in)
	}
	if len(f.uploads) != 1 || string(f.uploads[0]) != "clip bytes" || f.lifecycle != `{"expiration_duration_seconds":3600}` {
		t.Fatalf("fal copy: %d uploads, lifecycle %q", len(f.uploads), f.lifecycle)
	}

	// The copy cannot be made (the clip is gone): Sonilo is not asked, and no signed URL leaks.
	gone := req
	gone.VideoURL = f.srv.URL + "/missing.mp4"
	_, err = NewSounds(keysFor("fal"), &memAudio{}, nil, nil).Foley(context.Background(), gone)
	if !errors.Is(err, ErrNoRoute) || f.calls[defaultFoleySonilo] != 1 || strings.Contains(err.Error(), "sig=") {
		t.Fatalf("missing clip: %v, sonilo calls %d", err, f.calls[defaultFoleySonilo])
	}

	f.failFal = true
	if _, err := NewSounds(keysFor("fal"), &memAudio{}, nil, nil).Foley(context.Background(), req); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("both routes down: %v", err)
	}
	if _, err := s.Foley(context.Background(), FoleyRequest{TenantID: uuid.New(), VersionID: "v1"}); err == nil {
		t.Fatal("foley without a clip must fail")
	}
}

// Foley is for paid ads from the sound cue level up, unless the owner switched it off.
func TestFoleyOnlyFromTheCueLevel(t *testing.T) {
	ads := NewAds(NewVoices(keysFor("fal"), &memAudio{}, nil), nil)
	for level, want := range map[string]bool{AudioVoice: false, AudioSFX: true, AudioTrack: true, AudioScore: true} {
		if got := ads.foleyOn(AdRequest{Audio: level}); got != want {
			t.Errorf("%s: foley %v, want %v", level, got, want)
		}
	}
	if ads.foleyOn(AdRequest{Audio: AudioScore, NoFoley: true}) {
		t.Error("Foley Off still makes foley")
	}
	cfg := DefaultAudioConfig()
	cfg.FoleyGain = 0
	if ads.WithAudio(cfg).foleyOn(AdRequest{Audio: AudioScore}) {
		t.Error("a 0 foley gain still makes foley")
	}
}

// A scene's foley stays in the mix only while the scene shows the clip it was made from.
func TestFoleyCuesFollowTheirClip(t *testing.T) {
	c := SceneCache{FoleyURL: "https://x/foley.mp3", FoleyKey: "k/foley.mp3", VideoKey: "k/clip.mp4", FoleyFor: "k/clip.mp4"}
	if !hasOwnFoley(c) {
		t.Fatal("own foley not seen")
	}
	cues := []SFXCue{{URL: "https://x/whoosh.mp3", At: 0}, foleyCue(c, 1, 3, 5, 0.3, "https://x/clip.mp4")}
	if cues[1].Gain != 0.3 || cues[1].Seconds != 5 || cues[1].At != 3 {
		t.Fatalf("foley cue = %+v", cues[1])
	}
	same := []AdScene{{}, {VideoURL: "https://x/clip.mp4"}}
	if got := foleyCuesFor(cues, same); len(got) != 2 {
		t.Fatalf("same clip: %d cues", len(got))
	}
	remade := []AdScene{{}, {VideoURL: "https://x/new-clip.mp4"}}
	if got := foleyCuesFor(cues, remade); len(got) != 1 || got[0].URL != "https://x/whoosh.mp3" {
		t.Fatalf("remade clip: %+v", got)
	}
	if got := foleyCuesFor(cues, []AdScene{{}}); len(got) != 1 {
		t.Fatalf("scene gone: %+v", got)
	}
	c.FoleyFor = "k/other.mp4"
	if hasOwnFoley(c) {
		t.Fatal("foley from another clip seen as its own")
	}
}

// A reused clip takes its foley with it; foley made from another clip is dropped, and a scene
// that takes only the voice from an entry takes no foley.
func TestFoleyGoesWithTheClip(t *testing.T) {
	files := newSceneFiles(t)
	tenant := uuid.New()
	vk, _ := files.put("marketflow/"+tenant.String()+"/video-drafts/clips/v1-scene.mp4", []byte("clip"))
	fk, fu := files.put("marketflow/"+tenant.String()+"/audio-drafts/voice/v1-scene-foley.mp3", []byte("foley"))
	ak, _ := files.put("marketflow/"+tenant.String()+"/audio-drafts/voice/v1-scene.mp3", []byte("voice"))
	ads := NewAds(nil, nil).WithClips(nil, files)
	req := AdRequest{TenantID: tenant, VersionID: "v2"}
	sp := ScenePlan{SceneID: "s2", Hash: "abcdef0123456789"}
	c := SceneCache{VideoKey: vk, AudioKey: ak, FoleyKey: fk, FoleyURL: fu, FoleyFor: vk, FoleyCostUSD: 0.075}

	got, err := ads.reuse(context.Background(), req, c, sp)
	if err != nil {
		t.Fatal(err)
	}
	if got.FoleyKey == fk || !strings.Contains(got.FoleyKey, "v2-") || got.FoleyFor != got.VideoKey || !hasOwnFoley(got) || !ads.cachedFoley(context.Background(), &got) {
		t.Fatalf("reused clip foley = %+v", got)
	}

	stale := c
	stale.FoleyFor = "marketflow/" + tenant.String() + "/video-drafts/clips/older.mp4"
	if got, _ := ads.reuse(context.Background(), req, stale, sp); got.FoleyKey != "" || got.FoleyCostUSD != 0 {
		t.Fatalf("stale foley kept: %+v", got)
	}

	voiceOnly := c
	voiceOnly.VideoKey, voiceOnly.VideoURL = "", ""
	if got, _ := ads.reuse(context.Background(), req, voiceOnly, sp); got.FoleyKey != "" {
		t.Fatalf("voice only reuse took the foley: %+v", got)
	}
}

// makeFoley runs on clip scenes still without their own foley, and on nothing else.
func TestMakeFoleyOnlyNewClips(t *testing.T) {
	f := newFakeProviders(t)
	f.failFalPath = "mirelo-ai"
	f.clip = []byte("clip bytes")
	ads := NewAds(NewVoices(keysFor("fal"), &memAudio{}, nil), nil)
	req := AdRequest{TenantID: uuid.New(), VersionID: "v1", Audio: AudioSFX}
	plan := AdPlan{Scenes: []ScenePlan{
		{SceneID: "s1", Hash: "1111111111111111", Work: WorkPresenter},
		{SceneID: "s2", Hash: "2222222222222222", Work: WorkClip},
		{SceneID: "s3", Hash: "3333333333333333", Work: WorkClip},
		{SceneID: "s4", Hash: "4444444444444444", Work: WorkStill},
	}}
	outs := []sceneOut{
		{cache: SceneCache{VideoURL: "https://x/talk.mp4"}, seconds: 4},
		{cache: SceneCache{VideoURL: f.srv.URL + "/clip.mp4", VideoKey: "k/clip.mp4"}, seconds: 5},
		{cache: SceneCache{VideoURL: "https://x/old.mp4", VideoKey: "k/old.mp4", FoleyKey: "k/old-foley.mp3", FoleyFor: "k/old.mp4"}, seconds: 5},
		{seconds: 3},
	}
	made := ads.makeFoley(context.Background(), req, plan, outs)
	if made[0] != nil || made[1] == nil || made[2] != nil || made[3] != nil || f.calls[defaultFoleySonilo] != 1 {
		t.Fatalf("made = %v, calls %v", made, f.calls)
	}
	if in := f.inputs[defaultFoleySonilo]; in["video_url"] != f.srv.URL+fakeFalCopy || string(f.uploads[0]) != "clip bytes" {
		t.Fatalf("foley made from %v", in["video_url"])
	}
	req.NoFoley = true
	if made := ads.makeFoley(context.Background(), req, plan, outs); made[1] != nil || f.calls[defaultFoleySonilo] != 1 {
		t.Fatalf("Foley Off still made foley: %v", made)
	}
}

// The quote prices foley for new clip scenes with the other sound extras (charged after the
// render), and not for a reused clip that still has its own foley.
func TestAdPlanQuotesFoley(t *testing.T) {
	newFakeProviders(t)
	newFakeEleven(t, "creator")
	files := newSceneFiles(t)
	keys := keysFor("elevenlabs", "higgsfield", "fal")
	posters := NewPosters(keys, &memStore{}, nil)
	ads := NewAds(NewVoices(keys, files, nil), nil).WithPresenters(NewPresenters(keys, nil)).WithClips(NewClips(keys, files, posters, nil), files)
	tenant := uuid.New()
	req := AdRequest{TenantID: tenant, VersionID: "v1", Format: "1080x1920", Kind: AdPresenter, Audio: AudioSFX,
		ActorURL: "https://x/actor.jpg", Photos: []string{"https://x/p.jpg"},
		Scenes: []ScriptScene{
			{ID: "s1", Shot: ShotPresenter, Voiceover: "Parents, the holiday is here."},
			{ID: "s2", Shot: ShotProduct, Asset: 1, Voiceover: "Kids build their own games.", Visual: "a child coding"},
			{ID: "s3", Shot: ShotEndCard, Voiceover: "WhatsApp us today."},
		}}
	plan, err := ads.Plan(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	clip := plan.Scenes[1]
	if clip.Work != WorkClip || plan.Scenes[0].FoleyUSD != 0 || plan.Scenes[2].FoleyUSD != 0 {
		t.Fatalf("plan scenes = %+v", plan.Scenes)
	}
	want := 0.015 * math.Ceil(foleySeconds(clip.Seconds)) // per second routes bill whole seconds
	if math.Abs(clip.FoleyUSD-want) > 1e-9 || math.Abs(plan.FoleyUSD-want) > 1e-9 {
		t.Fatalf("foley quote = %v (plan %v), want %v", clip.FoleyUSD, plan.FoleyUSD, want)
	}
	if math.Abs(plan.AudioExtrasUSD()-(plan.SFXUSD+plan.MusicUSD+want)) > 1e-9 {
		t.Fatalf("extras = %v", plan.AudioExtrasUSD())
	}
	if base := plan.WithoutAudioExtras(); base.FoleyUSD != 0 || math.Abs(base.CostUSD-(plan.CostUSD-plan.AudioExtrasUSD())) > 1e-9 {
		t.Fatalf("without extras = %+v", base)
	}

	off := req
	off.NoFoley = true
	if p, _ := ads.Plan(context.Background(), off); p.FoleyUSD != 0 || math.Abs(p.CostUSD-(plan.CostUSD-want)) > 1e-9 {
		t.Fatalf("Foley Off plan = %v (cost %v)", p.FoleyUSD, p.CostUSD)
	}

	// A revision that reuses the clip and its foley pays nothing for the foley.
	vk, vu := files.put("marketflow/"+tenant.String()+"/video-drafts/clips/v1-s2.mp4", []byte("clip"))
	fk, fu := files.put("marketflow/"+tenant.String()+"/audio-drafts/voice/v1-s2-foley.mp3", []byte("foley"))
	rev := req
	rev.VersionID = "v2"
	rev.Cache = map[string]SceneCache{"old": {Hash: "old", SceneID: "s2", VisualHash: clip.VisualHash, VideoKey: vk, VideoURL: vu,
		FoleyKey: fk, FoleyURL: fu, FoleyFor: vk}}
	p, err := ads.Plan(context.Background(), rev)
	if err != nil || !p.Scenes[1].VisualCached || p.Scenes[1].FoleyUSD != 0 || p.FoleyUSD != 0 {
		t.Fatalf("reused clip plan = %+v %v", p.Scenes[1], err)
	}
	// The same clip without its foley gets foley made for it.
	rev.Cache["old"] = SceneCache{Hash: "old", SceneID: "s2", VisualHash: clip.VisualHash, VideoKey: vk, VideoURL: vu}
	if p, _ := ads.Plan(context.Background(), rev); !p.Scenes[1].VisualCached || math.Abs(p.FoleyUSD-want) > 1e-9 {
		t.Fatalf("reused clip without foley = %+v", p.Scenes[1])
	}
}
