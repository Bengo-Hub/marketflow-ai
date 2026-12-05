package team

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// A script cut off at the token limit is asked for afresh with more room, not "repaired" with
// the same limit (2026-12-03: four cut-off scripts in a row failed a video ad).
func TestCutOffScriptIsAskedAgainWithMoreRoom(t *testing.T) {
	script := `{"format":"presenter","hooks":["Dry skin this cold?","",""],"scenes":[
	 {"id":"s1","duration_s":3,"shot":"presenter","visual":"presenter","voiceover":"Shea butter lotion made in Kisumu","caption":"Dry skin?"},
	 {"id":"s2","duration_s":4,"shot":"product_clip","visual":"lotion spread","voiceover":"","caption":"KES 850"}],"cta":"WhatsApp"}`
	calls := 0
	var asks []string
	rt, _ := newRuntime(ugcSpec(), func(_, user string) string {
		calls++
		asks = append(asks, user)
		if !strings.Contains(user, "finish the whole JSON object") {
			return script[:60] // cut off mid-JSON
		}
		return script
	}, fitDecider{})
	// The Studio writer writes every script (studio_handoff.go).
	res, err := rt.WriteVideoScript(context.Background(), VideoScriptRequest{TenantID: uuid.New(), Offering: "Shea Butter Body Lotion",
		Seconds: 15, Photos: 1, Delivery: DeliveryUGC})
	if err != nil || res.Script == nil {
		t.Fatalf("cut-off script not recovered: %v (calls %d, asks %d)", err, calls, len(asks))
	}
	if calls < 2 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestCutOffAndReplyTokens(t *testing.T) {
	if !cutOff("length", nil) || !cutOff("max_tokens", nil) || cutOff("stop", nil) {
		t.Fatal("finish reasons")
	}
	if !cutOff("", errors.New("video_script: unexpected end of JSON input")) || cutOff("", errors.New("video_script: invalid")) {
		t.Fatal("errors")
	}
	if replyTokens("video_script") <= defaultReplyTokens || replyTokens("answer") != defaultReplyTokens {
		t.Fatal("reply tokens")
	}
}
