package media

import (
	"context"
	"fmt"
	"image"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// Assembly runs here with ffmpeg (owner's choice, 2026-10-24): free, no upload
// round trips, and the captions and end card are our compositor's exact words.

// Ad limits.
const (
	MaxAdScenes     = 12
	MaxAdSeconds    = 60
	minSceneSeconds = 1.0
	adFPS           = 30
	maxSceneBytes   = 300 << 20
	maxAudioBytes   = 32 << 20
	// endCardSeconds is how long the closing words stay on screen.
	endCardSeconds = 3.0
	// musicGain keeps the bed under the voice.
	musicGain = 0.18
)

// AdScene is one scene in order: a clip (presenter, product motion) or a still
// shown with a slow push-in.
type AdScene struct {
	VideoURL string  `json:"video_url,omitempty"`
	ImageURL string  `json:"image_url,omitempty"`
	Seconds  float64 `json:"seconds"`
	// StartAt takes the scene from this point of a longer clip (owner footage,
	// a screen recording).
	StartAt float64 `json:"start_at,omitempty"`
	// RampAt and RampSpeed speed a clip up from RampAt seconds into the scene (owner_media.go);
	// a RampSpeed of 1 or less plays it as shot.
	RampAt    float64 `json:"ramp_at,omitempty"`
	RampSpeed float64 `json:"ramp_speed,omitempty"`
	// Fit shows the whole frame over a blurred fill instead of cropping to cover:
	// for landscape footage and screen recordings in a portrait ad.
	Fit bool `json:"fit,omitempty"`
	// AudioURL is the scene's own voice-over (one per scene, so a presenter's lips and the
	// cut match the words exactly). The scenes' audio is laid end to end; a scene without
	// it is silent under the music.
	AudioURL string `json:"audio_url,omitempty"`
	// Speaker is who reads the scene in a two-voice ad ("" in a one-voice ad). With two or
	// more speakers each scene voice is levelled to AudioMix.VoiceMatchLUFS before the join.
	Speaker string `json:"speaker,omitempty"`
	// FadeIn and FadeOut are the scene's transition fades in seconds, through FadeColour
	// (black or white; motion.go applyTransitions).
	FadeIn     float64 `json:"fade_in,omitempty"`
	FadeOut    float64 `json:"fade_out,omitempty"`
	FadeColour string  `json:"fade_colour,omitempty"`
	// EnterFX and ExitFX are a punch or whip at the scene's start and end, FXSec long
	// (motion.go applyTransitions); a scene whose effect this ffmpeg cannot draw gets a dip.
	EnterFX string  `json:"enter_fx,omitempty"`
	ExitFX  string  `json:"exit_fx,omitempty"`
	FXSec   float64 `json:"fx_sec,omitempty"`
}

// AssembleRequest is a whole ad.
type AssembleRequest struct {
	TenantID  uuid.UUID
	VersionID string
	Format    string
	Scenes    []AdScene
	VoiceURL  string       // the full voice-over, optional
	Words     []WordTiming // its timings, for captions
	Captions  bool
	// SceneCaptions are the script's on-screen captions, each shown over its scene near
	// the top of the safe band.
	SceneCaptions []CaptionLine
	MusicURL      string // optional bed
	// Mix is the voice clean up, the sound cues and the music ducking; the zero value is the
	// plain mix.
	Mix     AudioMix
	EndCard *Overlay // the closing words (headline, price, CTA, logo), over the last seconds
	LogoURL string   // fetched into EndCard.Logo when set
	// SceneLogo lays the logo small in a corner over every scene before the end card
	// (creative.logo_every_scene), in SceneLogoCorner, on the same plate as the end card.
	SceneLogo       bool
	SceneLogoCorner string
	// AINote, when set, is shown small for the whole ad, over the end card too: the disclosure
	// required whenever a synthetic person appears.
	AINote string
	// Style is how the words come in and the scenes change (motion.go); the zero value is
	// still words and hard cuts, as before J7.
	Style MotionStyle
	// Encode is service_config media.encode from marketflow-api; nil keeps the defaults
	// (encodeprofile.go).
	Encode *EncodeProfile
	// Intro, when set, shows the brand and the ad's theme over the first introSeconds.
	Intro *IntroCard
	// SafeZone is service_config media.safe_zone from marketflow-api: the margins of a vertical
	// video kept clear of words (safe_zone.go). nil keeps Meta's Reels safe zone.
	SafeZone *SafeZone
}

// AdStore keeps finished ads (httpware's video-drafts type).
type AdStore interface {
	PutAd(ctx context.Context, tenantID uuid.UUID, versionID, path string) (key, url string, size int64, err error)
}

// Assembler joins scenes, voice, music, captions and the end card into one ad.
type Assembler struct {
	store  AdStore
	fetch  *http.Client
	ffmpeg string
	posts  *Posters // logo download
	logger *zap.Logger
	// threads is MF_MEDIA_FFMPEG_THREADS, the encoder threads per run (0: ffmpeg's choice).
	threads int
	// uploadMax is the longest uploaded video accepted, in seconds (transcode.go).
	uploadMax int
}

// WithThreads caps the encoder threads of every ffmpeg run (0 keeps ffmpeg's choice).
func (a *Assembler) WithThreads(n int) *Assembler {
	if n >= 0 {
		a.threads = n
	}
	return a
}

// NewAssembler builds the assembler; ffmpeg is looked up on PATH once.
func NewAssembler(store AdStore, posters *Posters, logger *zap.Logger) *Assembler {
	if logger == nil {
		logger = zap.NewNop()
	}
	path, _ := exec.LookPath("ffmpeg")
	return &Assembler{store: store, fetch: fetchClient(3 * time.Minute), ffmpeg: path, posts: posters,
		logger: logger.Named("media.assemble")}
}

// Ready reports whether ads can be assembled here.
func (a *Assembler) Ready() bool { return a != nil && a.ffmpeg != "" && a.store != nil }

func (r *AssembleRequest) validate() (size image.Point, total float64, err error) {
	size, ok := Formats[r.Format]
	if !ok {
		return size, 0, fmt.Errorf("media: unknown format %q", r.Format)
	}
	if len(r.Scenes) == 0 || len(r.Scenes) > MaxAdScenes {
		return size, 0, fmt.Errorf("media: an ad has 1 to %d scenes", MaxAdScenes)
	}
	for i, s := range r.Scenes {
		src := s.VideoURL
		if src == "" {
			src = s.ImageURL
		}
		if (s.VideoURL == "") == (s.ImageURL == "") || (!strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "http://")) {
			return size, 0, fmt.Errorf("media: scene %d needs one http(s) video or image link", i+1)
		}
		if s.Seconds < minSceneSeconds {
			return size, 0, fmt.Errorf("media: scene %d is shorter than %.0f s", i+1, minSceneSeconds)
		}
		if s.StartAt < 0 || (s.StartAt > 0 && s.VideoURL == "") {
			return size, 0, fmt.Errorf("media: scene %d: start_at needs a video and cannot be negative", i+1)
		}
		total += s.Seconds
	}
	if total > MaxAdSeconds {
		return size, 0, fmt.Errorf("media: an ad is up to %d seconds", MaxAdSeconds)
	}
	return size, total, nil
}

// Make assembles and stores the ad. Every input is downloaded first, so a
// missing scene fails before any encoding.
func (a *Assembler) Make(ctx context.Context, req AssembleRequest) (*MediaResult, error) {
	if !a.Ready() {
		return nil, ErrNoFFmpeg
	}
	size, total, err := req.validate()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "ad-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	enc := DefaultEncodeProfile().With(req.Encode)

	// 1. Each scene to the format, 30 fps, its exact length, with its transition fades.
	applyTransitions(req.Scenes, req.Style)
	var list strings.Builder
	for i, s := range req.Scenes {
		raw := filepath.Join(dir, fmt.Sprintf("raw%d", i))
		url := s.VideoURL
		if url == "" {
			url = s.ImageURL
		}
		if err := downloadTo(ctx, a.fetch, url, raw, maxSceneBytes, fmt.Sprintf("scene %d", i+1)); err != nil {
			return nil, err
		}
		out := filepath.Join(dir, fmt.Sprintf("s%d.mp4", i))
		err := a.normalize(ctx, raw, out, s, size.X, size.Y, enc)
		if err != nil && (s.EnterFX != "" || s.ExitFX != "") && ctx.Err() == nil {
			// The punch or whip could not be drawn here: the scene changes with a plain dip instead.
			a.logger.Warn("scene transition effect failed; using a plain fade", zap.Int("scene", i+1), zap.Error(err))
			err = a.normalize(ctx, raw, out, plainTransition(s), size.X, size.Y, enc)
		}
		if err != nil {
			return nil, fmt.Errorf("media: scene %d: %w", i+1, err)
		}
		fmt.Fprintf(&list, "file '%s'\n", filepath.ToSlash(out))
	}
	listPath := filepath.Join(dir, "scenes.txt")
	if err := os.WriteFile(listPath, []byte(list.String()), 0o600); err != nil {
		return nil, err
	}
	joined := filepath.Join(dir, "joined.mp4")
	if err := a.run(ctx, "-f", "concat", "-safe", "0", "-i", listPath, "-c", "copy", joined); err != nil {
		return nil, fmt.Errorf("media: join scenes: %w", err)
	}

	// 2. Layers: one per caption line, then the end card.
	type layer struct {
		path       string
		start, end float64
		in         string // its entrance (motion.go); "" for none
	}
	var layers []layer
	lines := 0
	if req.Captions {
		for i, l := range CaptionLines(req.Words) {
			if l.Start >= total {
				break
			}
			img, err := composeCaption(req.Format, l.Text, req.SafeZone)
			if err != nil {
				return nil, err
			}
			p := filepath.Join(dir, fmt.Sprintf("cap%d.png", i))
			if err := writePNG(p, img); err != nil {
				return nil, err
			}
			layers = append(layers, layer{p, l.Start, math.Min(l.End, total), req.Style.CaptionIn})
			lines++
		}
	}
	// The intro (J7): the brand and the theme over the opening, in the scene captions' place, so
	// the first scene's own caption waits until it has gone.
	// The logo is read once; a missing or broken logo leaves it out quietly, never failing the ad.
	var logo image.Image
	if req.LogoURL != "" && a.posts != nil {
		if l, err := a.posts.download(ctx, req.LogoURL); err == nil {
			logo = l
		} else {
			a.logger.Info("logo not drawn", zap.Error(err))
		}
	}
	introEnd, introLogo := 0.0, false
	if req.Intro != nil && (strings.TrimSpace(req.Intro.Brand) != "" || strings.TrimSpace(req.Intro.Theme) != "" || logo != nil) {
		// The opening brand card shows the logo (owner, 2026-12-05), on the end card's plate.
		in := *req.Intro
		if in.Logo == nil {
			in.Logo = logo
		}
		if req.EndCard != nil && in.Plate.Style == "" && len(in.Plate.Tints) == 0 {
			in.Plate = req.EndCard.Plate
		}
		introLogo = in.Logo != nil
		img, err := composeIntro(req.Format, in, req.SafeZone)
		if err != nil {
			return nil, err
		}
		p := filepath.Join(dir, "intro.png")
		if err := writePNG(p, img); err != nil {
			return nil, err
		}
		introEnd = math.Min(introSeconds, total)
		layers = append(layers, layer{p, 0, introEnd, req.Style.OnScreenIn})
	}
	for i, l := range req.SceneCaptions {
		if l.Start < introEnd {
			if strings.EqualFold(strings.TrimSpace(l.Text), strings.TrimSpace(req.Intro.Theme)) {
				continue // the intro already said it
			}
			l.Start = introEnd
		}
		if l.Start >= total || l.End-l.Start < captionMinSeconds || strings.TrimSpace(l.Text) == "" {
			continue
		}
		img, err := composeSceneCaption(req.Format, l.Text, req.SafeZone)
		if err != nil {
			return nil, err
		}
		p := filepath.Join(dir, fmt.Sprintf("scap%d.png", i))
		if err := writePNG(p, img); err != nil {
			return nil, err
		}
		layers = append(layers, layer{p, l.Start, math.Min(l.End, total), req.Style.OnScreenIn})
	}
	logoUntil := total
	if req.EndCard != nil {
		card := *req.EndCard
		if card.Logo == nil {
			card.Logo = logo
		}
		img, err := composeEndCard(req.Format, card, req.SafeZone)
		if err != nil {
			return nil, err
		}
		p := filepath.Join(dir, "endcard.png")
		if err := writePNG(p, img); err != nil {
			return nil, err
		}
		start := math.Max(0, total-endCardSeconds)
		// Captions give way to the end card.
		kept := layers[:0]
		for _, l := range layers {
			if l.start < start {
				l.end = math.Min(l.end, start)
				kept = append(kept, l)
			}
		}
		layers = append(kept, layer{p, start, total, ""})
		logoUntil = start
	}
	// The corner logo starts as the intro's own logo goes, so the opening never shows two.
	logoFrom := 0.0
	if introLogo {
		logoFrom = introEnd
	}
	if req.SceneLogo && logo != nil && logoUntil > logoFrom {
		plate := PlateStyle{}
		if req.EndCard != nil {
			plate = req.EndCard.Plate
		}
		if wm, err := ComposeWatermark(req.Format, logo, req.SceneLogoCorner, plate); err == nil && wm != nil {
			p := filepath.Join(dir, "scenelogo.png")
			if err := writePNG(p, wm); err == nil {
				layers = append(layers, layer{p, logoFrom, logoUntil, ""})
			}
		}
	}
	// The disclosure goes last, so nothing is drawn over it.
	if note := strings.TrimSpace(req.AINote); note != "" {
		img, err := composeNote(req.Format, note, req.SafeZone)
		if err != nil {
			return nil, err
		}
		p := filepath.Join(dir, "ainote.png")
		if err := writePNG(p, img); err != nil {
			return nil, err
		}
		layers = append(layers, layer{p, 0, total, ""})
	}

	// 3. Audio: the voice (each scene's own, laid end to end, or one voice-over) and the
	// music mixed into one track of the ad's length.
	voicePath := ""
	switch {
	case sceneAudio(req.Scenes):
		if voicePath, err = a.sceneVoice(ctx, dir, req.Scenes, req.Mix); err != nil {
			return nil, fmt.Errorf("media: scene voice: %w", err)
		}
	case req.VoiceURL != "":
		voicePath = filepath.Join(dir, "voice.audio")
		if err := downloadTo(ctx, a.fetch, req.VoiceURL, voicePath, maxAudioBytes, "voice"); err != nil {
			return nil, err
		}
	}
	musicPath := ""
	if req.MusicURL != "" {
		musicPath = filepath.Join(dir, "music.audio")
		if err := downloadTo(ctx, a.fetch, req.MusicURL, musicPath, maxAudioBytes, "music"); err != nil {
			return nil, err
		}
	}
	// A cue that cannot be fetched is left out; it never fails the ad.
	var cues []placedCue
	for i, c := range req.Mix.SFX {
		if c.At >= total {
			continue
		}
		p := filepath.Join(dir, fmt.Sprintf("sfx%d.audio", i))
		if err := downloadTo(ctx, a.fetch, c.URL, p, maxAudioBytes, fmt.Sprintf("sound cue %d", i+1)); err != nil {
			a.logger.Warn("sound cue left out", zap.Error(err))
			continue
		}
		cues = append(cues, placedCue{path: p, at: c.At, gain: c.Gain, seconds: c.Seconds})
	}
	mixPath := ""
	if voicePath != "" || musicPath != "" || len(cues) > 0 {
		mixPath = filepath.Join(dir, "mix.wav")
		if err := a.mix(ctx, voicePath, musicPath, cues, req.Mix, mixPath, total); err != nil {
			return nil, fmt.Errorf("media: mix audio: %w", err)
		}
	}

	// 4. One filter graph: the layers over the video, and the mix brought to -14 LUFS by a
	// two-pass loudnorm (measured first, then applied linearly). A mix that cannot be
	// measured (silence) gets the one-pass filter.
	args := []string{"-i", joined}
	next := 1
	if mixPath != "" {
		args = append(args, "-i", mixPath)
		next = 2
	}
	for _, l := range layers {
		args = append(args, "-i", l.path)
	}
	var graph []string
	v := "[0:v]"
	for i, l := range layers {
		outLabel := fmt.Sprintf("[v%d]", i)
		if l.in == "" || l.in == TextNone {
			graph = append(graph, fmt.Sprintf("%s[%d:v]overlay=0:0:format=auto:enable='between(t,%.3f,%.3f)'%s", v, next+i, l.start, l.end, outLabel))
		} else {
			// The entrance moves the layer for its first quarter second (eval=frame).
			graph = append(graph, fmt.Sprintf("%s[%d:v]overlay=%s:eval=frame:format=auto:enable='between(t,%.3f,%.3f)'%s",
				v, next+i, overlayPosition(l.in, l.start), l.start, l.end, outLabel))
		}
		v = outLabel
	}
	graph = append(graph, v+"format=yuv420p[vout]")
	if mixPath != "" {
		loud := loudTarget
		if m, err := a.measureLoudness(ctx, mixPath); err == nil {
			loud = m.secondPass()
		} else {
			a.logger.Info("loudness not measured; one-pass loudnorm", zap.Error(err))
		}
		graph = append(graph, fmt.Sprintf("[1:a]%s,aresample=48000,apad[aout]", loud))
	}
	out := filepath.Join(dir, "ad.mp4")
	args = append(args, "-filter_complex", strings.Join(graph, ";"), "-map", "[vout]")
	if mixPath != "" {
		args = append(append(args, "-map", "[aout]"), enc.AudioArgs()...)
	} else {
		args = append(args, "-an")
	}
	args = append(args, "-t", strconv.FormatFloat(total, 'f', 3, 64), "-r", strconv.Itoa(adFPS))
	args = append(append(args, enc.VideoArgs(size.X, size.Y, adFPS, a.threads)...), "-movflags", "+faststart", out)
	if err := a.run(ctx, args...); err != nil {
		stepFail(ctx, StepAssemble, err)
		return nil, fmt.Errorf("media: assemble: %w", err)
	}

	sum, err := fileSHA256(out)
	if err != nil {
		return nil, err
	}
	stepDone(ctx, StepAssemble)
	stepStart(ctx, StepUpload, 0)
	key, url, n, err := a.store.PutAd(ctx, req.TenantID, req.VersionID, out)
	if err != nil {
		stepFail(ctx, StepUpload, err)
		return nil, fmt.Errorf("media: store ad: %w", err)
	}
	stepDone(ctx, StepUpload)
	return &MediaResult{URL: url, Key: key, Bytes: n, Seconds: total, Width: size.X, Height: size.Y, SHA256: sum, CaptionLines: lines}, nil
}

// cleanPTS renumbers a scene's frames from zero at the ad's frame rate. Inputs
// carry their own timing (a WebP still's decoder, a phone clip's variable rate),
// and after the scenes are joined any odd timestamp shifts the clock that
// switches the captions and the end card on and off.
var cleanPTS = fmt.Sprintf("setpts=N/(%d*TB)", adFPS)

// sceneColour converts every scene to one colour standard (BT.709, TV range),
// and sceneColourTags writes it into each piece. Sources differ: a JPEG or WebP
// still decodes as full or TV range BT.601, a PNG or phone clip carries none.
// Joined pieces with different colour parameters make ffmpeg rebuild its
// filter graph mid-ad, and the caption and end card layers (single images,
// already consumed) then vanish for the rest of the ad.
const sceneColour = "scale=out_color_matrix=bt709:out_range=tv,format=yuv420p"

var sceneColourTags = []string{"-color_range", "tv", "-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709"}

// normalize turns one scene into a silent H.264 piece of the format: a clip is
// cropped to cover (or fitted over a blurred fill) and held on its last frame
// if it is short; a still gets a slow push-in.
func (a *Assembler) normalize(ctx context.Context, in, out string, s AdScene, w, h int, enc EncodeProfile) error {
	dur := strconv.FormatFloat(s.Seconds, 'f', 3, 64)
	// frame is the scene at w x h before the push-in or hold.
	frame := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d", w, h, w, h)
	if s.Fit {
		frame = fitFilter(w, h)
	}
	var args []string
	// The transition fades run in this encode, after the clean timestamps (motion.go).
	fades := ""
	if f := fadeFilters(s); f != "" {
		fades = "," + f
	}
	// A whip's smear runs with the fades; a punch's zoom runs before the clean timestamps.
	if f := whipFilter(s, w); f != "" {
		fades += "," + f
	}
	pts := cleanPTS
	if f := enterFilter(s, w, h); f != "" {
		pts = f + "," + cleanPTS
	}
	if s.VideoURL == "" {
		frames := int(math.Ceil(s.Seconds * adFPS))
		// zoompan turns the single input frame into exactly `frames` frames with
		// clean timestamps. The still must not be looped (-loop 1): zoompan would
		// restart its zoom on every looped frame (no motion), make d frames for
		// each (slow), and leave timestamps that break the overlays' clock after
		// the scenes are joined. The push-in works on a 2x frame so it does not judder.
		zoomStep := 0.08 / float64(frames)
		vf := fmt.Sprintf("%s,scale=%d:%d,zoompan=z='min(zoom+%.6f,1.08)':x='iw/2-(iw/zoom/2)':y='ih/2-(ih/zoom/2)':d=%d:s=%dx%d:fps=%d,setsar=1,%s%s,%s",
			frame, w*2, h*2, zoomStep, frames, w, h, adFPS, pts, fades, sceneColour)
		args = []string{"-i", in, "-filter_complex", vf, "-frames:v", strconv.Itoa(frames)}
	} else {
		vf := fmt.Sprintf("%s,setsar=1,fps=%d,tpad=stop_mode=clone:stop_duration=%s,%s%s,%s", frame, adFPS, dur, pts, fades, sceneColour)
		if s.RampSpeed > 1 && s.RampAt > 0 && s.RampAt < s.Seconds {
			// The speed-up runs on the source first; the frame, hold and fades then work as for any clip.
			vf = rampFilter("0:v", "ramped", s.RampAt, s.RampSpeed) + ";[ramped]" + vf
		}
		args = []string{"-ss", strconv.FormatFloat(s.StartAt, 'f', 3, 64), "-i", in, "-filter_complex", vf, "-t", dur}
	}
	args = append(append(args, "-an"), enc.SceneArgs(adFPS, a.threads)...)
	args = append(append(args, sceneColourTags...), out)
	return a.run(ctx, args...)
}

// fitFilter shows the whole input frame inside w x h over a blurred fill of itself. The fill is
// blurred at a quarter size (cheap), kept even for 4:2:0, then scaled back up and darkened so the
// fitted frame stands out. The fitted frame is scaled with lanczos, the sharpest of ffmpeg's
// scalers, so a downscale keeps its detail.
func fitFilter(w, h int) string {
	bw, bh := w/8*2, h/8*2
	return fmt.Sprintf("split[bgsrc][fgsrc];"+
		"[bgsrc]scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d,boxblur=12:2,scale=%d:%d,eq=brightness=-0.12[bg];"+
		"[fgsrc]scale=%d:%d:force_original_aspect_ratio=decrease:flags=lanczos[fg];[bg][fg]overlay=(W-w)/2:(H-h)/2",
		bw, bh, bw, bh, w, h, w, h)
}

func (a *Assembler) run(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, a.ffmpeg, append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)...)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, truncate(string(b), 400))
	}
	return nil
}

// TryAudioFilter runs an audio filter chain over a moment of silence and reports whether
// this ffmpeg accepts it (every filter present, every option valid).
func (a *Assembler) TryAudioFilter(ctx context.Context, chain string) error {
	return a.run(ctx, "-f", "lavfi", "-i", "anullsrc=r=48000:cl=mono", "-t", "0.2", "-af", chain, "-f", "null", "-")
}
