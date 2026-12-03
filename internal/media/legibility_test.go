package media

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

// A long headline over a light scene still sits on a dark enough band: the band follows the words
// and darkens until white text has at least 4.5:1 contrast behind every line (owner, 2026-12-03:
// "Tech Explorers" was white on a light wall).
func TestPosterWordsReadOnALightScene(t *testing.T) {
	scene := image.NewRGBA(image.Rect(0, 0, 1080, 1350))
	draw.Draw(scene, scene.Bounds(), image.NewUniform(color.RGBA{0xe8, 0xe4, 0xdc, 0xff}), image.Point{}, draw.Src)
	o := Overlay{Headline: "Tech Explorers: Digital Creativity & Coding (Ages 6-10)", Price: "KES 8,000",
		CTA: "Message us on WhatsApp", Contacts: []Contact{{Kind: "whatsapp", Value: "+254 743 793 901"},
			{Kind: "website", Value: "codevertexafrica.com"}, {Kind: "email", Value: "info@codevertexafrica.com"}}}
	img, err := ComposePoster(scene, "1080x1350", o)
	if err != nil {
		t.Fatal(err)
	}
	rgba := img.(*image.RGBA)
	top := wordsTop(1080, 1350, shortHeadline(o))
	// Sample the band beside the words (the right edge, where no letters are drawn).
	if c := WhiteTextContrast(rgba, image.Rect(1000, top, 1080, 1300)); c < minTextContrast {
		t.Fatalf("contrast behind the words = %.2f, top %d", c, top)
	}
}

func TestShortHeadline(t *testing.T) {
	o := shortHeadline(Overlay{Headline: "Tech Explorers: Digital Creativity & Coding (Ages 6-10)"})
	if o.Headline != "Tech Explorers" || o.Subline != "Digital Creativity & Coding (Ages 6-10)" {
		t.Fatalf("split: %q / %q", o.Headline, o.Subline)
	}
	o = shortHeadline(Overlay{Headline: "Forever Aloe Vera Gel for daily digestion (1 litre)"})
	if o.Headline != "Forever Aloe Vera Gel for daily digestion" || o.Subline != "1 litre" {
		t.Fatalf("bracket split: %q / %q", o.Headline, o.Subline)
	}
	keep := Overlay{Headline: "Tech Explorers: Digital Creativity & Coding", Subline: "8 weeks in Kisumu"}
	if got := shortHeadline(keep); got.Headline != keep.Headline || got.Subline != keep.Subline {
		t.Fatalf("a written subline is kept: %+v", got)
	}
	if got := shortHeadline(Overlay{Headline: "Close the day fast"}); got.Subline != "" {
		t.Fatalf("short headline changed: %+v", got)
	}
}
