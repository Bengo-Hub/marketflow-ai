package team

import (
	"encoding/json"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/promptopt"
)

// One writer for every video script (owner, 2026-12-05): the Team page, the chat and WhatsApp no
// longer write scripts or storyboards in a team turn. A turn that asks for a video hands the
// Studio a prefilled brief, and the Studio's own writer (WriteVideoScript, called by
// marketflow-api) writes the script with everything it alone applies: the setting brief, the
// market's people, the owner's photos and clips, the review and the offers guard. A team-made
// script skipped all of those (a Kenyan POS ad came back with white people and a product scene
// with no product photo). The turn makes no model call for the video, so it charges nothing for it.

// StudioHandoffContract is the contract of a turn's video step.
const StudioHandoffContract = "studio_handoff"

// StudioHandoff is what a turn's video step hands the Studio.
type StudioHandoff struct {
	Playbook string `json:"playbook"`
	// Approach is the ad template the request's words point to, "" when none.
	Approach string `json:"approach,omitempty"`
	// Delivery is ugc for a creator-style (ugc-video) request, else "".
	Delivery string `json:"delivery,omitempty"`
	// Task is what the Marketing Manager asked for, for the Studio's request box.
	Task string `json:"task,omitempty"`
}

// studioHandoffText is what the owner reads in the turn.
const studioHandoffText = "This video is made in the Studio. It writes the script for your brand, your market and the " +
	"photos and clips you choose, draws the storyboard, and shows the price before anything is charged. " +
	"Press **Write it in the Studio** to open it with your request filled in."

// isVideoScriptStep reports a step that would write a video script.
func isVideoScriptStep(contract string) bool { return contract == "video_script" }

// studioHandoffStep is a video step's result: the handoff, with no model call.
func studioHandoffStep(out Step, playbook, task string, spec *promptopt.TaskSpec) Step {
	h := StudioHandoff{Playbook: playbook, Task: trimTo(strings.TrimSpace(task), 600)}
	if spec != nil {
		h.Approach = spec.Approach
	}
	if playbook == "ugc-video" {
		h.Delivery = DeliveryUGC
	}
	b, _ := json.Marshal(h)
	out.Contract, out.Output, out.Text, out.Error = StudioHandoffContract, b, studioHandoffText, ""
	return out
}
