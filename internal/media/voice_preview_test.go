package media

import "testing"

// The voice picker plays the provider's own free sample; a non-https link is dropped.
func TestVoicePreviewLink(t *testing.T) {
	v := apiVoice{ID: "v1", Name: "Amani", Preview: "https://storage.example/v1.mp3"}.library(true)
	if v.PreviewURL != "https://storage.example/v1.mp3" {
		t.Fatalf("preview = %q", v.PreviewURL)
	}
	if previewLink("http://x/y.mp3") != "" || previewLink("  ") != "" {
		t.Fatal("unsafe link kept")
	}
}
