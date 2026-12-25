package media

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The audio ladder: what an ad's soundtrack holds, by plan. Each level adds to the one below:
//   - voice: the cleaned scene voices only (and the owner's own track, when they supply one);
//   - sfx: a short sound cue at the start of the scenes the writer marked;
//   - track: the owner's supplied backing track at the fixed bed gain, as before;
//   - score: music generated for the ad from its mood and length, ducked under the voice
//     (it dips while someone speaks and rises in the gaps), with a short fade in and out.
//     A supplied track is ducked the same way.
//
// The level comes from the tenant's plan features through AudioConfig.Ladder, never from a
// plan name. Every default lives in DefaultAudioConfig; AudioConfigFromEnv overrides them.

// Audio levels, lowest first.
const (
	AudioVoice = "voice"
	AudioSFX   = "sfx"
	AudioTrack = "track"
	AudioScore = "score"
)

var audioRank = map[string]int{AudioVoice: 0, AudioSFX: 1, AudioTrack: 2, AudioScore: 3}

// audioLevelOf is a request's level; an empty or unknown level is voice, the cheapest.
func audioLevelOf(level string) string {
	if _, ok := audioRank[level]; ok {
		return level
	}
	return AudioVoice
}

// audioAtLeast reports whether level includes min.
func audioAtLeast(level, min string) bool { return audioRank[audioLevelOf(level)] >= audioRank[min] }

// Ducking is how generated (or score-level) music sits under the voice: its base gain, the
// sidechain compressor keyed on the voice, and the fades.
type Ducking struct {
	MusicGain float64 // the bed's gain before ducking
	Threshold float64 // sidechaincompress threshold (linear)
	Ratio     float64
	AttackMS  float64
	ReleaseMS float64
	FadeIn    float64 // seconds
	FadeOut   float64 // seconds
}

// AudioConfig holds every audio setting of the ad pipeline.
type AudioConfig struct {
	// Ladder maps a plan feature to the audio level it grants; the highest wins.
	Ladder map[string]string
	// CreditLevel is the level every paid ad gets whatever the plan's features (MF_AUDIO_CREDIT_LEVEL,
	// default sfx; "voice" turns it off). Sound cues and music are charged in credits after the
	// render for what was made, and a balance that cannot cover them lowers the level first
	// (affordableAudio), so a tenant paying by credits loses nothing. Until 2026-12-05 the level came
	// from plan features only: a credit-paying tenant such as hadia, whose plan has no video
	// feature (the video gate lets credit payers through), always got the voice level, and its ads
	// carried no sound cue, transition or sting at all.
	CreditLevel string
	// VoiceFilter is the ffmpeg clean up chain run on each scene voice before the two pass
	// loudnorm ("" turns it off).
	VoiceFilter string
	// SFXGain is a sound cue's gain under the voice; SFXSeconds the cue length asked for (1 to 3).
	SFXGain    float64
	SFXSeconds float64
	// MusicGain is the generated music's base gain; Duck the rest of its mix.
	MusicGain float64
	Duck      Ducking
	// MusicLiftGain is the bed between spoken lines in an ad with a voice (audio_mode.go): above
	// MusicGain, the music lifts in the gaps while the duck keeps it where it was under the words.
	// MusicOnlyGain is the bed of an ad with no voice at all, the full level before the master.
	MusicLiftGain float64
	MusicOnlyGain float64
	// LibraryMusicSeconds is the length a platform library bed is made at, so one track serves an
	// ad of any length.
	LibraryMusicSeconds float64
	// MusicStyle closes every music prompt; MusicModel is the ElevenLabs Music model id.
	MusicStyle string
	MusicModel string
	// Deliveries override the voice settings per delivery (MF_VOICE_DELIVERY_SETTINGS).
	Deliveries map[string]DeliveryOverride
	// TwoVoiceDeliveries are the deliveries whose scripts may be read by two voices taking
	// turns (owner, 2026-11-14: UGC only); every other delivery is one voice.
	TwoVoiceDeliveries map[string]bool
	// SpeakerVoices are the default voices per speaker gender, best first (ids or name
	// prefixes); a gender without a list ranks the account's voices of that gender.
	SpeakerVoices map[string][]string
	// VoiceMatchLUFS levels every scene voice of an ad read by two or more voices to the same
	// loudness before the mix, so neither voice sits above the other (0 turns it off).
	VoiceMatchLUFS float64
	// TransitionSFX and RevealSFX are the platform sounds under each scene cut and the end card's
	// reveal (transitions.go), made once in the platform library; "" turns one off.
	TransitionSFX string
	RevealSFX     string
	// IntroSFX is the short sting under the opening brand card ("" turns it off).
	IntroSFX string
	// FoleyGain is the gain of a clip scene's foley under the voice and music (foley.go,
	// MF_AUDIO_FOLEY_GAIN): sound made from the clip's own picture, lower than a cue because it
	// runs under the whole scene.
	FoleyGain float64
	// PresenterPadSeconds is the silence kept at each end of a presenter scene's voice when it is
	// cut to its speech before lip-sync (owner, 2026-12-24, presenter_trim.go;
	// MF_AUDIO_PRESENTER_PAD_SECONDS, "off" keeps the voice whole). Presenter routes bill every
	// started second of the audio they are sent, and voice files open with up to 1.3 s of silence.
	PresenterPadSeconds float64
}

// Audio defaults (owner, 2026-11-12).
const (
	defaultVoiceFilter = "highpass=f=80,afftdn=nr=10:nf=-40,deesser=i=0.4,equalizer=f=3500:t=q:w=1.2:g=-2"
	defaultMusicStyle  = "instrumental, no vocals, advert background, builds gently"
	defaultMusicModel  = "music_v2_5"
	// The transition and reveal sounds (owner, 2026-12-05), made once in the platform library.
	defaultTransitionSFX = "soft airy whoosh transition, no music, no voice"
	defaultRevealSFX     = "bright short reveal chime, positive, no voice"
	defaultIntroSFX      = "short warm opening sting, two soft notes, no voice"
	minSFXSeconds        = 1.0
	maxSFXSeconds        = 3.0
	maxSFXChars          = 60
	// defaultVoiceMatchLUFS is a speech level with headroom under the -14 LUFS master.
	defaultVoiceMatchLUFS = -18.0
	minVoiceMatchLUFS     = -30.0
	maxVoiceMatchLUFS     = -10.0
)

// DefaultAudioConfig is the one place the audio defaults live.
func DefaultAudioConfig() AudioConfig {
	return AudioConfig{
		Ladder: map[string]string{
			"ai_video_presenter_premium": AudioScore,
			"ai_video_cinematic":         AudioTrack,
			"ai_video_presenter":         AudioSFX,
		},
		CreditLevel: AudioSFX,
		VoiceFilter: defaultVoiceFilter,
		SFXGain:     0.35,
		SFXSeconds:  2,
		// 2026-11-19 audit: a lower bed and a firmer duck, so the music never sits on the speech.
		MusicGain: 0.25,
		Duck:      Ducking{Threshold: 0.015, Ratio: 12, AttackMS: 20, ReleaseMS: 450, FadeIn: 0.5, FadeOut: 1.5},
		// Audio modes (owner, 2026-12-05): the bed lifts about 3 dB between lines; a music-only bed
		// plays near full level, with headroom for the cues before the -14 LUFS master.
		MusicLiftGain:       0.35,
		MusicOnlyGain:       0.8,
		LibraryMusicSeconds: MaxAdSeconds,
		MusicStyle:          defaultMusicStyle,
		MusicModel:          defaultMusicModel,
		// Two voices for UGC only (owner, 2026-11-14).
		TwoVoiceDeliveries:  map[string]bool{DeliveryUGC: true},
		VoiceMatchLUFS:      defaultVoiceMatchLUFS,
		TransitionSFX:       defaultTransitionSFX,
		RevealSFX:           defaultRevealSFX,
		IntroSFX:            defaultIntroSFX,
		FoleyGain:           defaultFoleyGain,
		PresenterPadSeconds: defaultPresenterPad,
	}
}

// Ducking is the music mix with the configured base gain.
func (c AudioConfig) Ducking() Ducking {
	d := c.Duck
	d.MusicGain = c.MusicGain
	return d
}

// LevelFor is the audio level a plan's features grant: the highest level of any feature that
// is on, voice when none matches.
func (c AudioConfig) LevelFor(features map[string]bool) string {
	level := AudioVoice
	if _, ok := audioRank[c.CreditLevel]; ok {
		level = c.CreditLevel
	}
	for feature, on := range features {
		if l, ok := c.Ladder[feature]; on && ok && audioRank[l] > audioRank[level] {
			level = l
		}
	}
	return level
}

// ParseAudioLadder reads "feature=level,feature=level".
func ParseAudioLadder(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		feature, level, ok := strings.Cut(item, "=")
		feature, level = strings.TrimSpace(feature), strings.TrimSpace(level)
		if _, known := audioRank[level]; !ok || feature == "" || !known {
			return nil, fmt.Errorf("audio ladder entry %q is not feature=voice|sfx|track|score", item)
		}
		out[feature] = level
	}
	if len(out) == 0 {
		return nil, errors.New("audio ladder is empty")
	}
	return out, nil
}

// AudioConfigFromEnv reads the overrides: MF_AUDIO_LADDER, MF_VOICE_FILTER ("off" turns the
// clean up off), MF_AUDIO_SFX_GAIN, MF_AUDIO_SFX_SECONDS, MF_AUDIO_MUSIC_GAIN,
// MF_ELEVENLABS_MUSIC_MODEL and MF_VOICE_DELIVERY_SETTINGS (JSON). A bad value keeps its
// default; the error lists every bad value.
func AudioConfigFromEnv(getenv func(string) string) (AudioConfig, error) {
	cfg := DefaultAudioConfig()
	var errs []error
	get := func(k string) string { return strings.TrimSpace(getenv(k)) }
	if v := get("MF_AUDIO_LADDER"); v != "" {
		if l, err := ParseAudioLadder(v); err != nil {
			errs = append(errs, fmt.Errorf("MF_AUDIO_LADDER: %w", err))
		} else {
			cfg.Ladder = l
		}
	}
	if v := strings.TrimSpace(get("MF_AUDIO_CREDIT_LEVEL")); v != "" {
		if _, ok := audioRank[v]; ok {
			cfg.CreditLevel = v
		} else {
			errs = append(errs, fmt.Errorf("MF_AUDIO_CREDIT_LEVEL must be voice, sfx, track or score"))
		}
	}
	switch v := get("MF_VOICE_FILTER"); {
	case v == "":
	case strings.EqualFold(v, "off"):
		cfg.VoiceFilter = ""
	case strings.ContainsAny(v, ";[]'\""):
		// One plain chain only: labels or a second graph would break the scene filter.
		errs = append(errs, fmt.Errorf("MF_VOICE_FILTER must be one filter chain"))
	default:
		cfg.VoiceFilter = v
	}
	gain := func(key string, dst *float64) {
		if v := get(key); v != "" {
			g, err := strconv.ParseFloat(v, 64)
			if err != nil || !(g > 0 && g <= 1) { // also refuses NaN
				errs = append(errs, fmt.Errorf("%s must be a gain above 0 and at most 1", key))
				return
			}
			*dst = g
		}
	}
	gain("MF_AUDIO_SFX_GAIN", &cfg.SFXGain)
	gain("MF_AUDIO_MUSIC_GAIN", &cfg.MusicGain)
	gain("MF_AUDIO_MUSIC_LIFT_GAIN", &cfg.MusicLiftGain)
	gain("MF_AUDIO_MUSIC_ONLY_GAIN", &cfg.MusicOnlyGain)
	gain("MF_AUDIO_FOLEY_GAIN", &cfg.FoleyGain)
	if v := get("MF_AUDIO_LIBRARY_MUSIC_SECONDS"); v != "" {
		if s, err := strconv.ParseFloat(v, 64); err != nil || math.IsNaN(s) || s < minMusicSeconds || s > 2*MaxAdSeconds {
			errs = append(errs, fmt.Errorf("MF_AUDIO_LIBRARY_MUSIC_SECONDS must be %g to %d seconds", minMusicSeconds, 2*MaxAdSeconds))
		} else {
			cfg.LibraryMusicSeconds = s
		}
	}
	if v := get("MF_AUDIO_SFX_SECONDS"); v != "" {
		if s, err := strconv.ParseFloat(v, 64); err != nil || math.IsNaN(s) {
			errs = append(errs, fmt.Errorf("MF_AUDIO_SFX_SECONDS must be a number"))
		} else {
			cfg.SFXSeconds = min(max(s, minSFXSeconds), maxSFXSeconds)
		}
	}
	for key, dst := range map[string]*string{"MF_AUDIO_TRANSITION_SFX": &cfg.TransitionSFX, "MF_AUDIO_REVEAL_SFX": &cfg.RevealSFX, "MF_AUDIO_INTRO_SFX": &cfg.IntroSFX} {
		switch v := get(key); {
		case v == "":
		case strings.EqualFold(v, "off"):
			*dst = ""
		default:
			if r := []rune(v); len(r) > maxSFXChars {
				v = string(r[:maxSFXChars])
			}
			*dst = v
		}
	}
	switch v := get("MF_AUDIO_PRESENTER_PAD_SECONDS"); {
	case v == "":
	case strings.EqualFold(v, "off"):
		cfg.PresenterPadSeconds = -1
	default:
		if s, err := strconv.ParseFloat(v, 64); err != nil || math.IsNaN(s) || s < 0 || s > maxPresenterPad {
			errs = append(errs, fmt.Errorf("MF_AUDIO_PRESENTER_PAD_SECONDS must be 0 to %g seconds, or off", maxPresenterPad))
		} else {
			cfg.PresenterPadSeconds = s
		}
	}
	if v := get("MF_ELEVENLABS_MUSIC_MODEL"); v != "" {
		cfg.MusicModel = v
	}
	if v := get("MF_VOICE_DELIVERY_SETTINGS"); v != "" {
		if d, err := ParseDeliveryOverrides(v); err != nil {
			errs = append(errs, fmt.Errorf("MF_VOICE_DELIVERY_SETTINGS: %w", err))
		} else {
			cfg.Deliveries = d
		}
	}
	if v := get("MF_AD_TWO_VOICE_DELIVERIES"); v != "" {
		if d, err := parseDeliveryList(v); err != nil {
			errs = append(errs, fmt.Errorf("MF_AD_TWO_VOICE_DELIVERIES: %w", err))
		} else {
			cfg.TwoVoiceDeliveries = d
		}
	}
	for gender, key := range map[string]string{"male": "MF_ELEVENLABS_MALE_VOICES", "female": "MF_ELEVENLABS_FEMALE_VOICES"} {
		if list := splitVoiceList(get(key)); len(list) > 0 {
			if cfg.SpeakerVoices == nil {
				cfg.SpeakerVoices = map[string][]string{}
			}
			cfg.SpeakerVoices[gender] = list
		}
	}
	switch v := get("MF_VOICE_MATCH_LUFS"); {
	case v == "":
	case strings.EqualFold(v, "off"):
		cfg.VoiceMatchLUFS = 0
	default:
		l, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(l) || l < minVoiceMatchLUFS || l > maxVoiceMatchLUFS {
			errs = append(errs, fmt.Errorf("MF_VOICE_MATCH_LUFS must be off or a level from %g to %g", minVoiceMatchLUFS, maxVoiceMatchLUFS))
		} else {
			cfg.VoiceMatchLUFS = l
		}
	}
	return cfg, errors.Join(errs...)
}

// parseDeliveryList reads "ugc,story": known deliveries only; "none" or "off" is an empty set.
func parseDeliveryList(s string) (map[string]bool, error) {
	out := map[string]bool{}
	if v := strings.ToLower(strings.TrimSpace(s)); v == "none" || v == "off" {
		return out, nil
	}
	for _, k := range strings.Split(s, ",") {
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" {
			continue
		}
		if _, ok := Deliveries[k]; !ok {
			return nil, fmt.Errorf("unknown delivery %q", k)
		}
		out[k] = true
	}
	return out, nil
}

// splitVoiceList reads a comma-separated list of voice ids or names.
func splitVoiceList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// SFXCue is one sound cue placed in the ad.
type SFXCue struct {
	URL string  `json:"url"`
	At  float64 `json:"at"` // seconds from the ad's start
	// Gain is this cue's own gain (0 is the mix's SFXGain); Seconds cuts it to its scene (0 plays
	// it whole). A clip scene's foley uses both (foley.go).
	Gain    float64 `json:"gain,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	// scene and video tie a foley cue to the clip it was made from (foleyCuesFor).
	scene int
	video string
}

// placedSFX is one cue in the mix graph: its start, gain (0 is the mix's SFXGain) and length
// (0 is the whole file).
type placedSFX struct {
	at, gain, seconds float64
}

// AudioMix is how the assembler builds the soundtrack. The zero value is the mix as it was
// before the ladder: voice and, when given, the music bed at the fixed gain.
type AudioMix struct {
	VoiceFilter string   // run on each scene voice ("" for none)
	SFX         []SFXCue // cues at their times
	SFXGain     float64
	// Duck, when set, ducks the music under the voice and fades it (the score level). The voice
	// it keys on is every scene voice laid end to end, so with two voices the music dips under
	// whichever one is speaking.
	Duck *Ducking
	// VoiceMatchLUFS, when not 0, levels each scene voice to this loudness before they are
	// joined; the assembler applies it only when the scenes have two or more speakers.
	VoiceMatchLUFS float64
}

// stereo48 makes every input of a ducked mix one format, so the sidechain sees the voice as it
// is mixed.
const stereo48 = "aformat=sample_rates=48000:channel_layouts=stereo"

// voicePieceFilter is one scene voice's filter: resampled, cleaned, then padded or cut to the
// scene's length.
func voicePieceFilter(chain, dur string) string {
	if chain = strings.TrimSpace(chain); chain == "" {
		return "aresample=48000,apad,atrim=0:" + dur
	}
	return "aresample=48000," + chain + ",apad,atrim=0:" + dur
}

// mixInputs are the inputs of the mix, in input order: the voice, the music, then each cue.
type mixInputs struct {
	voice, music bool
	sfx          []placedSFX // each cue's start, gain and length
	mix          AudioMix
	total        float64
}

// mixGraph builds the mix's filter graph, ending in [a]. Without cues or ducking it is the
// graph the assembler always used.
func mixGraph(in mixInputs) []string {
	musicIdx := 0
	if in.voice {
		musicIdx = 1
	}
	fade := func(d Ducking) string {
		return fmt.Sprintf("[%d:a]aresample=48000,%s,apad,atrim=0:%.3f,volume=%g,afade=t=in:st=0:d=%.3f,afade=t=out:st=%.3f:d=%.3f",
			musicIdx, stereo48, in.total, d.MusicGain, d.FadeIn, math.Max(0, in.total-d.FadeOut), d.FadeOut)
	}
	if len(in.sfx) == 0 {
		switch {
		case in.voice && !in.music:
			return []string{"[0:a]aresample=48000,apad[a]"}
		case !in.voice && in.music && in.mix.Duck != nil:
			return []string{fade(*in.mix.Duck) + "[a]"}
		case !in.voice && in.music:
			return []string{fmt.Sprintf("[0:a]aresample=48000,volume=%.2f,apad[a]", musicGain*3)}
		}
	}
	var graph, mixIn []string
	duck := in.voice && in.music && in.mix.Duck != nil
	next := 0
	if in.voice {
		if duck {
			graph = append(graph, "[0:a]aresample=48000,"+stereo48+",apad,asplit=2[vo][key]")
		} else {
			graph = append(graph, "[0:a]aresample=48000,apad[vo]")
		}
		mixIn = append(mixIn, "[vo]")
		next++
	}
	if in.music {
		next++
		switch {
		case duck:
			d := *in.mix.Duck
			graph = append(graph, fade(d)+"[mu]",
				fmt.Sprintf("[mu][key]sidechaincompress=threshold=%g:ratio=%g:attack=%g:release=%g[md]", d.Threshold, d.Ratio, d.AttackMS, d.ReleaseMS))
			mixIn = append(mixIn, "[md]")
		case in.mix.Duck != nil:
			graph = append(graph, fade(*in.mix.Duck)+"[md]")
			mixIn = append(mixIn, "[md]")
		default:
			graph = append(graph, fmt.Sprintf("[%d:a]aresample=48000,volume=%.2f[m]", musicIdx, musicGain))
			mixIn = append(mixIn, "[m]")
		}
	}
	for k, c := range in.sfx {
		gain := in.mix.SFXGain
		if c.gain > 0 {
			gain = c.gain
		}
		trim := ""
		if c.seconds > 0 {
			// Cut to its scene with a short fade, so a scene's foley never runs into the next one.
			fade := math.Min(0.25, c.seconds/4)
			trim = fmt.Sprintf(",atrim=0:%.3f,afade=t=out:st=%.3f:d=%.3f", c.seconds, c.seconds-fade, fade)
		}
		graph = append(graph, fmt.Sprintf("[%d:a]aresample=48000,%s%s,volume=%g,adelay=%d:all=1[s%d]",
			next, stereo48, trim, gain, int(math.Round(math.Max(0, c.at)*1000)), k))
		mixIn = append(mixIn, fmt.Sprintf("[s%d]", k))
		next++
	}
	graph = append(graph, fmt.Sprintf("%samix=inputs=%d:duration=first:dropout_transition=0:normalize=0[a]", strings.Join(mixIn, ""), len(mixIn)))
	return graph
}

// musicPrompt is the music asked for: the ad's mood, then its arc (musicArc), then the
// configured style.
func musicPrompt(mood, delivery, style, arc string) string {
	mood = strings.TrimSpace(mood)
	if mood == "" {
		mood = strings.ToLower(DeliveryFor(delivery).Name)
	}
	if r := []rune(mood); len(r) > 200 {
		mood = string(r[:200])
	}
	p := strings.Trim(mood, " ,.")
	if arc = strings.Trim(strings.TrimSpace(arc), " ,."); arc != "" {
		p += ", " + arc
	}
	return strings.TrimSpace(p + ", " + style)
}

// maxArcMoods caps the moods named in an arc, so a long script still gets a short prompt.
const maxArcMoods = 4

// defaultArc is the arc of an ad whose script names no scene moods.
const defaultArc = "calm opening, building through the middle, peaking warmly at the closing card"

// musicArc is the shape of the ad's music (owner, 2026-12-05, Phase 2): one track that builds and
// peaks as the closing card comes in, where the reveal chime plays, instead of a track per scene
// (too costly). The script's scene moods, when it names them, set the steps ("calm opening, then
// tense, warm release at the closing card"), with repeats merged and at most maxArcMoods named; a
// one-scene ad has no arc.
func musicArc(scenes []ScriptScene) string {
	if len(scenes) < 2 {
		return ""
	}
	var moods []string
	for _, s := range scenes {
		m := strings.ToLower(strings.Trim(strings.Join(strings.Fields(s.Mood), " "), " ,."))
		if r := []rune(m); len(r) > 40 {
			m = strings.TrimSpace(string(r[:40]))
		}
		if m != "" && (len(moods) == 0 || moods[len(moods)-1] != m) {
			moods = append(moods, m)
		}
	}
	if len(moods) < 2 {
		return defaultArc
	}
	if len(moods) > maxArcMoods {
		// Keep the opening, the last steps and the release.
		moods = append(moods[:1], moods[len(moods)-maxArcMoods+1:]...)
	}
	last := len(moods) - 1
	parts := []string{moods[0] + " opening"}
	for _, m := range moods[1:last] {
		parts = append(parts, "then "+m)
	}
	parts = append(parts, moods[last]+" release peaking at the closing card")
	return strings.Join(parts, ", ")
}

// AudioWithoutPaidParts is the nearest level below this one with no generated parts: score
// keeps a supplied backing track (track), sfx drops to the voice. Used when the balance cannot
// cover the cues and music.
func AudioWithoutPaidParts(level string) string {
	switch audioLevelOf(level) {
	case AudioScore:
		return AudioTrack
	case AudioSFX:
		return AudioVoice
	}
	return audioLevelOf(level)
}

// AudioChargeKey is the charge key of a render's cues and music: the render's own key plus
// ":audio", so a retry of the same charge never pays twice and a lost job's refund finds it.
func AudioChargeKey(renderKey string) string { return renderKey + ":audio" }

// CostChargeKey is the charge key of a top-up to the real provider cost (registry.Overrun): the
// work's own key plus ":cost", so a retried top-up never pays twice and a lost job's refund finds it.
func CostChargeKey(chargeKey string) string { return chargeKey + ":cost" }
