package media

import (
	"context"
	"image"
	"strings"
	"testing"
)

// The owner's scene rules (2026-12-05): AI tells kept out of the prompts and caught by the review,
// and a payment scene that shows the payment in the business's setting.

var testSceneRules = []SceneRule{
	{Match: []string{"hand", "hands", "holding", "holds"}, Line: "Every hand has exactly five fingers."},
	{Match: []string{"phone", "smartphone", "scrolls"}, Line: "A phone in use is held the right way up, its screen lit and facing the person using it."},
	{Match: []string{"m-pesa", "mobile money", "pay by phone"}, Line: "The customer pays at the business's counter or at home.", Shots: []string{ShotBRoll}, Drop: []string{"matatu", "bus", "commute"}},
}

func TestSceneRulesAddLinesAndDropTheCommute(t *testing.T) {
	sc := applySceneRules(ScriptScene{ID: "s4", Shot: ShotBRoll, Visual: "A couple rides in a matatu, she holds a phone",
		Voiceover: "Pay with M-Pesa in seconds"}, testSceneRules)
	if strings.Contains(sc.Visual, "matatu") {
		t.Fatalf("a payment scene loses its matatu: %q", sc.Visual)
	}
	for _, want := range []string{"five fingers", "right way up", "counter or at home"} {
		if !strings.Contains(sc.Extra, want) {
			t.Fatalf("extra %q lacks %q", sc.Extra, want)
		}
	}
	again := applySceneRules(sc, testSceneRules)
	if again.Extra != sc.Extra {
		t.Fatal("applying twice adds nothing")
	}
	// The lines reach the prompts, through the overlay filter.
	if got := sceneText(sc); !strings.Contains(got, "screen lit") || !strings.Contains(sceneVisual(sc), "five fingers") {
		t.Fatalf("the prompt lacks the rules: %q", got)
	}
	card := applySceneRules(ScriptScene{Shot: ShotEndCard, Visual: "Gift boxes on the street stall", Voiceover: "Order now, pay by M-Pesa"}, testSceneRules)
	if card.Visual != "Gift boxes on the street stall" || strings.Contains(card.Extra, "counter or at home") {
		t.Fatalf("the payment rule is for b-roll only: %+v", card)
	}
	plain := applySceneRules(ScriptScene{Visual: "Gift boxes on a shelf"}, testSceneRules)
	if plain.Extra != "" {
		t.Fatalf("a scene the rules do not match gets nothing: %q", plain.Extra)
	}
	// A visual that would be left empty is kept.
	if v := dropClauses("A matatu passes", []string{"matatu"}); v != "A matatu passes" {
		t.Fatalf("visual = %q", v)
	}
}

func TestSceneRulesNeverChangeTheSceneHash(t *testing.T) {
	sc := ScriptScene{ID: "s2", Shot: ShotBRoll, Visual: "She holds the gift box", Setting: "Nairobi shop", Voiceover: "Wrapped with care"}
	ruled := NeutralScenes([]ScriptScene{sc}, &CueRules{SceneRules: testSceneRules}, nil, nil, nil)[0]
	if ruled.Extra == "" {
		t.Fatal("the hands rule should match")
	}
	req, sp := AdRequest{}, ScenePlan{Work: WorkClip}
	if sceneHash(req, sc, sp, "") != sceneHash(req, ruled, sp, "") {
		t.Fatal("a new rule must not make a finished ad's scene pay again")
	}
}

func TestPayingSceneDrawsFromTheSharedPaymentPicture(t *testing.T) {
	photos := []string{"https://x/gift.jpg", "https://x/brand.jpg", "https://pool/mpesa-hands.jpg", "https://pool/mpesa-agent.jpg"}
	info := []PhotoInfo{{}, {Library: true, Caption: "the shop counter", Tags: []string{"counter"}},
		{Library: true, Pay: true, Caption: "hands holding a phone with mobile money open", Tags: []string{"mobile money", "phone"}},
		{Library: true, Pay: true, Caption: "a customer at a mobile money agent", Tags: []string{"agent"}}}
	c := newFrameChooser(photos, nil, info)
	f := c.choose(ScriptScene{ID: "s4", Shot: ShotBRoll, Visual: "A bride's mother holds her phone", Voiceover: "Lipa na M-Pesa, it's that easy"})
	if !f.Pay || f.Source != FrameGenerated || f.Ref != photos[2] {
		t.Fatalf("a paying scene is drawn from the payment picture: %+v", f)
	}
	if f := c.choose(ScriptScene{ID: "s1", Shot: ShotBRoll, Visual: "A woman wraps a gift at the counter"}); f.Pay || f.URL == photos[2] || f.URL == photos[3] {
		t.Fatalf("another scene never uses a payment picture: %+v", f)
	}
	if f := c.choose(ScriptScene{ID: "s9", Shot: ShotProduct, Asset: 3}); f.URL != photos[0] {
		t.Fatalf("a payment picture is never the offering's own photo: %+v", f)
	}
	// Payment received keeps the drawn notice, never the buyer's picture.
	if payingScene(ScriptScene{Visual: "The owner's phone shows payment received from M-Pesa"}) {
		t.Fatal("a payment arriving is not the buyer paying")
	}
	for _, s := range []string{"She pays via M-Pesa", "an STK push pops up", "they pay by phone", "Lipa na M-Pesa", "he enters his PIN"} {
		if !payingScene(ScriptScene{Visual: s}) {
			t.Fatalf("%q is a paying scene", s)
		}
	}
	p := payScenePrompt("1080x1920", "", "at the gift counter", nil, Who{})
	if !strings.Contains(p, "right way up") || !strings.Contains(p, "reference") || !strings.Contains(p, "gift counter") {
		t.Fatalf("pay prompt = %q", p)
	}
}

func TestPayingSceneStillUsesTheRefAndNoPlacement(t *testing.T) {
	s := &Storyboards{}
	req := StoryboardRequest{Format: "1080x1920", Scenes: []ScriptScene{{ID: "s4", Shot: ShotBRoll, Visual: "A customer pays with mobile money at the counter"}},
		Photos: []string{"https://pool/mpesa.jpg"}, PhotoInfo: []PhotoInfo{{Library: true, Pay: true, Caption: "mobile money on a phone"}}}
	stills, generated := s.Plan(req)
	if generated != 1 || stills[0].Ref != "https://pool/mpesa.jpg" || !strings.Contains(stills[0].Prompt, "mobile payment screen") {
		t.Fatalf("stills = %+v", stills)
	}
}

func TestReviewAsksForTheAITellsWhateverThePrompt(t *testing.T) {
	var user string
	r := NewReviewer(func(_ context.Context, system, u string, _ []string) (string, string, float64, error) {
		user = u
		return `{"pass":false,"issues":[{"frame":"s3","kind":"ai_tell","severity":"high","note":"phone held upside down, screen dark"}]}`, "m", 0, nil
	}, func(context.Context) ReviewSettings {
		return ReviewSettings{Enabled: true, Prompt: "A custom prompt from the settings."}
	})
	v, err := r.Review(context.Background(), ReviewBrief{Kind: "video"}, []ReviewFrame{{Label: "s3", Image: image.NewRGBA(image.Rect(0, 0, 8, 8))}})
	if err != nil || v.Pass || len(v.Issues) != 1 || v.Issues[0].Kind != IssueAITell {
		t.Fatalf("verdict = %+v, %v", v, err)
	}
	for _, want := range []string{"five fingers", "decades old", "Kenyan", "upside down", "from the back", "screen dark"} {
		if !strings.Contains(user, want) {
			t.Fatalf("the review is not asked about %q", want)
		}
	}
	if len(redoable(allHigh(v))) != 1 || layoutOnly(v.Issues) {
		t.Fatal("an AI tell is redrawn, not laid out again")
	}
	if !strings.Contains(defaultReviewPrompt, "ai_tell") {
		t.Fatal("the default prompt names the kind")
	}
}

func TestClipNegativePromptCarriesTheTells(t *testing.T) {
	for _, want := range []string{"extra fingers", "upside-down phone", "dark phone screen", "vintage cars"} {
		if !strings.Contains(clipNegativePrompt, want) {
			t.Fatalf("negative prompt lacks %q", want)
		}
	}
}
