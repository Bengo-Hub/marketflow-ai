package media

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// Each delivery moves differently (J7), and the transitions never fade the hook's first frame or
// the end card.
func TestMotionStylesAndTransitions(t *testing.T) {
	if StyleFor(DeliveryUGC).Transition != TransitionCut || StyleFor("unknown") != StyleFor(DeliveryAd) {
		t.Fatal("styles by delivery")
	}
	seen := map[string]bool{}
	for _, d := range []string{DeliveryAd, DeliveryUGC, DeliveryKids, DeliveryStory, DeliveryInfo} {
		seen[StyleFor(d).CaptionIn+"/"+StyleFor(d).Transition] = true
	}
	if len(seen) < 4 {
		t.Fatalf("the deliveries should not all move alike: %v", seen)
	}
	scenes := []AdScene{{Seconds: 3}, {Seconds: 3}, {Seconds: 4}}
	applyTransitions(scenes, StyleFor(DeliveryKids))
	if scenes[0].FadeIn != 0 || scenes[0].FadeOut == 0 || scenes[1].FadeIn == 0 || scenes[2].FadeOut != 0 || scenes[1].FadeColour != "white" {
		t.Fatalf("transitions %+v", scenes)
	}
	if f := fadeFilters(scenes[1]); !strings.Contains(f, "fade=t=in") || !strings.Contains(f, "fade=t=out:st=2.920") {
		t.Fatalf("fades %q", f)
	}
	for _, in := range []string{TextRise, TextSlide, TextDrop} {
		if p := overlayPosition(in, 1.5); !strings.Contains(p, "lt(t,1.750)") {
			t.Fatalf("%s entrance %q", in, p)
		}
	}
	if overlayPosition(TextNone, 0) != "x=0:y=0" {
		t.Fatal("no entrance")
	}
	if introTheme([]ScriptScene{{Caption: " Soft skin in 7 days "}}, Overlay{Headline: "Shea"}) != "Soft skin in 7 days" ||
		introTheme(nil, Overlay{Headline: "Shea"}) != "Shea" {
		t.Fatal("intro theme")
	}
}

// ffmpeg takes the moving words, the fades and the intro in one assembly. Needs ffmpeg.
func TestAssembleWithMotionAndIntro(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	mk := func(name string, args ...string) string {
		p := filepath.Join(dir, name)
		if out, err := exec.Command(ff, append(append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...), p)...).CombinedOutput(); err != nil {
			t.Fatalf("make %s: %v %s", name, err, out)
		}
		return p
	}
	files := map[string]string{
		"/clip.mp4":  mk("clip.mp4", "-f", "lavfi", "-i", "testsrc=size=720x1280:rate=24:duration=2", "-c:v", "libx264", "-pix_fmt", "yuv420p"),
		"/still.png": mk("still.png", "-f", "lavfi", "-i", "testsrc=size=1080x1920:duration=1", "-frames:v", "1"),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, p)
	}))
	defer srv.Close()
	for _, d := range []string{DeliveryAd, DeliveryKids} {
		store := &fileStore{dir: t.TempDir()}
		a := NewAssembler(store, nil, nil)
		res, err := a.Make(context.Background(), AssembleRequest{
			TenantID: uuid.New(), VersionID: "motion-" + d, Format: "1080x1920",
			Scenes: []AdScene{{VideoURL: srv.URL + "/clip.mp4", Seconds: 2.5}, {ImageURL: srv.URL + "/still.png", Seconds: 4}},
			Words:  estimateWords("Soft skin all week. Order shea butter today.", 5), Captions: true,
			SceneCaptions: []CaptionLine{{Text: "Soft skin in 7 days", Start: 0, End: 2.5}, {Text: "Made in Kisumu", Start: 2.5, End: 6.5}},
			EndCard:       &Overlay{Headline: "Shea butter", CTA: "Order on WhatsApp"},
			Style:         StyleFor(d),
			Intro:         &IntroCard{Brand: "Amani Shea", Theme: "Soft skin in 7 days"},
		})
		if err != nil {
			t.Fatalf("%s: %v", d, err)
		}
		if res.Seconds != 6.5 || res.CaptionLines < 2 {
			t.Fatalf("%s: %+v", d, res)
		}
	}
}
