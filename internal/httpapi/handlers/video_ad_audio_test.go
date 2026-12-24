package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/media"
	"github.com/bengobox/marketflow-ai/internal/registry"
	"github.com/bengobox/marketflow-ai/internal/team"
)

type fakeContextSource struct {
	tc  team.TenantContext
	err error
}

func (f fakeContextSource) Load(context.Context, uuid.UUID) (team.TenantContext, error) {
	return f.tc, f.err
}

// The soundtrack level follows the plan's features (owner, 2026-11-12), with sound cues for every
// tenant paying by credits (MF_AUDIO_CREDIT_LEVEL, 2026-12-05). A plan that cannot be
// read gets the voice-only level, the cheapest, so nobody is overcharged.
func TestAudioLevelFollowsPlanFeatures(t *testing.T) {
	ads := media.NewAds(nil, nil)
	level := func(src team.ContextSource) string {
		h := &OSHandler{ads: ads, source: src}
		return h.audioLevel(context.Background(), uuid.New())
	}
	cases := []struct {
		features map[string]bool
		want     string
	}{
		{map[string]bool{"ai_video_template": true}, media.AudioSFX},
		{map[string]bool{"ai_video_template": true, "ai_video_presenter": true}, media.AudioSFX},
		{map[string]bool{"ai_video_presenter": true, "ai_video_cinematic": true}, media.AudioTrack},
		{map[string]bool{"ai_video_presenter": true, "ai_video_cinematic": true, "ai_video_presenter_premium": true}, media.AudioScore},
	}
	for _, c := range cases {
		if got := level(fakeContextSource{tc: team.TenantContext{Features: c.features}}); got != c.want {
			t.Errorf("features %v: level %q, want %q", c.features, got, c.want)
		}
	}
	// The platform owner's tenant gets the top level whatever its features; a demo tenant is
	// never marked exempt by marketflow-api, so it gets only what its plan's features give.
	if got := level(fakeContextSource{tc: team.TenantContext{Exempt: true}}); got != media.AudioScore {
		t.Errorf("platform owner: level %q, want score", got)
	}
	if got := level(fakeContextSource{tc: team.TenantContext{Features: map[string]bool{"ai_static_ads": true}}}); got != media.AudioSFX {
		t.Errorf("free plan (as the demo tenant): level %q, want sfx (cues are charged in credits)", got)
	}
	if got := level(fakeContextSource{err: errors.New("marketflow-api down")}); got != media.AudioVoice {
		t.Errorf("unreadable plan: level %q, want voice", got)
	}
	if got := (&OSHandler{ads: ads}).audioLevel(context.Background(), uuid.New()); got != media.AudioVoice {
		t.Errorf("no source: level %q, want voice", got)
	}
}

// Cues and music are charged for what was made: nothing made costs nothing, part made costs
// its share (rounded up), and never more than quoted.
func TestMadeExtraCredits(t *testing.T) {
	cases := []struct {
		quoted          int
		quotedUSD, made float64
		want            int
	}{
		{4, 0.40, 0.40, 4},
		{4, 0.40, 0.10, 1},
		{4, 0.40, 0.11, 2},
		{4, 0.40, 0, 0},
		{4, 0.40, 0.90, 4},
		{0, 0.40, 0.40, 0},
		{4, 0, 0.40, 0},
	}
	for _, c := range cases {
		if got := madeExtraCredits(c.quoted, c.quotedUSD, c.made); got != c.want {
			t.Errorf("madeExtraCredits(%d, %.2f, %.2f) = %d, want %d", c.quoted, c.quotedUSD, c.made, got, c.want)
		}
	}
}

// Review fix (2026-11-12): paid cues and music are made only when the balance covers the
// whole quote; otherwise the ad drops to the nearest level without paid parts.
func TestAffordableAudioLowersTheLevel(t *testing.T) {
	reg := registry.Defaults()
	plan := media.AdPlan{Kind: media.AdTemplate, Audio: media.AudioScore, VoiceChars: 300, MusicUSD: 0.30}
	full, err := adCredits(reg, plan)
	if err != nil {
		t.Fatal(err)
	}
	h := &OSHandler{credits: &balanceCredits{n: int64(full)}}
	if level, lowered := h.affordableAudio(context.Background(), uuid.New(), reg, plan); lowered || level != media.AudioScore {
		t.Fatalf("a balance covering the quote keeps the level: %s %v", level, lowered)
	}
	h = &OSHandler{credits: &balanceCredits{n: int64(full - 1)}}
	if level, lowered := h.affordableAudio(context.Background(), uuid.New(), reg, plan); !lowered || level != media.AudioTrack {
		t.Fatalf("a short balance drops score to track: %s %v", level, lowered)
	}
}

// Foley rides with the other sound extras (2026-12-24): its cost is in the price, the quote
// names its part for the Sound panel, and a balance short of it lowers the level like cues do.
func TestFoleyCreditsRideWithTheExtras(t *testing.T) {
	reg := registry.Defaults()
	base := media.AdPlan{Kind: media.AdTemplate, Audio: media.AudioSFX, VoiceChars: 300}
	withFoley := base
	withFoley.FoleyUSD = 0.075
	b, _ := adCredits(reg, base)
	f, _ := adCredits(reg, withFoley)
	if f-b != reg.CostCredits(0.075) || foleyCredits(reg, withFoley) != f-b || foleyCredits(reg, base) != 0 {
		t.Fatalf("foley added %d credits, quote names %d", f-b, foleyCredits(reg, withFoley))
	}
	presenter := media.AdPlan{Kind: media.AdPresenter, Audio: media.AudioSFX, VoiceChars: 300, CostUSD: 1.2, FoleyUSD: 0.075}
	if foleyCredits(reg, presenter) <= 0 {
		t.Fatalf("presenter foley credits = %d", foleyCredits(reg, presenter))
	}
	h := &OSHandler{credits: &balanceCredits{n: int64(f - 1)}}
	if level, lowered := h.affordableAudio(context.Background(), uuid.New(), reg, withFoley); !lowered || level != media.AudioVoice {
		t.Fatalf("a balance short of the foley keeps %s (%v)", level, lowered)
	}
	if got := madeExtraCredits(f-b, withFoley.AudioExtrasUSD(), 0.036); got <= 0 || got > f-b {
		t.Fatalf("cheaper foley charged %d of %d", got, f-b)
	}
}

// Review fix: a template ad's cues and music add their cost only, not a second render
// surcharge.
func TestTemplateExtrasAddNoSecondSurcharge(t *testing.T) {
	reg := registry.Defaults()
	reg.Settings.FixedSurcharge = 5
	base := media.AdPlan{Kind: media.AdTemplate, VoiceChars: 300}
	withCue := base
	withCue.SFXUSD = 0.004
	b, _ := adCredits(reg, base)
	c, _ := adCredits(reg, withCue)
	if c-b != reg.CostCredits(0.004) || c-b >= 5 {
		t.Fatalf("one cue added %d credits (cost alone is %d)", c-b, reg.CostCredits(0.004))
	}
}
