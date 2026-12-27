package team

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

func gellyPlan() MediaPlan {
	return MediaPlan{Seconds: 30, Shape: "vertical", Opening: "A mother in her thirties on a bedroom floor, looking at her child's dry elbow",
		Hook:     "Dry skin again?",
		Shots:    textList{"her fingers squeeze clear gel from the tube.", "she smooths it on the child's arm", "the tube's label close up on the bedside table"},
		OnScreen: "Gentle care for dry skin", CTA: "Message me on WhatsApp to order yours"}
}

// The request names every essential in plain words: the exact length and shape, who it is for, the
// opening shot, the first line, the shots in order, the words on screen and the next step.
func TestRequestTextNamesEveryEssential(t *testing.T) {
	got, p, ok := requestText(gellyPlan(), "video", "Aloe Vera Gelly", "parents of young children", "", "en", MaxTodayPromptChars)
	want := `Make a 30 second vertical video ad for Aloe Vera Gelly, for parents of young children. ` +
		`Open on a mother in her thirties on a bedroom floor, looking at her child's dry elbow. First line: "Dry skin again?". ` +
		`Then show: her fingers squeeze clear gel from the tube; she smooths it on the child's arm; the tube's label close up on the bedside table. ` +
		`Words on screen: "Gentle care for dry skin". End with: "Message me on WhatsApp to order yours".`
	if !ok || got != want {
		t.Fatalf("ok %v\ngot  %s\nwant %s", ok, got, want)
	}
	if p.Seconds != 30 || p.Shape != "vertical" {
		t.Errorf("plan = %+v", p)
	}
	// The Studio and the optimiser read the length and the shape back from the words.
	if parsed := promptopt.Parse(got); parsed.Seconds != 30 || parsed.Shape != "vertical" {
		t.Errorf("the request reads back as %d %q", parsed.Seconds, parsed.Shape)
	}
	sw, _, ok := requestText(gellyPlan(), "video", "Aloe Vera Gelly", "wazazi", "", "sw", MaxTodayPromptChars)
	if parsed := promptopt.Parse(sw); !ok || parsed.Seconds != 30 || parsed.Shape != "vertical" || !strings.HasPrefix(sw, "Tengeneza tangazo la video") {
		t.Errorf("Swahili request = %q (%d, %q)", sw, parsed.Seconds, parsed.Shape)
	}
}

func TestRequestTextRefusesALoosePlan(t *testing.T) {
	for name, change := range map[string]func(*MediaPlan){
		"no opening":     func(p *MediaPlan) { p.Opening = "" },
		"no first line":  func(p *MediaPlan) { p.Hook = "" },
		"one shot":       func(p *MediaPlan) { p.Shots = p.Shots[:1] },
		"no next step":   func(p *MediaPlan) { p.CTA = "" },
		"loose opening":  func(p *MediaPlan) { p.Opening = "Eye-catching shots of the product in use" },
		"snippets shots": func(p *MediaPlan) { p.Shots = textList{"Show snippets of happy parents", "the tube on a table"} },
	} {
		p := gellyPlan()
		change(&p)
		if got, _, ok := requestText(p, "video", "Aloe Vera Gelly", "parents", "", "en", MaxTodayPromptChars); ok {
			t.Errorf("%s: kept %q", name, got)
		}
	}
	if _, _, ok := requestText(MediaPlan{Headline: "Soft skin", CTA: "Message me on WhatsApp"}, "poster", "Aloe Vera Gelly", "parents", "", "en", MaxTodayPromptChars); ok {
		t.Error("a poster with no picture was kept")
	}
	poster, _, ok := requestText(MediaPlan{Shape: "square", Picture: "the tube on a wooden table beside a folded towel", Headline: "Soft skin, simple care", CTA: "Message me on WhatsApp"},
		"poster", "Aloe Vera Gelly", "parents", sharedBusiness, "en", MaxTodayPromptChars)
	if !ok || !strings.HasPrefix(poster, "Make a square poster for Aloe Vera Gelly from {{business}}, for parents. The picture: the tube") || strings.Contains(poster, "second") {
		t.Errorf("poster = %q, %v", poster, ok)
	}
}

// Over the box's limit the extras go, in order; what is left is never cut mid-line.
func TestRequestTextFitsTheBox(t *testing.T) {
	full, _, _ := requestText(gellyPlan(), "video", "Aloe Vera Gelly", "parents", "", "en", MaxTodayPromptChars)
	n := len([]rune(full))
	a, _, ok := requestText(gellyPlan(), "video", "Aloe Vera Gelly", "parents", "", "en", n-1)
	if !ok || strings.Contains(a, "Words on screen") || !strings.Contains(a, "label close up") {
		t.Errorf("first the words on screen go: %v %q", ok, a)
	}
	b, _, ok := requestText(gellyPlan(), "video", "Aloe Vera Gelly", "parents", "", "en", len([]rune(a))-1)
	if !ok || strings.Contains(b, "label close up") || !strings.HasSuffix(b, `order yours".`) {
		t.Errorf("then the third shot: %v %q", ok, b)
	}
	if _, _, ok := requestText(gellyPlan(), "video", "Aloe Vera Gelly", "parents", "", "en", 100); ok {
		t.Error("a request that cannot fit was kept")
	}
}

func TestMediaPlanReadsLooseJSON(t *testing.T) {
	var p MediaPlan
	if err := json.Unmarshal([]byte(`{"seconds":"20 seconds","shots":"one thing happens; another thing happens"}`), &p); err != nil || p.Seconds != 20 || len(p.Shots) != 2 {
		t.Fatalf("plan = %+v, %v", p, err)
	}
	if err := json.Unmarshal([]byte(`{"seconds":null,"shots":null}`), &p); err != nil || p.Seconds != 0 || p.Shots != nil {
		t.Fatalf("null plan = %+v, %v", p, err)
	}
	for n, want := range map[int]int{0: 30, 10: 15, 20: 15, 25: 30, 40: 45, 90: 60} {
		if got := nearestLength(n); got != want {
			t.Errorf("nearestLength(%d) = %d, want %d", n, got, want)
		}
	}
}

func TestExactLength(t *testing.T) {
	cases := []struct {
		in      string
		seconds int
		want    string
	}{
		{"Make a short vertical video ad for our gel.", 0, "Make a 30 second vertical video ad for our gel."},
		{"Short vertical video ad. Hook: hello.", 15, "15 second vertical video ad. Hook: hello."},
		{"Make a vertical video ad (30s) for our gel.", 0, "Make a 30 second vertical video ad for our gel."},
		{"A video (about 45 seconds) for our gel.", 30, "A 45 second video for our gel."},
		{"Make a 60 second video ad, a short clip of the shop first.", 0, "Make a 60 second video ad, a clip of the shop first."},
		{"Make a video ad for our gel.", 45, "Make a 45 second video ad for our gel."},
		{"Make a short video ad. Hold the label for 3 seconds.", 0, "Make a 30 second video ad. Hold the label for 3 seconds."},
		{"Make a vertical poster for our gel.", 30, "Make a vertical poster for our gel."},
		{"A series of 4 vertical videos of 10 seconds each.", 0, "A series of 4 vertical videos of 10 seconds each."},
	}
	for _, c := range cases {
		if got := ExactLength(c.in, c.seconds); got != c.want {
			t.Errorf("ExactLength(%q, %d)\n got %q\nwant %q", c.in, c.seconds, got, c.want)
		}
	}
}

func TestInventedService(t *testing.T) {
	vitamins := "Forever Kids | Chewable multivitamins designed for growing children."
	offerings := []string{"Forever Kids"}
	for s, bad := range map[string]bool{
		"Forever Kids Course Promo Video":                  true,
		"Show the Forever Kids workshops":                  true,
		"Book a course slot for your child":                true,
		"Join our training on WhatsApp":                    true,
		"Enrol today":                                      true,
		"Of course, breakfast comes first":                 false,
		"A child back from class opens the pack":           false,
		"A world-class start to the day with Forever Kids": false,
		"Message me on WhatsApp to order Forever Kids":     false,
	} {
		if got := inventedService(s, offerings, vitamins); (got != "") != bad {
			t.Errorf("inventedService(%q) = %q, want bad %v", s, got, bad)
		}
	}
	if got := inventedService("Book a course slot", []string{"Tech Explorers"}, "Tech Explorers | A coding course for ages 6 to 10"); got != "" {
		t.Errorf("a school's own course was refused: %q", got)
	}
	v := &VideoScript{Scenes: []Scene{{ID: "s1", Voiceover: "Growing fast? Join our holiday class today."}}, CTA: "Message us on WhatsApp"}
	if f := GuardOffers(v, vitamins); len(f) != 1 || v.Scenes[0].Voiceover != "Growing fast?" {
		t.Errorf("the script kept the class: %+v %q", f, v.Scenes[0].Voiceover)
	}
}
