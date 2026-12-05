package media

import (
	"regexp"
	"strings"
)

// Writer's notes never reach the screen (2026-12-05: a POS ad's end card showed "[NEED: POS
// System price in KES and what it includes]"). The script writer marks a fact it needs with a
// bracketed note; the owner sees it in the Studio editor, but a caption, a voice-over or a picture
// prompt is made without it.

// scriptNote matches a bracketed writer's note: [NEED: ...], [TODO ...], [note ...], [confirm ...]
// and any other square-bracketed aside, including one cut off at the end of the text.
var scriptNote = regexp.MustCompile(`\s*\[[^\]]*(\]|$)`)

// stripNotes removes the notes from one text and tidies the spacing left behind.
func stripNotes(s string) string {
	if !strings.Contains(s, "[") {
		return s
	}
	return strings.TrimSpace(strings.Join(strings.Fields(scriptNote.ReplaceAllString(s, "")), " "))
}

// StripNotes is the scenes with every writer's note taken out of the caption, the voice-over and
// the visual.
func StripNotes(scenes []ScriptScene) []ScriptScene {
	out := make([]ScriptScene, len(scenes))
	for i, s := range scenes {
		s.Caption, s.Voiceover, s.Visual = stripNotes(s.Caption), stripNotes(s.Voiceover), stripNotes(s.Visual)
		out[i] = s
	}
	return out
}
