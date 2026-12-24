package wordpack

import (
	"strings"
	"unicode"

	swd "github.com/kirklin/go-swd"
	"github.com/mozillazg/go-pinyin"
)

// BlockedMatch keeps the generated aliases in sync with the active go-swd labels.
func BlockedMatch(m swd.Match) bool {
	if m.Risk == swd.RiskHigh {
		return true
	}
	switch m.Label {
	case swd.PoliticalFigure, swd.PoliticalEntity,
		swd.SexualSuggestive, swd.SexualTerms,
		swd.ViolentIncidents, swd.ContrabandEntity,
		swd.InappropriateProfanity, swd.InappropriateOral, swd.InappropriateEthics,
		swd.InappropriateSuperstition, swd.ReligionGeneral:
		return true
	}
	return false
}

// Spellings returns the untoned spelling and initials of a Chinese phrase.
// Do not silently drop unknown characters or convert single characters.
func Spellings(word string) (string, string) {
	var full, initials strings.Builder
	args := pinyin.NewArgs()
	for _, r := range word {
		if !unicode.Is(unicode.Han, r) {
			return "", ""
		}
		syllables := pinyin.SinglePinyin(r, args)
		if len(syllables) == 0 || syllables[0] == "" {
			return "", ""
		}
		full.WriteString(syllables[0])
		initials.WriteByte(syllables[0][0])
	}
	if initials.Len() < 2 {
		return "", ""
	}
	return full.String(), initials.String()
}
