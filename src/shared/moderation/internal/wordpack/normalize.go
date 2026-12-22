package wordpack

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

func Normalized(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Mn, unicode.Me) || r == '\u2800' || r == '\u3164' || r == '\u1160' {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFKC.String(text))
}

func Compact(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPunct(r) || unicode.IsSymbol(r) {
			return -1
		}
		return r
	}, text)
}
