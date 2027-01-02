// Package plain writes generated text with the characters a person types. Models put in long dashes,
// hyphens that do not break and invisible spaces, and readers take those for a machine's writing
// (owner's rule). On 2027-01-02 half of the campaigns carried them in their names.
package plain

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	keys = strings.NewReplacer("\u2010", "-", "\u2011", "-", "\u2012", "\u2013", "\u2015", "\u2014",
		"\u00a0", " ", "\u2009", " ", "\u202f", " ", "\u200b", "", "\u2060", "", "\ufeff", "")
	dashRange = regexp.MustCompile(`(\d)[ \t]*[\x{2013}\x{2014}][ \t]*((?:KES|KSh|USD|\$)?[ \t]?\d)`)
	dashStart = regexp.MustCompile(`(?m)^([ \t]*)[\x{2013}\x{2014}][ \t]*`)
	dashEnd   = regexp.MustCompile(`(?m)[ \t]*[\x{2013}\x{2014}][ \t]*$`)
	dashInner = regexp.MustCompile(`[ \t]*\x{2014}[ \t]*|[ \t]+\x{2013}[ \t]+`)
)

// Text writes "KES 200 to 500" for a range, a comma for a dash between words, "- " for one that opens
// a line, and a plain hyphen or space for their look-alikes.
func Text(s string) string {
	if !strings.ContainsAny(s, "\u2010\u2011\u2012\u2013\u2014\u2015\u00a0\u2009\u202f\u200b\u2060\ufeff") {
		return s
	}
	s = dashRange.ReplaceAllString(keys.Replace(s), "$1 to $2")
	s = dashEnd.ReplaceAllString(dashStart.ReplaceAllString(s, "$1- "), "")
	return strings.ReplaceAll(dashInner.ReplaceAllString(s, ", "), "\u2013", "-")
}

// JSON is a writer's JSON answer with every text in it written by Text. What is no JSON comes back as
// it is.
func JSON(body string) string {
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return body
	}
	out, err := json.Marshal(value(v))
	if err != nil {
		return body
	}
	return string(out)
}

func value(v any) any {
	switch v := v.(type) {
	case string:
		return Text(v)
	case []any:
		for i := range v {
			v[i] = value(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = value(v[k])
		}
	}
	return v
}
