package media

import (
	"context"
	"math"
	"os"
	"testing"

	"github.com/google/uuid"
)

// The cut keeps the speech and a short pad, and is skipped when there is little to save.
func TestPresenterCutFor(t *testing.T) {
	// The Swahili test line: speech from 1.2 s to 5.5 s in a 5.9 s file.
	c, ok := presenterCutFor([]span{{1.2, 3.0}, {3.4, 5.5}}, 5.9, 0.15)
	if !ok || math.Abs(c.from-1.05) > 1e-9 || math.Abs(c.to-5.65) > 1e-9 {
		t.Fatalf("cut = %+v %v", c, ok)
	}
	if _, ok := presenterCutFor([]span{{0.02, 4.95}}, 5.0, 0.15); ok {
		t.Fatal("a voice with no silence to speak of is kept")
	}
	if _, ok := presenterCutFor(nil, 5, 0.15); ok {
		t.Fatal("no speech found: kept")
	}
	if _, ok := presenterCutFor([]span{{1, 2}}, 5, -1); ok {
		t.Fatal("trim off: kept")
	}
	w := shiftWords([]WordTiming{{Text: "Karibu", Start: 1.2, End: 1.7}, {Text: "leo", Start: 5.3, End: 5.8}}, 1.05, 4.6)
	if math.Abs(w[0].Start-0.15) > 1e-9 || math.Abs(w[1].End-4.6) > 1e-9 {
		t.Fatalf("shifted words = %+v", w)
	}
}

// Only a presenter scene's voice is cut, and the cut voice replaces the whole one. Needs ffmpeg.
func TestTrimForLipSync(t *testing.T) {
	ff := ffmpegOrSkip(t)
	dir := t.TempDir()
	// 1 s of silence, 2 s of tone, 1 s of silence.
	p := makeMedia(t, ff, dir, "voice.mp3", "-f", "lavfi", "-i", "anullsrc=r=44100:cl=mono:d=1", "-f", "lavfi", "-i", "sine=frequency=330:duration=2",
		"-f", "lavfi", "-i", "anullsrc=r=44100:cl=mono:d=1", "-filter_complex", "[0][1][2]concat=n=3:v=0:a=1", "-c:a", "libmp3lame")
	audio, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	store := &memAudio{}
	ads := NewAds(NewVoices(keysFor(), store, nil), NewAssembler(newSceneFiles(t), nil, nil))
	req := AdRequest{TenantID: uuid.New(), VersionID: "v1"}
	v := &VoiceResult{URL: "https://x/whole.mp3", Key: "whole", Audio: audio}
	words := []WordTiming{{Text: "Karibu", Start: 1.0, End: 3.0}}

	if _, _, _, _, ok := ads.trimForLipSync(context.Background(), req, ScenePlan{SceneID: "s2", Hash: "2222222222222222", Work: WorkClip}, v, words, nil, 0); ok {
		t.Fatal("a clip scene's voice is not cut")
	}
	url, key, secs, moved, ok := ads.trimForLipSync(context.Background(), req, ScenePlan{SceneID: "s1", Hash: "1111111111111111", Work: WorkPresenter}, v, words, nil, 0)
	if !ok || len(store.puts) != 1 || store.puts[key] == nil || url == "" {
		t.Fatalf("presenter voice not cut: %v %q", ok, key)
	}
	if secs < 2.1 || secs > 2.6 || moved[0].Start > 0.3 {
		t.Fatalf("cut voice %.2f s, first word at %.2f", secs, moved[0].Start)
	}
}
