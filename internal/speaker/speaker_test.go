package speaker

import "testing"

func TestSay(t *testing.T) {
	amani := Speaker{Name: "Amani", From: "Health & Glow", Line: "Amani from Health & Glow"}
	person := Speaker{Name: "Amani", Line: "Amani, your Forever Health & Wellness Coach"}
	cafe := Speaker{Name: "Vera", From: "The Corner Cafe", Line: "Vera from The Corner Cafe"}
	for _, c := range []struct {
		s                    Speaker
		business, text, want string
	}{
		{amani, "Amani Health & Glow", "Hi Joy, I'm Vera from Amani Health & Glow. The gel is KES 2,374.",
			"Hi Joy, I'm Amani from Health & Glow. The gel is KES 2,374."},
		{amani, "Amani Health & Glow", "Welcome to Amani Health & Glow.", "Welcome to Amani Health & Glow."},
		{amani, "Amani Health & Glow", "Mimi ni Vera. Aloe Vera gel, aloe-Vera drink.", "Mimi ni Amani. Aloe Vera gel, aloe-Vera drink."},
		{person, "Amani Otieno", "I'm Vera from Amani Otieno, happy to help.", "I'm Amani, your Forever Health & Wellness Coach, happy to help."},
		{cafe, "THE CORNER CAFE LIMITED", "I'm Vera from THE CORNER CAFE LIMITED.", "I'm Vera from The Corner Cafe."},
		// A business with Vera in its name keeps it.
		{Speaker{Name: "Amani", From: "Amani Vera Shop", Line: "Amani from Amani Vera Shop"}, "Amani Vera Shop",
			"I'm Vera. Amani Vera Shop is open.", "I'm Amani. Amani Vera Shop is open."},
		// An older marketflow-api sends no speaker, and a slow one no name.
		{Speaker{}, "Amani Health & Glow", "I'm Vera from Amani Health & Glow.", "I'm Vera from Amani Health & Glow."},
		{amani, "", "I'm Vera.", "I'm Amani."},
	} {
		if got := c.s.Say(c.text, c.business); got != c.want {
			t.Errorf("Say(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}
