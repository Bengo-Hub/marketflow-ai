package media

import (
	"context"
	"image"
	"image/color"
	"math"
	"strings"
	"testing"
)

func TestAudioModeOf(t *testing.T) {
	for in, want := range map[string]string{"music": AudioModeMusic, " Music_Only ": AudioModeMusic,
		"music_voice": AudioModeMusicVoice, "": AudioModeMusicVoice, "odd": AudioModeMusicVoice} {
		if got := AudioModeOf(in); got != want {
			t.Fatalf("AudioModeOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// Music only drops every narrator line and speaker, keeps a presenter's words, and gives a silent
// scene without a length one from its caption; music and voice changes nothing.
func TestWithAudioMode(t *testing.T) {
	req := AdRequest{Kind: AdPresenter, AudioMode: AudioModeMusic, Scenes: []ScriptScene{
		{ID: "s1", Shot: ShotPresenter, Voiceover: "Hi, I'm here."},
		{ID: "s2", Shot: ShotBRoll, Voiceover: "Narration.", Speaker: "male", Caption: "Share one link", DurationS: 3},
		{ID: "s3", Shot: ShotEndCard, Voiceover: "Order now.", Caption: "Create a free gift list today"},
	}}
	out := WithAudioMode(req)
	if out.Scenes[0].Voiceover == "" {
		t.Fatal("a presenter still speaks in a music-only ad")
	}
	if out.Scenes[1].Voiceover != "" || out.Scenes[1].Speaker != "" || out.Scenes[1].DurationS != 3 {
		t.Fatalf("narrated scene = %+v", out.Scenes[1])
	}
	if out.Scenes[2].Voiceover != "" || out.Scenes[2].DurationS < 2 || out.Scenes[2].DurationS > 5 {
		t.Fatalf("silent scene without a length = %+v", out.Scenes[2])
	}
	if req.Scenes[1].Voiceover == "" {
		t.Fatal("the caller's scenes must not change")
	}
	again := WithAudioMode(out)
	if again.Scenes[2].DurationS != out.Scenes[2].DurationS {
		t.Fatal("WithAudioMode must be idempotent")
	}
	req.AudioMode = AudioModeMusicVoice
	if WithAudioMode(req).Scenes[1].Voiceover != "Narration." {
		t.Fatal("music and voice keeps the narration")
	}
	// A template ad's presenter-shot scene has no presenter to speak it.
	tpl := AdRequest{AudioMode: AudioModeMusic, Scenes: []ScriptScene{{Shot: ShotPresenter, Voiceover: "x"}}}
	if WithAudioMode(tpl).Scenes[0].Voiceover != "" {
		t.Fatal("no presenter kind: no voice")
	}
}

func TestCaptionSeconds(t *testing.T) {
	if captionSeconds("") != 2 || captionSeconds(strings.Repeat("word ", 30)) != 5 {
		t.Fatal("caption length bounds")
	}
	if s := captionSeconds("Share one link on WhatsApp"); s <= 2 || s >= 5 {
		t.Fatalf("five words = %v", s)
	}
}

// The lift raises the bed between lines by exactly lift/gain and lowers the threshold so the
// level under a line is where it was.
func TestLiftDuckKeepsSpeechLevel(t *testing.T) {
	d := DefaultAudioConfig().Ducking()
	l := liftDuck(d, 0.35)
	if l.MusicGain != 0.35 || l.Threshold >= d.Threshold {
		t.Fatalf("lift = %+v", l)
	}
	// Under a line over both thresholds the music comes out at gain_dB - (1-1/r)(key_dB - thr_dB).
	key := -18.0 // a voice at about -18 dBFS
	out := func(x Ducking) float64 {
		db := func(v float64) float64 { return 20 * math.Log10(v) }
		return db(x.MusicGain) - (1-1/x.Ratio)*(key-db(x.Threshold))
	}
	if math.Abs(out(l)-out(d)) > 1e-9 {
		t.Fatalf("under speech: %v dB lifted vs %v dB before", out(l), out(d))
	}
	if liftDuck(d, 0.2) != d || liftDuck(d, d.MusicGain) != d {
		t.Fatal("a lift at or below the bed changes nothing")
	}
	low := d
	low.Threshold = 0.001
	if liftDuck(low, 1).Threshold < minDuckThreshold {
		t.Fatal("threshold kept within ffmpeg's range")
	}
}

func TestMusicMix(t *testing.T) {
	cfg := DefaultAudioConfig()
	if m := cfg.MusicMix(false); m.MusicGain != cfg.MusicOnlyGain {
		t.Fatalf("music only bed = %v", m.MusicGain)
	}
	if m := cfg.MusicMix(true); m.MusicGain != cfg.MusicLiftGain || m.Threshold >= cfg.Duck.Threshold {
		t.Fatalf("voiced bed = %+v", m)
	}
	// No voice: the bed alone, faded, at the music-only gain.
	d := cfg.MusicMix(false)
	g := strings.Join(mixGraph(mixInputs{music: true, total: 20, mix: AudioMix{Duck: &d}}), ";")
	if !strings.Contains(g, "volume=0.8") || strings.Contains(g, "sidechaincompress") {
		t.Fatalf("music-only graph = %s", g)
	}
	// With a voice: ducked, lifted.
	v := cfg.MusicMix(true)
	g = strings.Join(mixGraph(mixInputs{voice: true, music: true, total: 20, mix: AudioMix{Duck: &v}}), ";")
	if !strings.Contains(g, "volume=0.35") || !strings.Contains(g, "sidechaincompress") {
		t.Fatalf("voiced graph = %s", g)
	}
}

func TestAudioConfigModeEnv(t *testing.T) {
	env := map[string]string{"MF_AUDIO_MUSIC_LIFT_GAIN": "0.4", "MF_AUDIO_MUSIC_ONLY_GAIN": "0.7", "MF_AUDIO_LIBRARY_MUSIC_SECONDS": "45"}
	cfg, err := AudioConfigFromEnv(func(k string) string { return env[k] })
	if err != nil || cfg.MusicLiftGain != 0.4 || cfg.MusicOnlyGain != 0.7 || cfg.LibraryMusicSeconds != 45 {
		t.Fatalf("cfg = %+v %v", cfg, err)
	}
	env = map[string]string{"MF_AUDIO_MUSIC_LIFT_GAIN": "2", "MF_AUDIO_LIBRARY_MUSIC_SECONDS": "1"}
	cfg, err = AudioConfigFromEnv(func(k string) string { return env[k] })
	if err == nil || cfg.MusicLiftGain != DefaultAudioConfig().MusicLiftGain || cfg.LibraryMusicSeconds != MaxAdSeconds {
		t.Fatalf("bad values keep defaults: %+v %v", cfg, err)
	}
}

// A music-only quote has no voice cost; on a plan without music of its own it still gets the
// library bed, priced once; music and voice keeps the voice and no bed below the score level.
func TestMusicOnlyQuote(t *testing.T) {
	newFakeProviders(t)
	newFakeEleven(t, "free")
	ads := NewAds(NewVoices(keysFor("fal"), &memAudio{}, nil), nil)
	req := AdRequest{Format: "1080x1920", Photos: []string{"https://x/p.jpg"}, AudioMode: AudioModeMusic,
		Scenes: []ScriptScene{
			{ID: "s1", Shot: ShotProduct, Voiceover: "Soft skin all week.", Caption: "Soft skin all week", DurationS: 3},
			{ID: "s2", Shot: ShotEndCard, Voiceover: "Order on WhatsApp.", Caption: "Order today"},
		}}
	if err := ads.Validate(req); err != nil {
		t.Fatalf("a music-only script without words is valid: %v", err)
	}
	music, err := ads.Plan(context.Background(), req)
	if err != nil || music.VoiceChars != 0 || music.VoiceUSD != 0 || music.AudioMode != AudioModeMusic {
		t.Fatalf("music-only plan = %+v %v", music, err)
	}
	if music.MusicUSD <= 0 || music.MusicRoute == "" || math.Abs(music.CostUSD-(music.SFXUSD+music.MusicUSD)) > 1e-9 {
		t.Fatalf("voice-level plan still gets the library bed: %+v", music)
	}
	req.AudioMode = AudioModeMusicVoice
	voiced, err := ads.Plan(context.Background(), req)
	if err != nil || voiced.VoiceUSD <= 0 || voiced.MusicUSD != 0 {
		t.Fatalf("music and voice at the voice level = %+v %v", voiced, err)
	}
	// The owner's own track replaces the bed.
	req.AudioMode, req.MusicURL = AudioModeMusic, "https://x/track.mp3"
	own, _ := ads.Plan(context.Background(), req)
	if own.MusicUSD != 0 {
		t.Fatalf("own track: no bed to pay for, got %+v", own)
	}
}

func TestLibraryMusicPrompt(t *testing.T) {
	a := NewAds(nil, nil)
	p, lib := a.adMusic(AdRequest{AudioMode: AudioModeMusic, Mood: "the tenant's own words", Delivery: DeliveryAd})
	if !lib || strings.Contains(p, "tenant") || !strings.Contains(p, DefaultAudioConfig().MusicStyle) {
		t.Fatalf("library prompt = %q %v", p, lib)
	}
	if p2, _ := a.adMusic(AdRequest{AudioMode: AudioModeMusic, Mood: "other", Delivery: DeliveryAd}); p2 != p {
		t.Fatal("every tenant shares the same bed for a delivery")
	}
	if p, _ := a.adMusic(AdRequest{AudioMode: AudioModeMusicVoice}); p != "" {
		t.Fatal("music and voice below the score level has no bed")
	}
	if _, lib := a.adMusic(AdRequest{AudioMode: AudioModeMusic, Audio: AudioScore}); lib {
		t.Fatal("the score level makes the ad's own track")
	}
	if a.musicSeconds(true, 20) != MaxAdSeconds || a.musicSeconds(false, 20) != 20 {
		t.Fatal("music lengths")
	}
}

func TestPickLogo(t *testing.T) {
	tried := []string{}
	ok := map[string]bool{"https://acc/logo.png": true}
	fetch := func(u string) bool { tried = append(tried, u); return ok[u] }
	got := pickLogo([]string{"https://dead/logo.png", "", "ftp://x", "https://dead/logo.png", "https://acc/logo.png", "https://brief/l.png"}, fetch)
	if got != "https://acc/logo.png" || len(tried) != 2 {
		t.Fatalf("pickLogo = %q after %v", got, tried)
	}
	if pickLogo([]string{"https://dead/logo.png"}, fetch) != "" || pickLogo(nil, fetch) != "" {
		t.Fatal("no readable logo: none, never an error")
	}
}

// The opening card shows the logo, even with no brand or theme to write.
func TestComposeIntroDrawsTheLogo(t *testing.T) {
	logo := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			logo.Set(x, y, color.RGBA{200, 20, 20, 255})
		}
	}
	opaque := func(img *image.RGBA) int {
		n := 0
		for i := 3; i < len(img.Pix); i += 4 {
			if img.Pix[i] > 0 {
				n++
			}
		}
		return n
	}
	bare, err := ComposeIntro("1080x1920", IntroCard{Brand: "Hadia", Theme: "One link, zero duplicates"})
	if err != nil {
		t.Fatal(err)
	}
	with, err := ComposeIntro("1080x1920", IntroCard{Brand: "Hadia", Theme: "One link, zero duplicates", Logo: logo})
	if err != nil {
		t.Fatal(err)
	}
	if opaque(with) <= opaque(bare)+1000 {
		t.Fatalf("intro with a logo draws it: %d vs %d", opaque(with), opaque(bare))
	}
	only, err := ComposeIntro("1080x1920", IntroCard{Logo: logo})
	if err != nil || opaque(only) == 0 {
		t.Fatalf("logo-only intro = %v", err)
	}
}
