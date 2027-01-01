package compliance

import (
	"strings"

	"golang.org/x/text/unicode/norm"
)

// plainLetters writes look-alike signs as the letters they stand for, for reading only: the bold and
// slanted letters people copy from "fancy text" pages (U+1D400 and on, full-width letters) and the
// signs without a width between two letters. A banned word written with them passed every rule, and
// Meta's ad standards forbid exactly that (Circumventing Systems, read 2027-01-01).
func plainLetters(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	return norm.NFKC.String(strings.Map(func(r rune) rune {
		switch r {
		case '\u00ad', '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff':
			return -1
		}
		return r
	}, s))
}
