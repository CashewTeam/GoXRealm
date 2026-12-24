package moderation

import (
	"strings"
	"unicode"

	"github.com/mozillazg/go-pinyin"
	"golang.org/x/text/unicode/norm"
)

type phoneticAliases map[string]bool

func isLatinLetter(r rune) bool { return r >= 'a' && r <= 'z' }
func isHan(r rune) bool         { return unicode.Is(unicode.Han, r) }

func transliterate(key string) string {
	args := pinyin.NewArgs()
	args.Fallback = func(r rune, _ pinyin.Args) []string { return []string{string(r)} }
	return strings.Join(pinyin.LazyPinyin(key, args), "")
}

// The regular name key already folds case, full-width forms and separators.
// Fold marked vowels and numeric tones here, without altering literal rules.
var umlaut = strings.NewReplacer("ü", "v", "ǖ", "v", "ǘ", "v", "ǚ", "v", "ǜ", "v")

func foldTones(key string) string {
	key = umlaut.Replace(key)
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(key))
}

func removeToneNumbers(key string) string {
	return strings.Map(func(r rune) rune {
		if r >= '1' && r <= '5' {
			return -1
		}
		return r
	}, key)
}

// Keep the unbroken spelling for inserted separators and also retain word
// boundaries so that "ABC-room" can match ABC without matching "abcde".
type phoneticName struct {
	key        string
	mixedSound string
	tokens     []string
}

func latinTokens(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !isLatinLetter(r) })
}

func newPhoneticName(name, folded string) phoneticName {
	if !strings.ContainsFunc(folded, isLatinLetter) {
		return phoneticName{}
	}
	key := removeToneNumbers(folded)
	result := phoneticName{key: key}
	if strings.ContainsFunc(key, isHan) {
		result.mixedSound = transliterate(folded)
	}
	if name != key {
		result.tokens = latinTokens(foldTones(strings.ToLower(norm.NFKC.String(name))))
	}
	return result
}

func (aliases phoneticAliases) whole(key string) bool {
	return aliases[strings.Trim(key, "0123456789")]
}

func (aliases phoneticAliases) matches(name phoneticName) bool {
	if name.key == "" || len(aliases) == 0 {
		return false
	}
	if aliases.whole(name.key) || name.mixedSound != "" && aliases.whole(removeToneNumbers(name.mixedSound)) {
		return true
	}
	for _, token := range name.tokens {
		if len(token) >= 3 && aliases[token] {
			return true
		}
	}
	// Never scan short initials inside English words. For longer romanizations
	// also check bounded substrings to catch wrappers around the spelling.
	for _, token := range latinTokens(name.key) {
		if len(token) >= 3 && aliases[token] {
			return true
		}
		for start := 0; start+6 <= len(token); start++ {
			for end := start + 6; end <= min(start+32, len(token)); end++ {
				if aliases[token[start:end]] {
					return true
				}
			}
		}
	}
	return false
}
