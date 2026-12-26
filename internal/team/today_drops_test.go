package team

import (
	"strings"
	"testing"
)

// Each left-out idea is counted under its reason, so a short set says why.
func TestTodayDropsAreCounted(t *testing.T) {
	allowed := []string{"POS System"}
	long := strings.Repeat("A clear request about the till for a shop owner. ", 4)
	raw := ideasJSON(
		idea("a", "video", "POS System", "speed", long),
		idea("b", "video", "Unknown thing", "x", long),
		idea("c", "video", "POS System", "short", "too short"),
		idea("d", "video", "POS System", "speed", long+" again"),
		idea("e", "poster", "POS System", "guarantee", long+" guaranteed"),
	)
	drops := dropTally{}
	out := keepTodayIdeas(raw, allowed, 5, false, func(s string) bool { return !strings.Contains(s, "guaranteed") }, drops)
	if len(out) != 1 {
		t.Fatalf("one idea kept, got %d", len(out))
	}
	want := map[string]int{dropOffering: 1, dropShort: 1, dropDuplicate: 1, dropChecks: 1}
	for k, v := range want {
		if drops[k] != v {
			t.Fatalf("%s: want %d, got %v", k, v, drops)
		}
	}
	keepTodayIdeas("not json", allowed, 3, false, nil, drops)
	if drops[dropNotJSON] != 1 {
		t.Fatalf("unreadable answer counted: %v", drops)
	}
	// The old entry point still works without a tally.
	if got := cleanTodayIdeas(raw, allowed, 5, false, nil); len(got) == 0 {
		t.Fatal("cleanTodayIdeas keeps ideas without a tally")
	}
}

func TestStoryDropsAreCounted(t *testing.T) {
	allowed := []string{"Aloe Vera Gel"}
	premise := strings.Repeat("A mother finds the gel her daughter hid before the holiday trip. ", 2)
	raw := `{"stories":[
		{"title":"One","offering":"Aloe Vera Gel","premise":"` + premise + `","cast":[{"name":"Wanjiru","role":"mother"}],"episodes":3},
		{"title":"Two","offering":"Aloe Vera Gel","premise":"` + premise + ` and more","cast":[]},
		{"title":"Three","offering":"Nothing","premise":"` + premise + `","cast":[{"name":"A"}]}
	]}`
	drops := dropTally{}
	out := keepStoryIdeas(raw, allowed, 3, false, nil, drops)
	if len(out) != 1 || drops[dropNoCast] != 1 || drops[dropOffering] != 1 {
		t.Fatalf("kept %d, drops %v", len(out), drops)
	}
	var nilTally dropTally
	nilTally.add(dropChecks) // a nil tally counts nothing and does not panic
}
