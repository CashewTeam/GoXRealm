package main

import (
	"context"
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

	snap = ctrl.Snapshot()
	if snap.Status.OnlinePlayers != 1 || len(snap.Rooms) != 1 || len(snap.Rooms[0].Players) != 1 {
		t.Fatalf("expected 1 player in lobby snapshot, got online=%d rooms=%+v", snap.Status.OnlinePlayers, snap.Rooms)
	}

	// Standalone server UI can promote/revoke player as admin live and persist adminUuids
	if err := ctrl.SetPlayerAdmin(cli.PlayerUUID(), true); err != nil {
		t.Fatalf("set player admin: %v", err)
	}
	snap = ctrl.Snapshot()
	if !snap.Rooms[0].Players[0].IsAdmin || len(snap.Config.AdminUUIDs) != 1 {
		t.Fatalf("expected promoted player admin in snapshot & config, got player=%+v admins=%+v", snap.Rooms[0].Players[0], snap.Config.AdminUUIDs)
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
	if ctrl.Snapshot().Rooms[0].Players[0].IsAdmin || len(ctrl.Snapshot().Config.AdminUUIDs) != 0 {
		t.Fatal("expected admin permission revoked")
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
