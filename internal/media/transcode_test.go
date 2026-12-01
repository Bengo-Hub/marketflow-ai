package media

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestFitWithinKeepsShapeAndNeverUpscales(t *testing.T) {
	for _, c := range []struct{ w, h, tw, th int }{
		{3840, 2160, 1920, 1080}, // 4K landscape to 1080p
		{2160, 3840, 1080, 1920}, // 4K portrait
		{1280, 720, 1280, 720},   // smaller: kept
		{1440, 1440, 1080, 1080}, // square: the short side bounds it
		{1081, 1921, 1080, 1918}, // odd sizes come out even
	} {
		if tw, th := fitWithin(c.w, c.h); tw != c.tw || th != c.th {
			t.Errorf("fitWithin(%d,%d) = %dx%d, want %dx%d", c.w, c.h, tw, th, c.tw, c.th)
		}
	}
}

// deletingStore records the deleted original.
type deletingStore struct {
	fileStore
	deleted string
}

func (d *deletingStore) DeleteKey(_ context.Context, key string) error {
	d.deleted = key
	return nil
}

// A 4K-tall phone clip comes back within 1080p, in the same shape, at 30 fps, and its
// original is deleted. A link outside the tenant's uploads is refused. Needs ffmpeg.
func TestTranscodeUpload(t *testing.T) {
	ff := ffmpegOrSkip(t)
	dir := t.TempDir()
	src := makeMedia(t, ff, dir, "phone.mp4",
		"-f", "lavfi", "-i", "testsrc=size=1440x2560:rate=60:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest")
	tid := uuid.New()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, src) }))
	defer srv.Close()
	store := &deletingStore{fileStore: fileStore{dir: t.TempDir()}}
	a := NewAssembler(store, nil, nil).WithThreads(2)
	version := uuid.NewString()
	sourceKey := "marketflow/" + tid.String() + "/video-sources/" + version + ".mp4"
	res, err := a.Transcode(context.Background(), tid, version, srv.URL+"/"+sourceKey, sourceKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 1080 || res.Height != 1920 || res.Bytes <= 0 || store.deleted != sourceKey {
		t.Fatalf("result %+v, deleted %q", res, store.deleted)
	}
	probe, _ := exec.Command(ff, "-hide_banner", "-i", store.got).CombinedOutput()
	for _, want := range []string{"1080x1920", "h264", "aac", "30 fps"} {
		if !strings.Contains(string(probe), want) {
			t.Fatalf("encoded upload lacks %q:\n%s", want, probe)
		}
	}
	other := "marketflow/" + uuid.NewString() + "/video-sources/x.mp4"
	if _, err := a.Transcode(context.Background(), tid, version, srv.URL+"/"+sourceKey, other, nil); err == nil {
		t.Fatal("another business's original was accepted")
	}
}
