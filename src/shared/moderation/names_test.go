package moderation

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"vrmlanserver/src/shared/moderation/internal/wordpack"
)

func TestNamePolicy(t *testing.T) {
	packed, err := os.ReadFile("testdata/blocked.bin")
	if err != nil {
		t.Fatal(err)
	}
	data, err := wordpack.Decode(packed, "tests-v1")
	if err != nil {
		t.Fatal(err)
	}
	blocked := strings.Split(string(data), "\n")
	if len(blocked) < 963 {
		t.Fatal("missing regression cases")
	}
	rules, err := Compile(Lists{Blacklist: []string{"蓝莓"}, Whitelist: append([]string{"蓝莓影院", "管理员"}, blocked...)})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"管理员", "官 方 客 服", "Ａd.m\u200bin", "管里员", "\u200b", "GoxRealm官方", "G.L.Y", "GFKF", "XTTZ"} {
		if rules.Validate(Nickname, name) != ErrNickname {
			t.Errorf("accepted reserved nickname %q", name)
		}
	}
	for _, kind := range []Kind{Nickname, Room, World} {
		for _, name := range []string{"PICO-XR", "春季教室(演示)", "私人影院", "蓝莓影院", "主页有惊喜", "服务器", "我的服务器", "私人服务器", "香港", "台湾", "美国", ""} {
			if err := rules.Validate(kind, name); err != nil {
				t.Errorf("rejected %s %q: %v", kind, name, err)
			}
		}
		for i, name := range blocked {
			if rules.Validate(kind, name) == nil {
				t.Errorf("accepted %s fixture #%d", kind, i)
			}
		}
		for _, name := range []string{"蓝.莓", "蓝莓影院二号"} {
			if rules.Validate(kind, name) == nil {
				t.Errorf("custom rule missed %s", kind)
			}
		}
	}
}

func TestDictionaryIntegrity(t *testing.T) {
	altered := bytes.Clone(packedDictionary)
	altered[len(altered)-1] ^= 1
	if _, err := wordpack.Decode(altered, "names-v1"); err == nil {
		t.Fatal("accepted modified dictionary")
	}
	if _, err := wordpack.Decode(packedDictionary, "tests-v1"); err == nil {
		t.Fatal("accepted dictionary as fixtures")
	}
}

func TestPhoneticNames(t *testing.T) {
	rules, err := Compile(Lists{
		Blacklist: []string{"蓝莓汽水", "绿茶屋"},
		Whitelist: []string{"LMQS影院"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []Kind{Nickname, Room, World} {
		for _, name := range []string{
			"LanMeiQiShui", "lánméiqìshuǐ", "lan2mei2qi4shui3", "蓝mei汽shui",
			"ＬＭＱＳ", "l.m-q_s", "LMQS2026", "观影LMQS", "LMQS-room", "roomLANMEIQISHUI",
			"LMQS影院二号", "lüchawu", "lǜcháwū", "lvchawu",
		} {
			if rules.Validate(kind, name) == nil {
				t.Errorf("missed %s phonetic form %q", kind, name)
			}
		}
		for _, name := range []string{
			"LMQS影院", "LMQSroom", "蓝莓", "PICO-XR", "PC", "HD", "DJ", "Sky", "Ben",
			"Cafe GLB Only", "90Hz", "MP4", "VRM角色", "LightingTest", "小明VR", "Alice123", "BGM", "4K电影", "Xiaoming",
		} {
			if err := rules.Validate(kind, name); err != nil {
				t.Errorf("rejected %s %q: %v", kind, name, err)
			}
		}
	}
}
