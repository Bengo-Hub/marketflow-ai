package media

import (
	"encoding/json"
	"image"
	"math"
	"testing"
)

// A zone that is missing, or has a field out of range, keeps Meta's margins for that field.
func TestSafeZoneResolve(t *testing.T) {
	var none *SafeZone
	if got := none.Resolve(); got != DefaultSafeZone {
		t.Fatalf("nil zone: %+v", got)
	}
	bad := &SafeZone{Top: 0.9, Bottom: -1, Side: math.NaN()}
	if got := bad.Resolve(); got != DefaultSafeZone {
		t.Fatalf("out-of-range zone kept: %+v", got)
	}
	mine := &SafeZone{Top: 0.2, Bottom: 0.4}
	if got := mine.Resolve(); got != (SafeZone{Top: 0.2, Bottom: 0.4, Side: 0.06}) {
		t.Fatalf("configured zone not used: %+v", got)
	}
	// The setting arrives as JSON from service_config: numbers and numeric strings are read, junk
	// is ignored and never fails the request.
	var got SafeZone
	if err := json.Unmarshal([]byte(`{"top":"0.2","bottom":0.4,"side":"wide"}`), &got); err != nil || got != (SafeZone{Top: 0.2, Bottom: 0.4}) {
		t.Fatalf("decoded %+v, %v", got, err)
	}
	if err := json.Unmarshal([]byte(`"oops"`), &got); err != nil || got != (SafeZone{}) {
		t.Fatalf("junk decoded to %+v, %v", got, err)
	}
}

// The 9:16 layout keeps the top 14%, the bottom 35% and 6% on each side clear, and stacks the
// words from the bottom of the zone up: the AI note, the spoken captions, the scene captions.
func TestSafeZoneLayoutPositions(t *testing.T) {
	lay, err := layoutFor("1080x1920", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := image.Rect(65, 269, 1015, 1248); lay.Safe != want {
		t.Fatalf("safe rect %v, want %v", lay.Safe, want)
	}
	if !(lay.Safe.Min.Y < lay.SceneBottom && lay.SceneBottom < lay.CaptionBottom && lay.CaptionBottom < lay.NoteY && lay.NoteY == lay.Safe.Max.Y) {
		t.Fatalf("words not stacked inside the zone: %+v", lay)
	}
	if lay.NoteFromTop || !lay.EndCard.In(lay.Safe) || lay.EndCard.Max.Y >= lay.NoteY {
		t.Fatalf("end card %v or note not inside the zone above the note", lay.EndCard)
	}
	if (lay.W-lay.MaxW)/2 <= lay.Safe.Min.X {
		t.Fatalf("caption width %d reaches the side margin", lay.MaxW)
	}
	// A wider bottom margin from settings lifts every line with it.
	high, _ := layoutFor("1080x1920", &SafeZone{Bottom: 0.45})
	if high.Safe.Max.Y != 1920-864 || high.CaptionBottom >= lay.CaptionBottom || high.SceneBottom >= lay.SceneBottom {
		t.Fatalf("a wider bottom margin did not move the words: %+v", high)
	}
	// Square and landscape keep the layout they had.
	land, _ := layoutFor("1920x1080", nil)
	h := float64(land.H)
	if land.H != 1080 || land.CaptionBottom != int(h*captionBottomY) || land.SceneBottom != int(h*introBottom) || !land.NoteFromTop {
		t.Fatalf("landscape layout changed: %+v", land)
	}
}

// Every layer of a vertical template ad is drawn inside the zone, the default one and a
// configured one.
func TestSafeZoneLayersDrawInside(t *testing.T) {
	long := "Order shea butter today and get free delivery across Kisumu town this week"
	for _, z := range []*SafeZone{nil, {Top: 0.2, Bottom: 0.42, Side: 0.1}} {
		lay, _ := layoutFor("1080x1920", z)
		layers := map[string]func() (*image.RGBA, error){
			"spoken": func() (*image.RGBA, error) { return composeCaption("1080x1920", long, z) },
			"scene":  func() (*image.RGBA, error) { return composeSceneCaption("1080x1920", long, z) },
			"intro": func() (*image.RGBA, error) {
				return composeIntro("1080x1920", IntroCard{Brand: "Amani Shea", Theme: long}, z)
			},
			"note": func() (*image.RGBA, error) { return composeNote("1080x1920", "AI-generated", z) },
			"end card": func() (*image.RGBA, error) {
				return composeEndCard("1080x1920", Overlay{Headline: "Shea butter in Kisumu", Subline: long, Price: "KES 850", CTA: "Chat on WhatsApp"}, z)
			},
		}
		for name, draw := range layers {
			img, err := draw()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			box := drawnBounds(img)
			if box.Empty() {
				t.Fatalf("%s drew nothing", name)
			}
			if !box.In(lay.Safe) {
				t.Fatalf("zone %+v: %s drawn at %v, outside %v", z, name, box, lay.Safe)
			}
		}
	}
}

// drawnBounds is the smallest rectangle holding every pixel that is not fully transparent.
func drawnBounds(img *image.RGBA) image.Rectangle {
	b := img.Bounds()
	out := image.Rectangle{}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.RGBAAt(x, y).A != 0 {
				out = out.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return out
}
