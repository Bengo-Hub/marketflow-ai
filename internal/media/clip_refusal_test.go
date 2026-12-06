package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/ai"
)

// The 749a0f79 prompts were 2,106 and 2,217 characters; Hailuo takes 2,000.
func TestFitClipPromptKeepsTheSceneFirst(t *testing.T) {
	scene := "A Black Kenyan mother walks her young daughter along Oginga-Odinga Road. "
	cues := strings.Repeat("Kenyan roads: traffic drives on the left in right-hand-drive vehicles. ", 30)
	long := scene + cues + "No text."
	if utf8.RuneCountInString(long) <= 2000 {
		t.Fatal("the test prompt must be over the limit")
	}
	got := fitClipPrompt(long, 2000)
	if n := utf8.RuneCountInString(got); n > 2000 || !strings.HasPrefix(got, strings.TrimSpace(scene)) || !strings.HasSuffix(got, ".") {
		t.Fatalf("fitted %d chars: %q...", n, got[:80])
	}
	if fitClipPrompt("short.", 2000) != "short." || fitClipPrompt(long, 0) != long {
		t.Fatal("a prompt within its limit, or a route with no limit, is unchanged")
	}
	// One sentence too long is cut at a word.
	word := strings.Repeat("word ", 600)
	if got := fitClipPrompt(word, 2000); utf8.RuneCountInString(got) > 2000 || strings.HasSuffix(got, "wor") {
		t.Fatalf("cut %d chars ending %q", utf8.RuneCountInString(got), got[len(got)-5:])
	}
}

func TestFalRefusalReasonReachesTheError(t *testing.T) {
	body := `{"request_id":"r1","status":"ERROR","error":"Unexpected status code: 422",
		"payload":{"detail":[{"type":"string_too_long","loc":["body","prompt"],"msg":"String should have at most 2000 characters"}]}}`
	_, ok, _, msg := parseFalDelivery([]byte(body))
	if ok || !strings.Contains(msg, "prompt: String should have at most 2000 characters") {
		t.Fatalf("msg %q", msg)
	}
	if !isInputRefusal(msg, "") {
		t.Fatal("a 422 is an input refusal")
	}
	refused, why := inputRefused(&errJobFailed{provider: "fal", status: "refused", detail: msg})
	if !refused || !strings.Contains(why, "2000 characters") {
		t.Fatalf("refused %v %q", refused, why)
	}
	// A 422 answer to the submit or the result read counts too, with fal's detail as the reason.
	se := &ai.StatusError{Provider: "fal", Code: 422, Body: `{"detail":[{"loc":["body","image_url"],"msg":"Image too small"}]}`}
	if refused, why := inputRefused(fmt.Errorf("wrapped: %w", se)); !refused || why != "image_url: Image too small" {
		t.Fatalf("422 status: %v %q", refused, why)
	}
	// An outage and a safety refusal are not input refusals.
	for _, err := range []error{&ai.StatusError{Provider: "fal", Code: 503}, ErrContentRefused, errors.New("timeout")} {
		if refused, _ := inputRefused(err); refused {
			t.Fatalf("%v is not an input refusal", err)
		}
	}
	// The refusal never counts as an outage of the route.
	if ai.Retryable(&errJobFailed{provider: "fal", status: "refused", detail: msg}) {
		t.Fatal("a refused input must not trip the route's breaker")
	}
}

// A route that refused a job's input is not asked again for the job's next clip; another job asks
// it again. Clips over the limit are fitted first, so Hailuo never sees them.
func TestRefusedRouteIsSkippedForTheRestOfTheJob(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	f := newFakeProviders(t)
	src := filepath.Join(t.TempDir(), "src.mp4")
	if out, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=720x1280:rate=24:duration=6",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", src).CombinedOutput(); err != nil {
		t.Fatalf("make test clip: %v %s", err, out)
	}
	f.clip, _ = os.ReadFile(src)
	f.refuseFalPath = "hailuo"
	c := NewClips(keysFor("higgsfield", "fal"), &fileStore{dir: t.TempDir()}, nil, nil)
	const hailuo = "fal-ai/minimax/hailuo-2.3-fast/standard/image-to-video"
	req := ClipRequest{TenantID: uuid.New(), VersionID: "v1", SceneURL: f.srv.URL + "/scene.png", Format: "1080x1920", Seconds: 5,
		Prompt: "A mother and daughter walk to school. " + strings.Repeat("The street is busy with matatus. ", 80)}

	job := WithRefusalMemory(context.Background())
	for i := 0; i < 3; i++ {
		if _, rt, _, err := c.Animate(job, req, filepath.Join(t.TempDir(), "c.mp4")); err != nil || rt.Key == "fal/hailuo-2.3-fast" {
			t.Fatalf("clip %d: %v on %s", i, err, rt.Key)
		}
	}
	if n := f.calls[hailuo]; n != 1 {
		t.Fatalf("hailuo asked %d times in one job, want 1", n)
	}
	if p, _ := f.inputs[hailuo]["prompt"].(string); utf8.RuneCountInString(p) > 2000 {
		t.Fatalf("hailuo got a %d character prompt", utf8.RuneCountInString(p))
	}
	// A new job asks again: the refusal is about that job's input, not the route.
	if _, _, _, err := c.Animate(WithRefusalMemory(context.Background()), req, filepath.Join(t.TempDir(), "c.mp4")); err != nil {
		t.Fatal(err)
	}
	if n := f.calls[hailuo]; n != 2 {
		t.Fatalf("a new job asks hailuo again: %d calls", n)
	}
}
