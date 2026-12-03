package media

import (
	"image/color"
	"testing"
)

// A text card's background is the brand's colours, top to a darker bottom, at the poster size,
// and the poster compositor draws the words over it.
func TestTextCardScene(t *testing.T) {
	img, err := TextCardScene("1080x1350", [][3]int{{0x1f, 0x7a, 0x4d}, {0x10, 0x30, 0x60}}, color.RGBA{})
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 1080 || b.Dy() != 1350 {
		t.Fatalf("size %v", b)
	}
	if c := img.RGBAAt(1079, 0); c.G != 0x7a {
		t.Fatalf("top is not the brand colour: %v", c)
	}
	lum := func(c color.RGBA) int { return int(c.R) + int(c.G) + int(c.B) }
	if lum(img.RGBAAt(0, 1349)) >= lum(img.RGBAAt(1079, 0)) {
		t.Fatal("the bottom is not darker than the top")
	}
	if _, err := ComposePoster(img, "1080x1350", Overlay{Headline: "Fresh bread every morning", Subline: "Baked at 5 in Kisumu"}); err != nil {
		t.Fatalf("compose over the card: %v", err)
	}
	// No brand colours: a deep default, never an error.
	if _, err := TextCardScene("1080x1080", nil, color.RGBA{}); err != nil {
		t.Fatal(err)
	}
	if _, err := TextCardScene("9x9", nil, color.RGBA{}); err == nil {
		t.Fatal("unknown format accepted")
	}
}
