package compliance

import (
	"strings"
	"testing"
)

const (
	nutritionNote = "Food and Drug Administration"
	skinNote      = "not a substitute for medical advice"
	incomeNote    = "do not reflect typical earnings"
	weightNote    = "Individual results may vary"
)

// The replies of 28 and 29 December 2026 carried two or three notes under a refusal, a greeting or
// a question. A note stands under a claim only.
func TestCheckChatNotesOnlyUnderClaims(t *testing.T) {
	f := NewFilter()
	none := []string{
		"Welcome to Amani Aloe. I can help with Forever aloe products, how to order, or how the business works.",
		"We don't do loans, but we can help with skin care or vitamins. Shall I show you one?",
		"Are you after something for your skin, your energy or your weight?",
		"The Aloe Vera Gel is on our shop page, or message us on WhatsApp to order.",
		"I've passed your message to the team. What's your phone number?",
	}
	for _, s := range none {
		if got, blocked, _ := f.CheckChat(s, "flp", nil); blocked || got != s {
			t.Errorf("a note where nothing is claimed: %q", got)
		}
	}
	claims := []struct{ text, note string }{
		{"Aloe Vera Gel supports digestion and your immune system.", nutritionNote},
		{"Arctic Sea is rich in omega-3, great for your heart.", nutritionNote},
		{"Inasaidia tumbo na afya kwa ujumla.", nutritionNote},
		{"The gelly soothes and hydrates dry skin.", skinNote},
		{"You earn a profit on every sale you make.", incomeNote},
		{"Clean 9 is popular for weight management.", weightNote},
	}
	for _, c := range claims {
		got, blocked, _ := f.CheckChat(c.text, "flp", nil)
		if blocked || !strings.HasPrefix(got, c.text) || !strings.Contains(got, c.note) {
			t.Errorf("%q lost its note: %q", c.text, got)
		}
		// The next claim of the same kind has no second note, whether the stored reply kept the
		// note or only the claim.
		for _, before := range []string{got, c.text} {
			if again, _, _ := f.CheckChat(c.text, "flp", []string{before}); strings.Contains(again, c.note) {
				t.Errorf("the note came twice: %q", again)
			}
		}
	}
}

// Blocked claims stay blocked in a chat, and other business types keep their own rules.
func TestCheckChatKeepsTheBlocks(t *testing.T) {
	f := NewFilter()
	for _, s := range []string{"Aloe cures diabetes.", "It treats ulcers.", "This is easy money."} {
		if _, blocked, _ := f.CheckChat(s, "flp", nil); !blocked {
			t.Errorf("%q passed", s)
		}
	}
	if got, blocked, _ := f.CheckChat("Our salad supports a healthy lunch.", "cafe", nil); blocked || got != "Our salad supports a healthy lunch." {
		t.Errorf("another type got Forever's notes: %q", got)
	}
	if _, blocked, _ := f.CheckChat("This tea cures headaches.", "retail", nil); !blocked {
		t.Error("the shared baseline must still block")
	}
}
