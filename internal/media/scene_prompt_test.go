package media

import (
	"strings"
	"testing"
)

func TestPosterScenePromptKeepsTheLabelAndNamesTheColours(t *testing.T) {
	req := PosterRequest{Prompt: "Kids coding in a bright classroom. ", Palette: [][3]int{{0x6d, 0x28, 0xd9}, {0xf5, 0xc5, 0x18}, {0x70, 0x20, 0xd0}}}
	p := posterScenePrompt(req)
	if !strings.Contains(p, "purple and yellow") || !strings.Contains(p, "No text, no letters") || strings.Contains(p, "..") {
		t.Fatalf("no photo: %q", p)
	}
	req.PhotoURLs = []string{"https://example.com/aloe.jpg"}
	p = posterScenePrompt(req)
	if !strings.Contains(p, "label and logo") || strings.Contains(p, "no logos,") {
		t.Fatalf("with photo: %q", p)
	}
	if !strings.Contains(posterExpect(req), "not wrong_brand") || posterExpect(PosterRequest{Prompt: "x"}) != "x" {
		t.Fatal("expect")
	}
	if paletteNames(nil) != "" {
		t.Fatal("empty palette")
	}
}

func TestScenePromptAudienceAndLayout(t *testing.T) {
	req := PosterRequest{Prompt: "A jar of shea butter on a wooden table", Audience: "mothers of young children in Kisumu."}
	p := posterScenePrompt(req)
	if !strings.Contains(p, "Show the people it is for: mothers of young children in Kisumu.") || !strings.Contains(p, "lower third") {
		t.Fatalf("audience: %q", p)
	}
	req.Overlay = Overlay{Layout: LayoutHero}
	if p := posterScenePrompt(req); strings.Contains(p, "Show the people") || !strings.Contains(p, "product is the hero") {
		t.Fatalf("hero: %q", p)
	}
	req.Overlay = Overlay{Layout: LayoutList, Points: []string{"one", "two"}}
	if p := posterScenePrompt(req); !strings.Contains(p, "lower half") {
		t.Fatalf("rows need the lower half: %q", p)
	}
}

// The business's town reaches the poster scene, as it reaches every video scene through the
// setting brief (owner, 2026-12-04: Hadia's posters looked like stock pictures from nowhere).
func TestScenePromptPlacesTheSceneInTheBusinessTown(t *testing.T) {
	req := PosterRequest{Prompt: "A couple opens gifts at home", Audience: "couples planning a wedding", Place: "Nairobi, Kenya"}
	if p := posterScenePrompt(req); !strings.Contains(p, "in a real everyday setting in Nairobi, Kenya") {
		t.Fatalf("place: %q", p)
	}
	req.Audience = ""
	if p := posterScenePrompt(req); !strings.Contains(p, "Set in a real everyday place in Nairobi, Kenya") {
		t.Fatalf("place without audience: %q", p)
	}
	req.Overlay = Overlay{Layout: LayoutHero}
	if p := posterScenePrompt(req); strings.Contains(p, "Nairobi") {
		t.Fatalf("a pack shot is not placed in the town: %q", p)
	}
	req.Overlay, req.Place = Overlay{}, ""
	if p := posterScenePrompt(req); strings.Contains(p, "everyday") {
		t.Fatalf("no place, no setting line: %q", p)
	}
}

func TestClipPromptNamesBrandColoursAndAudience(t *testing.T) {
	p := clipPrompt(withBrandCues("Slow pan over the jar", [][3]int{{0x6d, 0x28, 0xd9}}, Who{Audience: "busy mothers"}))
	for _, want := range []string{"Slow pan over the jar", "purple", "busy mothers", "Keep the product unchanged."} {
		if !strings.Contains(p, want) {
			t.Fatalf("missing %q in %q", want, p)
		}
	}
	if withBrandCues("x", nil, Who{Audience: " "}) != "x" {
		t.Fatal("no palette and no audience leave the prompt as it is")
	}
	if p := withBrandCues("", nil, Who{Audience: "students"}); !strings.HasPrefix(p, defaultMotion) {
		t.Fatalf("empty motion keeps the default: %q", p)
	}
}

// Storyboard stills name the brand colours and the audience, the same way in the storyboard and
// in the render's plan, so a kept still's prompt matches.
func TestStoryboardStillsCarryBrandCues(t *testing.T) {
	pal := [][3]int{{0x6d, 0x28, 0xd9}, {0xf5, 0xc5, 0x18}}
	if p := withStillCues("a mother at a market stall.", nil, Who{}); p != "a mother at a market stall." {
		t.Fatalf("no cues changes nothing: %q", p)
	}
	p := StillPrompt("1080x1920", "", withStillCues("a mother at a market stall.", pal, Who{Audience: "young mothers in Kisumu."}))
	if !strings.Contains(p, "purple and yellow") || !strings.Contains(p, "young mothers in Kisumu") || strings.Contains(p, "..") {
		t.Fatalf("still prompt: %q", p)
	}
	s := &Storyboards{}
	req := StoryboardRequest{Format: "1080x1920", Scenes: []ScriptScene{{ID: "s1", Shot: ShotBRoll, Visual: "a mother at a market stall"}},
		Palette: pal, Audience: "young mothers"}
	stills, generated := s.Plan(req)
	if generated != 1 || len(stills) != 1 || !strings.Contains(stills[0].Prompt, "purple and yellow") || !strings.Contains(stills[0].Prompt, "young mothers") {
		t.Fatalf("storyboard still prompt lacks the brand cues: %d %+v", generated, stills)
	}
}
