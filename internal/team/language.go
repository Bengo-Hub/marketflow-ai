package team

// languageName is how a writer is told the language: English, Swahili or the everyday Kenyan mix
// of both (code "mix", owner 2026-12-03, the default for Kenyan businesses).
func languageName(code string) string {
	switch code {
	case "review":
		// A review reply answers in the review's own language (growth plan Phase 6).
		return "the same language the review in FORM review_text is written in (English when it has no words)"
	case "chat":
		// A follow-up message goes on in the language the person wrote in.
		return "the same language FORM last_reply is written in (English when it is not given)"
	case "sw":
		return "Swahili"
	case "mix":
		// The way most Kenyans talk (owner, 2026-12-03): mostly English, with a Swahili word or
		// short phrase dropped in to stress a point, e.g. "Parents, si watoto wako wako kwa screen
		// siku mzima hii holiday? What if that screen time became something productive?"
		return "mostly English, the way Kenyans talk: drop in a Swahili word or a short Swahili phrase only to stress a point or sound warm (about one or two per scene, never whole Swahili sentences in a row), natural and respectful, no heavy slang"
	}
	return "English"
}
