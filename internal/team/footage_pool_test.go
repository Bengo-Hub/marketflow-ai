package team

import (
	"strings"
	"testing"
)

func TestFootageTaskListsClipMomentsForTheWriter(t *testing.T) {
	if footageTask(nil) != "" {
		t.Fatal("no clips described, nothing added")
	}
	got := footageTask([]FootageInfo{{Index: 2, Name: "Street to the hub", Seconds: 30.6, Description: "Ride along the main street.",
		Scenes: []FootageScene{{StartS: 8, EndS: 15, Label: "open street with shopfronts"}, {StartS: 36.5, EndS: 44, Label: "end card", Says: "Visit us"}}}})
	for _, want := range []string{"Clip 2, Street to the hub (31 s): Ride along the main street.", "8.0 to 15.0 s: open street with shopfronts",
		`(heard: "Visit us")`, "set start_s", "exactly on the beat that names the place"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestBeatRuleAsksForPlaceJourneyAndBeatMatching(t *testing.T) {
	for _, want := range []string{"2 to 4 seconds", "PLACE JOURNEY", "the street or road that leads there", "never an empty room", "Swahili or Sheng"} {
		if !strings.Contains(beatRule, want) {
			t.Errorf("beat rule lost %q", want)
		}
	}
}

func TestFitFootageStartsKeepsStartsInsideTheirClip(t *testing.T) {
	v := VideoScript{Scenes: []Scene{
		{Shot: "owner_footage", Asset: 1, StartS: 12},
		{Shot: "owner_footage", Asset: 1, StartS: 40},
		{Shot: "b_roll", Asset: 1, StartS: 3},
		{Shot: "owner_footage", Asset: 2, StartS: 5},
	}}
	fitFootageStarts(&v, []FootageInfo{{Index: 1, Seconds: 30}})
	got := []float64{v.Scenes[0].StartS, v.Scenes[1].StartS, v.Scenes[2].StartS, v.Scenes[3].StartS}
	if got[0] != 12 || got[1] != 0 || got[2] != 0 || got[3] != 5 {
		t.Fatalf("starts = %v", got)
	}
}
