package rag

import (
	"net/url"
	"strings"
)

// Answers cite the help article they came from (owner, 7 December 2026, plan C4): when the best
// knowledge base match was made from a help article (metadata.help_url, e.g. Hadia's help centre
// seeded by hadia-api tools/helpgen), the answer ends with a "More help" link to it. Only https
// links from the knowledge base are used, never one from the model's text.

// minHelpSimilarity is how close the best match must be before its article is offered; below
// it the answer likely came from somewhere else.
const minHelpSimilarity = 0.45

// withHelpLink appends the best match's article to answer, unless the answer already links it.
func withHelpLink(answer string, chunks []SearchResult) string {
	link, title := bestHelpLink(chunks)
	if link == "" || strings.TrimSpace(answer) == "" || strings.Contains(answer, link) {
		return answer
	}
	return strings.TrimRight(answer, "\n ") + "\n\nMore help: [" + title + "](" + link + ")"
}

// bestHelpLink is the article of the most similar chunk, when it has one and is close enough.
func bestHelpLink(chunks []SearchResult) (string, string) {
	var best *SearchResult
	for i := range chunks {
		if best == nil || chunks[i].Similarity > best.Similarity {
			best = &chunks[i]
		}
	}
	if best == nil || best.HelpURL == "" || best.Similarity < minHelpSimilarity {
		return "", ""
	}
	u, err := url.Parse(best.HelpURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", ""
	}
	title := strings.NewReplacer("[", "", "]", "").Replace(strings.TrimSpace(best.Title))
	if title == "" {
		title = "Help article"
	}
	return u.String(), title
}
