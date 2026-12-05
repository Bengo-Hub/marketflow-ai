package osrun

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/bengobox/marketflow-ai/internal/registry"
	"github.com/bengobox/marketflow-ai/internal/team"
)

// Studio video kinds (marketflow-api creative.VideoTemplate and friends).
const (
	KindTemplate         = "template"
	KindPresenter        = "presenter"
	KindPresenterPremium = "presenter_premium"
)

// Studio video length limits (marketflow-api minAdSeconds and maxAdSeconds) and the default.
const (
	minSeconds     = 15
	maxSeconds     = 60
	defaultSeconds = 30
)

// ErrNoScript is a run with no video to make.
var ErrNoScript = errors.New("osrun: this plan has no video to make")

// HasVideo reports whether an approved run asks for a video the Studio can make.
func (r *Run) HasVideo() bool {
	_, _, err := r.PickVideo(-1)
	return err == nil
}

// PickVideo returns what a run's video step hands the Studio and the step's index (the Studio
// writes every script, team.StudioHandoff). step >= 0 is the owner's pick and must be a usable
// video step; otherwise the first usable one is taken. A run kept from before the handoff has a
// video_script step instead: its approach and delivery are read from it, and its script is not used.
func (r *Run) PickVideo(step int) (*team.StudioHandoff, int, error) {
	if r == nil || !r.Approved {
		return nil, -1, ErrNoScript
	}
	read := func(i int) *team.StudioHandoff {
		if i < 0 || i >= len(r.Steps) {
			return nil
		}
		s := r.Steps[i]
		if s.Error != "" || len(s.Output) == 0 {
			return nil
		}
		switch s.Contract {
		case team.StudioHandoffContract:
			var h team.StudioHandoff
			if json.Unmarshal(s.Output, &h) != nil {
				return nil
			}
			return &h
		case "video_script":
			var v team.VideoScript
			if json.Unmarshal(s.Output, &v) != nil || len(v.Scenes) < 2 {
				return nil
			}
			h := &team.StudioHandoff{Playbook: s.Playbook, Approach: v.Approach, Task: s.Task}
			if s.Playbook == "ugc-video" {
				h.Delivery = team.DeliveryUGC
			}
			return h
		}
		return nil
	}
	if step >= 0 {
		if v := read(step); v != nil {
			return v, step, nil
		}
		return nil, -1, ErrNoScript
	}
	for i := range r.Steps {
		if v := read(i); v != nil {
			return v, i, nil
		}
	}
	return nil, -1, ErrNoScript
}

// secondsInText finds a length in the request: "30 second", "30s", "30-sec", "sekunde 30".
var secondsInText = regexp.MustCompile(`(?i)\b(\d{1,3})\s*-?\s*(?:s|secs?|seconds?|sekunde)\b|\bsekunde\s*(\d{1,3})\b`)

// secondsInTier reads a registry tier's length, such as template_video_30s.
var secondsInTier = regexp.MustCompile(`_(\d{1,3})s$`)

// VideoSpec is the length and kind of the video a run asks for: the request's own words
// first ("a 30 second presenter video"), then the plan's tier, then 30 seconds and template.
// The length is kept within Studio's 15 to 60 seconds.
func (r *Run) VideoSpec() (seconds int, kind string) {
	tier := r.Tier
	if r.Plan != nil && r.Plan.Recommended.Tier != "" {
		tier = r.Plan.Recommended.Tier
	}
	seconds = defaultSeconds
	if m := secondsInTier.FindStringSubmatch(tier); m != nil {
		seconds, _ = strconv.Atoi(m[1])
	}
	if m := secondsInText.FindStringSubmatch(r.Text); m != nil {
		n := m[1]
		if n == "" {
			n = m[2]
		}
		if v, err := strconv.Atoi(n); err == nil {
			seconds = v
		}
	}
	seconds = min(max(seconds, minSeconds), maxSeconds)

	switch {
	case tier == registry.PresenterPremium:
		kind = KindPresenterPremium
	case tier == registry.Presenter || r.Playbook == "ugc-video":
		kind = KindPresenter
	default:
		kind = KindTemplate
	}
	text := strings.ToLower(r.Text)
	switch {
	case strings.Contains(text, "template"):
		kind = KindTemplate
	case kind == KindTemplate && strings.Contains(text, "presenter"):
		kind = KindPresenter
	}
	return seconds, kind
}
