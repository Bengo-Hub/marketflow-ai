package promptopt

import "testing"

// The language the owner asks for wins over the language the request is written in; a mix is
// read before English, and a request that names none keeps the detected language.
func TestParseRequestedLanguage(t *testing.T) {
	cases := map[string]string{
		"Write ads for aloe gel on TikTok for 7 days, in Swahili.":                   "sw",
		"Make a poster for shea butter, in English and Swahili mixed.":               "mixed",
		"Make a poster for shea butter, in English + Swahili":                        "mixed",
		"Nataka tangazo la bidhaa zangu kwa kiingereza tafadhali":                    "en",
		"Nataka matangazo ya shea butter wiki hii kwa kiswahili":                     "sw",
		"Write an email to mothers in Kisumu about our gel, in English.":             "en",
		"Write an email to mothers in Kisumu about our gel.":                         "en",
		"Nataka matangazo ya TikTok ya shea butter lotion, budget elfu tatu kwa wiki": "sw",
	}
	for text, want := range cases {
		if got := Parse(text).Language; got != want {
			t.Errorf("Parse(%q).Language = %q, want %q", text, got, want)
		}
	}
}
