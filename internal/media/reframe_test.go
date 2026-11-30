package media

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// A reframe job is its own kind, so it is never pushed to the version's render callback.
func TestReframeJobID(t *testing.T) {
	v := uuid.NewString()
	id := ReframeJobID(v, "1080x1920")
	if got, kind := JobVersion(id); got != v || kind != "reframe" {
		t.Fatalf("JobVersion(%q) = %q %q", id, got, kind)
	}
	if _, kind := JobVersion(v); kind != "render" {
		t.Fatalf("a render id must stay a render: %q", kind)
	}
}

// Only a link under this tenant's own storage prefix may be reframed.
func TestReframeSourceOK(t *testing.T) {
	tid := uuid.New()
	ok := "https://media.example/marketflow/" + tid.String() + "/video-drafts/ads/v.mp4"
	if err := reframeSourceOK(tid, ok); err != nil {
		t.Fatalf("own video refused: %v", err)
	}
	other := "https://media.example/marketflow/" + uuid.NewString() + "/video-drafts/ads/v.mp4"
	if err := reframeSourceOK(tid, other); !errors.Is(err, ErrReframeSource) {
		t.Fatalf("another tenant's video: %v", err)
	}
	for _, bad := range []string{"file:///etc/passwd", "ftp://x/" + tid.String() + "/a", "not a url"} {
		if err := reframeSourceOK(tid, bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// A 1920x1080 ad becomes a 1080x1920 copy of the same length and frame rate, with its audio,
// stored beside the ad as <version>-<format>.mp4. Needs ffmpeg.
func TestReframeLandscapeToVertical(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "ad.mp4")
	if out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=1920x1080:rate=30:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", src).CombinedOutput(); err != nil {
		t.Fatalf("make source: %v %s", err, out)
	}
	tid := uuid.New()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, src)
	}))
	defer srv.Close()

	store := &fileStore{dir: t.TempDir()}
	a := NewAssembler(store, nil, nil)
	version := uuid.NewString()
	res, err := a.Reframe(context.Background(), tid, version, srv.URL+"/marketflow/"+tid.String()+"/video-drafts/ads/x.mp4", "1080x1920", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 1080 || res.Height != 1920 || res.Bytes <= 0 || res.SHA256 == "" ||
		!strings.HasSuffix(res.Key, "/ads/"+version+"-1080x1920.mp4") {
		t.Fatalf("result = %+v", res)
	}
	probe, _ := exec.Command(ff, "-hide_banner", "-i", store.got).CombinedOutput()
	s := string(probe)
	for _, want := range []string{"1080x1920", "h264", "aac", "30 fps", "Duration: 00:00:02.0"} {
		if !strings.Contains(s, want) {
			t.Fatalf("reframed ad lacks %q:\n%s", want, s)
		}
	}
	if _, err := a.Reframe(context.Background(), tid, version, srv.URL+"/x.mp4", "999x1", nil, 0); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestVariantNameAndRate(t *testing.T) {
	if VariantName("1080x1920", 0) != "1080x1920" || VariantName("1080x1920", 16<<20) != "1080x1920-16mb" {
		t.Fatal("variant names")
	}
	// 16 MB over 60 s: 16777216*0.92*8/1000/60 = 2058 kbps in all, 1962 for the picture.
	if k := variantKbps(16<<20, 60); k != 1962 {
		t.Fatalf("kbps = %d", k)
	}
	// 1 MB cannot hold 90 s.
	if k := variantKbps(1<<20, 90); k != 0 {
		t.Fatalf("kbps = %d, want 0", k)
	}
}

// A noisy picture far over 1 MB comes back under the limit and is named for it. Needs ffmpeg.
func TestReframeFitsUnderTheSizeLimit(t *testing.T) {
	ff := ffmpegOrSkip(t)
	dir := t.TempDir()
	src := makeMedia(t, ff, dir, "noise.mp4",
		"-f", "lavfi", "-i", "nullsrc=size=1280x720:rate=30:duration=3,geq=random(1)*255:128:128",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=3",
		"-c:v", "libx264", "-preset", "ultrafast", "-crf", "10", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest")
	tid := uuid.New()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, src) }))
	defer srv.Close()
	store := &fileStore{dir: t.TempDir()}
	a := NewAssembler(store, nil, nil).WithThreads(2)
	version := uuid.NewString()
	res, err := a.Reframe(context.Background(), tid, version, srv.URL+"/marketflow/"+tid.String()+"/video-drafts/ads/x.mp4", "1080x1080", nil, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes > 1<<20 || !strings.HasSuffix(res.Key, "/ads/"+version+"-1080x1080-1mb.mp4") {
		t.Fatalf("result = %+v", res)
	}
	if _, err := a.Reframe(context.Background(), tid, version, srv.URL+"/marketflow/"+tid.String()+"/video-drafts/ads/x.mp4", "1080x1080", nil, 1000); err == nil {
		t.Fatal("a limit under 1 MB was accepted")
	}
}
