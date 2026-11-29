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
	if got := PickDomain("Zoho One", urls); got != "zoho.com" {
		t.Fatalf("got %q, want zoho.com", got)
	}
	// No host carries a word of the name: nothing is picked.
	if got := PickDomain("Zoho One", []string{"https://example.org/review"}); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	if got := PickDomain("Zoho", []string{"https://www.linkedin.com/company/zoho"}); got != "" {
		t.Fatalf("social site picked: %q", got)
	}
}
