package media

import (
	"context"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func (s *fileStore) PutAd(_ context.Context, tenantID uuid.UUID, versionID, path string) (string, string, int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", 0, err
	}
	s.got = filepath.Join(s.dir, versionID+"-ad.mp4")
	if err := os.WriteFile(s.got, b, 0o600); err != nil {
		return "", "", 0, err
	}
	key := "marketflow/" + tenantID.String() + "/video-drafts/ads/" + versionID + ".mp4"
	return key, "https://media.example/" + key, int64(len(b)), nil
}

// Lines break at sentence ends and after four words, hold until the next line,
// and never flash for less than the minimum.
func TestCaptionLines(t *testing.T) {
	var words []WordTiming
	for i, w := range strings.Fields("Soft skin all week long. Order shea butter on WhatsApp today!") {
		words = append(words, WordTiming{Text: w, Start: float64(i) * 0.3, End: float64(i)*0.3 + 0.25})
	}
	lines := CaptionLines(words)
	got := make([]string, len(lines))
	for i, l := range lines {
		got[i] = l.Text
	}
	want := []string{"Soft skin all week", "long.", "Order shea butter on", "WhatsApp today!"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q", got)
	}
	for i := 0; i+1 < len(lines); i++ {
		if lines[i].End != lines[i+1].Start {
			t.Fatalf("line %d does not hold until the next: %+v", i, lines)
		}
	}
	if l := CaptionLines([]WordTiming{{Text: "Hi", Start: 1, End: 1.1}}); l[0].End-l[0].Start < captionMinSeconds {
		t.Fatalf("too short: %+v", l)
	}
	// Fast speech: a line also ends before it runs past captionMaxSeconds.
	fast := CaptionLines(estimateWords("Soft skin all week long", 2.5))
	if len(fast) < 2 {
		t.Fatalf("a 2.5 s run of five words must split: %+v", fast)
	}
}

// Captions are white on a dark box (spoken and scene captions, at the left) or with a black
// outline (intro and AI note), at most two lines, inside Meta's 9:16 safe zone and low in it
// (J7: never over a presenter's face): the AI note at the zone's bottom, the spoken words just
// above it, the scene captions and the intro above those, none of them above 40%.
func TestCaptionsStayInTheSafeBand(t *testing.T) {
	intro := func(format, text string) (*image.RGBA, error) {
		return ComposeIntro(format, IntroCard{Brand: "Amani Shea", Theme: text})
	}
	lay, err := layoutFor("1080x1920", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		draw   func(string, string) (*image.RGBA, error)
		y0, y1 int
	}{
		{"spoken", ComposeCaption, lay.SceneBottom, lay.CaptionBottom},
		{"scene", ComposeSceneCaption, 1920 * 40 / 100, lay.SceneBottom},
		{"intro", intro, 1920 * 40 / 100, lay.SceneBottom},
		// The note is one short line (aiNote), the longest being the Swahili one.
		{"ai note", func(f, _ string) (*image.RGBA, error) { return ComposeNote(f, aiNote(AdPresenter, "sw")) }, lay.CaptionBottom, lay.Safe.Max.Y - 20},
	} {
		img, err := c.draw("1080x1920", "Order shea butter today and get free delivery across Kisumu town")
		if err != nil {
			t.Fatal(err)
		}
		white, black := 0, 0
		b := img.Bounds()
		for y := 0; y < b.Dy(); y++ {
			for x := 0; x < b.Dx(); x++ {
				px := img.RGBAAt(x, y)
				if px.A == 0 {
					continue
				}
				if y < c.y0 || y >= c.y1+20 || x < 1080/6-20 || x > 1080*5/6+20 {
					t.Fatalf("%s caption drawn outside the safe band at %d,%d", c.name, x, y)
				}
				if px.R > 240 && px.G > 240 && px.B > 240 {
					white++
				} else if px.R < 15 && px.G < 15 && px.B < 15 {
					black++
				}
			}
		}
		if white == 0 || black == 0 {
			t.Fatalf("%s caption: white %d, outline %d", c.name, white, black)
		}
	}
}

// Every presenter ad carries the AI note in its language; a template ad of the owner's own photos
// does not.
func TestAINote(t *testing.T) {
	if aiNote(AdPresenter, "en") != "AI-generated" || aiNote(AdPresenterPremium, "sw") != "Imetengenezwa kwa AI" {
		t.Fatal("presenter ads carry the note in their language")
	}
	if aiNote(AdTemplate, "en") != "" || aiNote("", "en") != "" {
		t.Fatal("template ads carry no note")
	}
}

// Owner 2026-11-14: the on-screen AI note is the owner's choice. The zero request keeps it; an
// owner who turned the label off gets no note on a presenter ad.
func TestAdAINoteHonoursTheOwnersChoice(t *testing.T) {
	if adAINote(AdRequest{Kind: AdPresenter, Language: "sw"}) != "Imetengenezwa kwa AI" {
		t.Fatal("the label is on unless the owner turns it off")
	}
	if adAINote(AdRequest{Kind: AdPresenter, Language: "en", NoAILabel: true}) != "" {
		t.Fatal("no note when the owner turned the label off")
	}
	if adAINote(AdRequest{Kind: AdTemplate, Language: "en"}) != "" {
		t.Fatal("template ads still carry no note")
	}
}

func TestAssembleValidates(t *testing.T) {
	a := NewAssembler(&fileStore{dir: t.TempDir()}, nil, nil)
	a.ffmpeg = "ffmpeg" // validation runs before ffmpeg is used
	for _, req := range []AssembleRequest{
		{Format: "800x600", Scenes: []AdScene{{ImageURL: "https://x/a.png", Seconds: 2}}},
		{Format: "1080x1350"},
		{Format: "1080x1350", Scenes: []AdScene{{ImageURL: "https://x/a.png", VideoURL: "https://x/a.mp4", Seconds: 2}}},
		{Format: "1080x1350", Scenes: []AdScene{{ImageURL: "file:///etc/passwd", Seconds: 2}}},
		{Format: "1080x1350", Scenes: []AdScene{{ImageURL: "https://x/a.png", Seconds: 0.5}}},
		{Format: "1080x1350", Scenes: []AdScene{{ImageURL: "https://x/a.png", Seconds: 61}}},
		{Format: "1080x1350", Scenes: []AdScene{{ImageURL: "https://x/a.png", Seconds: 2, StartAt: 1}}},
	} {
		if _, err := a.Make(context.Background(), req); err == nil {
			t.Errorf("accepted %+v", req)
		}
	}
	a.ffmpeg = ""
	if _, err := a.Make(context.Background(), AssembleRequest{}); !errors.Is(err, ErrNoFFmpeg) {
		t.Fatalf("no ffmpeg: %v", err)
	}
}

// A clip scene and a still scene, a voice-over with music, captions and an end
// card make one 1080x1920 ad of the scenes' length, H.264 with AAC. Needs ffmpeg.
func TestAssembleMakesTheAd(t *testing.T) {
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
	// The clip is shorter than its scene, so its last frame must be held.
	files := map[string]string{
		"/clip.mp4": mk("clip.mp4", "-f", "lavfi", "-i", "testsrc=size=720x1280:rate=24:duration=2", "-c:v", "libx264", "-pix_fmt", "yuv420p"),
		// WebP, as on the website: its decoder's timing once broke the overlays.
		"/still.webp": mk("still.webp", "-f", "lavfi", "-i", "testsrc=size=1200x1200:duration=1", "-frames:v", "1", "-c:v", "libwebp"),
		"/voice.mp3":  mk("voice.mp3", "-f", "lavfi", "-i", "sine=frequency=440:duration=3", "-c:a", "libmp3lame"),
		"/music.mp3":  mk("music.mp3", "-f", "lavfi", "-i", "sine=frequency=220:duration=10", "-c:a", "libmp3lame"),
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

	store := &fileStore{dir: t.TempDir()}
	a := NewAssembler(store, nil, nil)
	res, err := a.Make(context.Background(), AssembleRequest{
		TenantID: uuid.New(), VersionID: "ad1", Format: "1080x1920",
		// The landscape-style clip is fitted over a blurred fill, from 0.5 s in. The
		// voice runs into the still, so captions must show over the last scene too.
		Scenes:   []AdScene{{VideoURL: srv.URL + "/clip.mp4", Seconds: 3, StartAt: 0.5, Fit: true}, {ImageURL: srv.URL + "/still.webp", Seconds: 6}},
		VoiceURL: srv.URL + "/voice.mp3", MusicURL: srv.URL + "/music.mp3",
		Words: estimateWords("Soft skin all week. Order shea butter today.", 5), Captions: true,
		EndCard: &Overlay{Headline: "Shea butter", Price: "KES 850", CTA: "Order on WhatsApp"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Seconds != 9 || res.Width != 1080 || res.Height != 1920 || res.SHA256 == "" || res.CaptionLines < 2 ||
		!strings.HasSuffix(res.Key, "/video-drafts/ads/ad1.mp4") {
		t.Fatalf("result = %+v", res)
	}
	probe, _ := exec.Command(ff, "-hide_banner", "-i", store.got).CombinedOutput()
	s := string(probe)
	for _, want := range []string{"1080x1920", "h264", "aac", "30 fps", "Duration: 00:00:09.0"} {
		if !strings.Contains(s, want) {
			t.Fatalf("stored ad lacks %q:\n%s", want, s)
		}
	}

	// Real frames, not just the container: probing size and duration let a
	// broken overlay clock and a frozen push-in pass before.
	frame := func(at string) image.Image {
		t.Helper()
		p := filepath.Join(dir, "f"+at+".png")
		if out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-y", "-i", store.got, "-ss", at, "-frames:v", "1", p).CombinedOutput(); err != nil {
			t.Fatalf("frame at %s: %v %s", at, err, out)
		}
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		img, err := png.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		return img
	}
	rgb := func(img image.Image, x, y int) (int, int, int) {
		r, g, b, _ := img.At(x, y).RGBA()
		return int(r >> 8), int(g >> 8), int(b >> 8)
	}
	// The spoken words are captioned small at the bottom of the Reels safe zone (2026-12-08):
	// white letters between the scene captions and the AI note, where the test pattern has no
	// white. The band comes from the layout so the test follows the zone's settings.
	lay, err := layoutFor("1080x1920", nil)
	if err != nil {
		t.Fatal(err)
	}
	f45, white := frame("4.5"), 0
	for y := lay.SceneBottom; y < lay.CaptionBottom; y += 2 {
		for x := lay.Safe.Min.X; x < lay.Safe.Max.X; x += 2 {
			if r, g, b := rgb(f45, x, y); r > 225 && g > 225 && b > 225 {
				white++
			}
		}
	}
	if white < 300 {
		t.Fatalf("no caption in the lower third at 4.5 s (%d white points)", white)
	}
	// The still moves: the same spot differs between two moments of the push-in.
	a1, a2 := frame("3.3"), frame("5.7")
	diff := 0
	for y := 200; y < 400; y += 10 {
		for x := 200; x < 880; x += 10 {
			r1, g1, b1 := rgb(a1, x, y)
			r2, g2, b2 := rgb(a2, x, y)
			diff += abs(r1-r2) + abs(g1-g2) + abs(b1-b2)
		}
	}
	if diff < 2000 {
		t.Fatalf("the still does not move (difference %d)", diff)
	}
	// The end card's price chip (accent purple) in the last seconds, under the headline, inside
	// the end card's part of the safe zone.
	f84, chip := frame("8.4"), false
	for y := lay.EndCard.Min.Y; y < lay.EndCard.Max.Y && !chip; y += 5 {
		for x := lay.EndCard.Min.X; x < lay.EndCard.Max.X && !chip; x += 20 {
			chip = isAccentPurple(rgb(f84, x, y))
		}
	}
	if !chip {
		t.Fatal("no end card price chip at 8.4 s")
	}
}

// isAccentPurple is the end card's price chip colour, about (110, 38, 216) after encoding. The
// red floor keeps the test pattern's pure blue bars (0, 0, 250) from passing for it.
func isAccentPurple(r, g, b int) bool {
	return r >= 60 && b >= 150 && g <= 110 && b >= r+40
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Spoken captions start at the safe band's left edge, YouTube style, not centred.
func TestCaptionsSitAtTheLeft(t *testing.T) {
	img, err := ComposeCaption("1080x1920", "Hi")
	if err != nil {
		t.Fatal(err)
	}
	minX := img.Bounds().Dx()
	b := img.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			if img.RGBAAt(x, y).A != 0 && x < minX {
				minX = x
			}
		}
	}
	if minX > 1080/6 {
		t.Fatalf("a short caption starts at x=%d; want it at the left edge of the safe band (%d)", minX, 1080/6)
	}
}
