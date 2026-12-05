package team

import "fmt"

// musicOnlyTask is the writer's brief for an ad with no narrator (owner, 2026-12-05). It follows
// the hadia reference ad on Google Ads: background music only, short on-screen lines carry the
// message, a cut every two to three seconds, the brand from the first frame, the real moment of
// use (a phone showing the chat or the payment) on screen, and a closing card with the logo.
func musicOnlyTask(seconds int, presenter bool) string {
	s := fmt.Sprintf("This ad has no narrator: background music plays and the captions carry the whole message. "+
		"Leave the voiceover empty on every scene%s. Each caption is one short line the viewer reads at a glance, "+
		"at most 6 words, and together the captions tell the story in order: the hook, the moment of use, the result, the offer. "+
		"Set each scene's duration_s from 2 to 4 seconds so the picture changes often and the scenes add up to about %d seconds. "+
		"Every visual shows the idea its caption names, people in action, so the ad reads with the sound off. ", presenterExcept(presenter), seconds)
	return s + "The first scene is the hook: its caption is the ad's theme in at most 6 words in the buyer's terms, " +
		"such as the result or the offer, never the brand's name alone (the opening screen also shows the brand's name and logo). " +
		"Hooks are short on-screen lines too."
}

func presenterExcept(presenter bool) string {
	if presenter {
		return " except a presenter's, where the presenter speaks (at most 200 characters)"
	}
	return ""
}

// clearNarration empties every voiceover but a presenter's in a music-only script, so a line the
// writer added anyway is never voiced or charged; the speaker goes with it.
func clearNarration(v *VideoScript, presenter bool) {
	for i := range v.Scenes {
		s := &v.Scenes[i]
		if presenter && s.Shot == "presenter" {
			continue
		}
		s.Voiceover, s.Speaker = "", ""
	}
}
