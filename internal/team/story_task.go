package team

import (
	"fmt"
	"strings"
)

// Story series (owner, 2026-12-05): drama-style video ads in episodes, the way micro-drama apps
// hold viewers. marketflow-api plans the episodes (creative/story_series.go) and sends each one's
// series part with the bible (premise, genre, cast). The writer keeps the same characters in every
// episode, opens on a hook inside two seconds, builds, turns and ends an episode on a cliffhanger
// that points to the next one; the finale resolves the story with the offering as the answer and
// one next step. Persuasion stays honest: no invented deadlines, stock, reviews or prices.

// SeriesKindStory marks a story series part (marketflow-api creative.SeriesKindStory).
const SeriesKindStory = "story"

// Story stages (marketflow-api creative.StoryEpisodeStage and StoryFinaleStage).
const (
	StageEpisode = "episode"
	StageFinale  = "finale"
)

// StoryCast is one recurring character.
type StoryCast struct {
	Name  string `json:"name"`
	Role  string `json:"role"`
	Look  string `json:"look,omitempty"`
	Voice string `json:"voice,omitempty"`
}

// StoryBible is what every episode of a story series shares.
type StoryBible struct {
	Premise string      `json:"premise"`
	Genre   string      `json:"genre,omitempty"`
	Cast    []StoryCast `json:"cast"`
}

// Story episode lengths.
const (
	storyMinSeconds     = 15
	storyMaxSeconds     = 60
	storyDefaultSeconds = 30
)

// normalizeStory fits a story episode's request: the stage from its place in the series, 15 to 60
// seconds (30 when unset), and no ad template, since the episode's own structure leads.
func normalizeStory(in *VideoScriptRequest) {
	s := in.Series
	s.Stage = StageEpisode
	if s.Index >= s.Total {
		s.Stage = StageFinale
	}
	if in.Seconds < storyMinSeconds || in.Seconds > storyMaxSeconds {
		in.Seconds = storyDefaultSeconds
	}
	in.Approach = ""
}

// storyTask tells the writer the series' bible, where this episode sits and how it must be built.
func storyTask(s *SeriesPart, offering string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\nThis is episode %d of %d of a short drama series of video ads.", s.Index, s.Total)
	if st := s.Story; st != nil {
		if p := trimTo(strings.TrimSpace(st.Premise), 600); p != "" {
			fmt.Fprintf(&b, " The story: %s.", strings.TrimSuffix(p, "."))
		}
		if g := trimTo(strings.TrimSpace(st.Genre), 40); g != "" {
			fmt.Fprintf(&b, " Genre: %s.", g)
		}
		if len(st.Cast) > 0 {
			b.WriteString(" The same characters appear in every episode, always with these names and looks:")
			for _, c := range st.Cast {
				fmt.Fprintf(&b, " %s (%s", trimTo(c.Name, 40), trimTo(c.Role, 80))
				if l := strings.TrimSpace(c.Look); l != "" {
					fmt.Fprintf(&b, "; %s", trimTo(l, 200))
				}
				if c.Voice != "" {
					fmt.Fprintf(&b, "; a %s voice", c.Voice)
				}
				b.WriteString(");")
			}
			b.WriteString(" every scene with a person in it names which character it is in the visual, and only these characters speak.")
		}
	}
	if beat := strings.TrimSpace(s.Clue); beat != "" {
		fmt.Fprintf(&b, " This episode's beat: %s.", trimTo(strings.TrimSuffix(beat, "."), 300))
	}
	b.WriteString(" Build it like a micro-drama: the first scene is a hook the viewer feels inside two seconds (a conflict, a surprise or a question), then it escalates, then one turn.")
	if s.Stage == StageFinale {
		fmt.Fprintf(&b, " This is the finale: resolve the story, and %q is what solves the characters' problem, shown and named plainly.", trimTo(offering, 120))
		if c := strings.TrimSpace(s.CTA); c != "" {
			fmt.Fprintf(&b, " End on one next step: %s.", trimTo(c, 120))
		}
	} else {
		b.WriteString(" End on a cliffhanger: the last scene leaves the problem open, so the viewer wants the next episode.")
		if n := strings.TrimSpace(s.Next); n != "" {
			fmt.Fprintf(&b, " The last voiceover line or caption points to it: %q.", trimTo(n, 120))
		}
		fmt.Fprintf(&b, " %q may appear in the story, but it is not the answer yet and nothing is sold in this episode.", trimTo(offering, 120))
	}
	b.WriteString(" Stay honest: no invented deadline, stock count, review or price.\n")
	return b.String()
}
