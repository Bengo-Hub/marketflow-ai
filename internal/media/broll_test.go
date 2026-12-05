package media

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

// Only a picture with no people, product, brand or place is generic; in doubt it is not.
func TestGenericBRoll(t *testing.T) {
	generic := []string{
		"Sky time-lapse, clouds rolling over at dusk",
		"Rain on a window at night, soft bokeh behind",
		"Abstract warm light drifting slowly",
		"City traffic far away at night, lights streaking",
		"Waves rolling onto an empty shore. Slow motion.",
	}
	for _, v := range generic {
		if !GenericBRoll(v, "Amani Shea", "Kisumu") {
			t.Errorf("%q should be generic", v)
		}
	}
	notGeneric := map[string]string{
		"empty":         "",
		"no subject":    "A slow dolly forward",
		"person":        "A woman watching the rain on a window",
		"hands":         "Hands cupping rain water",
		"pronoun":       "Her window with rain outside",
		"product":       "The product glowing in soft light",
		"logo":          "Logo shimmering in abstract light",
		"shop":          "Rain on the shop window",
		"town word":     "Clouds over the town at dusk",
		"proper noun":   "Sunset over Kisumu bay",
		"capital place": "Clouds over Mount Kenya at dawn",
		"brand word":    "Shea light glowing at sunset",
		"digits":        "Sky time-lapse, 2026 sunrise",
		"quotes":        `Neon light spelling "open"`,
		"street":        "Rain on a busy street at night",
		"crowd":         "City lights over a crowd",
		"too long":      strings.Repeat("clouds drifting over the sky ", 12),
	}
	for name, v := range notGeneric {
		if GenericBRoll(v, "Amani Shea", "Kisumu") {
			t.Errorf("%s: %q should not be generic", name, v)
		}
	}
	if neutralBRoll(ScriptScene{Shot: ShotBRoll, Visual: "Rain on a window", Setting: "a salon in Kisumu"}) {
		t.Error("a scene with a setting brief is the business's own")
	}
	if neutralBRoll(ScriptScene{Shot: ShotProduct, Visual: "Rain on a window"}) || !neutralBRoll(ScriptScene{Shot: ShotBRoll, Visual: "Rain on a window"}) {
		t.Error("only b_roll is shared")
	}
}

func TestBRollKey(t *testing.T) {
	if brollSeconds(3) != 4 || brollSeconds(5) != 6 || brollSeconds(6) != 6 || brollSeconds(11) != MaxClipSeconds {
		t.Fatal("clip lengths")
	}
	k := brollKey("Rain on a  Window.", "1080x1920", "", 6)
	if k != brollKey("rain on a window", "1080x1920", TierStandard, 6) {
		t.Fatal("the key evens out case, spacing and the default tier")
	}
	for _, other := range []string{brollKey("rain on a window", "1080x1080", "", 6), brollKey("rain on a window", "1080x1920", TierPremium, 6),
		brollKey("rain on a window", "1080x1920", "", 8), libraryHash(LibrarySFX, "rain on a window|1080x1920|standard", 6)} {
		if other == k {
			t.Fatal("format, tier, length and kind each make a different clip")
		}
	}
}

// libSceneFiles is a served scene store with a platform library.
type libSceneFiles struct {
	*sceneFiles
	lib     map[string][]byte
	failPut bool
}

func (l *libSceneFiles) LibraryRead(_ context.Context, kind, hash string) ([]byte, bool) {
	d, ok := l.lib[kind+"/"+hash]
	return d, ok
}

func (l *libSceneFiles) LibraryPut(_ context.Context, kind, hash string, data []byte) error {
	if l.failPut {
		return errors.New("storage down")
	}
	l.lib[kind+"/"+hash] = data
	return nil
}

func (l *libSceneFiles) LibraryHas(_ context.Context, kind, hash string) bool {
	_, ok := l.lib[kind+"/"+hash]
	return ok
}

// A generic clip is kept in the library once and found by the next ad of any tenant; a scene that
// is not generic is never looked up or kept, and a library that cannot store only loses the reuse.
func TestBRollLibrary(t *testing.T) {
	files := &libSceneFiles{sceneFiles: newSceneFiles(t), lib: map[string][]byte{}}
	a := &Ads{files: files, logger: zap.NewNop()}
	req := AdRequest{Format: "1080x1920", Brand: "Amani Shea", Place: "Kisumu"}
	sc := ScriptScene{ID: "s2", Shot: ShotBRoll, Visual: "Rain on a window at night"}
	sp := ScenePlan{SceneID: "s2", Work: WorkClip, Frame: FrameGenerated, Seconds: 5}
	dir := t.TempDir()
	made := filepath.Join(dir, "made.mp4")
	if err := os.WriteFile(made, []byte("clip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !sharedBRoll(req, sc, sp) || a.brollInLibrary(context.Background(), req, sc, sp) {
		t.Fatal("a generic scene, not yet in the library")
	}
	a.keepBRoll(context.Background(), req, sc, sp, brollSeconds(clipSeconds(5)), made)
	if !a.brollInLibrary(context.Background(), req, sc, sp) {
		t.Fatal("the plan should find the kept clip")
	}
	got := filepath.Join(dir, "got.mp4")
	if !a.brollFromLibrary(context.Background(), req, sc, sp, clipSeconds(5), got) {
		t.Fatal("library hit")
	}
	if b, _ := os.ReadFile(got); string(b) != "clip" {
		t.Fatalf("copied %q", b)
	}
	// A longer scene than the kept clip is not served a short clip.
	if a.brollFromLibrary(context.Background(), req, sc, sp, 8, filepath.Join(dir, "long.mp4")) {
		t.Fatal("a clip shorter than the scene was reused")
	}
	// Not generic: the owner's photo, a branded frame, a person, a setting.
	for name, c := range map[string]struct {
		req AdRequest
		sc  ScriptScene
		sp  ScenePlan
	}{
		"owner photo": {req, sc, ScenePlan{Work: WorkClip, Frame: FramePhoto, Seconds: 5}},
		"cue words":   {AdRequest{Format: req.Format, CueWords: map[string]string{"s2": "SALE"}}, sc, sp},
		"banner":      {AdRequest{Format: req.Format, PlainStills: map[string]string{"s2": "https://x/plain.png"}}, sc, sp},
		"person":      {req, ScriptScene{ID: "s2", Shot: ShotBRoll, Visual: "A man by a rainy window"}, sp},
		"setting":     {req, ScriptScene{ID: "s2", Shot: ShotBRoll, Visual: "Rain on a window at night", Setting: "Kisumu"}, sp},
		"still":       {req, sc, ScenePlan{Work: WorkStill, Frame: FrameGenerated, Seconds: 5}},
	} {
		if sharedBRoll(c.req, c.sc, c.sp) {
			t.Errorf("%s should not be shared", name)
		}
	}
	// A store without a library and a library that cannot store never fail the scene.
	plain := &Ads{files: newSceneFiles(t), logger: zap.NewNop()}
	if plain.library() != nil || plain.brollFromLibrary(context.Background(), req, sc, sp, 5, got) || plain.brollInLibrary(context.Background(), req, sc, sp) {
		t.Fatal("no library")
	}
	plain.keepBRoll(context.Background(), req, sc, sp, 6, made)
	broken := &libSceneFiles{sceneFiles: newSceneFiles(t), lib: map[string][]byte{}, failPut: true}
	(&Ads{files: broken, logger: zap.NewNop()}).keepBRoll(context.Background(), req, sc, sp, 6, made)
	if len(broken.lib) != 0 {
		t.Fatal("a failed put kept nothing")
	}
}

// The music builds to the closing card: the script's scene moods when it names them, else the
// default build; a one-scene ad has no arc.
func TestMusicArc(t *testing.T) {
	if musicArc([]ScriptScene{{Mood: "calm"}}) != "" {
		t.Fatal("one scene, no arc")
	}
	if got := musicArc([]ScriptScene{{}, {}, {}}); got != defaultArc {
		t.Fatalf("default arc %q", got)
	}
	got := musicArc([]ScriptScene{{Mood: "Calm"}, {Mood: "calm"}, {Mood: " tense "}, {Mood: "warm."}})
	if got != "calm opening, then tense, warm release peaking at the closing card" {
		t.Fatalf("scene moods %q", got)
	}
	long := musicArc([]ScriptScene{{Mood: "calm"}, {Mood: "curious"}, {Mood: "tense"}, {Mood: "urgent"}, {Mood: "hopeful"}, {Mood: "warm"}})
	if !strings.HasPrefix(long, "calm opening") || !strings.Contains(long, "warm release") || strings.Count(long, ",") != maxArcMoods-1 {
		t.Fatalf("capped arc %q", long)
	}
	p := musicPrompt("warm, hopeful", DeliveryAd, "instrumental, no vocals", defaultArc)
	if p != "warm, hopeful, "+defaultArc+", instrumental, no vocals" {
		t.Fatalf("prompt %q", p)
	}
	if musicPrompt("upbeat", DeliveryAd, "instrumental", "") != "upbeat, instrumental" {
		t.Fatal("no arc keeps the old prompt")
	}
}
