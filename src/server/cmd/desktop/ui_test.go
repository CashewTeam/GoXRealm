package main

import (
	"bytes"
	"context"
	"fmt"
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

	if snap.DownloadMbps != 9.5 {
		t.Fatalf("expected 9.5 Mbps idle download budget, got %v", snap.DownloadMbps)
	}
	cfg.UplinkMbps = 20
	if err := ctrl.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if updated := ctrl.Snapshot(); updated.DownloadMbps != 19 || updated.BoundAddr != snap.BoundAddr {
		t.Fatal("uplink change was not applied to the running server")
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
	if snap.Status.OnlinePlayers != 2 || snap.Status.InRoomPlayers != 1 || snap.Status.SocialPlayers != 1 || len(snap.Rooms) != 3 || len(snap.Rooms[0].Players) != 1 || len(snap.SocialPlayers) != 1 {
		t.Fatalf("expected 1 room player + 1 social player + 3 built-in rooms, got online=%d inRoom=%d social=%d rooms=%+v socialList=%+v",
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

	// Render all 4 MyGo Native UI tabs headlessly via ui.NewTester to verify zero layout/runtime panics
	// and verify Snapshot()+View() stays fast (no per-frame OS syscalls like net.Interfaces).
	app := NewServerApp(ctrl)
	app.disableClipboard = true
	tester := ui.NewTester(app.View, 980, 680)
	start := time.Now()
	for i := 0; i < 16; i++ {
		app.activeTab = i % 4
		tester.Frame()
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("16 UI frames took too long (%v); check for blocking syscalls in View()", elapsed)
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
	app.activeTab = 1
	var createdSnap core.RoomSnapshot
	for _, rm := range ctrl.Snapshot().Rooms {
		if rm.RoomID == created.RoomID {
			createdSnap = rm
			break
		}
	}
	app.openEditRoomEditor(createdSnap)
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

	// Delete room and verify removal persists (leaving Lobby #0 + 2 built-in world rooms)
	if err := ctrl2.DeleteRoom(created.RoomID); err != nil {
		t.Fatalf("DeleteRoom: %v", err)
	}
	if len(ctrl2.Snapshot().Rooms) != 3 {
		t.Fatalf("expected Lobby + 2 built-in world rooms remaining after delete, got %+v", ctrl2.Snapshot().Rooms)
	}
}

func TestDesktopInlineRoomEditPreservesScrollAndSwitchesSmoothly(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")

	usdzPath := filepath.Join(tmp, "Gallery.usdz")
	if err := os.WriteFile(usdzPath, bytes.Repeat([]byte("USDZ-SCROLL-TEST-"), 1024), 0o644); err != nil {
		t.Fatalf("write usdz: %v", err)
	}

	ctrl, err := NewServerController(cfgPath)
	if err != nil {
		t.Fatalf("new controller: %v", err)
	}
	defer ctrl.Close()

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

	// Populate 12 persistent rooms so the Rooms tab has a deep scrollable list.
	var createdIDs []uint32
	for i := 1; i <= 12; i++ {
		wt := protocol.WorldTypeDefault
		uPath := ""
		if i >= 9 {
			wt = protocol.WorldTypeUSD
			uPath = usdzPath
		}
		rm, err := ctrl.CreateRoom(core.PersistentRoomConfig{
			Name:        fmt.Sprintf("DeepRoom-%02d", i),
			MaxPlayers:  8,
			LayoutType:  protocol.RoomLayoutRound,
			RoundRadius: 1.25,
			WorldType:   wt,
			USDZPath:    uPath,
		})
		if err != nil {
			t.Fatalf("create room %d: %v", i, err)
		}
		createdIDs = append(createdIDs, rm.RoomID)
	}

	app := NewServerApp(ctrl)
	app.disableClipboard = true
	app.disableDialogs = true
	app.activeTab = 1
	tester := ui.NewTester(app.View, 980, 680)
	tester.Frame()

	if app.roomsScroll.MaxY < 400 {
		t.Fatalf("expected scrollable room list (MaxY >= 400), got MaxY=%v", app.roomsScroll.MaxY)
	}

	// Scroll down near the bottom of the room list so room #10 and #11 are in view.
	tester.Move(480, 460)
	tester.Scroll(480, 460, 0, app.roomsScroll.MaxY-100)
	tester.Frame()
	scrolledY := app.roomsScroll.Y
	if scrolledY < 350 {
		t.Fatalf("expected roomsScroll.Y >= 350 after scrolling down, got %v (MaxY=%v)", scrolledY, app.roomsScroll.MaxY)
	}

	// Verify tab switches & conditional banners preserve roomsScroll.Y.
	app.activeTab = 2
	tester.Frame()
	app.activeTab = 3
	tester.Frame()
	app.activeTab = 1
	tester.Frame()
	if app.roomsScroll.Y != scrolledY {
		t.Fatalf("expected roomsScroll.Y preserved across tab switches (%v), got %v", scrolledY, app.roomsScroll.Y)
	}

	// Click "编辑" on room #10 (near the bottom of the scrolled list).
	targetRoomA := createdIDs[9]  // Room #10 (USD world)
	targetRoomB := createdIDs[10] // Room #11 (USD world)
	if err := tester.Click(fmt.Sprintf("编辑房间 #%d", targetRoomA)); err != nil {
		t.Fatalf("click edit on room #%d: %v", targetRoomA, err)
	}
	tester.Frame()

	if !app.roomEditorOpen || !app.roomEditing || app.roomEditID != targetRoomA {
		t.Fatalf("expected inline editor open for room #%d, got open=%v editing=%v id=%d",
			targetRoomA, app.roomEditorOpen, app.roomEditing, app.roomEditID)
	}
	if app.roomsScroll.Y < 350 {
		t.Fatalf("editing room #%d jumped toward top: roomsScroll.Y=%v (was %v)", targetRoomA, app.roomsScroll.Y, scrolledY)
	}
	if !tester.HasText("收起编辑") || !tester.HasText("编辑中") {
		t.Fatal("expected active card to show '收起编辑' button and '编辑中' pill")
	}
	if !tester.HasText("基础信息") || !tester.HasText("空间与排布") || !tester.HasText("USD 世界资源") || !tester.HasText("房间封面预览与选择") {
		t.Fatal("expected polished editor sections rendered inline")
	}

	// Verify inline editor is rendered directly BELOW room #10's card header (not at the top of the list).
	cardHeaderRect, okHeader := tester.Find(fmt.Sprintf("房间 #%d · DeepRoom-10", targetRoomA))
	editorTitleRect, okEditor := tester.Find(fmt.Sprintf("编辑房间 #%d", targetRoomA))
	if !okHeader || !okEditor {
		t.Fatalf("expected both card header (%v) and inline editor title (%v) found", okHeader, okEditor)
	}
	if editorTitleRect.Y <= cardHeaderRect.Y {
		t.Fatalf("expected inline editor (Y=%v) to render below room #%d header (Y=%v)",
			editorTitleRect.Y, targetRoomA, cardHeaderRect.Y)
	}

	// Smoothly switch inline editing from room #10 directly to room #11 below it without jumping to top!
	// Scroll down past the expanded #10 card so room #11's edit button is visible in the viewport.
	for attempt := 0; attempt < 6; attempt++ {
		if err := tester.Click(fmt.Sprintf("编辑房间 #%d", targetRoomB)); err == nil {
			break
		} else if attempt == 5 {
			t.Fatalf("switch inline edit to room #%d: %v", targetRoomB, err)
		}
		tester.Move(480, 460)
		tester.Scroll(480, 460, 0, 260)
		tester.Frame()
	}
	tester.Frame()

	if !app.roomEditorOpen || !app.roomEditing || app.roomEditID != targetRoomB {
		t.Fatalf("expected inline editor switched to room #%d, got open=%v editing=%v id=%d",
			targetRoomB, app.roomEditorOpen, app.roomEditing, app.roomEditID)
	}
	if app.roomsScroll.Y < 350 {
		t.Fatalf("switching inline edit to room #%d jumped toward top: roomsScroll.Y=%v", targetRoomB, app.roomsScroll.Y)
	}
	cardBRect, okCardB := tester.Find(fmt.Sprintf("房间 #%d · DeepRoom-11", targetRoomB))
	if !okCardB || cardBRect.Y < 200 || cardBRect.Y > 650 {
		t.Fatalf("expected room #%d header anchored inside visible viewport after collapse of upper card, got rect=%+v ok=%v",
			targetRoomB, cardBRect, okCardB)
	}

	// Trigger inline validation error and verify feedback is shown right inside the inline action bar without jumping.
	app.roomMaxPlayers = "0"
	app.submitRoomFormAsync()
	tester.Frame()
	if !tester.HasText("房间最大人数必须为 1~1000 的整数") {
		t.Fatal("expected inline validation error feedback rendered inside editor")
	}
	if app.roomsScroll.Y < 350 {
		t.Fatalf("validation error caused scroll jump: roomsScroll.Y=%v", app.roomsScroll.Y)
	}

	// Fix form, save room #11, and verify scroll stays down at room #11 while toolbar shows success summary.
	app.roomMaxPlayers = "9"
	app.roomName = "DeepRoom-11-InlineSaved"
	app.submitRoomFormAsync()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		saving, _, _ := app.roomStatus()
		if !saving && !app.roomEditorOpen {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	tester.Frame()
	if app.roomEditorOpen {
		t.Fatal("expected inline editor closed after successful save")
	}
	if app.roomsScroll.Y < 300 {
		t.Fatalf("saving inline room edit jumped scroll to top: roomsScroll.Y=%v", app.roomsScroll.Y)
	}
	if !tester.HasText("DeepRoom-11-InlineSaved") {
		t.Fatal("expected updated room name visible after save")
	}

	// Finally, verify clicking "+ 新建房间" in the pinned toolbar opens "新建持久化房间" right under the top toolbar,
	// AND scrolling down from an open top create-editor to click "编辑" on a bottom room compensates the
	// collapsed top panel height so the clicked bottom card stays anchored in view without jumping!
	if err := tester.Click("+ 新建房间"); err != nil {
		t.Fatalf("click '+ 新建房间' from pinned toolbar while scrolled: %v", err)
	}
	tester.Frame()
	if !app.roomEditorOpen || app.roomEditing || app.roomsScroll.Y != 0 {
		t.Fatalf("expected create-room editor open at top (Y=0), got open=%v editing=%v Y=%v",
			app.roomEditorOpen, app.roomEditing, app.roomsScroll.Y)
	}
	if !tester.HasText("新建持久化房间") {
		t.Fatal("expected '新建持久化房间' header visible right below toolbar")
	}

	// Scroll down to bottom while create-room editor is still open at the top, then click edit on room #10.
	tester.Move(480, 460)
	tester.Scroll(480, 460, 0, app.roomsScroll.MaxY-100)
	tester.Frame()
	if err := tester.Click(fmt.Sprintf("编辑房间 #%d", targetRoomA)); err != nil {
		t.Fatalf("switch from top create-editor directly to bottom room #%d: %v", targetRoomA, err)
	}
	tester.Frame()
	if !app.roomEditorOpen || !app.roomEditing || app.roomEditID != targetRoomA || app.roomsScroll.Y < 300 {
		t.Fatalf("expected smooth switch to room #%d without jumping to top, got open=%v editing=%v id=%d Y=%v",
			targetRoomA, app.roomEditorOpen, app.roomEditing, app.roomEditID, app.roomsScroll.Y)
	}
	cardARect, okCardA := tester.Find(fmt.Sprintf("房间 #%d · DeepRoom-10", targetRoomA))
	if !okCardA || cardARect.Y < 180 || cardARect.Y > 650 {
		t.Fatalf("expected room #%d anchored in viewport after top create-editor collapsed, got rect=%+v ok=%v",
			targetRoomA, cardARect, okCardA)
	}

	// Clicking "收起编辑" collapses inline editing in-place without resetting scroll to 0.
	if err := tester.Click(fmt.Sprintf("收起编辑房间 #%d", targetRoomA)); err != nil {
		t.Fatalf("click '收起编辑' on room #%d: %v", targetRoomA, err)
	}
	tester.Frame()
	if app.roomEditorOpen || app.roomEditing || app.roomsScroll.Y < 300 {
		t.Fatalf("expected collapsed inline editor with preserved scroll (Y>=300), got open=%v editing=%v Y=%v",
			app.roomEditorOpen, app.roomEditing, app.roomsScroll.Y)
	}
}

func TestDesktopServerWorldAndPrivateRoomUI(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	usdzPath := filepath.Join(tmp, "SpringHall.usdz")
	if err := os.WriteFile(usdzPath, bytes.Repeat([]byte("USDZ-WORLD-UI-"), 1024), 0o644); err != nil {
		t.Fatalf("write usdz: %v", err)
	}

	ctrl, err := NewServerController(cfgPath)
	if err != nil {
		t.Fatalf("new controller: %v", err)
	}
	defer ctrl.Close()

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

	// 1. Create a custom world via controller -> auto-creates 1 persistent public room.
	worldSnap, err := ctrl.CreateWorld(core.WorldConfig{
		Name:                     "春日礼堂",
		Description:              "樱花季活动大厅",
		AutoCreatePersistentRoom: true,
		USDZPath:                 usdzPath,
	})
	if err != nil {
		t.Fatalf("CreateWorld: %v", err)
	}
	if worldSnap.TotalRoomCount != 1 {
		t.Fatalf("expected 1 auto-created room on new world, got %+v", worldSnap)
	}

	// 2. Create a private room under that world -> gets a 6-char invite code visible in desktop UI.
	privInfo, err := ctrl.CreateRoom(core.PersistentRoomConfig{
		WorldID:    worldSnap.WorldID,
		Name:       "社团私密茶会",
		Visibility: protocol.RoomVisibilityPrivate,
		MaxPlayers: 6,
		LayoutType: protocol.RoomLayoutRound,
	})
	if err != nil {
		t.Fatalf("CreateRoom(private): %v", err)
	}
	if !privInfo.Visibility.IsPrivate() || len(privInfo.InviteCode) != core.InviteCodeLength {
		t.Fatalf("expected private room with invite code, got %+v", privInfo)
	}

	app := NewServerApp(ctrl)
	app.disableClipboard = true
	app.disableDialogs = true
	tester := ui.NewTester(app.View, 1060, 720)

	// Tab 0 (世界管理): shows XR 世界 + 春日礼堂 + inline editor opens cleanly.
	app.activeTab = 0
	tester.Frame()
	if !tester.HasText("世界库管理") || !tester.HasText("XR 世界") || !tester.HasText("春日礼堂") {
		t.Fatal("expected Tab 0 to display 世界库管理, XR 世界, and 春日礼堂")
	}
	if err := tester.Click("编辑世界 " + worldSnap.WorldID); err != nil {
		t.Fatalf("click inline edit world: %v", err)
	}
	tester.Frame()
	if !app.worldEditorOpen || !app.worldEditing || app.worldEditID != worldSnap.WorldID {
		t.Fatalf("expected inline world editor open for %s", worldSnap.WorldID)
	}

	// Click "+ 开房" -> switches to Tab 1 with world pre-selected and room editor open.
	app.closeWorldEditor()
	tester.Frame()
	if err := tester.Click("在该世界开房 " + worldSnap.WorldID); err != nil {
		t.Fatalf("click +开房: %v", err)
	}
	tester.Frame()
	if app.activeTab != 1 || !app.roomEditorOpen || app.roomWorldID != worldSnap.WorldID {
		t.Fatalf("expected Tab 1 room creator preselected to %s, got tab=%d open=%v wid=%s",
			worldSnap.WorldID, app.activeTab, app.roomEditorOpen, app.roomWorldID)
	}
	app.closeRoomEditor()
	tester.Frame()

	// Tab 1 (房间与玩家): displays private room badge, plaintext invite code, and copy button works!
	if !tester.HasText("🔒 私密房间") || !tester.HasText("联机码: "+privInfo.InviteCode) {
		t.Fatalf("expected private room badge and invite code %q rendered on Rooms tab", privInfo.InviteCode)
	}
	if err := tester.Click(fmt.Sprintf("复制房间 #%d 联机码", privInfo.RoomID)); err != nil {
		t.Fatalf("click copy invite code: %v", err)
	}
	tester.Frame()
	if app.copyFeedbackText != "已复制联机码 "+privInfo.InviteCode {
		t.Fatalf("expected copy feedback for %q, got %q", privInfo.InviteCode, app.copyFeedbackText)
	}

	// Delete custom world -> closes both rooms under it, leaving built-in worlds (xr_default + 2 built-in 3D worlds) & their rooms.
	if err := ctrl.DeleteWorld(worldSnap.WorldID); err != nil {
		t.Fatalf("DeleteWorld: %v", err)
	}
	snapAfter := ctrl.Snapshot()
	if len(snapAfter.Worlds) != 3 || snapAfter.Worlds[0].WorldID != protocol.BuiltInXRWorldID || len(snapAfter.Rooms) != 3 {
		t.Fatalf("expected 3 built-in worlds and 3 rooms after DeleteWorld, got worlds=%d rooms=%d",
			len(snapAfter.Worlds), len(snapAfter.Rooms))
	}
}
