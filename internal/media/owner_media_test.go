package media

import (
	"context"
	"strings"
	"testing"
)

// An ad made from the owner's media animates the owner's product photos and b-roll, and keeps
// footage, end cards and screenshot scenes as they were; without Enhance nothing changes.
func TestEnhanceSceneTurnsOwnerPhotosIntoClips(t *testing.T) {
	req := AdRequest{Kind: AdTemplate, Enhance: true}
	photo := ScenePlan{Work: WorkStill, Frame: FramePhoto, Origin: OriginOffering, source: "https://x/p.jpg"}
	for name, c := range map[string]struct {
		shot   string
		sp     ScenePlan
		static bool
		want   string
	}{
		"product photo":    {ShotProduct, photo, false, WorkClip},
		"product scene":    {ShotProductScene, ScenePlan{Work: WorkStill, Frame: FrameGenerated, source: "https://x/s.jpg"}, false, WorkClip},
		"b-roll":           {ShotBRoll, ScenePlan{Work: WorkStill, Frame: FrameGenerated, source: "https://x/b.jpg"}, false, WorkClip},
		"end card":         {ShotEndCard, photo, false, WorkStill},
		"screenshot still": {ShotBRoll, ScenePlan{Work: WorkStill, Frame: FrameGenerated, source: "https://x/b.jpg"}, true, WorkStill},
		"library photo":    {ShotProduct, ScenePlan{Work: WorkStill, Frame: FramePhoto, Origin: OriginLibrary, source: "https://x/l.jpg"}, false, WorkStill},
		"footage":          {ShotFootage, ScenePlan{Work: WorkFootage, Frame: FrameFootage, source: "https://x/c.mp4"}, false, WorkFootage},
	} {
		sp := c.sp
		enhanceScene(req, ScriptScene{Shot: c.shot}, &sp, c.static)
		if sp.Work != c.want {
			t.Errorf("%s: work %s, want %s", name, sp.Work, c.want)
		}
	}
	off := req
	off.Enhance = false
	sp := photo
	enhanceScene(off, ScriptScene{Shot: ShotProduct}, &sp, false)
	if sp.Work != WorkStill {
		t.Fatalf("without Enhance the photo became %s", sp.Work)
	}
}

// The motion line names the camera move and keeps the label as photographed; a scene without a
// move gets a default one by its place.
func TestOwnerClipPromptKeepsTheProduct(t *testing.T) {
	sp := ScenePlan{Work: WorkClip, Frame: FramePhoto, Origin: OriginOffering}
	p, ok := ownerClipPrompt(ScriptScene{Shot: ShotProduct, Visual: "the jar on a kitchen counter", Move: "slow orbit"}, sp, 0)
	if !ok || !strings.Contains(p, "slow orbit") || !strings.Contains(p, "label") || !strings.Contains(p, "jar") {
		t.Fatalf("prompt %q", p)
	}
	p, _ = ownerClipPrompt(ScriptScene{Shot: ShotProduct}, sp, 1)
	if !strings.Contains(p, defaultMoves[1]) {
		t.Fatalf("default move missing: %q", p)
	}
	if _, ok := ownerClipPrompt(ScriptScene{Shot: ShotBRoll}, ScenePlan{Work: WorkClip, Frame: FrameGenerated}, 0); ok {
		t.Fatal("a b-roll clip got the owner photo prompt")
	}
}

// A product_scene starts from a generated still drawn from the owner's product photo.
func TestProductSceneFrameNamesItsPhoto(t *testing.T) {
	c := newFrameChooser([]string{"https://x/1.jpg", "https://x/2.jpg"}, nil, nil)
	f := c.choose(ScriptScene{Shot: ShotProductScene, Asset: 2})
	if f.Source != FrameGenerated || f.Ref != "https://x/2.jpg" || f.Photo != 2 {
		t.Fatalf("frame %+v", f)
	}
	c = newFrameChooser([]string{"https://x/logo.png"}, nil, []PhotoInfo{{Library: true, Logo: true}})
	if f := c.choose(ScriptScene{Shot: ShotProductScene}); f.Ref != "" {
		t.Fatalf("a logo was used as the product: %+v", f)
	}
}

// The camera move changes a clip's hash, never a still's.
func TestMoveChangesOnlyAClipHash(t *testing.T) {
	req := AdRequest{Kind: AdTemplate}
	s := ScriptScene{ID: "s1", Shot: ShotProduct, Voiceover: "Fresh"}
	moved := s
	moved.Move = "slow orbit"
	clip := ScenePlan{Work: WorkClip, source: "https://x/p.jpg"}
	if sceneHash(req, s, clip, "") == sceneHash(req, moved, clip, "") {
		t.Fatal("the move did not change the clip's hash")
	}
	still := ScenePlan{Work: WorkStill, source: "https://x/p.jpg"}
	if sceneHash(req, s, still, "") != sceneHash(req, moved, still, "") {
		t.Fatal("the move changed a still's hash")
	}
}

// The best moment skips the first moments and any hard cut, and prefers motion.
func TestBestWindowAvoidsCutsAndPrefersMotion(t *testing.T) {
	var times, scores []float64
	for i := 0; i < 50; i++ { // 10 s at 5 samples a second
		t0 := float64(i) / 5
		times = append(times, t0)
		s := 0.01
		if t0 >= 6 && t0 < 9 {
			s = 0.1 // the moving part
		}
		if t0 == 4 {
			s = 0.8 // a hard cut
		}
		scores = append(scores, s)
	}
	start := bestWindow(times, scores, 10, 3)
	if start < 5.8 || start > 6.2 {
		t.Fatalf("start %.2f, want about 6", start)
	}
	if got := bestWindow(times, scores, 3, 3); got != 0 {
		t.Fatalf("a clip as long as the scene starts at %.2f", got)
	}
}

// A clip with footage to spare is sped up towards the cut; a short one plays as shot.
func TestPlanCutRamps(t *testing.T) {
	c := planCut(nil, nil, 20, 4)
	if c.RampSpeed <= 1 || c.RampAt <= 0 || c.RampAt >= 4 {
		t.Fatalf("cut %+v", c)
	}
	c = planCut(nil, nil, 4, 4)
	if c.RampSpeed != 0 {
		t.Fatalf("short clip %+v", c)
	}
	f := rampFilter("0:v", "ramped", 2.4, 1.5)
	if !strings.Contains(f, "trim=0:2.400") || !strings.Contains(f, "/1.500") || !strings.HasSuffix(f, "[ramped]") {
		t.Fatalf("filter %q", f)
	}
}

// A shorter limit for a clip upload applies; a missing one keeps the server's.
func TestUploadLimitContext(t *testing.T) {
	ctx := context.Background()
	if uploadLimitFrom(WithUploadLimit(ctx, 0)) != 0 {
		t.Fatal("zero set a limit")
	}
	if uploadLimitFrom(WithUploadLimit(ctx, 30)) != 30 {
		t.Fatal("the clip limit was lost")
	}
}

// A product_scene needs a product photo and its storyboard still.
func TestValidateProductScene(t *testing.T) {
	a := NewAds(nil, nil)
	req := AdRequest{VersionID: "00000000-0000-0000-0000-000000000001", Format: "1080x1920", Kind: AdTemplate,
		Scenes: []ScriptScene{{ID: "s1", Shot: ShotProductScene, Voiceover: "Fresh every morning"}, {ID: "s2", Shot: ShotEndCard, Voiceover: "Order now"}},
		Photos: []string{"https://x/p.jpg"}}
	if err := a.Validate(req); err == nil || !strings.Contains(err.Error(), "storyboard") {
		t.Fatalf("no still: %v", err)
	}
	req.Stills = map[string]string{"s1": "https://x/s1.jpg"}
	if err := a.Validate(req); err != nil {
		t.Fatalf("valid product scene refused: %v", err)
	}
	req.PhotoInfo = []PhotoInfo{{Library: true}}
	if err := a.Validate(req); err == nil || !strings.Contains(err.Error(), "photo of the product") {
		t.Fatalf("no product photo: %v", err)
	}
}

// A scene Plan keeps plain to fit the per-video limit stays a still while the others become
// real scenes.
func TestPlainScenesStayStill(t *testing.T) {
	req := AdRequest{Kind: AdTemplate, Enhance: true, PlainScenes: []string{"s3"}}
	for id, want := range map[string]string{"s1": WorkClip, "s3": WorkStill} {
		sp := ScenePlan{Work: WorkStill, Frame: FrameGenerated, source: "https://x/b.jpg"}
		enhanceScene(req, ScriptScene{ID: id, Shot: ShotBRoll}, &sp, false)
		if sp.Work != want {
			t.Errorf("%s: work %s, want %s", id, sp.Work, want)
		}
	}
}

// The opening scene shows a reaction; later scenes keep their people silent.
func TestHookPeopleReact(t *testing.T) {
	sp := ScenePlan{StillPrompt: "A kitchen. " + silentPeople, Prompt: "Push in. " + silentPeople}
	hookPeople(&sp)
	if strings.Contains(sp.StillPrompt, silentPeople) || !strings.Contains(sp.Prompt, reactingPeople) {
		t.Fatalf("opening scene not turned into a reaction: %+v", sp)
	}
}
