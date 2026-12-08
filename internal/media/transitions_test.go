package media

import (
	"context"
	"reflect"
	"testing"

	"go.uber.org/zap"
)

// A whoosh goes under each cut and the reveal under the end card; a scene with its own cue keeps
// only that one, and nothing goes before the first scene.
func TestTransitionCues(t *testing.T) {
	scenes := []ScriptScene{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "end", Shot: ShotEndCard}}
	starts := []float64{0, 3, 6, 9}
	own := []bool{false, false, true, false}
	got := transitionCues(scenes, starts, own, "w.mp3", "r.mp3")
	want := []SFXCue{{URL: "w.mp3", At: 3}, {URL: "r.mp3", At: 9}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cues = %+v", got)
	}
	if got := transitionCues(scenes, starts, own, "", "r.mp3"); len(got) != 1 || got[0].URL != "r.mp3" {
		t.Fatalf("whoosh off: %+v", got)
	}
}

// The owner's "Sound: Off" on the new ad form leaves out every shared sound, without asking the
// sound library for one.
func TestTransitionSoundsOff(t *testing.T) {
	a := &Ads{sounds: &Sounds{}, audio: DefaultAudioConfig(), logger: zap.NewNop()}
	req := AdRequest{Audio: AudioScore, NoTransitionSounds: true,
		Scenes: []ScriptScene{{ID: "a"}, {ID: "b"}, {ID: "end", Shot: ShotEndCard}}}
	if got := a.shared(context.Background(), req, []float64{0, 3, 6}, nil); got != (sharedCues{}) {
		t.Fatalf("sounds off still placed cues: %+v", got)
	}
}

func TestTransitionSoundSettings(t *testing.T) {
	cfg, err := AudioConfigFromEnv(func(k string) string {
		return map[string]string{"MF_AUDIO_TRANSITION_SFX": "off", "MF_AUDIO_REVEAL_SFX": "a soft bell", "MF_AUDIO_INTRO_SFX": "off"}[k]
	})
	if err != nil || cfg.TransitionSFX != "" || cfg.IntroSFX != "" || cfg.RevealSFX != "a soft bell" {
		t.Fatalf("settings: %+v %v", cfg, err)
	}
	if d := DefaultAudioConfig(); d.TransitionSFX == "" || d.IntroSFX == "" || len([]rune(d.IntroSFX)) > maxSFXChars || len([]rune(d.TransitionSFX)) > maxSFXChars || len([]rune(d.RevealSFX)) > maxSFXChars {
		t.Fatal("defaults")
	}
}
