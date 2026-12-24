package media

import (
	"context"
	"sync"

	"go.uber.org/zap"
)

// Transition sounds (owner, 2026-12-05, Phase 2): a soft whoosh under each cut between scenes and
// a short reveal chime as the end card comes in, at the sound-effects audio level and up. Both are
// platform sounds (AudioConfig.TransitionSFX and RevealSFX), made once in the platform library
// (library.go) and free for every later ad. A scene that carries its own cue keeps only that one,
// so two sounds never stack on a cut. A sound that cannot be had is left out; it never fails an ad.

// sharedCues are the transition, reveal and opening sounds of one ad ("" when off or not made).
type sharedCues struct {
	whoosh, reveal, intro string
	costUSD               float64
}

// transitionCues are the cues at each cut: the reveal where the end card starts, the whoosh at
// every other cut. starts are the scenes' start times; own marks scenes with their own cue. The
// first scene has no cut before it.
func transitionCues(scenes []ScriptScene, starts []float64, own []bool, whoosh, reveal string) []SFXCue {
	var out []SFXCue
	for i := 1; i < len(scenes) && i < len(starts); i++ {
		if i < len(own) && own[i] {
			continue
		}
		url := whoosh
		if scenes[i].Shot == ShotEndCard {
			url = reveal
		}
		if url != "" {
			out = append(out, SFXCue{URL: url, At: starts[i]})
		}
	}
	return out
}

// shared makes (or takes from the library) the ad's transition and reveal sounds, side by side.
func (a *Ads) shared(ctx context.Context, req AdRequest, starts []float64, own []bool) sharedCues {
	var out sharedCues
	if a.sounds == nil || req.NoTransitionSounds || !audioAtLeast(req.Audio, AudioSFX) || len(req.Scenes) < 2 {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	get := func(name, prompt string, seconds float64, dst *string) {
		defer wg.Done()
		if prompt == "" {
			return
		}
		r, err := a.sounds.Effect(ctx, SoundRequest{TenantID: req.TenantID, VersionID: req.VersionID, Name: name,
			Prompt: prompt, Seconds: seconds, Tier: tierOf(req)})
		if err != nil {
			a.logger.Info("transition sound left out", zap.String("sound", name), zap.Error(err))
			return
		}
		mu.Lock()
		*dst = r.URL
		out.costUSD += r.CostUSD
		mu.Unlock()
	}
	// Only the sounds this ad places are fetched: a two-scene ad with an end card needs no whoosh.
	needWhoosh, needReveal := false, false
	for _, c := range transitionCues(req.Scenes, starts, own, "w", "r") {
		needWhoosh, needReveal = needWhoosh || c.URL == "w", needReveal || c.URL == "r"
	}
	whoosh, reveal := a.audio.TransitionSFX, a.audio.RevealSFX
	if !needWhoosh {
		whoosh = ""
	}
	if !needReveal {
		reveal = ""
	}
	// The opening sting goes under the brand card, unless the first scene carries its own cue.
	intro := a.audio.IntroSFX
	if req.NoIntro || (len(own) > 0 && own[0]) {
		intro = ""
	}
	wg.Add(3)
	go get("transition-sfx", whoosh, minSFXSeconds, &out.whoosh)
	go get("reveal-sfx", reveal, revealSFXSeconds, &out.reveal)
	go get("intro-sfx", intro, introSFXSeconds, &out.intro)
	wg.Wait()
	return out
}

// The end card chime's and the opening sting's lengths.
const (
	revealSFXSeconds = 1.5
	introSFXSeconds  = 1.5
)

// SoundSamples are the shared transition sounds the Sound panel plays (owner, 2026-12-24): the
// whoosh on cuts, the end card chime and the opening sting, as links to their library files. A
// sound the library does not hold yet is left out: a preview never pays to make one.
type SoundSamples struct {
	Transition string `json:"transition,omitempty"`
	Reveal     string `json:"reveal,omitempty"`
	Intro      string `json:"intro,omitempty"`
}

// SoundSamples finds the platform's shared transition sounds in the library.
func (a *Ads) SoundSamples(ctx context.Context) SoundSamples {
	if a == nil || a.sounds == nil {
		return SoundSamples{}
	}
	return SoundSamples{
		Transition: a.sounds.librarySample(ctx, a.audio.TransitionSFX, minSFXSeconds),
		Reveal:     a.sounds.librarySample(ctx, a.audio.RevealSFX, revealSFXSeconds),
		Intro:      a.sounds.librarySample(ctx, a.audio.IntroSFX, introSFXSeconds),
	}
}

// librarySample is the library link of a shared cue as Effect would find it, or "" when the
// library does not hold it (or cannot give links).
func (s *Sounds) librarySample(ctx context.Context, prompt string, seconds float64) string {
	if s == nil || prompt == "" {
		return ""
	}
	l, ok := s.library.(libraryLinker)
	if !ok {
		return ""
	}
	u, _ := l.LibraryURL(ctx, LibrarySFX, libraryHash(LibrarySFX, prompt, s.lengthFor(CapSFX, seconds)))
	return u
}
