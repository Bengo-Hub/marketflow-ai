package team

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

// A team turn that asks for a video hands the Studio the request with no model call: the Studio
// writer writes every script (owner, 2026-12-05).
func TestVideoTurnHandsOffToStudio(t *testing.T) {
	rt, f := newRuntime(ugcSpec(), func(string, string) string {
		t.Fatal("no model call for a video step")
		return ""
	}, fitDecider{})
	res, err := rt.Ask(context.Background(), Request{TenantID: uuid.New(), Text: "nataka video", ApprovePlan: true, CreditsAvailable: 430})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Steps) == 0 || res.Steps[0].Contract != StudioHandoffContract || res.Steps[0].Error != "" {
		t.Fatalf("steps = %+v", res.Steps)
	}
	var h StudioHandoff
	if err := json.Unmarshal(res.Steps[0].Output, &h); err != nil || h.Playbook != "ugc-video" || h.Delivery != DeliveryUGC || h.Task == "" {
		t.Fatalf("handoff = %+v, %v", h, err)
	}
	if len(f.systems) != 0 {
		t.Fatalf("model called %d times", len(f.systems))
	}
}
