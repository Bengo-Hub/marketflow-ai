package media

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func routeKeys(rs []Route) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Key
	}
	return out
}

// Seed Audio is the last voice route on every tier: ElevenLabs direct first, then fal's ElevenLabs
// routes, then Seed Audio. Its sound cue route follows fal's ElevenLabs effects.
func TestSeedAudioOrderAfterElevenLabs(t *testing.T) {
	r := NewRouter(VoiceRoutes)
	for tier, want := range map[string][]string{
		TierStandard: {"elevenlabs/eleven-v4-turbo", falVoiceTurboRoute, seedVoiceRoute},
		TierPremium:  {"elevenlabs/eleven-v4-turbo", "elevenlabs/eleven-v4", falVoiceRoute, falVoiceTurboRoute, seedVoiceRoute},
	} {
		got := routeKeys(r.Order(CapVoice, tier, nil))
		if !strings.HasPrefix(got[0], "elevenlabs/") || got[len(got)-1] != seedVoiceRoute || len(got) != len(want) {
			t.Errorf("%s: %v, want ElevenLabs first and Seed Audio last (%v)", tier, got, want)
		}
	}
	// Even after fal's ElevenLabs routes keep failing (short of their breaker), Seed Audio stays behind them.
	r.Failed(falVoiceTurboRoute, errors.New("boom"), false)
	r.Failed(falVoiceTurboRoute, errors.New("boom"), false)
	if got := routeKeys(r.Order(CapVoice, TierStandard, nil)); got[len(got)-1] != seedVoiceRoute {
		t.Errorf("unreliable fal ElevenLabs: %v", got)
	}
	// With the fal ElevenLabs breaker open, Seed Audio runs before it.
	r.Failed(falVoiceTurboRoute, errors.New("boom"), false)
	if got := routeKeys(r.Order(CapVoice, TierStandard, nil)); got[len(got)-1] != falVoiceTurboRoute {
		t.Errorf("open breaker goes last: %v", got)
	}

	s := routeKeys(NewRouter(SoundRoutes).OrderFor(CapSFX, TierStandard, 5, nil))
	if len(s) != 2 || s[0] != "fal/elevenlabs-sfx-v3" || s[1] != seedSFXRoute {
		t.Errorf("sound cues: %v", s)
	}
	if m := routeKeys(NewRouter(SoundRoutes).OrderFor(CapMusic, TierStandard, 30, nil)); strings.Contains(strings.Join(m, ","), "seed") {
		t.Errorf("music stays on ElevenLabs: %v", m)
	}
}

// When ElevenLabs direct is not usable and fal's ElevenLabs routes fail, Seed Audio reads the
// script from a prompt that names the language and the accent, without direction tags.
func TestSeedAudioVoiceFallback(t *testing.T) {
	f := newFakeProviders(t)
	newFakeEleven(t, "free")
	f.failFalPath = "elevenlabs/tts"
	v := NewVoices(keysFor("elevenlabs", "fal"), &memAudio{}, nil)
	res, err := v.Make(context.Background(), VoiceRequest{TenantID: uuid.New(), VersionID: "v1", Text: "[excited] Lipa kwa M-Pesa leo", Language: "sw", Voice: "Brian"})
	if err != nil {
		t.Fatal(err)
	}
	in := f.inputs[defaultSeedAudio]
	p, _ := in["prompt"].(string)
	if res.Route != seedVoiceRoute || res.Attempts != 2 || res.Timings != "estimated" || res.Voice != "Seed Audio male" || res.SubstitutedFor != "Brian" {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(p, "in Swahili") || !strings.Contains(p, "Kenyan accent") || !strings.Contains(p, `"Lipa kwa M-Pesa leo"`) ||
		strings.Contains(p, "[excited]") || !strings.Contains(p, "male") {
		t.Fatalf("prompt = %q", p)
	}
	if want := 0.17 * float64(res.Characters) / 1000; res.CostUSD != want {
		t.Fatalf("cost %v, want %v", res.CostUSD, want)
	}

	// A British voice keeps its accent in English.
	emily := LibraryVoice{Name: "Emily E.", Accent: "british", Gender: "female"}
	if p := seedVoicePrompt(emily, Delivery{}, VoiceRequest{Language: "en", Text: "Hi"}); !strings.Contains(p, "British accent") ||
		!strings.Contains(p, "in English") || !strings.Contains(p, "female") {
		t.Fatalf("british prompt = %q", p)
	}

	// The tenant's brand_say tells Seed Audio how to say the name, only when the lines name it.
	named := VoiceRequest{Language: "en", Text: "Grow with Codevertex today", Brand: "Codevertex", BrandSay: "Code-ver-tex"}
	if p := seedVoicePrompt(emily, Delivery{}, named); !strings.Contains(p, `saying the name "Codevertex" as "Code-ver-tex"`) ||
		!strings.HasSuffix(p, `"Grow with Codevertex today"`) {
		t.Fatalf("brand prompt = %q", p)
	}
	for _, r := range []VoiceRequest{
		{Language: "en", Text: "Grow today", Brand: "Codevertex", BrandSay: "Code-ver-tex"},
		{Language: "en", Text: "Grow with Codevertex", Brand: "Codevertex"},
		{Language: "en", Text: "Grow with Codevertex", Brand: "Codevertex", BrandSay: " codevertex "},
	} {
		if p := seedVoicePrompt(emily, Delivery{}, r); strings.Contains(p, "saying the name") {
			t.Fatalf("no hint wanted for %+v: %q", r, p)
		}
	}
}

// Seed Audio needs fal's key and fal's balance, like the other fal routes.
func TestSeedAudioEligibility(t *testing.T) {
	newFakeProviders(t)
	newFakeEleven(t, "free")
	v := NewVoices(keysFor("elevenlabs"), &memAudio{}, nil)
	routes := v.router.Order(CapVoice, TierStandard, func(rt Route) bool { return v.eligible(context.Background(), rt) && v.covered(rt, 100) })
	if len(routes) != 0 {
		t.Fatalf("no fal key and a free ElevenLabs plan: %v", routeKeys(routes))
	}
	prev := providerBalances
	providerBalances = NewBalances()
	t.Cleanup(func() { providerBalances = prev })
	// 0.01 USD left covers 100 characters on ElevenLabs turbo (0.004) but not on Seed Audio (0.017).
	providerBalances.Set("fal", BalanceReading{Remaining: 0.01, Unit: "usd", LowMark: 5})
	v = NewVoices(keysFor("fal"), &memAudio{}, nil)
	got := routeKeys(v.router.Order(CapVoice, TierStandard, func(rt Route) bool { return v.eligible(context.Background(), rt) && v.covered(rt, 100) }))
	if strings.Contains(strings.Join(got, ","), seedVoiceRoute) || len(got) != 1 {
		t.Fatalf("low fal balance: %v", got)
	}
}

// The Seed Audio models come from the media/routes settings, in fal's text-to-audio category.
func TestSeedAudioConfigured(t *testing.T) {
	fal := fakeFal{known: true, models: map[string]string{"bytedance/seed-audio-2/text-to-audio": "text-to-audio", "x/image": "text-to-image"}}
	m := RouteModelsFromSettings(map[string]string{RouteKeyVoiceSeed: "bytedance/seed-audio-2/text-to-audio", RouteKeySFXSeed: "x/image"}, fal, nil)
	if m.VoiceSeed != "bytedance/seed-audio-2/text-to-audio" || m.SFXSeed != "" {
		t.Fatalf("models = %+v", m)
	}
	if got := falVoiceEndpoint(context.Background(), seedVoiceRoute); got != defaultSeedAudio {
		t.Fatalf("default endpoint %s", got)
	}
	withRouteModels(t, m, fal)
	if got := falVoiceEndpoint(context.Background(), seedVoiceRoute); got != "bytedance/seed-audio-2/text-to-audio" {
		t.Fatalf("configured endpoint %s", got)
	}
	if got := falVoiceEndpoint(context.Background(), falVoiceTurboRoute); got != defaultFalVoiceStandard {
		t.Fatalf("fal ElevenLabs endpoint unchanged: %s", got)
	}
}

// A cue falls back to Seed Audio when fal's ElevenLabs effects fail; the prompt asks for the length.
func TestSeedAudioSFXFallback(t *testing.T) {
	f := newFakeProviders(t)
	f.failFalPath = "sound-effects"
	s := NewSounds(keysFor("fal"), &memAudio{}, nil, nil)
	res, err := s.Effect(context.Background(), SoundRequest{TenantID: uuid.New(), VersionID: "v1", Name: "cue-1", Prompt: "a till chime", Seconds: 3})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := f.inputs[defaultSeedAudio]["prompt"].(string)
	if res.Route != seedSFXRoute || !strings.Contains(p, "3 seconds long: a till chime") || !strings.Contains(p, "no speech") {
		t.Fatalf("result %+v, prompt %q", res, p)
	}
	if want := 0.0025 * 3; res.CostUSD < want-1e-9 || res.CostUSD > want+1e-9 {
		t.Fatalf("cost %v, want %v", res.CostUSD, want)
	}
}
