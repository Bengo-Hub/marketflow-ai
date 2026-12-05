package team

import (
	"strings"
	"testing"
)

func TestScriptTaskKnowsTheAudioMode(t *testing.T) {
	in := VideoScriptRequest{Offering: "Gift registry", Seconds: 20, Photos: 2}
	voiced := scriptTask(in)
	if !strings.Contains(voiced, "what the narrator says") {
		t.Fatal("music and voice keeps the narrator brief")
	}
	in.MusicOnly = true
	music := scriptTask(in)
	if strings.Contains(music, "what the narrator says") || !strings.Contains(music, "Leave the voiceover empty on every scene.") ||
		!strings.Contains(music, "about 20 seconds") {
		t.Fatalf("music-only brief = %s", music)
	}
	in.Presenter = true
	if !strings.Contains(scriptTask(in), "except a presenter's") {
		t.Fatal("a presenter still speaks in a music-only ad")
	}
}

func TestClearNarration(t *testing.T) {
	v := VideoScript{Scenes: []Scene{
		{Shot: "presenter", Voiceover: "Hi", Speaker: "female"},
		{Shot: "b_roll", Voiceover: "Narration", Speaker: "male"},
	}}
	clearNarration(&v, true)
	if v.Scenes[0].Voiceover != "Hi" || v.Scenes[1].Voiceover != "" || v.Scenes[1].Speaker != "" {
		t.Fatalf("presenter ad = %+v", v.Scenes)
	}
	clearNarration(&v, false)
	if v.Scenes[0].Voiceover != "" {
		t.Fatal("a template ad has no presenter to speak")
	}
}
