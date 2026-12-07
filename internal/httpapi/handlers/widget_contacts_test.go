package handlers

import (
	"testing"

	sharedcache "github.com/Bengo-Hub/cache"
)

// The header lists the business's support line first, then each active outlet's numbers once;
// only an https Google link passes as the review link.
func TestBuildWidgetExtras(t *testing.T) {
	d := sharedcache.TenantDetails{
		Name: "Urban Loft", ContactPhone: "0712 345 678",
		Metadata: map[string]any{
			"support":           map[string]any{"whatsapp": "+254712345678", "email": "help@loft.example"},
			"google_review_url": "https://g.page/r/abc/review",
		},
	}
	outlets := []widgetOutlet{
		{Name: "Westlands", Status: "active", Metadata: map[string]any{"contact_phones": []any{
			map[string]any{"label": "Safaricom", "value": "+254 700 111 222"},
			map[string]any{"label": "Dup", "value": "+254712345678"},
		}}},
		{Name: "Closed shop", Status: "archived", Metadata: map[string]any{"phone": "+254733000000"}},
		{Name: "Karen", Metadata: map[string]any{"phone": "0722 000 111"}},
	}
	x := buildWidgetExtras(d, outlets)
	if len(x.Contacts) != 3 {
		t.Fatalf("want 3 contacts, got %+v", x.Contacts)
	}
	if x.Contacts[0].Label != "Urban Loft" || x.Contacts[0].WhatsApp != "+254712345678" || x.Contacts[0].Email != "help@loft.example" {
		t.Fatalf("support first: %+v", x.Contacts[0])
	}
	if x.Contacts[1].Label != "Westlands (Safaricom)" || x.Contacts[1].Phone != "+254700111222" {
		t.Fatalf("outlet with label: %+v", x.Contacts[1])
	}
	if x.Contacts[2].Label != "Karen" || x.Contacts[2].Phone != "0722000111" {
		t.Fatalf("plain outlet phone: %+v", x.Contacts[2])
	}
	if x.ReviewURL != "https://g.page/r/abc/review" {
		t.Fatalf("review url: %q", x.ReviewURL)
	}
	for _, bad := range []string{"http://g.page/r/x", "https://evil.example/review", "javascript:alert(1)"} {
		if _, ok := googleReviewURL(map[string]any{"google_review_url": bad}); ok {
			t.Fatalf("%q must not pass", bad)
		}
	}
}
