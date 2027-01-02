package team

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/library"
	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

// "Generate with AI" on the profile and brand context forms (owner, 2026-11-11): one field
// at a time, from the business's own context, within the field's length, through the same
// compliance and banned-claims checks as every draft.
func TestSuggestFieldText(t *testing.T) {
	var gotSystem, gotUser string
	r, _ := newRuntime(promptopt.TaskSpec{}, func(system, user string) string {
		gotSystem, gotUser = system, user
		return `{"text":"Handmade shea butter care from Kisumu, for soft skin all day."}`
	}, nil)
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "tagline", Form: map[string]string{"name": "Shea Glow"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Text == "" || len([]rune(out.Text)) > 80 || len(out.Items) != 0 {
		t.Fatalf("tagline: %+v", out)
	}
	if !strings.Contains(gotUser, "Shea butter lotion made in Kisumu") || !strings.Contains(gotUser, "Shea Glow") || !strings.Contains(gotSystem, "80") {
		t.Fatalf("prompt carries the business context, the form and the limit:\nSYSTEM %s\nUSER %s", gotSystem, gotUser)
	}
}

func TestSuggestFieldList(t *testing.T) {
	r, _ := newRuntime(promptopt.TaskSpec{}, func(string, string) string {
		return `{"items":["Busy mothers in Kisumu","Salon owners","","Students who want affordable skin care","Office workers","Gym goers","Extra one"]}`
	}, nil)
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "audience"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) == 0 || len(out.Items) > 5 || out.Text != "" {
		t.Fatalf("audience list: %+v", out)
	}
	for _, it := range out.Items {
		if strings.TrimSpace(it) == "" {
			t.Fatal("empty items are dropped")
		}
	}
}

// A headline that does not fit is dropped, never cut mid phrase (a live Google ad showed "Explore
// Arctic Sea for", 2026-12-28).
func TestSuggestAdLinesAreNeverCut(t *testing.T) {
	r, _ := newRuntime(promptopt.TaskSpec{}, func(string, string) string {
		return `{"items":["Explore Arctic Sea for daily omega","Soft skin all day"]}`
	}, nil)
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "ad_headline"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0] != "Soft skin all day" {
		t.Fatalf("headlines: %q", out.Items)
	}
}

// A product is only called what its own description calls it: live Google texts sold omega-3 softgels
// as "a refreshing aloe drink", because the writer had nothing but the name (2026-12-27).
func TestSuggestAdLinesCallAProductWhatItIs(t *testing.T) {
	var gotSystem, gotUser string
	r, _ := newRuntime(promptopt.TaskSpec{}, func(system, user string) string {
		gotSystem, gotUser = system, user
		return `{"items":["Arctic Sea, a daily aloe drink","Try Arctic Sea for hydration","Arctic Sea omega-3 every day","Berry Nectar, a fruity drink","A drink for busy mornings"]}`
	}, nil)
	products := "Arctic Sea: Omega-3 DHA and EPA for every day.\nForever Berry Nectar: Aloe gel with cranberry for a fruity daily drink."
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "ad_headline",
		Form: map[string]string{"offer": "Arctic Sea; Forever Berry Nectar", "products": products}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(out.Items, "|"); got != "Arctic Sea omega-3 every day|Berry Nectar, a fruity drink|A drink for busy mornings" {
		t.Fatalf("headlines: %q", got)
	}
	if !strings.Contains(gotUser, products) || !strings.Contains(gotSystem, "FORM products says what each product is") {
		t.Fatalf("the writer reads each product's own line:\nSYSTEM %s\nUSER %s", gotSystem, gotUser)
	}
}

// The inbox's default reply always carries a link placeholder the auto reply can fill, inside
// the 500 characters marketflow-api keeps.
func TestSuggestInboxReplyKeepsLink(t *testing.T) {
	cases := map[string]string{
		"kept":     `{"text":"Thank you for asking! See prices and leave your number here: {{booking_link}}"}`,
		"dropped":  `{"text":"Thank you for asking! See our prices and leave your number on our page."}`,
		"too long": `{"text":"` + strings.Repeat("Thanks for asking about our shea butter. ", 15) + `{{profile_link}}"}`,
	}
	for name, reply := range cases {
		r, _ := newRuntime(promptopt.TaskSpec{}, func(string, string) string { return reply }, nil)
		out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "inbox_reply_text"})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		hasLink := strings.Contains(out.Text, "{{profile_link}}") || strings.Contains(out.Text, "{{booking_link}}")
		if !hasLink || len([]rune(out.Text)) > 500 || strings.Count(out.Text, "{{") != 1 {
			t.Fatalf("%s: %q", name, out.Text)
		}
	}
	if got := withLink("{{profile_link}}", 500); got != "" {
		t.Fatalf("a bare placeholder is no reply: %q", got)
	}
}

// One refused line is written once more, with a word on why, and never a third time.
func TestSuggestFieldTriesOnceMore(t *testing.T) {
	var systems []string
	replies := []string{`{"text":"Only KES 99 until Friday!"}`, `{"text":"Soft skin all day, made in Kisumu."}`}
	r, _ := newRuntime(promptopt.TaskSpec{}, func(system, _ string) string {
		systems = append(systems, system)
		return replies[min(len(systems), len(replies))-1]
	}, nil)
	ask := FieldSuggestRequest{TenantID: uuid.New(), Field: "meta_primary_text", Form: map[string]string{"offer": "Shea butter lotion"}}
	out, err := r.SuggestField(context.Background(), ask)
	if err != nil || out.Text != "Soft skin all day, made in Kisumu." {
		t.Fatalf("second try: %+v %v", out, err)
	}
	if len(systems) != 2 || strings.Contains(systems[0], "last try was refused") || !strings.Contains(systems[1], "last try was refused") {
		t.Fatalf("%d tries: %q", len(systems), systems)
	}
	systems, replies = nil, replies[:1]
	if _, err := r.SuggestField(context.Background(), ask); !errors.Is(err, ErrSuggestionBlocked) || len(systems) != 2 {
		t.Fatalf("twice refused: %v after %d tries", err, len(systems))
	}
}

func TestSuggestFieldRefusals(t *testing.T) {
	r, _ := newRuntime(promptopt.TaskSpec{}, func(string, string) string { return `{"text":"It cures eczema in a week."}` }, nil)
	if _, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "password"}); !errors.Is(err, ErrUnknownField) {
		t.Fatalf("only listed fields: %v", err)
	}
	// The business bans this claim: the suggestion is refused, never shown.
	r.source = ctxSource{TenantContext{BusinessType: "generic", MarketingContext: `{"banned_claims":["cures eczema"]}`}}
	if _, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "bio"}); !errors.Is(err, ErrSuggestionBlocked) {
		t.Fatalf("banned claim: %v", err)
	}
}

// "What has worked before" learns from the tenant's own competitors, reference ads and
// complaints (owner, 2026-11-28), and a lesson that names a competitor would still be the
// model's job to avoid; the prompt says so.
func TestSuggestLearningsFromCompetitors(t *testing.T) {
	var gotSystem, gotUser string
	f := &fakeLLM{reply: func(system, user string) string {
		gotSystem, gotUser = system, user
		return `{"items":["Short vertical videos of a couple opening gifts hold attention","Show M-Pesa contributions landing in real time"]}`
	}}
	router := llm.NewRouter(llm.Config{Providers: oneSource{f}, Defaults: llm.DefaultPolicy(llm.Defaults{})})
	r := New(Config{Library: library.MustLoad(), Opt: fixedOpt{}, Router: router, Source: ctxSource{TenantContext{
		BusinessType: "generic", MarketingContext: `{"positioning":"Gift registry for Kenyan celebrations"}`, HasPlan: true,
		MarketSignals: &MarketSignals{
			Competitors: []string{"Zola", "M-Changa"},
			References:  []ReferenceAd{{URL: "https://example.com/a", Platform: "tiktok", Notes: "couple unboxing gifts"}},
			Complaints:  []string{"Guests duplicate gifts"},
		},
	}}})
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "learnings"})
	if err != nil || len(out.Items) != 2 {
		t.Fatalf("learnings: %v %+v", err, out)
	}
	for _, want := range []string{"Zola; M-Changa", "couple unboxing gifts", "Guests duplicate gifts", "Gift registry for Kenyan celebrations"} {
		if !strings.Contains(gotUser, want) {
			t.Fatalf("prompt misses %q:\n%s", want, gotUser)
		}
	}
	if !strings.Contains(gotSystem, "Never name another business") {
		t.Fatalf("system must forbid naming rivals: %s", gotSystem)
	}
	// The ad writers never see the names.
	if strings.Contains(marketBlock(&MarketSignals{Competitors: []string{"Zola"}, Complaints: []string{"x"}}, "ad_copy_batch"), "Zola") {
		t.Fatal("competitor names must not reach the ad writers")
	}
}

// Search themes for one offering (owner, 2026-12-01): the prompt carries the offering's own
// description and its avoided words, and asks for what buyers search, not the brand name.
func TestSuggestSearchThemes(t *testing.T) {
	var gotSystem, gotUser string
	r, _ := newRuntime(promptopt.TaskSpec{}, func(system, user string) string {
		gotSystem, gotUser = system, user
		return `{"items":["weighbridge software","axle load management system","portable axle weighing scales"]}`
	}, nil)
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "search_theme",
		Form: map[string]string{"offer": "TruLoad", "description": "Axle-load management with portable weighing and weighbridges", "avoid_words": "books"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 3 || out.Items[0] != "weighbridge software" {
		t.Fatalf("themes: %+v", out)
	}
	if !strings.Contains(gotSystem, "brand name alone") || !strings.Contains(gotUser, "Axle-load management") || !strings.Contains(gotUser, "avoid_words: books") {
		t.Fatalf("prompt:\nSYSTEM %s\nUSER %s", gotSystem, gotUser)
	}
}

// An ad form's audience is for its one offering (owner, 2026-12-03): the offering leads the
// prompt, the brand context is secondary and the business's other products are left out.
func TestSuggestAudienceForOneOffering(t *testing.T) {
	var gotSystem, gotUser string
	r, _ := newRuntime(promptopt.TaskSpec{}, func(system, user string) string {
		gotSystem, gotUser = system, user
		return `{"items":["Parents of children aged 6 to 10 in Kisumu","Primary schools"]}`
	}, nil)
	offer := "Tech Explorers: Digital Creativity & Coding (Ages 6-10): a first course in coding for children"
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "audience", Form: map[string]string{"offer": offer}})
	if err != nil || len(out.Items) != 2 {
		t.Fatalf("audience: %v %+v", err, out)
	}
	if !strings.Contains(gotSystem, "THIS offering only") || !strings.HasPrefix(gotUser, "THE OFFERING") || !strings.Contains(gotUser, "Ages 6-10") {
		t.Fatalf("the offering must lead:\nSYSTEM %s\nUSER %s", gotSystem, gotUser)
	}
	if strings.Contains(gotUser, "WHAT IT SELLS") {
		t.Fatalf("the other products must stay out:\n%s", gotUser)
	}
	// Without an offering the business-wide audience ask stays.
	if _, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "audience"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotSystem, "THIS offering only") {
		t.Fatal("a business-wide audience keeps the general ask")
	}
}

// A Google review reply is written in the review's own language, from the review's words and stars.
func TestSuggestReviewReply(t *testing.T) {
	var gotSystem, gotUser string
	r, _ := newRuntime(promptopt.TaskSpec{}, func(system, user string) string {
		gotSystem, gotUser = system, user
		return `{"text":"Asante sana Amina, tunafurahi huduma ilikufaa."}`
	}, nil)
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "review_reply", Language: "review",
		Form: map[string]string{"review_text": "Huduma nzuri sana", "stars": "5", "reviewer": "Amina"}})
	if err != nil || !strings.HasPrefix(out.Text, "Asante") {
		t.Fatalf("%+v %v", out, err)
	}
	if !strings.Contains(gotSystem, "same language the review") || !strings.Contains(gotUser, "FORM review_text: Huduma nzuri sana") {
		t.Fatalf("SYSTEM %s\nUSER %s", gotSystem, gotUser)
	}
}

// The message to a quiet lead goes on in the lead's language, is told nothing of the market, and is
// refused when it offers a price or a discount the business never gave.
func TestSuggestFollowUpMessage(t *testing.T) {
	var gotSystem, gotUser string
	reply := `{"text":"Habari Amina, ile Aloe Vera Gel uliuliza ni ya kunywa kila siku. Ungependa kuanza na chupa ngapi?"}`
	r, _ := newRuntime(promptopt.TaskSpec{}, func(system, user string) string {
		gotSystem, gotUser = system, user
		return reply
	}, nil)
	in := FieldSuggestRequest{TenantID: uuid.New(), Field: "follow_up_message",
		Form: map[string]string{"first_name": "Amina", "offer": "Aloe Vera Gel", "last_reply": "Bei ni gani?"}}
	out, err := r.SuggestField(context.Background(), in)
	if err != nil || !strings.HasPrefix(out.Text, "Habari Amina") {
		t.Fatalf("%+v %v", out, err)
	}
	if !strings.Contains(gotSystem, "same language FORM last_reply") || !strings.Contains(gotUser, "FORM last_reply: Bei ni gani?") || strings.Contains(gotUser, "MARKET (") {
		t.Fatalf("SYSTEM %s\nUSER %s", gotSystem, gotUser)
	}
	reply = `{"text":"Habari Amina, order today and get 20% off. Shall I send one?"}`
	if out, err := r.SuggestField(context.Background(), in); err == nil {
		t.Fatalf("an invented discount went through: %+v", out)
	}
}

// A broadcast field rewrites the sender's own text when FORM current is given, keeps the
// placeholders, and is refused when it invents an offer the form does not give.
func TestSuggestBroadcastCopy(t *testing.T) {
	var gotSystem, gotUser string
	reply := `{"text":"Dear {first_name}, our new menu is here. Come and taste it this week. {sender_name}"}`
	r, _ := newRuntime(promptopt.TaskSpec{}, func(system, user string) string {
		gotSystem, gotUser = system, user
		return reply
	}, nil)
	out, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "broadcast_email_body",
		Form: map[string]string{"current": "our new menu is here come taste it", "template": "Product launch",
			"placeholders": "{first_name}, {business_name}, {sender_name}"}})
	if err != nil || !strings.Contains(out.Text, "{first_name}") {
		t.Fatalf("%+v %v", out, err)
	}
	if !strings.Contains(gotSystem, "improve that text instead") || !strings.Contains(gotUser, "FORM current: our new menu") {
		t.Fatalf("SYSTEM %s\nUSER %s", gotSystem, gotUser)
	}
	reply = `{"text":"{business_name}: 50% off everything today only!"}`
	if _, err := r.SuggestField(context.Background(), FieldSuggestRequest{TenantID: uuid.New(), Field: "broadcast_sms",
		Form: map[string]string{"brief": "tell customers about the new menu"}}); err == nil {
		t.Fatal("an SMS that invents a discount must be refused")
	}
	for f := range BroadcastFields {
		if _, ok := FieldSpecs[f]; !ok {
			t.Fatalf("broadcast field %s has no spec", f)
		}
	}
}
