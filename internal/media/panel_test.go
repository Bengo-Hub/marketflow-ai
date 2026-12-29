package media

import (
	"context"
	"errors"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPanelLayout(t *testing.T) {
	tall, wide := image.Pt(720, 1280), image.Pt(1920, 1080)
	for _, c := range []struct {
		src, dst     image.Point
		video, panel image.Rectangle
	}{
		{tall, image.Pt(1920, 1080), image.Rect(1312, 0, 1920, 1080), image.Rect(0, 0, 1312, 1080)},
		{tall, image.Pt(1080, 1080), image.Rect(472, 0, 1080, 1080), image.Rect(0, 0, 472, 1080)},
		{wide, image.Pt(1080, 1920), image.Rect(0, 0, 1080, 608), image.Rect(0, 608, 1080, 1920)},
		{wide, image.Pt(1080, 1080), image.Rect(0, 0, 1080, 608), image.Rect(0, 608, 1080, 1080)},
	} {
		v, p, err := panelLayout(c.src, c.dst)
		if err != nil || v != c.video || p != c.panel {
			t.Errorf("%v in %v: video %v panel %v %v", c.src, c.dst, v, p, err)
		}
	}
	if _, _, err := panelLayout(tall, image.Pt(1080, 1920)); !errors.Is(err, ErrPanelShape) {
		t.Fatalf("same shape: %v", err)
	}
	if _, _, err := panelLayout(image.Point{}, wide); err == nil {
		t.Fatal("a video without a size")
	}
}

// White words stay readable on any brand colour, and marks in that colour stay visible.
func TestPanelColours(t *testing.T) {
	for _, c := range []color.RGBA{{0xff, 0xc1, 0x07, 0xff}, {0xff, 0xff, 0xff, 0xff}, {0x00, 0x80, 0x3c, 0xff}, {0x11, 0x11, 0x11, 0xff}, {}} {
		g := panelColour(c)
		if r := 1.05 / (relLuminance(g) + 0.05); r < 8 {
			t.Errorf("%v on %v: white contrast %.1f", c, g, r)
		}
		if spread := int(max(g.R, g.G, g.B)) - int(min(g.R, g.G, g.B)); muddy(c) && spread > 24 {
			t.Errorf("%v became a brown %v", c, g)
		}
		if l := lighter(g, g); (relLuminance(l)+0.05)/(relLuminance(g)+0.05) < 3 {
			t.Errorf("marks on %v do not stand out: %v", g, l)
		}
	}
}

// The words never run into the picture, and a small panel leaves the picture out.
func TestComposePanel(t *testing.T) {
	photo := image.NewRGBA(image.Rect(0, 0, 400, 400))
	for i := range photo.Pix {
		photo.Pix[i] = 0xff
	}
	o := Overlay{Headline: "Forever Bright Toothgel", CTA: "Order on WhatsApp", Accent: color.RGBA{0x00, 0x80, 0x3c, 0xff}}
	white := func(img *image.RGBA) (n int) {
		b := img.Bounds()
		for y := b.Dy() / 5; y < b.Dy()/2; y += 4 {
			for x := 0; x < b.Dx(); x += 4 {
				if c := img.RGBAAt(x, y); c.R > 250 && c.G > 250 && c.B > 250 {
					n++
				}
			}
		}
		return n
	}
	big, err := composePanel(image.Pt(1312, 1080), o, photo)
	if err != nil {
		t.Fatal(err)
	}
	if white(big) < 1000 {
		t.Fatal("the picture is missing on a large panel")
	}
	plain, err := composePanel(image.Pt(1312, 1080), o, nil)
	if err != nil || white(plain) > white(big)/4 {
		t.Fatalf("a panel without a picture has a card: %v", err)
	}
	if white(plain) == 0 {
		t.Fatal("without a picture the words stand in the middle, not at the foot")
	}
	if _, err := composePanel(image.Pt(1080, 472), o, photo); err != nil {
		t.Fatal(err)
	}
}

func TestReframeWithPanel(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	tid, vid := uuid.New(), uuid.NewString()
	src := filepath.Join(t.TempDir(), "v.mp4")
	if out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=360x640:rate=24:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", src).CombinedOutput(); err != nil {
		t.Fatalf("source: %v %s", err, out)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, src) }))
	defer srv.Close()
	store := &fileStore{dir: t.TempDir()}
	a := NewAssembler(store, nil, nil)
	link := srv.URL + "/marketflow/" + tid.String() + "/v.mp4"
	p := Panel{Overlay: Overlay{Headline: "Forever Bright Toothgel", CTA: "Order on WhatsApp"}}
	res, err := a.ReframeWithPanel(context.Background(), tid, vid, link, "1920x1080", nil, p)
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 1920 || res.Height != 1080 || res.Bytes == 0 || !strings.HasSuffix(res.Key, vid+"-1920x1080-panel.mp4") {
		t.Fatalf("result %+v", res)
	}
	w, h, err := a.probeSize(context.Background(), store.got)
	if err != nil || w != 1920 || h != 1080 {
		t.Fatalf("size %dx%d %v", w, h, err)
	}
	if s, err := a.probeSeconds(context.Background(), store.got); err != nil || s < 1.8 || s > 2.4 {
		t.Fatalf("length %.2f %v", s, err)
	}
	if b, _ := runReport(context.Background(), ff, store.got); !strings.Contains(string(b), "Audio:") {
		t.Fatal("the sound is gone")
	}
	// Another business's video, the shape it already has, and a panel without words are refused.
	if _, err := a.ReframeWithPanel(context.Background(), uuid.New(), vid, link, "1920x1080", nil, p); !errors.Is(err, ErrReframeSource) {
		t.Fatalf("another business: %v", err)
	}
	if _, err := a.ReframeWithPanel(context.Background(), tid, vid, link, "1080x1920", nil, p); !errors.Is(err, ErrPanelShape) {
		t.Fatalf("same shape: %v", err)
	}
	if _, err := a.ReframeWithPanel(context.Background(), tid, vid, link, "1920x1080", nil, Panel{}); err == nil {
		t.Fatal("a panel without words")
	}
}
