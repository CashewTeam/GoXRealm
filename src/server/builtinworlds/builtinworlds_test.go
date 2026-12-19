package builtinworlds_test

import (
	"errors"
	"path/filepath"
	"testing"

	"vrmlanserver/src/server/builtinworlds"
	"vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/protocol"
)

func TestPrepareAndRegisterAllBuiltInWorlds(t *testing.T) {
	tmp := t.TempDir()
	extractDir := filepath.Join(tmp, "builtin_worlds")

	prepared, err := builtinworlds.PrepareAll(extractDir)
	if err != nil {
		t.Fatalf("PrepareAll failed: %v", err)
	}
	if len(prepared) != 2 {
		t.Fatalf("expected 2 built-in worlds, got %d", len(prepared))
	}

	// Second call must hit the .ok fast-path cleanly.
	prepared2, err := builtinworlds.PrepareAll(extractDir)
	if err != nil {
		t.Fatalf("PrepareAll second call failed: %v", err)
	}
	if len(prepared2) != len(prepared) {
		t.Fatalf("expected %d worlds on second call, got %d", len(prepared), len(prepared2))
	}

	cfg := core.DefaultConfig()
	cfg.EnableUSDWorlds = true
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
	cfg.WorldsConfigPath = filepath.Join(tmp, "worlds.json")
	cfg.RoomsConfigPath = filepath.Join(tmp, "rooms.json")
	cfg.Normalize()

	srv := core.NewServer(cfg)
	if _, err := builtinworlds.RegisterAll(srv, extractDir, cfg.MaxPlayers); err != nil {
		t.Fatalf("RegisterAll first call failed: %v", err)
	}
	// Idempotent second call
	if _, err := builtinworlds.RegisterAll(srv, extractDir, cfg.MaxPlayers); err != nil {
		t.Fatalf("RegisterAll second call failed: %v", err)
	}

	// Verify both canonical worlds exist with exact VRMCHNK1 blob hashes matching manifests
	byID := make(map[string]core.WorldSnapshot)
	for _, w := range srv.ListWorlds() {
		byID[w.WorldID] = w
	}

	for _, p := range prepared {
		w, ok := byID[p.WorldID]
		if !ok {
			t.Fatalf("missing registered world %s (available=%v)", p.WorldID, byID)
		}
		if !w.IsBuiltInDemo {
			t.Fatalf("expected world %s IsBuiltInDemo=true", p.WorldID)
		}
		if w.WorldAssetHash != p.Manifest.USDZBlobSHA256 {
			t.Fatalf("world %s USDZ blob hash mismatch: got=%s want=%s", p.WorldID, w.WorldAssetHash, p.Manifest.USDZBlobSHA256)
		}
		if w.WorldGlbHash != p.Manifest.GLBBlobSHA256 {
			t.Fatalf("world %s GLB blob hash mismatch: got=%s want=%s", p.WorldID, w.WorldGlbHash, p.Manifest.GLBBlobSHA256)
		}
		if w.CoverHash == "" {
			t.Fatalf("world %s missing cover hash", p.WorldID)
		}
		if w.PublicRoomCount != 1 {
			t.Fatalf("world %s expected 1 persistent public room, got %d", p.WorldID, w.PublicRoomCount)
		}
		if err := srv.DeleteWorld(p.WorldID); !errors.Is(err, core.ErrWorldProtected) {
			t.Fatalf("expected DeleteWorld(%s) to return ErrWorldProtected, got %v", p.WorldID, err)
		}
	}

	if byID[protocol.BuiltInCinemaWorldID].DefaultLayoutType != protocol.RoomLayoutSideBySide {
		t.Fatalf("expected PrivateCinema default layout SideBySide (1), got %d", byID[protocol.BuiltInCinemaWorldID].DefaultLayoutType)
	}
	if byID[protocol.BuiltInDemoWorldID].DefaultLayoutType != protocol.RoomLayoutRound {
		t.Fatalf("expected SpringClassroom default layout Round (0), got %d", byID[protocol.BuiltInDemoWorldID].DefaultLayoutType)
	}

	// Verify restart persistence (reload from worlds.json + rooms.json, then RegisterAll again)
	srv2 := core.NewServer(cfg)
	if _, err := builtinworlds.RegisterAll(srv2, extractDir, cfg.MaxPlayers); err != nil {
		t.Fatalf("RegisterAll after restart failed: %v", err)
	}
	if len(srv2.ListWorlds()) != 3 { // xr_default + demo_spring_classroom + demo_private_cinema
		t.Fatalf("expected 3 total worlds after restart, got %d", len(srv2.ListWorlds()))
	}
	if len(srv2.ListRooms()) != 3 { // Lobby #0 + SpringClassroom + PrivateCinema
		t.Fatalf("expected 3 total rooms after restart, got %d", len(srv2.ListRooms()))
	}
}
