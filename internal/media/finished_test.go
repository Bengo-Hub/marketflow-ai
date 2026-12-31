package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const posterReply = `{"keep":[
 {"what":"logo","box":[5,210,215,420]},
 {"what":"outside","box":[1200,1300,1400,1500]},
 {"what":"line","box":[500,100,501,900]},
 {"what":"tooth gel","box":[950,650,110,420]}],
 "motion":"The aloe leaves on the left sway gently (as if a window is open) \u2014 the mint moves a little. The daylight shifts slowly. The logo, the words and the products stay still and sharp."}`

func TestReadPosterBoxesAndMotion(t *testing.T) {
	var asked string
	call := func(_ context.Context, system, user string, images []string) (string, string, float64, error) {
		asked = user
		if len(images) != 1 || !strings.HasPrefix(images[0], "data:image/jpeg;base64,") {
			t.Fatalf("the poster was not sent: %d pictures", len(images))
		}
		return posterReply, "gemini/x", 0.001, nil
	}
	got, err := ReadPoster(context.Background(), call, image.NewRGBA(image.Rect(0, 0, 40, 30)), PosterBrief{Business: "Glow", Offering: "Personal Care Pack"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, "Personal Care Pack") || !strings.Contains(asked, "Glow") {
		t.Fatalf("the brief did not reach the model: %q", asked)
	}
	if len(got.Keep) != 2 {
		t.Fatalf("keep = %+v, want the logo and the product only", got.Keep)
	}
	// The model gives top, left, bottom, right in thousandths; a flipped box is put right.
	if k := got.Keep[0]; k.X0 != 0.21 || k.Y0 != 0.005 || k.X1 != 0.42 || k.Y1 != 0.215 {
		t.Fatalf("logo = %+v", k)
	}
	if k := got.Keep[1]; k.Y0 != 0.11 || k.Y1 != 0.95 || k.X0 != 0.42 || k.X1 != 0.65 {
		t.Fatalf("product = %+v", k)
	}
	if strings.ContainsAny(got.Motion, "()[]\u2014\u2013") || !strings.HasPrefix(got.Motion, "The aloe leaves") {
		t.Fatalf("motion = %q", got.Motion)
	}
	if got.CostUSD != 0.001 || got.Model != "gemini/x" {
		t.Fatalf("model and cost = %+v", got)
	}
}

func TestReadPosterWithoutPrintIsAnError(t *testing.T) {
	for _, reply := range []string{`no json`, `{"keep":[],"motion":"Leaves sway."}`, `{"keep":"all"}`} {
		call := func(context.Context, string, string, []string) (string, string, float64, error) {
			return reply, "m", 0, nil
		}
		if _, err := ReadPoster(context.Background(), call, image.NewRGBA(image.Rect(0, 0, 4, 4)), PosterBrief{}); !errors.Is(err, ErrPosterUnread) {
			t.Fatalf("%s: err = %v", reply, err)
		}
	}
	if _, err := ReadPoster(context.Background(), nil, image.NewRGBA(image.Rect(0, 0, 4, 4)), PosterBrief{}); !errors.Is(err, ErrPosterUnread) {
		t.Fatalf("no model: err = %v", err)
	}
}

// A finished poster's prompt keeps its words and never moves the camera; a clean scene's prompt
// still bans text.
func TestFinishedPromptKeepsTheWords(t *testing.T) {
	_, in, err := clipInput(Route{Key: "fal/kling-v3-pro"}, ClipRequest{Finished: true, Seconds: 5,
		Prompt: "The mint leaves sway. The camera pushes in slowly. The daylight shifts."})
	if err != nil {
		t.Fatal(err)
	}
	p, neg := in["prompt"].(string), in["negative_prompt"].(string)
	if strings.Contains(p, "No text") || strings.Contains(p, "pushes in") || !strings.Contains(p, "mint leaves sway") || !strings.Contains(p, "printed word stays") {
		t.Fatalf("prompt = %q", p)
	}
	if strings.Contains(neg, "text, letters") || !strings.Contains(neg, "camera movement") {
		t.Fatalf("negative prompt = %q", neg)
	}
	if got := finishedPrompt("Slow zoom in."); strings.HasPrefix(got, ".") || !strings.Contains(got, "sway very gently") {
		t.Fatalf("a prompt with only camera words = %q", got)
	}
	if _, in, _ = clipInput(Route{Key: "fal/kling-v3-pro"}, ClipRequest{Seconds: 5, Prompt: "Steam rises"}); !strings.Contains(in["prompt"].(string), "No text") {
		t.Fatalf("a clean scene lost the ban on text: %v", in["prompt"])
	}
}

// The slow push ends on a part of the frame that still holds every kept part.
func TestPushNeverCutsAKeptPart(t *testing.T) {
	cases := [][]KeepBox{
		{{X0: 0.245, Y0: 0.003, X1: 0.9, Y1: 0.95}},                                // the logo touches the top
		{{X0: 0.3, Y0: 0.3, X1: 0.6, Y1: 0.6}},                                     // room on every side
		{{X0: 0, Y0: 0, X1: 1, Y1: 1}},                                             // no room at all
		{{X0: 0.0, Y0: 0.8, X1: 0.2, Y1: 1}, {X0: 0.7, Y0: 0.1, X1: 0.9, Y1: 0.4}}, // two corners
	}
	for i, keep := range cases {
		e := pushTo(keep, 1920, 1080)
		if w, h := e.X1-e.X0, e.Y1-e.Y0; w < 1/maxPush-1e-9 || w > 1+1e-9 || w-h > 1e-9 || h-w > 1e-9 {
			t.Fatalf("case %d: window %+v is not the frame's shape", i, e)
		}
		if e.X0 < -1e-9 || e.Y0 < -1e-9 || e.X1 > 1+1e-9 || e.Y1 > 1+1e-9 {
			t.Fatalf("case %d: window %+v leaves the frame", i, e)
		}
		for _, k := range keep {
			if k.X0 < e.X0-1e-9 || k.Y0 < e.Y0-1e-9 || k.X1 > e.X1+1e-9 || k.Y1 > e.Y1+1e-9 {
				t.Fatalf("case %d: %+v is cut by %+v", i, k, e)
			}
		}
	}
}

func TestKeepLayerShowsOnlyTheKeptParts(t *testing.T) {
	frame := image.NewRGBA(image.Rect(0, 0, 400, 300))
	draw.Draw(frame, frame.Bounds(), image.NewUniform(color.RGBA{200, 10, 10, 255}), image.Point{}, draw.Src)
	l := keepLayer(frame, []KeepBox{{X0: 0.25, Y0: 0.25, X1: 0.5, Y1: 0.5}})
	if c := l.NRGBAAt(150, 110); c.A != 255 || c.R != 200 {
		t.Fatalf("inside = %+v", c)
	}
	if c := l.NRGBAAt(300, 250); c.A != 0 {
		t.Fatalf("outside = %+v", c)
	}
	if c := l.NRGBAAt(207, 110); c.A == 0 || c.A == 255 {
		t.Fatalf("the edge is hard: %+v", c)
	}
}

// The poster laid back over a widened frame is itself in the middle, and a frame that shows
// another picture is told apart.
func TestPosterStaysItselfInAWidenedFrame(t *testing.T) {
	size := image.Pt(192, 108)
	inner := fitInside(144, 99, size)
	if inner.Dy() != 108 || inner.Dx() < 156 || inner.Dx() > 158 || inner.Min.X != (192-inner.Dx())/2 {
		t.Fatalf("inner = %v", inner)
	}
	pad, frame, other := image.NewRGBA(image.Rect(0, 0, 192, 108)), image.NewRGBA(image.Rect(0, 0, 192, 108)), image.NewRGBA(image.Rect(0, 0, 192, 108))
	draw.Draw(pad, pad.Bounds(), image.NewUniform(color.RGBA{100, 100, 100, 255}), image.Point{}, draw.Src)
	draw.Draw(frame, frame.Bounds(), image.NewUniform(color.RGBA{110, 100, 100, 255}), image.Point{}, draw.Src)
	draw.Draw(other, other.Bounds(), image.NewUniform(color.RGBA{250, 250, 250, 255}), image.Point{}, draw.Src)
	if d := seamDifference(frame, pad, inner); d > sameFrame {
		t.Fatalf("nearly the same picture: difference %v", d)
	}
	if d := seamDifference(other, pad, inner); d <= sameFrame {
		t.Fatalf("another picture: difference %v", d)
	}
	// Only one side fails to continue the poster.
	lopsided := image.NewRGBA(frame.Bounds())
	draw.Draw(lopsided, lopsided.Bounds(), frame, image.Point{}, draw.Src)
	draw.Draw(lopsided, image.Rect(150, 0, 192, 108), image.NewUniform(color.RGBA{250, 250, 250, 255}), image.Point{}, draw.Src)
	if d := seamDifference(lopsided, pad, inner); d <= sameFrame {
		t.Fatalf("one side is another picture: difference %v", d)
	}
	// 30 December 2026: the model moved the products in the middle, which the poster covers again.
	moved := image.NewRGBA(frame.Bounds())
	draw.Draw(moved, moved.Bounds(), frame, image.Point{}, draw.Src)
	draw.Draw(moved, image.Rect(40, 10, 150, 98), image.NewUniform(color.RGBA{250, 250, 250, 255}), image.Point{}, draw.Src)
	if d := seamDifference(moved, pad, inner); d > sameFrame {
		t.Fatalf("a changed middle under the poster counts: difference %v", d)
	}
	layPoster(frame, pad, inner)
	if c := frame.RGBAAt(96, 54); c.R != 100 {
		t.Fatalf("middle = %+v", c)
	}
	if c := frame.RGBAAt(2, 54); c.R != 110 {
		t.Fatalf("drawn side = %+v", c)
	}
	// The poster reaches the top of the frame, so its top edge does not fade.
	if c := frame.RGBAAt(96, 0); c.R != 100 {
		t.Fatalf("top edge = %+v", c)
	}
}

// finishedStore keeps clips on disk and pictures in memory.
type finishedStore struct {
	fileStore
	memStore
}

// A finished poster of another shape whose sides cannot be drawn keeps its own shape, and its kept
// part shows the poster's own pixels at the end of the clip. Needs ffmpeg.
func TestFinishedPosterMovesWithItsPrintUntouched(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	f := newFakeProviders(t)
	poster := image.NewRGBA(image.Rect(0, 0, 720, 494))
	draw.Draw(poster, poster.Bounds(), image.NewUniform(color.RGBA{230, 230, 230, 255}), image.Point{}, draw.Src)
	draw.Draw(poster, image.Rect(216, 148, 504, 346), image.NewUniform(color.RGBA{180, 20, 30, 255}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, poster); err != nil {
		t.Fatal(err)
	}
	f.scene = buf.Bytes()
	src := filepath.Join(t.TempDir(), "src.mp4")
	if out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:size=720x496:rate=24:duration=6",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", src).CombinedOutput(); err != nil {
		t.Fatalf("make test clip: %v %s", err, out)
	}
	f.clip, _ = os.ReadFile(src)
	store := &finishedStore{fileStore: fileStore{dir: t.TempDir()}}
	posters := NewPosters(keysFor("fal"), store, nil)
	c := NewClips(keysFor("fal"), store, posters, nil)
	reads := 0
	c.WithReader(func(context.Context, string, string, []string) (string, string, float64, error) {
		reads++
		return `{"keep":[{"what":"badge","box":[300,300,700,700]}],"motion":"The curtain sways."}`, "gemini/x", 0.002, nil
	})
	res, err := c.Make(context.Background(), ClipRequest{TenantID: uuid.New(), VersionID: "v1", SceneURL: f.srv.URL + "/scene.png",
		Format: "1920x1080", Seconds: 4, Finished: true, Overlay: Overlay{Headline: "Never drawn"}})
	if err != nil {
		t.Fatal(err)
	}
	if reads != 1 {
		t.Fatalf("the poster was read %d times, want once when no kept parts came with the request", reads)
	}
	if res.Width != 720 || res.Height != 494 {
		t.Fatalf("size = %dx%d, want the poster's own shape", res.Width, res.Height)
	}
	in := f.inputs["fal-ai/minimax/hailuo-2.3-fast/standard/image-to-video"]
	if in == nil || !strings.Contains(in["prompt"].(string), "curtain sways") || !strings.HasSuffix(in["image_url"].(string), "v1-frame.jpg") {
		t.Fatalf("clip input = %v", in)
	}
	shot := filepath.Join(t.TempDir(), "last.jpg")
	if out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-y", "-ss", "3.8", "-i", store.got, "-frames:v", "1", "-q:v", "2", shot).CombinedOutput(); err != nil {
		t.Fatalf("last frame: %v %s", err, out)
	}
	raw, err := os.Open(shot)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	img, err := jpeg.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	near := func(x, y int, want color.RGBA) bool {
		r, g, b, _ := img.At(x, y).RGBA()
		d := func(v uint32, w uint8) int { return max(int(v>>8)-int(w), int(w)-int(v>>8)) }
		return d(r, want.R) < 25 && d(g, want.G) < 25 && d(b, want.B) < 25
	}
	if !near(360, 247, color.RGBA{180, 20, 30, 255}) {
		t.Fatalf("the badge changed: %v", img.At(360, 247))
	}
	if !near(40, 40, color.RGBA{0, 0, 255, 255}) {
		t.Fatalf("the scene around it is not the moving clip: %v", img.At(40, 40))
	}
}
