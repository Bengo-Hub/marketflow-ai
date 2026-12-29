package handlers

import (
	"encoding/json"
	"image/color"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/media"
)

// marketflow-api sends the panel as it sends an end card; without a headline, or with a colour that is
// none, there is nothing to draw.
func TestPanelRequest(t *testing.T) {
	var req reframeRequest
	if err := json.Unmarshal([]byte(`{"format":"1920x1080","panel":{"headline":"Aloe toothgel","subline":"Glow Shop","price":"KES 900","cta":"Order today",
		"contacts":[{"kind":"whatsapp","value":"0700 000 000"}],"accent":"#00803c","logo_url":"https://cdn.example/l.png","logo_plate":{"style":"light"},
		"photo_url":"https://cdn.example/p.jpg"}}`), &req); err != nil || req.Panel == nil {
		t.Fatalf("request %+v %v", req, err)
	}
	p, ok := req.Panel.panel()
	o := p.Overlay
	if !ok || o.Headline != "Aloe toothgel" || o.Subline != "Glow Shop" || o.Price != "KES 900" || o.CTA != "Order today" || len(o.Contacts) != 1 ||
		o.Accent != (color.RGBA{0, 0x80, 0x3c, 0xff}) || o.Plate.Style != "light" || p.LogoURL == "" || p.PhotoURL == "" {
		t.Fatalf("panel %+v %v", p, ok)
	}
	if _, ok := (panelRequest{Headline: "Gel"}).panel(); !ok {
		t.Fatal("a panel without a colour takes the default one")
	}
	for _, bad := range []panelRequest{{Headline: "  "}, {Headline: "Gel", Accent: "green"}} {
		if _, ok := bad.panel(); ok {
			t.Fatalf("drawn: %+v", bad)
		}
	}
	// A copy with a panel is a job of its own, next to a post's copy in the same format.
	if a, b := media.ReframeJobID("v", media.PanelVariant("1080x1920")), media.ReframeJobID("v", media.VariantName("1080x1920", 0)); a == b || a != "v:reframe:1080x1920-panel" {
		t.Fatalf("jobs %q %q", a, b)
	}
}
