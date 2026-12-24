package moderation

import (
	_ "embed"
	"strings"
	"sync"

	"vrmlanserver/src/shared/moderation/internal/wordpack"
)

//go:embed dictionary.bin
var packedDictionary []byte

type dictionary struct {
	exact   map[string]bool
	aliases phoneticAliases
	phrases []string
}

var supplemental = sync.OnceValue(func() dictionary {
	data, err := wordpack.Decode(packedDictionary, "names-v1")
	if err != nil {
		panic("invalid embedded name dictionary: " + err.Error())
	}
	dict := dictionary{exact: make(map[string]bool), aliases: make(phoneticAliases)}
	for line := range strings.SplitSeq(string(data), "\n") {
		if phrase, ok := strings.CutPrefix(line, "*"); ok {
			dict.phrases = append(dict.phrases, phrase)
		} else if alias, ok := strings.CutPrefix(line, "@"); ok {
			dict.aliases[alias] = true
		} else if line != "" && !strings.HasPrefix(line, "!@") {
			dict.exact[line] = true
		}
	}
	return dict
})

func (d dictionary) matches(key string) bool {
	// Names and ambiguous words are matched as a whole, including numeric decorations.
	if d.exact[key] || d.exact[strings.Trim(key, "0123456789")] {
		return true
	}
	for _, phrase := range d.phrases {
		if strings.Contains(key, phrase) {
			return true
		}
	}
	return false
}
