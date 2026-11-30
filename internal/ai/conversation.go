package ai

import "strings"

// SummaryRole marks the stored summary of a conversation's earlier turns in a history slice
// (sessions.Service.LoadHistory puts it first). It is never sent as a role: Conversation folds it
// into the system prompt.
const SummaryRole = "summary"

// DefaultReplayMessages is how many earlier messages (three turns) a reply sees word for word;
// anything older reaches the model through the conversation's summary.
const DefaultReplayMessages = 6

// Recap is a short plain-text account of a conversation for a step that is not itself a chat
// reply (a specialist's brief): the summary, then the last keep messages, each cut to perMsg
// characters, the whole at most max characters (the newest kept). Empty without history.
func Recap(history []Message, keep, perMsg, max int) string {
	var summary string
	var turns []Message
	for _, m := range history {
		switch m.Role {
		case SummaryRole:
			summary = strings.TrimSpace(m.Content)
		case "user", "assistant":
			turns = append(turns, m)
		}
	}
	if keep > 0 && len(turns) > keep {
		turns = turns[len(turns)-keep:]
	}
	var b strings.Builder
	if summary != "" {
		b.WriteString("Summary: " + summary + "\n")
	}
	for _, m := range turns {
		who := "Assistant"
		if m.Role == "user" {
			who = "Owner"
		}
		text := strings.Join(strings.Fields(m.Content), " ")
		if r := []rune(text); perMsg > 0 && len(r) > perMsg {
			text = string(r[:perMsg]) + "…"
		}
		b.WriteString(who + ": " + text + "\n")
	}
	out := strings.TrimSpace(b.String())
	if r := []rune(out); max > 0 && len(r) > max {
		out = "…" + string(r[len(r)-max:])
	}
	return out
}

// Conversation builds the messages of one reply, the same way for every chat path: the system
// prompt with the conversation's summary after it, the last keep messages, then the question.
// The system prompt comes first and changes least, so a provider's prompt cache can reuse it.
func Conversation(system string, history []Message, keep int, question string) []Message {
	var summary string
	turns := make([]Message, 0, len(history))
	for _, m := range history {
		if m.Role == SummaryRole {
			summary = strings.TrimSpace(m.Content)
			continue
		}
		turns = append(turns, m)
	}
	if keep > 0 && len(turns) > keep {
		turns = turns[len(turns)-keep:]
	}
	if summary != "" {
		note := "Earlier in this conversation (a summary of what was said before the messages below):\n" + summary
		if system == "" {
			system = note
		} else {
			system += "\n\n" + note
		}
	}
	out := make([]Message, 0, len(turns)+2)
	if system != "" {
		out = append(out, Message{Role: "system", Content: system})
	}
	out = append(out, turns...)
	return append(out, Message{Role: "user", Content: question})
}
