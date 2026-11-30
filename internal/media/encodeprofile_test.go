package media

import (
	"strings"
	"testing"
)

func TestEncodeProfileDefaultsAreTheMeasuredDelivery(t *testing.T) {
	p := DefaultEncodeProfile()
	got := strings.Join(p.VideoArgs(1080, 1920, 30, 0), " ")
	for _, want := range []string{"-c:v libx264", "-preset fast", "-crf 22", "-maxrate 8000k", "-bufsize 16000k", "-profile:v high", "-g 60", "-pix_fmt yuv420p"} {
		if !strings.Contains(got, want) {
			t.Fatalf("delivery args %q miss %q", got, want)
		}
	}
	if strings.Contains(got, "-threads") {
		t.Fatalf("threads 0 must leave ffmpeg's own choice: %q", got)
	}
	if a := strings.Join(p.AudioArgs(), " "); a != "-c:a aac -b:a 128k -ar 48000" {
		t.Fatalf("audio args %q", a)
	}
}

func TestEncodeProfileScalesTheCapWithThePicture(t *testing.T) {
	p := DefaultEncodeProfile()
	// 1080x1080 is 9/16 of a 1080p frame: 8000k * 0.5625 = 4500k.
	got := strings.Join(p.VideoArgs(1080, 1080, 30, 2), " ")
	if !strings.Contains(got, "-maxrate 4500k") || !strings.Contains(got, "-bufsize 9000k") || !strings.Contains(got, "-threads 2") {
		t.Fatalf("square args %q", got)
	}
	// A tiny frame never drops under the floor.
	if got := strings.Join(p.VideoArgs(320, 180, 30, 0), " "); !strings.Contains(got, "-maxrate 1500k") {
		t.Fatalf("floor not kept: %q", got)
	}
}

func TestEncodeProfileSceneArgsAreTheHighQualityIntermediate(t *testing.T) {
	got := strings.Join(DefaultEncodeProfile().SceneArgs(30, 0), " ")
	if !strings.Contains(got, "-preset veryfast") || !strings.Contains(got, "-crf 17") || strings.Contains(got, "maxrate") {
		t.Fatalf("scene args %q", got)
	}
}

func TestEncodeProfileOverlayKeepsDefaultsForBadValues(t *testing.T) {
	bad := &EncodeProfile{Preset: "placebo; rm", CRF: 99, MaxrateKbps: 5, AudioKbps: 9999, GOPSeconds: -1, SceneCRF: 3}
	p := DefaultEncodeProfile().With(bad)
	if p != DefaultEncodeProfile() {
		t.Fatalf("bad values changed the profile: %+v", p)
	}
	good := &EncodeProfile{Preset: "medium", CRF: 23, MaxrateKbps: 6000, AudioKbps: 160, GOPSeconds: 4, SceneCRF: 16}
	p = DefaultEncodeProfile().With(good)
	if p.Preset != "medium" || p.CRF != 23 || p.MaxrateKbps != 6000 || p.AudioKbps != 160 || p.GOPSeconds != 4 || p.SceneCRF != 16 {
		t.Fatalf("good values not taken: %+v", p)
	}
	if DefaultEncodeProfile().With(nil) != DefaultEncodeProfile() {
		t.Fatal("nil overlay must keep defaults")
	}
}

func TestEncodeThreadsFromEnv(t *testing.T) {
	env := map[string]string{"MF_MEDIA_FFMPEG_THREADS": "2"}
	if n, err := EncodeThreadsFromEnv(func(k string) string { return env[k] }); err != nil || n != 2 {
		t.Fatalf("threads %d err %v", n, err)
	}
	env["MF_MEDIA_FFMPEG_THREADS"] = "-3"
	if n, err := EncodeThreadsFromEnv(func(k string) string { return env[k] }); err == nil || n != 0 {
		t.Fatalf("bad threads accepted: %d", n)
	}
}
