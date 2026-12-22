// Package moderation implements the offline name policy shared by the server and clients.
package moderation

import (
	"errors"
	"strings"
	"sync"
	"unicode/utf8"

	swd "github.com/kirklin/go-swd"
	"github.com/mozillazg/go-pinyin"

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

// Transliterate only for protected roles. Applying homophone matching to the
// whole dictionary would reject many unrelated short names.
func reserved(key string) bool {
	args := pinyin.NewArgs()
	args.Fallback = func(r rune, _ pinyin.Args) []string { return []string{string(r)} }
	sound := strings.Join(pinyin.LazyPinyin(key, args), "")
	return sound == "admin" || sound == "administrator" || sound == "system" ||
		strings.Contains(sound, "guanliyuan") || strings.Contains(sound, "guanfangkefu") ||
		strings.Contains(sound, "xitongtongzhi") || strings.Contains(sound, "goxrealmguanfang")
}

func Validate(kind Kind, name string) error { return (*Rules)(nil).Validate(kind, name) }

// Rules are immutable after compilation. The allowlist exempts a whole name
// from operator-defined rules only, never a substring of another name.
type Rules struct {
	deny  *swd.Engine
	allow map[string]bool
}

type Lists struct {
	Blacklist []string `json:"blacklist"`
	Whitelist []string `json:"whitelist"`
}

func Compile(l Lists) (*Rules, error) {
	r := &Rules{allow: make(map[string]bool)}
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
		words[wordpack.Compact(wordpack.Normalized(word))] = swd.Custom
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
	if clean == "" || (kind == Nickname && reserved(key)) {
		return invalid
	}
	for _, m := range builtin().MatchAll(key) {
		if m.Risk == swd.RiskHigh {
			return invalid
		}
		switch m.Label {
		case swd.PoliticalFigure, swd.PoliticalEntity,
			swd.SexualSuggestive, swd.SexualTerms,
			swd.ViolentIncidents, swd.ContrabandEntity,
			swd.InappropriateProfanity, swd.InappropriateOral, swd.InappropriateEthics,
			swd.InappropriateSuperstition, swd.ReligionGeneral:
			return invalid
		}
	}
	if supplemental().matches(key) {
		return invalid
	}
	if r != nil && r.deny != nil && !r.allow[clean] && r.deny.Detect(key) {
		return invalid
	}
	return nil
}
