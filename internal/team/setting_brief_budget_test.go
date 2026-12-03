package team

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/bengobox/marketflow-ai/internal/llm"
	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

// The setting brief only takes time the writer can spare: at most settingBriefBudget, never the
// writer's reserve, and skipped when what is left is too short.
func TestBriefBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if d, ok := settingBriefShare(ctx); !ok || d > settingBriefBudget || d < settingBriefBudget-time.Second {
		t.Fatalf("full budget: %v %v", d, ok)
	}
	short, cancel2 := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel2()
	if _, ok := settingBriefShare(short); ok {
		t.Fatal("the brief ate into the writer's reserve")
	}
	// The routing policy may set the brief's per-call cap.
	p, err := llm.ParsePolicy(`{"step_timeouts_seconds":{"setting_brief":8}}`, llm.Policy{})
	if err != nil || p.StepTimeout(settingBriefStep, settingBriefCallTimeout) != 8*time.Second {
		t.Fatalf("policy cap: %v %v", p.StepTimeouts, err)
	}
	if (llm.Policy{}).StepTimeout(settingBriefStep, settingBriefCallTimeout) != settingBriefCallTimeout {
		t.Fatal("the default cap")
	}
}

// The writer's second try goes without the setting brief.
func TestVideoScriptSecondTryWithoutSettingBrief(t *testing.T) {
	script := `{"format":"product in motion","hooks":["Dry skin?","",""],"scenes":[
	 {"id":"s1","duration_s":5,"shot":"b_roll","asset":1,"visual":"a jar on a shelf","voiceover":"Dry skin in the morning? Shea butter from Kisumu.","caption":"Dry skin?"},
	 {"id":"s2","duration_s":4,"shot":"end_card","asset":2,"visual":"","voiceover":"Order on WhatsApp.","caption":"Order now"}],"cta":"WhatsApp"}`
	withBrief, without := 0, 0
	rt, _ := newRuntime(promptopt.TaskSpec{}, func(sys, user string) string {
		if !strings.Contains(sys, "PLAYBOOK: Video ad script") {
			return "{}" // the Strategist's brief: unusable, so the address fallback is used
		}
		if strings.Contains(user, "Place every scene in the SETTING BRIEF") {
			withBrief++
			return "not json"
		}
		without++
		return script
	}, fitDecider{})
	rt.opt = nil
	res, err := rt.WriteVideoScript(context.Background(), VideoScriptRequest{TenantID: uuid.New(), Offering: "Shea Butter Body Lotion",
		Facts: "Price KES 850", Seconds: 25, Photos: 2, Place: PlaceFacts{Address: "Oginga Odinga Street", City: "Kisumu", Country: "Kenya"}})
	if err != nil {
		t.Fatal(err)
	}
	if withBrief == 0 || without != 1 || res.Script == nil {
		t.Fatalf("with brief %d, without %d", withBrief, without)
	}
}
