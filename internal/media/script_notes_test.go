package media

import "testing"

func TestStripNotes(t *testing.T) {
	got := StripNotes([]ScriptScene{
		{Caption: "WhatsApp for a demo. [NEED: POS System price in KES and what it includes]", Voiceover: "Stock updates. [NEED: confirm a POS sale reduces stock in Inventory befo"},
		{Caption: "Plain caption", Visual: "A cashier [note: Kisumu shop] taps the screen"},
	})
	if got[0].Caption != "WhatsApp for a demo." || got[0].Voiceover != "Stock updates." || got[1].Caption != "Plain caption" || got[1].Visual != "A cashier taps the screen" {
		t.Fatalf("stripped = %+v", got)
	}
}
