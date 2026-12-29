package media

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestParseWords(t *testing.T) {
	w, err := parseWords("Here: {\"lines\":[\" Aloe  Vera Gel \",\"aloe vera gel\",\"\",\"KES 3,200\"],\"shows\":\"A tube of gel\"}")
	if err != nil || len(w.Lines) != 2 || w.Lines[0] != "Aloe Vera Gel" || w.Lines[1] != "KES 3,200" || w.Shows != "A tube of gel" {
		t.Fatalf("%+v %v", w, err)
	}
	if w, err := parseWords(`{"lines":[],"shows":"A shop"}`); err != nil || w.Lines == nil || len(w.Lines) != 0 {
		t.Fatalf("a picture without words: %+v %v", w, err)
	}
	for _, bad := range []string{"", "no json", `{"shows":"x"}`, `{"lines":"x"}`} {
		if _, err := parseWords(bad); err == nil {
			t.Fatalf("%q was read", bad)
		}
	}
}

// Only the tenant's own stored files are read.
func TestReadWordsOwnFilesOnly(t *testing.T) {
	for _, video := range []bool{false, true} {
		_, err := ReadWords(context.Background(), &Posters{}, &Ads{asm: &Assembler{}}, uuid.New(), "https://elsewhere.example/x.jpg", video)
		if !errors.Is(err, ErrReframeSource) {
			t.Fatalf("video %v: %v", video, err)
		}
	}
}
