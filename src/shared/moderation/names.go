// Package moderation implements the offline name policy shared by the server and clients.
package moderation

import (
	"errors"
	"strings"
	"sync"
	"unicode/utf8"

	swd "github.com/kirklin/go-swd"

	"vrmlanserver/src/shared/moderation/internal/wordpack"
)

var ErrNickname = errors.New("昵称不符合社区规范，请修改后重试")

type Kind string

const (
	Nickname Kind = "nickname"
	Room     Kind = "room"
	World    Kind = "world"
)

var builtin = sync.OnceValue(func() *swd.Engine {
	engine, err := swd.New(swd.WithMaxGap(1))
	if err != nil {
		panic(err)
	} // compiled-in dictionary, independent of operator files
	return engine
})

var reservedInitials = phoneticAliases{"gly": true, "gfkf": true, "xttz": true}

func reserved(folded string, phonetic phoneticName) bool {
	sound := folded
	if phonetic.mixedSound != "" {
		sound = phonetic.mixedSound
	} else if strings.ContainsFunc(folded, isHan) {
		sound = transliterate(folded)
	}
	if sound == "admin" || sound == "administrator" || sound == "system" {
		return true
	}
	sound = removeToneNumbers(sound)
	return strings.Contains(sound, "guanliyuan") || strings.Contains(sound, "guanfangkefu") ||
		strings.Contains(sound, "xitongtongzhi") || strings.Contains(sound, "goxrealmguanfang") ||
		reservedInitials.matches(phonetic)
}

func Validate(kind Kind, name string) error { return (*Rules)(nil).Validate(kind, name) }

// Rules are immutable after compilation. The allowlist exempts a whole name
// from operator-defined rules only, never a substring of another name.
type Rules struct {
	deny    *swd.Engine
	aliases phoneticAliases
	allow   map[string]bool
}

type Lists struct {
	Blacklist []string `json:"blacklist"`
	Whitelist []string `json:"whitelist"`
}

func Compile(l Lists) (*Rules, error) {
	r := &Rules{allow: make(map[string]bool), aliases: make(phoneticAliases)}
	words := make(map[string]swd.Category)
	if len(l.Blacklist)+len(l.Whitelist) > 20000 {
		return nil, errors.New("自定义词条总数不能超过 20000")
	}
	for _, list := range [][]string{l.Blacklist, l.Whitelist} {
		for _, word := range list {
			if !utf8.ValidString(word) || len(word) > 512 || wordpack.Compact(wordpack.Normalized(word)) == "" {
				return nil, errors.New("词条不能为空、仅含符号或超过 512 字节")
			}
		}
	}
	for _, word := range l.Blacklist {
		key := wordpack.Compact(wordpack.Normalized(word))
		words[key] = swd.Custom
		if full, initials := wordpack.Spellings(key); full != "" {
			r.aliases[full] = true
			r.aliases[initials] = true
		}
	}
	for _, word := range l.Whitelist {
		r.allow[wordpack.Normalized(word)] = true
	}
	if len(words) > 0 {
		var err error
		r.deny, err = swd.New(swd.WithoutDefaultDict(), swd.WithWords(words))
		if err != nil {
			return nil, errors.New("自定义词库编译失败")
		}
	}
	return r, nil
}

func (r *Rules) Validate(kind Kind, name string) error {
	var invalid error
	switch kind {
	case Nickname:
		invalid = ErrNickname
	case Room:
		invalid = errors.New("房间名不符合社区规范，请修改后重试")
	case World:
		invalid = errors.New("世界名称不符合社区规范，请修改后重试")
	default:
		return errors.New("未知名称类型")
	}
	// Empty input requests the existing generated default. Servers check the resolved name too.
	if name == "" {
		return nil
	}
	if len(name) > 512 || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n\x00\u2028\u2029\u202a\u202b\u202d\u202e\u2066\u2067\u2068\u2069") {
		return invalid
	}
	clean := wordpack.Normalized(name)
	key := wordpack.Compact(clean)
	if clean == "" {
		return invalid
	}
	for _, m := range builtin().MatchAll(key) {
		if wordpack.BlockedMatch(m) {
			return invalid
		}
	}
	dict := supplemental()
	if dict.matches(key) {
		return invalid
	}
	folded := foldTones(key)
	phonetic := newPhoneticName(name, folded)
	if kind == Nickname && reserved(folded, phonetic) {
		return invalid
	}
	if dict.aliases.matches(phonetic) {
		return invalid
	}
	if r != nil && r.deny != nil && !r.allow[clean] {
		if r.deny.Detect(key) || r.aliases.matches(phonetic) {
			return invalid
		}
	}
	return nil
}
