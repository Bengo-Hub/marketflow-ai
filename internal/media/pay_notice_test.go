package media

import (
	"image"
	"testing"
)

// Decision 241: a phone showing a payment gets our drawn notice when the business has no phone
// screenshot, never on another scene, and never drawn by the image model.
func TestPayNoticePlan(t *testing.T) {
	pay := ScriptScene{ID: "s1", Shot: ShotBRoll, Visual: "a shop owner smiles at her phone as the payment notification pops up"}
	other := ScriptScene{ID: "s2", Shot: ShotBRoll, Visual: "a customer scrolls a phone on the bus"}
	if !payScene(pay) || payScene(other) {
		t.Fatal("pay scene detection")
	}
	img, err := PayNoticeScreen("KES 850", 540, 1080)
	if err != nil || img.Bounds().Dx() != 540 {
		t.Fatalf("notice: %v", err)
	}
	all := func(string) bool { return true }
	none := func(string) bool { return false }
	notice := []Screenshot{{ID: PayNoticeID, Device: DevicePhone}}
	sizes := map[string]image.Point{PayNoticeID: {540, 1080}}
	got := planScreens([]ScriptScene{other, pay}, DefaultScreenRules(), notice, sizes, all, none)
	if len(got) != 1 || got[0].SceneID != "s1" || got[0].ScreenID != PayNoticeID {
		t.Fatalf("placements = %+v", got)
	}

	// The business's own phone screenshot wins: the notice is not added.
	own := []Screenshot{{ID: "app", Device: DevicePhone}}
	if !anyFits(own, map[string]image.Point{"app": {500, 1000}}, DevicePhone) {
		t.Fatal("own phone screenshot not seen")
	}
	if anyFits(notice, sizes, DevicePhone) {
		t.Fatal("the drawn notice counts as the business's own")
	}
	if payAmount(nil) != "" || payAmount(&Overlay{Price: " KES 850 "}) != "KES 850" {
		t.Fatal("amount")
	}
}
