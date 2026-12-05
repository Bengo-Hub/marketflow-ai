package media

import (
	"context"
	"math"
	"slices"
	"strings"

	"go.uber.org/zap"
)

// Audio modes (owner, 2026-12-05): an ad is either music only, the new default, or music and voice.
//
// Music only: no voice-over is made or charged. The captions carry the message, the music is the
// bed at full level (AudioConfig.MusicOnlyGain) and the master is still brought to -14 LUFS. A
// presenter still speaks in its own scenes, and the music ducks under those lines. A plan whose
// audio level makes no music of its own still gets a bed: a platform library track, made once for
// the delivery's feel and free for every later ad (library.go).
//
// Music and voice: the narrator reads the script; the music ducks under each line and lifts a
// little between lines (AudioConfig.MusicLiftGain), the way professional ads breathe.
//
// An empty mode is music and voice, so a request from an older marketflow-api, and a version
// written before modes existed, sounds as it always did.
const (
	AudioModeMusic      = "music"
	AudioModeMusicVoice = "music_voice"
)

// AudioModeOf is a request's mode; anything but music only is music and voice.
func AudioModeOf(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case AudioModeMusic, "music_only":
		return AudioModeMusic
	}
	return AudioModeMusicVoice
}

// musicOnly reports whether the ad has no narrator.
func musicOnly(req AdRequest) bool { return AudioModeOf(req.AudioMode) == AudioModeMusic }

// WithAudioMode shapes the scenes for the request's mode. In a music-only ad every scene but a
// presenter's loses its voice-over and speaker, so nothing is voiced or charged for it, and a
// silent scene the script gave no length gets one from its caption. Music and voice is unchanged.
// Calling it twice gives the same request.
func WithAudioMode(req AdRequest) AdRequest {
	if !musicOnly(req) {
		return req
	}
	scenes := slices.Clone(req.Scenes)
	for i := range scenes {
		s := &scenes[i]
		if s.Shot == ShotPresenter && isPresenterKind(req.Kind) {
			continue
		}
		s.Voiceover, s.Speaker = "", ""
		if s.DurationS <= 0 {
			s.DurationS = captionSeconds(s.Caption)
		}
	}
	req.Scenes = scenes
	return req
}

// captionSeconds is how long a silent scene holds its caption: time to read it, 2 to 5 seconds
// (the reference ads cut every two to three seconds).
func captionSeconds(caption string) float64 {
	words := len(strings.Fields(caption))
	return min(max(1.2+0.4*float64(words), 2), 5)
}

// MusicMix is the music's place in the mix. With a voice in the ad (a narrator, or a presenter in
// a music-only ad) the bed lifts to MusicLiftGain between lines and ducks under them (liftDuck);
// with no voice at all it plays at MusicOnlyGain, the full bed.
func (c AudioConfig) MusicMix(voiced bool) Ducking {
	d := c.Ducking()
	if !voiced {
		if c.MusicOnlyGain > 0 {
			d.MusicGain = c.MusicOnlyGain
		}
		return d
	}
	return liftDuck(d, c.MusicLiftGain)
}

// minDuckThreshold is ffmpeg's lowest sidechaincompress threshold.
const minDuckThreshold = 0.000976563

// liftDuck raises the bed between spoken lines to lift while it stays where it was under the
// speech: the compressor's threshold drops by the lift over (1 - 1/ratio), so the extra gain
// reduction under a line equals the lift exactly. A lift at or below the bed changes nothing.
func liftDuck(d Ducking, lift float64) Ducking {
	if !(lift > d.MusicGain) || d.MusicGain <= 0 || d.Ratio <= 1 || d.Threshold <= 0 {
		return d
	}
	d.Threshold = max(d.Threshold*math.Pow(d.MusicGain/lift, 1/(1-1/d.Ratio)), minDuckThreshold)
	d.MusicGain = lift
	return d
}

// libraryMusicArc is the shape of a library bed: it fits ads of any length, so it has no peak.
const libraryMusicArc = "steady energy throughout, no big ending"

// libraryMusicPrompt is the platform library bed for a delivery: the delivery's feel and the
// configured style, nothing about one business, so every tenant shares the one track.
func libraryMusicPrompt(delivery, style string) string {
	return musicPrompt("", delivery, style, libraryMusicArc)
}

// adMusic is the music the ad is given: the score level's own track built on the script's moods,
// else in a music-only ad without the owner's track the library bed; "" for none. library marks
// the bed, which is made at AudioConfig.LibraryMusicSeconds so one track serves every length.
func (a *Ads) adMusic(req AdRequest) (prompt string, library bool) {
	switch {
	case audioLevelOf(req.Audio) == AudioScore:
		return musicPrompt(req.Mood, req.Delivery, a.audio.MusicStyle, musicArc(req.Scenes)), false
	case musicOnly(req) && strings.TrimSpace(req.MusicURL) == "":
		return libraryMusicPrompt(req.Delivery, a.audio.MusicStyle), true
	}
	return "", false
}

// musicSeconds is the length the ad's music is made at: the ad's own, or the library length for
// a library bed (the mix ends the track with the ad).
func (a *Ads) musicSeconds(library bool, adSeconds float64) float64 {
	if library {
		return max(adSeconds, a.audio.LibraryMusicSeconds)
	}
	return adSeconds
}

// quoteMusic prices the ad's music: nothing for a library bed already in the library or for the
// earlier version's track (cachedMusic), else the first route's price.
func (a *Ads) quoteMusic(ctx context.Context, req AdRequest, prompt string, library bool, adSeconds float64) (float64, string) {
	secs := a.musicSeconds(library, adSeconds)
	if c := a.cachedMusic(ctx, req, prompt, secs); c != nil {
		return 0, c.Route
	}
	if library && a.sounds.InLibrary(ctx, CapMusic, prompt, secs) {
		return 0, RouteLibrary
	}
	return a.sounds.Quote(ctx, CapMusic, tierOf(req), secs)
}

// pickLogo is the first of the candidate logos that fetch reads, in order, each link tried once;
// "" when none can be had (the ad is then made without a logo, never failed).
func pickLogo(candidates []string, fetch func(string) bool) string {
	seen := map[string]bool{}
	for _, u := range candidates {
		u = strings.TrimSpace(u)
		if !httpLink(u) || seen[u] {
			continue
		}
		seen[u] = true
		if fetch(u) {
			return u
		}
	}
	return ""
}

// resolveLogo is the logo the ad carries: the brand's own, else a fallback the API sent (the
// account logo, the brief's), whichever is the first that can be read.
func (a *Ads) resolveLogo(ctx context.Context, req AdRequest) string {
	cands := append([]string{req.LogoURL}, req.LogoFallbacks...)
	if a.asm == nil || a.asm.posts == nil {
		return strings.TrimSpace(req.LogoURL)
	}
	return pickLogo(cands, func(u string) bool {
		_, err := a.asm.posts.download(ctx, u)
		if err != nil {
			a.logger.Info("logo not readable; trying the next", zap.String("url", stableSource(u)), zap.Error(err))
		}
		return err == nil
	})
}

// InLibrary reports whether the platform library already holds this sound at the length make
// would ask for, so a quote can price it at nothing. A library that cannot say counts as missing.
func (s *Sounds) InLibrary(ctx context.Context, cap Capability, prompt string, seconds float64) bool {
	if s == nil || s.library == nil {
		return false
	}
	c, ok := s.library.(libraryChecker)
	if !ok {
		return false
	}
	kind := libraryKind(cap)
	secs := soundSeconds(cap, librarySeconds(kind, soundSeconds(cap, seconds)))
	return c.LibraryHas(ctx, kind, libraryHash(kind, strings.TrimSpace(prompt), secs))
}
