package mobile_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vrmlanserver/src/client/mobile"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
)

type testHubListener struct {
	connsCh    chan string
	roomsCh    chan string
	presenceCh chan string
	dmCh       chan string
	dmAckCh    chan string
	joinedCh   chan string
	leftCh     chan string
	avatarCh   chan string
}

func newTestHubListener() *testHubListener {
	return &testHubListener{
		connsCh:    make(chan string, 16),
		roomsCh:    make(chan string, 16),
		presenceCh: make(chan string, 16),
		dmCh:       make(chan string, 8),
		dmAckCh:    make(chan string, 8),
		joinedCh:   make(chan string, 8),
		leftCh:     make(chan string, 8),
		avatarCh:   make(chan string, 8),
	}
}

func (l *testHubListener) OnConnectionsChanged(s string) {
	select {
	case l.connsCh <- s:
	default:
	}
}
func (l *testHubListener) OnServerRoomsUpdated(_ string, r string) {
	select {
	case l.roomsCh <- r:
	default:
	}
}
func (l *testHubListener) OnServerWorldsUpdated(string, string)                       {}
func (l *testHubListener) OnUploadProgress(string, string, string, int64, int64, int64) {}
func (l *testHubListener) OnPresenceUpdated(p string) {
	select {
	case l.presenceCh <- p:
	default:
	}
}
func (l *testHubListener) OnDirectMessage(p string) {
	l.dmCh <- p
}
func (l *testHubListener) OnDirectMessageAck(p string) {
	l.dmAckCh <- p
}
func (l *testHubListener) OnRoomJoined(_ string, p string) {
	l.joinedCh <- p
}
func (l *testHubListener) OnRoomLeft(_ string, reason string) {
	l.leftCh <- reason
}
func (l *testHubListener) OnPlayerJoin(string)          {}
func (l *testHubListener) OnPlayerLeave(int64, string)  {}
func (l *testHubListener) OnAvatarUpdated(p string) {
	select {
	case l.avatarCh <- p:
	default:
	}
}
func (l *testHubListener) OnSeatUpdated(string)         {}
func (l *testHubListener) OnRoomSwitched(string)        {}
func (l *testHubListener) OnRoomLayoutUpdated(string)   {}
func (l *testHubListener) OnRoomWorldUpdated(string)    {}
func (l *testHubListener) OnXRWorldSync(string)         {}
func (l *testHubListener) OnPlayerRoleUpdated(string)   {}
func (l *testHubListener) OnChat(string)                {}
func (l *testHubListener) OnPlayerStatus(string)        {}
func (l *testHubListener) OnBrowserState(string)        {}
func (l *testHubListener) OnServerError(string, string) {}
func (l *testHubListener) OnDisconnected(string)        {}

func startHubTestServer(t *testing.T, name string) (string, func()) {
	t.Helper()
	cfg := servercore.DefaultConfig()
	cfg.ServerName = name
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.EnableLANDiscovery = false
	cfg.AvatarCacheDir = t.TempDir()
	srv := servercore.NewServer(cfg)
	gw := transport.NewServer(srv)
	ctx, cancel := context.WithCancel(context.Background())
	if err := gw.Start(ctx); err != nil {
		cancel()
		t.Fatalf("start test server %s failed: %v", name, err)
	}
	return gw.Addr(), func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = gw.Stop(stopCtx)
		stopCancel()
		cancel()
	}
}

func TestMobileHubMultiServerSocialRoomAndDM(t *testing.T) {
	addrA, stopA := startHubTestServer(t, "HubSrvA")
	defer stopA()
	addrB, stopB := startHubTestServer(t, "HubSrvB")
	defer stopB()

	tmpA := t.TempDir()
	tmpB := t.TempDir()
	cacheA := filepath.Join(tmpA, "cache")
	cacheB := filepath.Join(tmpB, "cache")
	_ = os.MkdirAll(cacheA, 0o755)
	_ = os.MkdirAll(cacheB, 0o755)

	hub1 := mobile.NewMobileHub()
	defer hub1.Close()
	l1 := newTestHubListener()
	hub1.SetListener(l1)
	if err := hub1.SetDataDir(tmpA, cacheA); err != nil {
		t.Fatalf("SetDataDir hub1: %v", err)
	}
	uuid1 := "11111111-1111-4111-8111-111111111111"
	uuid2 := "22222222-2222-4222-8222-222222222222"
	hub1.SetIdentity(uuid1, "PicoAlice", "")
	if err := hub1.SetFriendUUIDsJSON(`["` + uuid2 + `"]`); err != nil {
		t.Fatalf("SetFriendUUIDsJSON: %v", err)
	}

	srvJSON, _ := json.Marshal([]map[string]any{
		{"id": "srv-a", "name": "Alpha", "address": addrA, "password": "", "autoConnect": true},
		{"id": "srv-b", "name": "Beta", "address": addrB, "password": "", "autoConnect": true},
	})
	if err := hub1.SyncServersJSON(string(srvJSON), false, "", "", ""); err != nil {
		t.Fatalf("SyncServersJSON hub1: %v", err)
	}

	// Wait until hub1 connects to both servers in social mode
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var snap struct {
			Connections []struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"connections"`
		}
		if json.Unmarshal([]byte(hub1.GetConnectionsJSON()), &snap) == nil && len(snap.Connections) == 2 {
			if snap.Connections[0].State == "connected" && snap.Connections[1].State == "connected" {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Create room on Server B
	createdRaw, err := hub1.CreateServerRoomJSON("srv-b", `{"name":"LoungeB","maxPlayers":6}`, 4000)
	if err != nil {
		t.Fatalf("CreateServerRoomJSON failed: %v", err)
	}
	var createdRoom struct {
		RoomID int    `json:"roomId"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal([]byte(createdRaw), &createdRoom); err != nil || createdRoom.Name != "LoungeB" {
		t.Fatalf("unexpected created room JSON: %s (%v)", createdRaw, err)
	}

	// Setup hub2 connected to Server B and inside LoungeB
	hub2 := mobile.NewMobileHub()
	defer hub2.Close()
	l2 := newTestHubListener()
	hub2.SetListener(l2)
	_ = hub2.SetDataDir(tmpB, cacheB)
	hub2.SetIdentity(uuid2, "PicoBob", "")
	srv2JSON, _ := json.Marshal([]map[string]any{
		{"id": "srv-b", "name": "Beta", "address": addrB, "password": "", "autoConnect": true},
	})
	_ = hub2.SyncServersJSON(string(srv2JSON), false, "", "", "")
	if _, err := hub2.JoinServerRoomJSON("srv-b", createdRoom.RoomID, addrB, "", 5000); err != nil {
		t.Fatalf("hub2 JoinServerRoomJSON: %v", err)
	}
	if !hub2.IsInRoom() || hub2.ActiveServerID() != "srv-b" {
		t.Fatalf("hub2 should be in room on srv-b, got inRoom=%v srv=%s", hub2.IsInRoom(), hub2.ActiveServerID())
	}

	// Hub1 queries friend presence across all connected servers -> should report Hub2 inside LoungeB on srv-b
	presRaw, err := hub1.QueryPresenceJSON(`["`+uuid2+`"]`, 4000)
	if err != nil {
		t.Fatalf("QueryPresenceJSON: %v", err)
	}
	var presMap map[string]struct {
		Online   bool   `json:"online"`
		InRoom   bool   `json:"inRoom"`
		ServerID string `json:"serverId"`
		RoomName string `json:"roomName"`
	}
	if err := json.Unmarshal([]byte(presRaw), &presMap); err != nil {
		t.Fatalf("unmarshal presence: %v", err)
	}
	p2 := presMap[uuid2]
	if !p2.Online || !p2.InRoom || p2.ServerID != "srv-b" || p2.RoomName != "LoungeB" {
		t.Fatalf("unexpected hub2 presence: %+v (raw=%s)", p2, presRaw)
	}

	// Hub1 sends DM to Hub2
	if _, err := hub1.SendDirectMessageJSON(uuid2, "hello pico dm", "", "PicoBob"); err != nil {
		t.Fatalf("SendDirectMessageJSON: %v", err)
	}
	select {
	case dmRaw := <-l2.dmCh:
		var ev struct {
			Record struct {
				Text string `json:"text"`
			} `json:"record"`
		}
		if err := json.Unmarshal([]byte(dmRaw), &ev); err != nil || ev.Record.Text != "hello pico dm" {
			t.Fatalf("unexpected incoming DM on hub2: %s (%v)", dmRaw, err)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("timed out waiting for DM on hub2")
	}

	// Check DM conversations & MarkDMRead
	convsRaw := hub2.GetDMConversationsJSON()
	var convs struct {
		TotalUnread int `json:"totalUnread"`
	}
	if err := json.Unmarshal([]byte(convsRaw), &convs); err != nil || convs.TotalUnread != 1 {
		t.Fatalf("expected 1 unread DM on hub2, got: %s", convsRaw)
	}
	afterRead := hub2.MarkDMRead(uuid1)
	if err := json.Unmarshal([]byte(afterRead), &convs); err != nil || convs.TotalUnread != 0 {
		t.Fatalf("expected 0 unread DM after MarkDMRead, got: %s", afterRead)
	}

	// Leave room on hub2 -> keeps social connection online
	if err := hub2.LeaveRoom(4000); err != nil {
		t.Fatalf("LeaveRoom failed: %v", err)
	}
	if hub2.IsInRoom() {
		t.Fatalf("hub2 should no longer be inRoom after LeaveRoom")
	}
	time.Sleep(100 * time.Millisecond)
	var snap2 struct {
		Connections []struct {
			State  string `json:"state"`
			InRoom bool   `json:"inRoom"`
		} `json:"connections"`
	}
	if err := json.Unmarshal([]byte(hub2.GetConnectionsJSON()), &snap2); err != nil || len(snap2.Connections) != 1 || snap2.Connections[0].State != "connected" || snap2.Connections[0].InRoom {
		t.Fatalf("hub2 should remain connected in social mode after LeaveRoom, got: %s", hub2.GetConnectionsJSON())
	}
}

func TestMobileHubAvatarUploadAndEnsurePlain(t *testing.T) {
	addr, stop := startHubTestServer(t, "HubAvatarSrv")
	defer stop()

	tmp1 := t.TempDir()
	tmp2 := t.TempDir()
	cache1 := filepath.Join(tmp1, "cache")
	cache2 := filepath.Join(tmp2, "cache")
	_ = os.MkdirAll(cache1, 0o755)
	_ = os.MkdirAll(cache2, 0o755)

	hub1 := mobile.NewMobileHub()
	defer hub1.Close()
	l1 := newTestHubListener()
	hub1.SetListener(l1)
	if err := hub1.SetDataDir(tmp1, cache1); err != nil {
		t.Fatalf("SetDataDir hub1: %v", err)
	}
	hub1.SetIdentity("11111111-1111-4111-8111-111111111111", "PicoAlice", "")

	hub2 := mobile.NewMobileHub()
	defer hub2.Close()
	l2 := newTestHubListener()
	hub2.SetListener(l2)
	if err := hub2.SetDataDir(tmp2, cache2); err != nil {
		t.Fatalf("SetDataDir hub2: %v", err)
	}
	hub2.SetIdentity("22222222-2222-4222-8222-222222222222", "PicoBob", "")

	srvJSON, _ := json.Marshal([]map[string]any{
		{"id": "srv-1", "name": "RoomSrv", "address": addr, "password": "", "autoConnect": true},
	})
	if err := hub1.SyncServersJSON(string(srvJSON), false, "", "", ""); err != nil {
		t.Fatalf("SyncServersJSON hub1: %v", err)
	}
	if err := hub2.SyncServersJSON(string(srvJSON), false, "", "", ""); err != nil {
		t.Fatalf("SyncServersJSON hub2: %v", err)
	}

	if _, err := hub1.JoinServerRoomJSON("srv-1", 0, addr, "", 5000); err != nil {
		t.Fatalf("hub1 JoinServerRoomJSON: %v", err)
	}
	if _, err := hub2.JoinServerRoomJSON("srv-1", 0, addr, "", 5000); err != nil {
		t.Fatalf("hub2 JoinServerRoomJSON: %v", err)
	}

	srcBytes := []byte("glTF\x02\x00\x00\x00mock-vrm-avatar-payload-0123456789")
	srcPath := filepath.Join(tmp1, "avatar_test.vrm")
	if err := os.WriteFile(srcPath, srcBytes, 0o600); err != nil {
		t.Fatalf("write src vrm: %v", err)
	}

	uploadedHash, err := hub1.UploadAvatarFile(srcPath, "avatar_test.vrm", 5000)
	if err != nil || uploadedHash == "" {
		t.Fatalf("UploadAvatarFile failed: hash=%q err=%v", uploadedHash, err)
	}

	var avEv struct {
		AvatarHash string `json:"avatarHash"`
		Encrypted  bool   `json:"encrypted"`
		IV         string `json:"iv"`
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			t.Fatalf("timed out waiting for OnAvatarUpdated hash=%s", uploadedHash)
		}
		select {
		case raw := <-l2.avatarCh:
			if err := json.Unmarshal([]byte(raw), &avEv); err == nil && avEv.AvatarHash == uploadedHash {
				goto gotEvent
			}
		case <-time.After(rem):
			t.Fatalf("timed out waiting for OnAvatarUpdated hash=%s", uploadedHash)
		}
	}
gotEvent:

	plainPath, err := hub2.EnsurePlainAvatarFile(avEv.AvatarHash, avEv.Encrypted, avEv.IV, 5000)
	if err != nil {
		t.Fatalf("EnsurePlainAvatarFile failed: %v", err)
	}
	gotBytes, err := os.ReadFile(plainPath)
	if err != nil || string(gotBytes) != string(srcBytes) {
		t.Fatalf("EnsurePlainAvatarFile content mismatch: err=%v got=%q want=%q", err, gotBytes, srcBytes)
	}

	if err := hub1.ClearAvatar(); err != nil {
		t.Fatalf("ClearAvatar failed: %v", err)
	}
	clearDeadline := time.Now().Add(4 * time.Second)
	for {
		rem := time.Until(clearDeadline)
		if rem <= 0 {
			t.Fatalf("timed out waiting for cleared OnAvatarUpdated")
		}
		select {
		case raw := <-l2.avatarCh:
			var clr struct {
				AvatarHash string `json:"avatarHash"`
			}
			if err := json.Unmarshal([]byte(raw), &clr); err == nil && clr.AvatarHash == "" {
				return
			}
		case <-time.After(rem):
			t.Fatalf("timed out waiting for cleared OnAvatarUpdated")
		}
	}
}

func TestMobileHubAdminSnapshotRoomEditDeleteAndLiveRoomsBroadcast(t *testing.T) {
	const (
		adminUUID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		guestUUID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	)

	tmpSrv := t.TempDir()
	usdzPath := filepath.Join(tmpSrv, "ServerUSD.usdz")
	if err := os.WriteFile(usdzPath, []byte("PK\x03\x04remote-usd-scene-payload"), 0o600); err != nil {
		t.Fatalf("write usdz: %v", err)
	}

	cfg := servercore.DefaultConfig()
	cfg.ServerName = "AdminHubSrv"
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.EnableLANDiscovery = false
	cfg.EnableUSDWorlds = true
	cfg.AvatarCacheDir = filepath.Join(tmpSrv, "avatars")
	cfg.WorldCacheDir = filepath.Join(tmpSrv, "worlds")
	cfg.CoverCacheDir = filepath.Join(tmpSrv, "covers")
	cfg.EmptyRoomTTL = 80 * time.Millisecond
	cfg.AdminUUIDs = []string{adminUUID}

	srv := servercore.NewServer(cfg)
	usdRoom, err := srv.CreatePersistentRoom(servercore.PersistentRoomConfig{
		Name:      "RemoteUSDHall",
		WorldType: 2,
		USDZPath:  usdzPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom(USD): %v", err)
	}

	gw := transport.NewServer(srv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start gateway: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = gw.Stop(stopCtx)
		stopCancel()
	}()

	adminHub := mobile.NewMobileHub()
	defer adminHub.Close()
	adminListener := newTestHubListener()
	adminHub.SetListener(adminListener)
	_ = adminHub.SetDataDir(t.TempDir(), t.TempDir())
	adminHub.SetIdentity(adminUUID, "PicoAdmin", "")

	guestHub := mobile.NewMobileHub()
	defer guestHub.Close()
	guestListener := newTestHubListener()
	guestHub.SetListener(guestListener)
	_ = guestHub.SetDataDir(t.TempDir(), t.TempDir())
	guestHub.SetIdentity(guestUUID, "PicoGuest", "")

	srvJSON, _ := json.Marshal([]map[string]any{
		{"id": "remote-1", "name": "RemoteOne", "address": gw.Addr(), "password": "", "autoConnect": true},
	})
	if err := adminHub.SyncServersJSON(string(srvJSON), false, "", "", ""); err != nil {
		t.Fatalf("adminHub SyncServersJSON: %v", err)
	}
	if err := guestHub.SyncServersJSON(string(srvJSON), false, "", "", ""); err != nil {
		t.Fatalf("guestHub SyncServersJSON: %v", err)
	}

	parseConn := func(hub *mobile.MobileHub) (connected bool, isAdmin bool, rooms []struct {
		RoomID uint32 `json:"roomId"`
		Name   string `json:"name"`
	}) {
		var snap struct {
			Connections []struct {
				ID      string `json:"id"`
				State   string `json:"state"`
				IsAdmin bool   `json:"isAdmin"`
				Rooms   []struct {
					RoomID uint32 `json:"roomId"`
					Name   string `json:"name"`
				} `json:"rooms"`
			} `json:"connections"`
		}
		if json.Unmarshal([]byte(hub.GetConnectionsJSON()), &snap) == nil && len(snap.Connections) == 1 {
			c := snap.Connections[0]
			return c.State == "connected", c.IsAdmin, c.Rooms
		}
		return false, false, nil
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c1, a1, r1 := parseConn(adminHub)
		c2, _, r2 := parseConn(guestHub)
		if c1 && a1 && c2 && len(r1) >= 2 && len(r2) >= 2 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if c1, a1, _ := parseConn(adminHub); !c1 || !a1 {
		t.Fatalf("expected adminHub connected with isAdmin=true, got %s", adminHub.GetConnectionsJSON())
	}
	if c2, a2, _ := parseConn(guestHub); !c2 || a2 {
		t.Fatalf("expected guestHub connected with isAdmin=false, got %s", guestHub.GetConnectionsJSON())
	}

	// Dynamic admin grant & revoke in social mode updates guestHub.GetConnectionsJSON() live
	srv.SetAdmin(guestUUID, true)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, isAdm, _ := parseConn(guestHub); isAdm {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, isAdm, _ := parseConn(guestHub); !isAdm {
		t.Fatalf("expected guestHub isAdmin=true after SetAdmin(true), got %s", guestHub.GetConnectionsJSON())
	}
	srv.SetAdmin(guestUUID, false)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, isAdm, _ := parseConn(guestHub); !isAdm {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Create a custom non-USD room and immediately join it on guestHub so it stays alive >80ms while we test edit/delete
	createdRaw, err := adminHub.CreateServerRoomJSON("remote-1", `{"name":"CafeToEdit","maxPlayers":6}`, 4000)
	if err != nil {
		t.Fatalf("CreateServerRoomJSON: %v", err)
	}
	var created struct {
		RoomID int `json:"roomId"`
	}
	_ = json.Unmarshal([]byte(createdRaw), &created)
	if _, err := guestHub.JoinServerRoomJSON("remote-1", created.RoomID, gw.Addr(), "", 4000); err != nil {
		t.Fatalf("guestHub JoinServerRoomJSON: %v", err)
	}

	// Non-admin hub cannot edit or delete
	if _, err := guestHub.UpdateServerRoomJSON("remote-1", created.RoomID, `{"name":"Illegal"}`, 3000); err == nil {
		t.Fatal("expected non-admin UpdateServerRoomJSON to fail")
	}
	if err := guestHub.DeleteServerRoom("remote-1", created.RoomID, 3000); err == nil {
		t.Fatal("expected non-admin DeleteServerRoom to fail")
	}

	// Admin hub CANNOT edit USD room or switch non-USD room to worldType=2
	if _, err := adminHub.UpdateServerRoomJSON("remote-1", int(usdRoom.RoomID), `{"name":"TryEditUSD","worldType":0}`, 3000); err == nil {
		t.Fatal("expected UpdateServerRoomJSON on USD room to fail with ErrUSDWorldLocked")
	}
	if _, err := adminHub.UpdateServerRoomJSON("remote-1", created.RoomID, `{"name":"TrySwitchUSD","worldType":2}`, 3000); err == nil {
		t.Fatal("expected switching non-USD room to worldType=2 to fail")
	}

	// Admin hub edits remote custom non-USD room from social mode!
	updatedRaw, err := adminHub.UpdateServerRoomJSON("remote-1", created.RoomID, `{"name":"RenamedRemoteCafe","maxPlayers":7,"layoutType":1,"roundRadius":1.6,"worldType":1}`, 4000)
	if err != nil {
		t.Fatalf("adminHub UpdateServerRoomJSON: %v", err)
	}
	var updatedRoom struct {
		Name       string `json:"name"`
		LayoutType int    `json:"layoutType"`
		WorldType  int    `json:"worldType"`
	}
	if err := json.Unmarshal([]byte(updatedRaw), &updatedRoom); err != nil || updatedRoom.Name != "RenamedRemoteCafe" || updatedRoom.LayoutType != 1 || updatedRoom.WorldType != 1 {
		t.Fatalf("unexpected updatedRoom: %s (%v)", updatedRaw, err)
	}

	// Admin hub deletes custom room -> guestHub is evicted to social mode AND guestHub's room list removes the room (no ghost room!)
	if err := adminHub.DeleteServerRoom("remote-1", 0, 3000); err == nil {
		t.Fatal("expected deleting Lobby #0 to fail")
	}
	if err := adminHub.DeleteServerRoom("remote-1", created.RoomID, 4000); err != nil {
		t.Fatalf("adminHub DeleteServerRoom: %v", err)
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, _, guestRooms := parseConn(guestHub)
		found := false
		for _, r := range guestRooms {
			if int(r.RoomID) == created.RoomID {
				found = true
			}
		}
		if !found && !guestHub.IsInRoom() {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	_, _, finalGuestRooms := parseConn(guestHub)
	for _, r := range finalGuestRooms {
		if int(r.RoomID) == created.RoomID {
			t.Fatalf("ghost room #%d remained in guestHub connections snapshot after admin delete!", created.RoomID)
		}
	}

	// Create an empty custom non-USD room and verify EmptyRoomTTL (80ms) auto-destroys it and pushes rooms_updated to guestHub!
	ephemeralRaw, err := adminHub.CreateServerRoomJSON("remote-1", `{"name":"Ephemeral60sTest","maxPlayers":4}`, 4000)
	if err != nil {
		t.Fatalf("CreateServerRoomJSON ephemeral: %v", err)
	}
	var ephemeral struct {
		RoomID uint32 `json:"roomId"`
	}
	_ = json.Unmarshal([]byte(ephemeralRaw), &ephemeral)

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, _, guestRooms := parseConn(guestHub)
		stillPresent := false
		for _, r := range guestRooms {
			if r.RoomID == ephemeral.RoomID {
				stillPresent = true
			}
		}
		if !stillPresent {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("expected auto-destroyed empty room #%d to be removed from guestHub via rooms_updated", ephemeral.RoomID)
}
