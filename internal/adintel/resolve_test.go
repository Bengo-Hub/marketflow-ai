package adintel

import "testing"

func TestNeedsResolve(t *testing.T) {
	cases := map[string]bool{
		"Zoho One":         true,
		"zoho.com":         false,
		"AR12345678901234": false,
		"":                 false,
		"Odoo":             true,
	}
	for q, want := range cases {
		if got := NeedsResolve(q); got != want {
			t.Errorf("NeedsResolve(%q) = %v, want %v", q, got, want)
		}
	}
}

func TestPickDomain(t *testing.T) {
	urls := []string{
		"https://www.facebook.com/zoho",
		"https://www.g2.com/products/zoho-one",
		"https://www.zoho.com/one/",
	}
	if got := PickDomain("Zoho One", "KE", urls); got != "zoho.com" {
		t.Fatalf("got %q, want zoho.com", got)
	}
	// No host carries a word of the name: nothing is picked.
	if got := PickDomain("Zoho One", "KE", []string{"https://example.org/review"}); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	if got := PickDomain("Zoho", "KE", []string{"https://www.linkedin.com/company/zoho"}); got != "" {
		t.Fatalf("social site picked: %q", got)
	}
}

// The same name in another country is another company.
func TestPickDomainStaysInTheCountry(t *testing.T) {
	for _, c := range []struct {
		name, country string
		urls          []string
		want          string
	}{
		{"artcafe", "KE", []string{"https://www.artcafe.co.jp/"}, ""},
		{"artcafe", "KE", []string{"https://www.artcafe.co.jp/", "https://artcaffe.co.ke/", "https://artcafe.co.ke/menu"}, "artcafe.co.ke"},
		{"artcafe", "jp", []string{"https://www.artcafe.co.jp/"}, "artcafe.co.jp"},
		{"Bolt Food", "KE", []string{"https://food.bolt.eu/en/"}, "food.bolt.eu"},
		{"Monzo", "GB", []string{"https://monzo.co.uk/"}, "monzo.co.uk"},
		{"Monzo", "", []string{"https://monzo.co.uk/"}, ""},
	} {
		if got := PickDomain(c.name, c.country, c.urls); got != c.want {
			t.Errorf("PickDomain(%q, %q) = %q, want %q", c.name, c.country, got, c.want)
		}
	}
}
