package promptopt

import "testing"

func TestParseMediaLengthAndShape(t *testing.T) {
	cases := []struct {
		text    string
		seconds int
		shape   string
	}{
		{"Make a 30s video for my shop on TikTok", 30, "vertical"},
		{"a 60 second landscape video ad", 60, "landscape"},
		{"video ya sekunde 15 kwa status", 15, "vertical"},
		{"run ads for 30 days", 0, ""},
	}
	for _, c := range cases {
		p := Parse(c.text)
		if p.Seconds != c.seconds || p.Shape != c.shape {
			t.Errorf("%q: got %d %q, want %d %q", c.text, p.Seconds, p.Shape, c.seconds, c.shape)
		}
	}
	if !hasEntity(Entities{Seconds: 30}, "length") || hasEntity(Entities{}, "length") {
		t.Fatal("length is known only when seconds were given")
	}
	if q := clarifyingQuestion("length", "en"); q == "" || q == clarifyingQuestion("unknown", "en") {
		t.Fatal("the length question carries the recommendation")
	}
}
