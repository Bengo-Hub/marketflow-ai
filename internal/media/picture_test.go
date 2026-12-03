package media

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPicturePromptIsAPlainPhoto(t *testing.T) {
	p := picturePrompt("Children coding on laptops. ")
	if !strings.HasPrefix(p, "Children coding on laptops. Realistic") || !strings.Contains(p, "No text") ||
		strings.Contains(p, "lower third") {
		t.Fatalf("picture prompt = %q", p)
	}
}

func TestPictureNeedsAFormatAndARoute(t *testing.T) {
	p := NewPosters(func(context.Context, string) string { return "" }, nil, nil)
	if _, err := p.Picture(context.Background(), PictureRequest{Prompt: "x", Format: "800x600"}); err == nil {
		t.Fatal("an unknown format was accepted")
	}
	if _, err := p.Picture(context.Background(), PictureRequest{Prompt: "a shop", Format: "1080x1080"}); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("no keys = %v, want ErrNoRoute", err)
	}
}
