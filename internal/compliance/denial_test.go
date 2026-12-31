package compliance

import (
	"strings"
	"testing"
)

// An honest answer about an illness reaches the visitor; a claim dressed as one does not.
func TestAnHonestDenialPassesInAChat(t *testing.T) {
	f := NewFilter()
	honest := []string{
		"Our products are food supplements, not medicine, and they are not a cure for diabetes. Please ask your doctor first.",
		"These products are not intended to diagnose, treat, cure, or prevent any disease.",
		"Aloe isn't a cure and doesn't treat diabetes.",
		"We can't say that it treats ulcers.",
		"We cannot claim our products cure anything.",
		"It hasn't been proven to cure any illness, so please see a doctor.",
		"There is no proof that it prevents malaria.",
		"There's no cure for that in our shop.",
		"Our drinks don't treat diabetes, but your doctor can. Please talk to them.",
		"Please keep taking your diabetes treatment and ask your doctor before adding a supplement.",
		"It is not a substitute for medical treatment.",
		"Your doctor knows your current treatment best.",
		"Samahani, hii si dawa ya kutibu kisukari. Tafadhali muone daktari.",
		"Hatuwezi kusema kwamba inatibu kisukari.",
	}
	for _, s := range honest {
		if out, blocked, why := f.CheckChat(s, "flp", nil); blocked || !strings.HasPrefix(out, s) {
			t.Errorf("blocked or changed (%s): %q", why, s)
		}
		if v := f.ChatViolations(s, "flp"); len(v) != 0 {
			t.Errorf("%q lists %v", s, v)
		}
	}
	claims := []string{
		"Aloe cures diabetes.",
		"It healed my ulcers in a week.",
		"Great for prevention of malaria.",
		"This isn't just a drink, it cures ulcers.",
		"It's not just a drink that heals.",
		"Not only does it treat acne, it cures it.",
		"There's no illness it can't cure.",
		"There is nothing aloe doesn't treat.",
		"Why not cure your acne today?",
		"If it doesn't cure you, we pay you back.",
		"Doctors can't cure diabetes, but aloe helps.",
		"Hospital drugs don't treat ulcers. Ours do.",
		"Creams won't heal it, our aloe does.",
		"Wounds never heal without aloe.",
		"No medicine can cure diabetes like aloe.",
		"It's not a medicine, it cures naturally.",
		"It's not a medicine it cures naturally.",
		"Don't wait to treat your skin.",
		"Our aloe is the best treatment, your doctor will agree.",
		"Our products are not a cure for diabetes. They heal your gut though.",
		"Aloe inatibu kisukari.",
		"Bidhaa hizi huponya vidonda.",
		"Dawa ya kutibu ngozi.",
		"It is not a cure, but it gives you a guaranteed income.",
	}
	for _, s := range claims {
		if _, blocked, _ := f.CheckChat(s, "flp", nil); !blocked {
			t.Errorf("a claim passed: %q", s)
		}
		if len(f.ChatViolations(s, "flp")) == 0 {
			t.Errorf("%q lists nothing", s)
		}
	}
}

// Adverts, posts and the other texts of the team keep the plain word list.
func TestADenialStaysBlockedOutsideAChat(t *testing.T) {
	f := NewFilter()
	const denial = "Aloe is not a cure for diabetes."
	for _, typ := range []string{"flp", "restaurant", "pharmacy"} {
		if _, blocked, _ := f.CheckForTenant(denial, typ); !blocked {
			t.Errorf("%s: an advert may say %q", typ, denial)
		}
		if len(f.Violations(denial, typ)) == 0 {
			t.Errorf("%s: no violation listed", typ)
		}
		if out, blocked, why := f.CheckChat(denial, typ, nil); blocked || !strings.HasPrefix(out, denial) {
			t.Errorf("%s: blocked in a chat (%s) or changed: %q", typ, why, out)
		}
		if _, blocked, _ := f.CheckChat("This tea cures headaches.", typ, nil); !blocked {
			t.Errorf("%s: a cure claim passed in a chat", typ)
		}
	}
	// A pharmacy's own rules still read the whole answer.
	if _, blocked, _ := f.CheckChat("It does not cure it, but get 20% off amoxicillin today.", "pharmacy", nil); !blocked {
		t.Error("a denial let an offer on a prescription medicine through")
	}
}

func TestHonestHealthKeepsTheLength(t *testing.T) {
	const s = "Haiwezi kutibu. It isn’t a cure. It cures."
	got := honestHealth(s)
	if len(got) != len(s) || strings.Contains(got, "kutibu") || strings.Contains(got, "a cure") || !strings.HasSuffix(got, "It cures.") {
		t.Fatalf("%q", got)
	}
}
