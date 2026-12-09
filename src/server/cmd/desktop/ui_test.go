package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	clientcore "vrmlanserver/src/client/core"
	"vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/protocol"
)

func TestServerControllerLifecycleAndNativeUIViews(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")

	ctrl, err := NewServerController(cfgPath)
	if err != nil {
		t.Fatalf("new controller: %v", err)
	}
	defer ctrl.Close()

	cfg := core.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = filepath.Join(tmp, "avatars")
	if err := ctrl.SaveConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}

	if err := ctrl.Start(); err != nil {
		t.Fatalf("start server: %v", err)
	}
	snap := ctrl.Snapshot()
	if !snap.Running || snap.BoundAddr == "" {
		t.Fatalf("expected running server with bound addr, got %+v", snap)
	}

	// Connect a real client/core instance and verify Rooms snapshot reflects it
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli := clientcore.NewClient(clientcore.Callbacks{})
	_ = cli.SetAvatarCacheDir(filepath.Join(tmp, "client_avatars"))
	defer cli.Disconnect()

	if _, err := cli.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: snap.BoundAddr,
		Name:       "UIDashboardTester",
		ClientType: protocol.ClientTypeDesktop,
	}); err != nil {
		t.Fatalf("connect test client: %v", err)
	}

	// Connect a second client in SocialOnly mode (online, not in any room)
	cliSocial := clientcore.NewClient(clientcore.Callbacks{})
	_ = cliSocial.SetAvatarCacheDir(filepath.Join(tmp, "client_avatars"))
	defer cliSocial.Disconnect()
	if _, err := cliSocial.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: snap.BoundAddr,
		Name:       "SocialWatcher",
		ClientType: protocol.ClientTypeDesktop,
		SocialOnly: true,
	}); err != nil {
		t.Fatalf("connect social client: %v", err)
	}

	snap = ctrl.Snapshot()
	if snap.Status.OnlinePlayers != 2 || snap.Status.InRoomPlayers != 1 || snap.Status.SocialPlayers != 1 || len(snap.Rooms) != 1 || len(snap.Rooms[0].Players) != 1 || len(snap.SocialPlayers) != 1 {
		t.Fatalf("expected 1 room player + 1 social player, got online=%d inRoom=%d social=%d rooms=%+v socialList=%+v",
			snap.Status.OnlinePlayers, snap.Status.InRoomPlayers, snap.Status.SocialPlayers, snap.Rooms, snap.SocialPlayers)
	}

	// Standalone server UI can promote/revoke player as admin live (both in-room and social) and persist adminUuids
	if err := ctrl.SetPlayerAdmin(cli.PlayerUUID(), true); err != nil {
		t.Fatalf("set player admin: %v", err)
	}
	if err := ctrl.SetPlayerAdmin(cliSocial.PlayerUUID(), true); err != nil {
		t.Fatalf("set social player admin: %v", err)
	}
	snap = ctrl.Snapshot()
	if !snap.Rooms[0].Players[0].IsAdmin || !snap.SocialPlayers[0].IsAdmin || len(snap.Config.AdminUUIDs) != 2 {
		t.Fatalf("expected promoted admins in snapshot & config, got roomPlayer=%+v socialPlayer=%+v admins=%+v",
			snap.Rooms[0].Players[0], snap.SocialPlayers[0], snap.Config.AdminUUIDs)
	}

	// Render all 3 MyGo Native UI tabs headlessly via ui.NewTester to verify zero layout/runtime panics
	// and verify Snapshot()+View() stays fast (no per-frame OS syscalls like net.Interfaces).
	app := NewServerApp(ctrl)
	app.disableClipboard = true
	tester := ui.NewTester(app.View, 980, 680)
	start := time.Now()
	for i := 0; i < 15; i++ {
		app.activeTab = i % 3
		tester.Frame()
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("15 UI frames took too long (%v); check for blocking syscalls in View()", elapsed)
	}

	if err := ctrl.SetPlayerAdmin(cli.PlayerUUID(), false); err != nil {
		t.Fatalf("revoke player admin: %v", err)
	}
	if err := ctrl.SetPlayerAdmin(cliSocial.PlayerUUID(), false); err != nil {
		t.Fatalf("revoke social player admin: %v", err)
	}
	if ctrl.Snapshot().Rooms[0].Players[0].IsAdmin || ctrl.Snapshot().SocialPlayers[0].IsAdmin || len(ctrl.Snapshot().Config.AdminUUIDs) != 0 {
		t.Fatal("expected admin permissions revoked")
	}

	// Verify restart cleanly applies updated config
	cfg.ServerName = "RestartedVRMServer"
	if err := ctrl.Restart(&cfg); err != nil {
		t.Fatalf("restart server: %v", err)
	}
	snap = ctrl.Snapshot()
	if !snap.Running || snap.Config.ServerName != "RestartedVRMServer" {
		t.Fatalf("expected restarted server with updated name, got %+v", snap.Config)
	}

	if err := ctrl.Stop(); err != nil {
		t.Fatalf("stop server: %v", err)
	}
	if ctrl.Snapshot().Running {
		t.Fatal("expected server stopped")
	}
}

func TestServerAppPortFormNoColonAndDefault25545(t *testing.T) {
	tmp := t.TempDir()
	ctrl, err := NewServerController(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatalf("new controller: %v", err)
	}
	defer ctrl.Close()

	if ctrl.Snapshot().Config.ListenAddr != ":25545" {
		t.Fatalf("expected default ListenAddr :25545, got %q", ctrl.Snapshot().Config.ListenAddr)
	}

	app := NewServerApp(ctrl)
	if app.cfgListenPort != "25545" {
		t.Fatalf("expected UI port field without colon '25545', got %q", app.cfgListenPort)
	}

	app.cfgListenPort = "26000"
	parsed, err := app.parseFormConfig()
	if err != nil {
		t.Fatalf("parseFormConfig failed: %v", err)
	}
	if parsed.ListenAddr != ":26000" {
		t.Fatalf("expected parsed ListenAddr :26000, got %q", parsed.ListenAddr)
	}

	app.cfgListenPort = "99999"
	if _, err := app.parseFormConfig(); err == nil {
		t.Fatal("expected out-of-range port to fail validation")
	}
}

func TestDesktopStandaloneRoomManagementPersistenceAndUI(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")

	usdzPath := filepath.Join(tmp, "Classroom.usdz")
	if err := os.WriteFile(usdzPath, bytes.Repeat([]byte("USDZ-UI-TEST-DATA-"), 4096), 0o644); err != nil {
		t.Fatalf("write usdz: %v", err)
	}
	coverPath := filepath.Join(tmp, "cover.png")
	img := image.NewRGBA(image.Rect(0, 0, 24, 16))
	img.Set(2, 2, color.RGBA{R: 80, G: 180, B: 255, A: 255})
	var coverBuf bytes.Buffer
	if err := png.Encode(&coverBuf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(coverPath, coverBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write cover: %v", err)
	}

	ctrl, err := NewServerController(cfgPath)
	if err != nil {
		t.Fatalf("new controller: %v", err)
	}
	cfg := core.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = filepath.Join(tmp, "cache", "avatars")
	cfg.WorldCacheDir = filepath.Join(tmp, "cache", "worlds")
	cfg.CoverCacheDir = filepath.Join(tmp, "cache", "covers")
	if err := ctrl.SaveConfig(cfg); err != nil {
		t.Fatalf("save config: %v", err)
	}
	if err := ctrl.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	created, err := ctrl.CreateRoom(core.PersistentRoomConfig{
		Name:             "Classroom USD",
		MaxPlayers:       6,
		LayoutType:       protocol.RoomLayoutRound,
		RoundRadius:      1.5,
		WorldType:        protocol.WorldTypeUSD,
		USDZPath:         usdzPath,
		CoverPath:        coverPath,
		WorldRotationDeg: [3]float32{-90, 45, 0},
	})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	if created.RoomID == 0 || created.WorldType != protocol.WorldTypeUSD || created.CoverHash == "" || !created.Persistent {
		t.Fatalf("unexpected created room: %+v", created)
	}
	if created.WorldRotationDeg == nil || *created.WorldRotationDeg != [3]float32{-90, 45, 0} {
		t.Fatalf("expected created WorldRotationDeg=[-90 45 0], got %v", created.WorldRotationDeg)
	}

	// Render room cards + open room editor with cover preview & rotation fields via ui.NewTester
	app := NewServerApp(ctrl)
	app.disableClipboard = true
	app.disableDialogs = true
	app.openEditRoomEditor(ctrl.Snapshot().Rooms[1])
	if app.roomRotX != "-90" || app.roomRotY != "45" || app.roomRotZ != "0" {
		t.Fatalf("expected editor rotation strings (-90,45,0), got (%q,%q,%q)", app.roomRotX, app.roomRotY, app.roomRotZ)
	}
	app.roomRotX = "999"
	if _, err := app.parseRoomForm(); err == nil {
		t.Fatal("expected out-of-range rotation angle to fail parseRoomForm")
	}
	app.roomRotX = "-90"
	parsedForm, err := app.parseRoomForm()
	if err != nil || parsedForm.WorldRotationDeg != [3]float32{-90, 45, 0} {
		t.Fatalf("unexpected parseRoomForm result: %+v err=%v", parsedForm, err)
	}
	tester := ui.NewTester(app.View, 980, 680)
	start := time.Now()
	for i := 0; i < 10; i++ {
		tester.Frame()
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("10 room-editor frames took too long (%v)", elapsed)
	}

	// Update room name + rotation & verify
	updated, err := ctrl.UpdateRoom(core.PersistentRoomConfig{
		RoomID:           created.RoomID,
		Name:             "Classroom Renamed",
		MaxPlayers:       5,
		LayoutType:       protocol.RoomLayoutSideBySide,
		RoundRadius:      1.5,
		WorldType:        protocol.WorldTypeUSD,
		USDZPath:         usdzPath,
		CoverHash:        created.CoverHash,
		WorldRotationDeg: [3]float32{0, 180, -15},
	})
	if err != nil {
		t.Fatalf("UpdateRoom: %v", err)
	}
	if updated.Name != "Classroom Renamed" || updated.LayoutType != protocol.RoomLayoutSideBySide {
		t.Fatalf("unexpected updated room: %+v", updated)
	}
	if updated.WorldRotationDeg == nil || *updated.WorldRotationDeg != [3]float32{0, 180, -15} {
		t.Fatalf("unexpected updated WorldRotationDeg: %v", updated.WorldRotationDeg)
	}

	ctrl.Close()

	// Restart a fresh ServerController against the exact same config.json & rooms.json!
	ctrl2, err := NewServerController(cfgPath)
	if err != nil {
		t.Fatalf("new controller after restart: %v", err)
	}
	defer ctrl2.Close()
	if err := ctrl2.Start(); err != nil {
		t.Fatalf("start after restart: %v", err)
	}

	snap2 := ctrl2.Snapshot()
	var found *core.RoomSnapshot
	for i := range snap2.Rooms {
		if snap2.Rooms[i].RoomID == created.RoomID {
			found = &snap2.Rooms[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected persisted USD room #%d after restart, got rooms=%+v", created.RoomID, snap2.Rooms)
	}
	if found.Name != "Classroom Renamed" || found.WorldType != protocol.WorldTypeUSD ||
		found.WorldAssetHash != created.WorldAssetHash || found.CoverHash != created.CoverHash ||
		found.WorldRotationDeg != [3]float32{0, 180, -15} {
		t.Fatalf("restored desktop room mismatch: %+v", *found)
	}

	// Delete room and verify removal persists
	if err := ctrl2.DeleteRoom(created.RoomID); err != nil {
		t.Fatalf("DeleteRoom: %v", err)
	}
	if len(ctrl2.Snapshot().Rooms) != 1 {
		t.Fatalf("expected only Lobby remaining after delete, got %+v", ctrl2.Snapshot().Rooms)
	}
}
