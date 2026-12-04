package media

import (
	"encoding/json"
	"testing"

	"github.com/bengobox/marketflow-ai/internal/team"
)

// The scene's start inside its clip travels from the writer (team.Scene) through the api to the
// renderer (media.ScriptScene) under the same JSON name.
func TestStartSCrossesTheScriptAndRenderContracts(t *testing.T) {
	raw, _ := json.Marshal(team.Scene{ID: "s4", Shot: "owner_footage", Asset: 2, StartS: 12.5, Voiceover: "Visit us at Pioneer House"})
	var sc ScriptScene
	if err := json.Unmarshal(raw, &sc); err != nil || sc.StartS != 12.5 || sc.Asset != 2 {
		t.Fatalf("start_s lost: %v %+v", err, sc)
	}
	var none ScriptScene
	_ = json.Unmarshal([]byte(`{"id":"s1","shot":"b_roll"}`), &none)
	if none.StartS != 0 {
		t.Fatal("a scene without start_s starts at 0")
	}
}
