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
	if StyleFor(DeliveryUGC).Transition != TransitionWhip || StyleFor(DeliveryAd).Transition != TransitionPunch || StyleFor(DeliveryInfo).Transition != TransitionDip || StyleFor("unknown") != StyleFor(DeliveryAd) {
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

// A punch settles each later scene in and a whip smears both sides of every cut, never the hook's
// first frame or the end card; a scene whose effect fails falls back to a plain dip.
func TestPunchAndWhipTransitions(t *testing.T) {
	scenes := []AdScene{{Seconds: 3}, {Seconds: 3}, {Seconds: 4}}
	applyTransitions(scenes, StyleFor(DeliveryAd))
	if scenes[0].EnterFX != "" || scenes[1].EnterFX != TransitionPunch || scenes[2].EnterFX != TransitionPunch || scenes[1].ExitFX != "" {
		t.Fatalf("punch %+v", scenes)
	}
	if f := enterFilter(scenes[1], 1080, 1920); !strings.Contains(f, "zoompan=") || !strings.Contains(f, "lt(on,6)") || !strings.Contains(f, "s=1080x1920") {
		t.Fatalf("punch filter %q", f)
	}
	if enterFilter(scenes[0], 1080, 1920) != "" || whipFilter(scenes[1], 1080) != "" || fadeFilters(scenes[1]) != "" {
		t.Fatal("a punch scene has no whip or fade")
	}
	scenes = []AdScene{{Seconds: 3}, {Seconds: 3}, {Seconds: 4}}
	applyTransitions(scenes, StyleFor(DeliveryUGC))
	if scenes[0].EnterFX != "" || scenes[0].ExitFX != TransitionWhip || scenes[1].EnterFX != TransitionWhip || scenes[2].ExitFX != "" {
		t.Fatalf("whip %+v", scenes)
	}
	if f := whipFilter(scenes[1], 1080); f != "avgblur=sizeX=49:sizeY=1:enable='lt(t,0.120)+gt(t,2.880)'" {
		t.Fatalf("whip filter %q", f)
	}
	if f := whipFilter(scenes[0], 1080); !strings.Contains(f, "gt(t,2.880)") || strings.Contains(f, "lt(t,") {
		t.Fatalf("hook whip %q", f)
	}
	plain := plainTransition(scenes[1])
	if plain.EnterFX != "" || plain.ExitFX != "" || plain.FadeIn != 0.12 || plain.FadeOut != 0.12 || whipFilter(plain, 1080) != "" {
		t.Fatalf("fallback %+v", plain)
	}
	if f := fadeFilters(plain); !strings.Contains(f, "fade=t=in") || !strings.Contains(f, "color=black") {
		t.Fatalf("fallback fades %q", f)
	}
	info := []AdScene{{Seconds: 3}, {Seconds: 3}}
	applyTransitions(info, StyleFor(DeliveryInfo))
	if info[1].FadeIn == 0 || info[1].EnterFX != "" {
		t.Fatalf("an explainer fades plainly %+v", info)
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
	for _, d := range []string{DeliveryAd, DeliveryUGC, DeliveryKids} {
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
