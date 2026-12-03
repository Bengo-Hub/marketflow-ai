package team

import (
	"encoding/json"
	"testing"
)

// The poster brief keeps the layout, its rows (at most 5) and the accent word for the compositor.
func TestPosterBriefKeepsLayoutRows(t *testing.T) {
	out, err := parseContract("poster_brief", `{"headline":"5 signs of dry skin","cta":"Order on WhatsApp","layout":"list","points":["a","b","c","d","e","f"],"accent_word":"dry","image_prompt":"A jar"}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	var v PosterBrief
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	if v.Layout != "list" || len(v.Points) != 5 || v.AccentWord != "dry" {
		t.Fatalf("got %+v", v)
	}
}
