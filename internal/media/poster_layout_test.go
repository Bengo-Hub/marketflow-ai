package media

import (
	"image"
	"image/color"
	"strings"
	"testing"
)

func layoutOverlay(layout string) Overlay {
	return Overlay{
		Headline: "Five signs your skin needs more water this dry season", Subline: "Simple checks you can do at home in a minute",
		Price: "KES 850", CTA: "Order on WhatsApp today",
		Contacts:   []Contact{{Kind: ContactWhatsApp, Value: "+254 712 345 678"}, {Kind: ContactWeb, Value: "shea.example.co.ke"}},
		Accent:     color.RGBA{0xf5, 0xc5, 0x18, 0xff}, // a light yellow: the highlight must be darkened
		Layout:     layout,
		AccentWord: "water",
		Points: []string{"Sat 14 Dec", "Kisumu Social Hall, Oginga Odinga Street, next to the old post office", "2pm to 6pm",
			"Helps skin keep its moisture through the long dry afternoons", "Supports a calm, even tone"},
	}
}

func plainScene(c color.RGBA) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 800, 800))
	for i := range img.Pix {
		img.Pix[i] = [4]uint8{c.R, c.G, c.B, 0xff}[i%4]
	}
	return img
}

// Each layout lays its words out inside the frame, below the logo's row, and the band under them
// gives white words at least 4.5:1 on a light and on a dark scene.
func TestPosterLayoutsFitAndKeepContrast(t *testing.T) {
	scenes := map[string]image.Image{"light": plainScene(color.RGBA{0xfa, 0xfa, 0xf2, 0xff}), "dark": plainScene(color.RGBA{0x12, 0x14, 0x18, 0xff})}
	for _, layout := range []string{"", LayoutEvent, LayoutList, LayoutBenefits, LayoutTeaser, LayoutHero} {
		for format, size := range Formats {
			for name, scene := range scenes {
				o := fitLayout(size.X, size.Y, shortHeadline(layoutOverlay(layout)))
				top := wordsTop(size.X, size.Y, o)
				if top < 0 || top >= size.Y {
					t.Fatalf("%q %s %s: words top %d outside the frame", layout, format, name, top)
				}
				if layout != "" && top < layoutUnit(size.X, size.Y)*6/100+size.Y/9 {
					t.Errorf("%q %s %s: words climb into the logo row (top %d)", layout, format, name, top)
				}
				canvas := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
				cover(canvas, scene)
				words := bandUnderWords(canvas, o)
				if c := WhiteTextContrast(canvas, words); c < minTextContrast {
					t.Errorf("%q %s %s: contrast %.2f under the words", layout, format, name, c)
				}
				if _, err := ComposePoster(scene, format, layoutOverlay(layout)); err != nil {
					t.Fatalf("%q %s: %v", layout, format, err)
				}
			}
		}
	}
}

// A layout draws ink where its parts go: rows for a list, a centred pill for a teaser.
func TestPosterLayoutsDrawTheirParts(t *testing.T) {
	scene := plainScene(color.RGBA{0x20, 0x20, 0x20, 0xff})
	img, err := ComposePoster(scene, "1080x1080", layoutOverlay(LayoutTeaser))
	if err != nil {
		t.Fatal(err)
	}
	rgba := img.(*image.RGBA)
	// The pill sits centred near the bottom: its middle is the darkened yellow, not the scene.
	hi := highlightFor(color.RGBA{0xf5, 0xc5, 0x18, 0xff})
	found := false
	for y := 1080 - 200; y < 1080-40 && !found; y++ {
		if c := rgba.RGBAAt(540, y); absDiff(c.R, hi.R) < 6 && absDiff(c.G, hi.G) < 6 && absDiff(c.B, hi.B) < 6 {
			found = true
		}
	}
	if !found {
		t.Error("no centred call-to-action pill")
	}
	if wordsTop(1080, 1080, fitLayout(1080, 1080, layoutOverlay(LayoutList))) >= wordsTop(1080, 1080, layoutOverlay("")) {
		t.Error("the list rows take no room")
	}
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestLayoutHelpers(t *testing.T) {
	if CleanLayout(" Product_Hero ") != LayoutHero || CleanLayout("magazine") != "" {
		t.Fatal("CleanLayout")
	}
	if o := fitLayout(1080, 1080, Overlay{Layout: LayoutList}); o.Layout != "" {
		t.Fatal("a list with no rows is the band layout")
	}
	for text, want := range map[string]string{"Sat 14 Dec": eventDate, "2pm to 6pm": eventTime, "From 10:30": eventTime, "Kisumu Social Hall": eventPlace, "Jumamosi": eventDate} {
		if got := eventKind(text, 0); got != want {
			t.Errorf("eventKind(%q) = %s, want %s", text, got, want)
		}
	}
	if a, b, ok := findWord("Soft skin, softer days", "softer"); !ok || a != 11 || b != 17 {
		t.Errorf("findWord = %d %d %v", a, b, ok)
	}
	if _, _, ok := findWord("Softer days", "soft"); ok {
		t.Error("a part of a word is not the accent word")
	}
	for _, c := range []color.RGBA{{0xf5, 0xc5, 0x18, 0xff}, {0xff, 0xff, 0xff, 0xff}, {0x6d, 0x28, 0xd9, 0xff}, {}} {
		if h := highlightFor(c); 1.05/(relLuminance(h)+0.05) < minTextContrast {
			t.Errorf("highlight for %v fails the contrast rule: %v", c, h)
		}
	}
	bold, _, err := fonts()
	if err != nil {
		t.Fatal(err)
	}
	lines, _, _ := fitLines(bold, strings.Repeat("long row words ", 8), 300, 40, 2)
	if len(lines) != 2 {
		t.Errorf("a long row wraps to at most two lines: %q", lines)
	}
}

// A combo draws its products with callouts and a "How to use" box; a keyword DM poster draws the
// cream note with the keyword in an ink that passes 4.5:1 on the paper. Both stay below the logo
// row in every format.
func TestComboAndKeywordDMLayouts(t *testing.T) {
	combo := layoutOverlay(LayoutCombo)
	combo.Points = []string{"Aloe Vera Gel - daily gut support", "Forever Bee Pollen: natural energy", "Use: a capful of gel each morning",
		"Forever Lite Ultra - a protein shake", "How to use - pollen with breakfast", "A fourth product is left out"}
	products, use := comboParts(cleanPoints(combo.Points))
	if len(products) != 3 || len(use) != 2 || use[0] != "a capful of gel each morning" || use[1] != "pollen with breakfast" {
		t.Fatalf("combo parts: %q %q", products, use)
	}
	if n, c := splitCallout(products[1]); n != "Forever Bee Pollen" || c != "natural energy" {
		t.Fatalf("splitCallout = %q %q", n, c)
	}
	dm := layoutOverlay(LayoutKeywordDM)
	dm.AccentWord = " aloe "
	if k := dmKeyword(dm); k != "ALOE" {
		t.Fatalf("keyword = %q", k)
	}
	for _, o := range []Overlay{combo, dm} {
		for format, size := range Formats {
			f := fitLayout(size.X, size.Y, shortHeadline(o))
			if f.Layout != o.Layout {
				t.Fatalf("%s %s: layout dropped", o.Layout, format)
			}
			if top := wordsTop(size.X, size.Y, f); top < layoutUnit(size.X, size.Y)*6/100+size.Y/9 || top >= size.Y {
				t.Errorf("%s %s: words top %d", o.Layout, format, top)
			}
			canvas := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
			cover(canvas, plainScene(color.RGBA{0xfa, 0xfa, 0xf2, 0xff}))
			if c := WhiteTextContrast(canvas, bandUnderWords(canvas, f)); c < minTextContrast {
				t.Errorf("%s %s: contrast %.2f under the words", o.Layout, format, c)
			}
		}
	}
	if _, err := ComposePoster(plainScene(color.RGBA{0xfa, 0xfa, 0xf2, 0xff}), "1080x1080", combo); err != nil {
		t.Fatal(err)
	}
	// The note's paper shows in the lower part of a dark poster.
	img, err := ComposePoster(plainScene(color.RGBA{0x20, 0x20, 0x20, 0xff}), "1080x1350", dm)
	if err != nil {
		t.Fatal(err)
	}
	rgba := img.(*image.RGBA)
	paper := false
	for y := 1350 / 3; y < 1350 && !paper; y += 2 {
		for x := 60; x < 400 && !paper; x += 4 {
			if c := rgba.RGBAAt(x, y); c == noteFill {
				paper = true
			}
		}
	}
	if !paper {
		t.Error("no paper note on the keyword DM poster")
	}
	for _, c := range []color.RGBA{{0xf5, 0xc5, 0x18, 0xff}, {0xff, 0xff, 0xff, 0xff}, {0x6d, 0x28, 0xd9, 0xff}, {}} {
		if k := inkOn(c, noteFill); (relLuminance(noteFill)+0.05)/(relLuminance(k)+0.05) < minTextContrast {
			t.Errorf("keyword ink for %v fails on the paper: %v", c, k)
		}
	}
	// No keyword, no note; no products, no combo.
	if o := fitLayout(1080, 1080, Overlay{Layout: LayoutKeywordDM, AccentWord: "two words"}); o.Layout != "" {
		t.Error("a keyword DM poster without one keyword is the band layout")
	}
	if o := fitLayout(1080, 1080, Overlay{Layout: LayoutCombo, Points: []string{"Use: daily"}}); o.Layout != "" {
		t.Error("a combo without products is the band layout")
	}
	if CleanLayout("Keyword DM") != LayoutKeywordDM || CleanLayout("combo") != LayoutCombo {
		t.Error("CleanLayout for the new layouts")
	}
}

// The DM note's lead follows the ad's language; the keyword is drawn as written (decisions log 186).
func TestDMNoteLeadFollowsLanguage(t *testing.T) {
	cases := map[string]string{"": "DM me the word", "en": "DM me the word", "sw": "Tuma neno hili kwa DM",
		" SW ": "Tuma neno hili kwa DM", "mix": "Ni-DM neno hili", "fr": "DM me the word"}
	for lang, want := range cases {
		if got := dmLeadFor(lang); got != want {
			t.Errorf("dmLeadFor(%q) = %q, want %q", lang, got, want)
		}
	}
	dm := layoutOverlay(LayoutKeywordDM)
	dm.AccentWord, dm.Language = "aloe", "sw"
	if k := dmKeyword(dm); k != "ALOE" {
		t.Fatalf("keyword = %q", k)
	}
	for format, size := range Formats {
		f := fitLayout(size.X, size.Y, shortHeadline(dm))
		if f.Layout != LayoutKeywordDM || f.Language != "sw" {
			t.Fatalf("%s: layout %q language %q", format, f.Layout, f.Language)
		}
		canvas := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		if err := drawOverlay(canvas, f); err != nil {
			t.Fatalf("%s: %v", format, err)
		}
	}
}
