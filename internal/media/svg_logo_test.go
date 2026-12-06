package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

const testSVG = `<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" width="120" height="40"><rect width="120" height="40" fill="#e33"/></svg>`

func TestIsSVG(t *testing.T) {
	cases := []struct {
		ct   string
		body string
		want bool
	}{
		{"image/svg+xml", "", true},
		{"application/octet-stream", testSVG, true},
		{"text/plain", "  <svg xmlns='x'></svg>", true},
		{"image/png", "\x89PNG\r\n", false},
		{"text/html", "<html><body>not an svg</body></html>", false},
	}
	for _, c := range cases {
		if got := isSVG(c.ct, []byte(c.body)); got != c.want {
			t.Errorf("isSVG(%q, %q) = %v, want %v", c.ct, c.body, got, c.want)
		}
	}
}

// fakePNG is a 4x2 red PNG.
func fakePNG(t *testing.T) []byte {
	img := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for x := 0; x < 4; x++ {
		for y := 0; y < 2; y++ {
			img.Set(x, y, color.RGBA{R: 230, A: 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestSVGLogoIsDrawnThroughTheNextRasteriser(t *testing.T) {
	old := svgRasterisers
	defer func() { svgRasterisers = old }()
	pngData := fakePNG(t)
	var tried []string
	svgRasterisers = []func(context.Context, []byte, int) ([]byte, error){
		func(context.Context, []byte, int) ([]byte, error) {
			tried = append(tried, "rsvg")
			return nil, errors.New("not installed")
		},
		func(_ context.Context, svg []byte, w int) ([]byte, error) {
			tried = append(tried, "ffmpeg")
			if !bytes.Contains(svg, []byte("<svg")) || w != svgRasterWidth {
				t.Errorf("the rasteriser got %d bytes at width %d", len(svg), w)
			}
			return pngData, nil
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(testSVG))
	}))
	defer srv.Close()
	p := &Posters{fetch: srv.Client()}
	img, err := p.download(context.Background(), srv.URL+"/logo.svg")
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 4 || b.Dy() != 2 {
		t.Fatalf("got a %v image", b)
	}
	if len(tried) != 2 {
		t.Fatalf("tried %v; want rsvg then ffmpeg", tried)
	}
}

func TestSVGLogoWithNoRasteriserIsSkipped(t *testing.T) {
	old := svgRasterisers
	defer func() { svgRasterisers = old }()
	svgRasterisers = []func(context.Context, []byte, int) ([]byte, error){
		func(context.Context, []byte, int) ([]byte, error) { return nil, errors.New("not installed") },
	}
	if _, err := decodeSVG(context.Background(), []byte(testSVG)); !errors.Is(err, errNoSVGRasteriser) {
		t.Fatalf("err = %v; want errNoSVGRasteriser so the logo is skipped", err)
	}
	if _, err := decodeSVG(context.Background(), bytes.Repeat([]byte("a"), maxSVGBytes+1)); err == nil {
		t.Fatal("an oversized SVG must be refused")
	}
}

func TestPNGLogoStillDecodes(t *testing.T) {
	pngData := fakePNG(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngData)
	}))
	defer srv.Close()
	p := &Posters{fetch: srv.Client()}
	if _, err := p.download(context.Background(), srv.URL); err != nil {
		t.Fatalf("a PNG logo must decode as before: %v", err)
	}
}
