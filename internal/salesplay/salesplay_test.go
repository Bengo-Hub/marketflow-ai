package salesplay

import (
	"strings"
	"testing"
)

func names(items []Item) string {
	var out []string
	for _, i := range items {
		out = append(out, i.Name)
	}
	return strings.Join(out, ", ")
}

func shop() Sales {
	s := Sales{}
	for _, n := range []string{"VITAL5 PAK - GEL", "Forever Argi+ Stick Packs", "KIDS", "FOREVER ARCTIC SEA", "Aloe Liquid Soap", "Aloe Lips", "Toothgel", "Gelly",
		"Moisturizing Lotion", "Heat Lotion", "Ever-Shield Deodorant", "Avocado Face & Body Soap", "CLEAN9 VANILLA", "INFINITE SKIN CARE KIT", ""} {
		s.Items = append(s.Items, Item{Name: n, Price: "KES 1"})
	}
	return s
}

// The names are the ones of the public shop, the questions the ways people type them.
func TestMatchesFindTheProductTheyMean(t *testing.T) {
	s := shop()
	for q, want := range map[string]string{
		"how much is the toothgel":        "Toothgel",
		"price of tooth gel please":       "Toothgel",
		"bei ya toothgell ni ngapi":       "Toothgel",
		"aloe lips price":                 "Aloe Lips",
		"arctic sea how much?":            "FOREVER ARCTIC SEA",
		"how much is c9":                  "CLEAN9 VANILLA",
		"clean 9 price":                   "CLEAN9 VANILLA",
		"deodrant stick price":            "Ever-Shield Deodorant",
		"do you have a moisturizer":       "Moisturizing Lotion",
		"soap bei gani":                   "Aloe Liquid Soap, Avocado Face & Body Soap",
		"avocado soap":                    "Avocado Face & Body Soap",
		"I want to buy heat lotion":       "Heat Lotion",
		"how much is argi":                "Forever Argi+ Stick Packs",
		"how much is the aloe vera gel":   "", // the drink is not in the shop: no other product's price
		"how much does delivery cost":     "",
		"price?":                          "",
		"what do you sell and how much":   "",
		"how do I pay":                    "",
		"nataka kununua bidhaa bei gani?": "",
	} {
		if got := names(s.Matches(q, 3, false)); got != want {
			t.Errorf("%q finds %q, want %q", q, got, want)
		}
	}
	if got := names(s.Matches("something for my skin", 3, true)); got != "" {
		t.Errorf("a wish for the skin named %q", got)
	}
	if got := names(s.Matches("is the arctic sea good for me", 3, true)); got != "FOREVER ARCTIC SEA" {
		t.Errorf("the product named in full: %q", got)
	}
}

func TestPlaceInGivesTheTownItsCouriers(t *testing.T) {
	s := Sales{Play: Play{Delivery: "Yes, countrywide.", Couriers: []Courier{
		{Name: "Rider", Price: "KES 200 to 500", Towns: []string{"Nairobi", "South B"}},
		{Name: "Bus", Price: "about KES 300", Towns: []string{"Kisumu", "Mbale"}},
		{Name: "Express", Price: "about KES 490"},
		{Name: "Cross-border", Towns: []string{"Uganda", "Mbale Uganda", "Dar es Salaam"}},
	}}}
	for q, want := range map[string]string{
		"do you deliver to Kisumu?":    "Kisumu: Bus Express",
		"mnatuma mpaka kisumu":         "Kisumu: Bus Express",
		"deliver to dar es salaam pls": "Dar es Salaam: Cross-border",
		"I'm in Mbale Uganda":          "Mbale Uganda: Cross-border",
		"I'm in Mbale":                 "Mbale: Bus Express",
		"am in south b":                "South B: Rider Express",
		"do you reach Lodwar":          "Lodwar: Express", // no list names it, the countrywide one goes there
		"Homabay or somewhere":         "",
		"do you deliver?":              "",
	} {
		got := ""
		if p, ok := s.PlaceIn(q); ok {
			got = p.Name + ":"
			for _, c := range p.Couriers {
				got += " " + c.Name
			}
		}
		if got != want {
			t.Errorf("%q: %q, want %q", q, got, want)
		}
	}

	// A business with its own delivery areas answers with its own fee; without delivery words or
	// areas nothing is said about any town.
	own := Sales{Areas: []Area{{Name: "Busia Town", Fee: "KES 100", Aliases: []string{"Busia"}}}}
	if p, ok := own.PlaceIn("can you bring it to busia"); !ok || p.Fee != "KES 100" || len(p.Couriers) != 0 {
		t.Errorf("own area: %+v %v", p, ok)
	}
	if p, ok := own.PlaceIn("do you deliver to Kisumu"); ok {
		t.Errorf("claimed to know how it reaches %+v", p)
	}
	if _, ok := (Sales{}).PlaceIn("do you deliver to Kisumu"); ok {
		t.Error("nothing is known about how this business delivers")
	}
}

func TestTopicOf(t *testing.T) {
	for _, c := range []struct{ q, kind, want string }{
		{"Can it cure my diabetes?", "flp", TopicHealth},
		{"nina kisukari, mna dawa?", "flp", TopicHealth},
		{"something for my skin", "flp", TopicAdvice},
		{"which one is best for hair", "flp", TopicAdvice},
		{"how much is the toothgel", "flp", TopicBuy},
		{"do you deliver to Kisumu", "flp", TopicBuy},
		{"mnatuma mpaka Busia?", "flp", TopicBuy},
		{"How does the business work?", "flp", TopicBusiness},
		{"biashara hii inafanyaje kazi", "flp", TopicBusiness},
		{"nataka kujiunga", "flp", TopicBusiness},
		{"how does it work", "salon", TopicBusiness},
		{"do you have insulin in stock", "pharmacy", TopicBuy},
		{"which medication is good for malaria", "pharmacy", TopicHealth},
		{"I want an appointment on Saturday", "salon", TopicBuy},
		{"hello", "flp", ""},
		{"thanks", "flp", ""},
	} {
		if got := TopicOf(c.q, c.kind); got != c.want {
			t.Errorf("%q (%s) = %q, want %q", c.q, c.kind, got, c.want)
		}
	}
	if !AsksDelivery("Do you deliver to Kisumu?") || AsksDelivery("how much is the toothgel") {
		t.Error("delivery is told apart from a price")
	}
}

func TestStepFor(t *testing.T) {
	s := Sales{Play: Play{Steps: []Step{{Key: "a", Topics: []string{TopicBuy}}, {Key: "b", Topics: []string{TopicBuy, TopicHealth}}}}}
	if st, ok := s.StepFor(TopicHealth); !ok || st.Key != "b" {
		t.Errorf("health step: %+v", st)
	}
	if st, _ := s.StepFor(TopicBuy); st.Key != "a" {
		t.Errorf("the first step made for a topic wins: %+v", st)
	}
	if _, ok := s.StepFor(""); ok {
		t.Error("no topic, no step")
	}
}
