package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/protocol"
)

func TestNamePolicyHotReload(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ResolveRelativePaths(filepath.Join(t.TempDir(), "config.json"))
	srv := NewServer(cfg)
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	path := cfg.NamePolicyPath
	if err := SaveNamePolicy(path, moderation.Lists{Blacklist: []string{"蓝莓", "蓝莓汽水", "Player"}, Whitelist: []string{"蓝莓影院"}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for srv.checkName(moderation.Room, "蓝莓") == nil {
		if time.Now().After(deadline) {
			t.Fatal("policy was not reloaded")
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, name := range []string{"蓝莓", "LanMeiQiShui", "LMQS", ""} {
		_, _, err := srv.RegisterPlayer(protocol.HelloData{ProtocolVersion: protocol.ProtocolVersion, Name: name}, &mockSender{})
		if !errors.Is(err, moderation.ErrNickname) {
			t.Fatalf("nickname %q: %v", name, err)
		}
	}
	if _, err := srv.CreateRoomFromRequest(nil, protocol.RoomCreateRequest{Name: "蓝.莓"}); err == nil {
		t.Fatal("accepted banned room")
	}
	if _, err := srv.CreateRoom("蓝莓影院", 4); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"{", "{}", "{\"blacklist\":[],\"whitelist\":null}", ""} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := srv.policy.reload(); err == nil || srv.checkName(moderation.World, "蓝莓") == nil {
			t.Fatal("invalid update replaced active policy")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.policy.reload(); err == nil || srv.checkName(moderation.Room, "蓝莓") == nil {
		t.Fatal("deletion reset active policy")
	}
	if err := SaveNamePolicy(path, moderation.Lists{Blacklist: []string{}, Whitelist: []string{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.policy.reload(); err != nil || srv.checkName(moderation.Room, "蓝莓") != nil || srv.checkName(moderation.Room, "LMQS") != nil {
		t.Fatal("could not reset policy")
	}
}
