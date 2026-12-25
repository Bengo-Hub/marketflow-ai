package media

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"go.uber.org/zap"
)

// A presenter scene's voice cut to its speech before lip-sync (owner, 2026-12-24). Voice files
// open with 0.5 to 1.3 s of silence, and every presenter route bills each started second of the
// audio it is sent, so the silence was paid for on every presenter scene. The cut keeps a short
// pad at each end (AudioConfig.PresenterPadSeconds) so no word is clipped, moves the word timings
// with it and stores the cut voice under the scene's own name. A cut that fails keeps the voice
// whole: it costs a second, never the scene.

// Presenter trim bounds.
const (
	defaultPresenterPad = 0.15
	maxPresenterPad     = 1.0
	// minPresenterCut is the least silence worth a cut (an ffmpeg pass and a store).
	minPresenterCut = 0.1
)

// presenterCut is where a voice is cut: from and to in the original audio, in seconds.
type presenterCut struct{ from, to float64 }

// presenterCutFor is the cut that keeps a voice's speech and pad seconds of silence at each end,
// or false when there is not enough silence to be worth cutting.
func presenterCutFor(spans []span, total, pad float64) (presenterCut, bool) {
	if len(spans) == 0 || total <= 0 || pad < 0 {
		return presenterCut{}, false
	}
	c := presenterCut{from: math.Max(0, spans[0].start-pad), to: math.Min(total, spans[len(spans)-1].end+pad)}
	if c.to-c.from <= 0 || c.from+(total-c.to) < minPresenterCut {
		return presenterCut{}, false
	}
	return c, true
}

// shiftWords moves word timings to a voice cut at from, kept within the cut voice's length.
func shiftWords(words []WordTiming, from, length float64) []WordTiming {
	out := make([]WordTiming, len(words))
	for i, w := range words {
		w.Start = math.Min(math.Max(0, w.Start-from), length)
		w.End = math.Min(math.Max(w.Start, w.End-from), length)
		out[i] = w
	}
	return out
}

// CutAudio returns the part of an MP3 voice between from and to seconds, as an MP3.
func (a *Assembler) CutAudio(ctx context.Context, audio []byte, from, to float64) ([]byte, error) {
	if a == nil || a.ffmpeg == "" {
		return nil, ErrNoFFmpeg
	}
	dir, err := os.MkdirTemp("", "voice-cut-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "in.mp3"), filepath.Join(dir, "out.mp3")
	if err := os.WriteFile(in, audio, 0o600); err != nil {
		return nil, err
	}
	sec := func(s float64) string { return strconv.FormatFloat(s, 'f', 3, 64) }
	if err := a.run(ctx, "-i", in, "-ss", sec(from), "-to", sec(to), "-c:a", "libmp3lame", "-b:a", "128k", out); err != nil {
		return nil, fmt.Errorf("media: cut voice: %w", err)
	}
	b, err := os.ReadFile(out)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("media: cut voice: no audio written")
	}
	return b, nil
}

// trimForLipSync cuts a presenter scene's voice to its speech and stores it in place of the
// whole one. It returns the stored voice's link, key, length and word timings, or false when the
// voice is kept as it was.
func (a *Ads) trimForLipSync(ctx context.Context, req AdRequest, sp ScenePlan, v *VoiceResult, words []WordTiming, spans []span, total float64) (url, key string, seconds float64, moved []WordTiming, ok bool) {
	pad := a.audio.PresenterPadSeconds
	if sp.Work != WorkPresenter || pad < 0 || len(v.Audio) == 0 || !a.asm.Ready() || a.voices == nil || a.voices.store == nil {
		return "", "", 0, nil, false
	}
	if spans == nil {
		var err error
		if spans, total, err = a.asm.SpeechSpans(ctx, v.Audio); err != nil {
			return "", "", 0, nil, false
		}
	}
	cut, worth := presenterCutFor(spans, total, pad)
	if !worth {
		return "", "", 0, nil, false
	}
	data, err := a.asm.CutAudio(ctx, v.Audio, cut.from, cut.to)
	if err == nil {
		key, url, err = a.voices.store.PutAudio(ctx, req.TenantID, req.VersionID, sceneName(sp), data)
	}
	if err != nil {
		a.logger.Info("presenter voice kept whole", zap.String("scene", sp.SceneID), zap.Error(err))
		return "", "", 0, nil, false
	}
	seconds = cut.to - cut.from
	return url, key, seconds, shiftWords(words, cut.from, seconds), true
}
