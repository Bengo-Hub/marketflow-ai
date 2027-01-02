package plain

import "testing"

func TestText(t *testing.T) {
	for raw, want := range map[string]string{
		"9\u2011Day Reset in Nairobi \u2013 Sign up":                 "9-Day Reset in Nairobi, Sign up",
		"Yes \u2014 we deliver to Kisumu.":                           "Yes, we deliver to Kisumu.",
		"Soft skin\u2014all day":                                     "Soft skin, all day",
		"It costs KES 200\u2013500, or KES 300 \u2013 KES 490.":      "It costs KES 200 to 500, or KES 300 to KES 490.",
		"Two ways:\n\u2014 Easy Coach\n\u2013 G4S":                   "Two ways:\n- Easy Coach\n- G4S",
		"Order today \u2014":                                         "Order today",
		"The Nairobi\u2013Mombasa road":                              "The Nairobi-Mombasa road",
		"KES\u00a02,374 a bottle\u200b":                              "KES 2,374 a bottle",
		"well-known, \u201cgentle\u201d on skin \u2026 it\u2019s ok": "well-known, \u201cgentle\u201d on skin \u2026 it\u2019s ok",
		"Nothing to change - at all":                                 "Nothing to change - at all",
	} {
		if got := Text(raw); got != want {
			t.Errorf("%q\n got %q\nwant %q", raw, got, want)
		}
	}
}

func TestJSON(t *testing.T) {
	raw := `{"headline":"9\u2011Day Reset","points":["Soft \u2014 and light",{"n":12.50,"ok":true}],"none":null}`
	if got, want := JSON(raw), `{"headline":"9-Day Reset","none":null,"points":["Soft, and light",{"n":12.50,"ok":true}]}`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := JSON(`{"cut off`); got != `{"cut off` {
		t.Errorf("a broken answer was changed: %s", got)
	}
}
