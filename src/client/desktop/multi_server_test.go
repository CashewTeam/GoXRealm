package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

func startTestServer(t *testing.T, name string) (*servercore.Server, *transport.Server, string) {
	t.Helper()
	cfg := servercore.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.ServerName = name
	cfg.EnableLANDiscovery = false
	cfg.AvatarCacheDir = filepath.Join(t.TempDir(), "srv_avatars")
	coreSrv := servercore.NewServer(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	if err := coreSrv.Start(ctx); err != nil {
		cancel()
		t.Fatalf("core start: %v", err)
	}
	trSrv := transport.NewServer(coreSrv)
	if err := trSrv.Start(ctx); err != nil {
		_ = coreSrv.Stop()
		cancel()
		t.Fatalf("transport start: %v", err)
	}
	t.Cleanup(func() {
		_ = trSrv.Stop(context.Background())
		_ = coreSrv.Stop()
		cancel()
	})
	return coreSrv, trSrv, trSrv.Addr()
}

func bridgeJSONReq(t *testing.T, method, url string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode req: %v", err)
		}
	}
	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		t.Fatalf("new req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestMultiServerSocialRoomLifecycleFriendsAndDM(t *testing.T) {
	coreA, _, addrA := startTestServer(t, "ServerA")
	coreB, _, addrB := startTestServer(t, "ServerB")
	_, _ = coreA.CreateRoom("AlphaRoom", 8)
	_, _ = coreB.CreateRoom("BetaLounge", 8)

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "client_config.json")
	b := newLocalBridge(bridgeOptions{
		ConfigPath:    cfgPath,
		BotConfigPath: filepath.Join(tmp, "bot_config.json"),
		Edition:       "sidecar",
	})
	bridgeAddr, err := b.Start()
	if err != nil {
		t.Fatalf("bridge start: %v", err)
	}
	defer b.Stop()
	baseURL := "http://" + bridgeAddr

	// Add ServerA and ServerB with AutoConnect enabled (default true)
	_, respA := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/servers", map[string]any{
		"name": "SrvA",
		"host": "127.0.0.1",
		"port": corePortFromAddr(t, addrA),
	})
	srvAID := respA["server"].(map[string]any)["id"].(string)

	_, respB := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/servers", map[string]any{
		"name": "SrvB",
		"host": "127.0.0.1",
		"port": corePortFromAddr(t, addrB),
	})
	srvBID := respB["server"].(map[string]any)["id"].(string)

	// Wait for both servers to auto-connect in social mode (no room joined yet!)
	waitUntil(t, 5*time.Second, "dual auto-connect in social mode", func() bool {
		_, st := bridgeJSONReq(t, http.MethodGet, baseURL+"/bridge/connections", nil)
		conns, _ := st["connections"].([]any)
		var aReady, bReady bool
		for _, cAny := range conns {
			c := cAny.(map[string]any)
			if c["id"] == srvAID && c["state"] == "connected" && c["inRoom"] == false {
				aReady = true
			}
			if c["id"] == srvBID && c["state"] == "connected" && c["inRoom"] == false {
				bReady = true
			}
		}
		return aReady && bReady
	})

	// Neither ServerA nor ServerB lobby should show our bridge client while in social mode
	if roomsA := coreA.GetRoomsResponse().Rooms; roomsA[0].PlayerCount != 0 {
		t.Fatalf("expected 0 players in ServerA lobby during social mode, got %d", roomsA[0].PlayerCount)
	}

	// Create room on ServerB via bridge endpoint and browse it
	code, created := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/servers/"+srvBID+"/rooms", map[string]any{
		"name":       "StudioB",
		"maxPlayers": 6,
	})
	if code != http.StatusOK || created["ok"] != true {
		t.Fatalf("create server B room failed: code=%d %+v", code, created)
	}
	createdRoom := created["room"].(map[string]any)
	studioRoomID := uint32(createdRoom["roomId"].(float64))

	// Connect a friend client directly to ServerB and move them into StudioB
	friendUUID := "77777777-7777-4777-8777-777777777777"
	friendInbox := make(chan protocol.DMMessageData, 4)
	friendClient := clientcore.NewClient(clientcore.Callbacks{
		OnDirectMessage: func(dm protocol.DMMessageData) {
			friendInbox <- dm
		},
	})
	cCtx, cCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cCancel()
	if _, err := friendClient.Connect(cCtx, clientcore.ConnectOptions{
		ServerAddr: addrB,
		UUID:       friendUUID,
		Name:       "FriendB",
		ClientType: protocol.ClientTypeDesktop,
		RoomID:     studioRoomID,
	}); err != nil {
		t.Fatalf("friendClient connect: %v", err)
	}
	defer friendClient.Disconnect()

	// Favorite FriendB via bridge & refresh presence
	code, fResp := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/friends", map[string]any{
		"uuid":           friendUUID,
		"nickname":       "FriendB",
		"lastServerAddr": addrB,
	})
	if code != http.StatusOK {
		t.Fatalf("add friend failed: %d %+v", code, fResp)
	}
	_, fRefreshed := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/friends/refresh", nil)
	friendsList := fRefreshed["friends"].([]any)
	if len(friendsList) != 1 {
		t.Fatalf("expected 1 friend, got %+v", friendsList)
	}
	fEntry := friendsList[0].(map[string]any)
	if fEntry["online"] != true || fEntry["inRoom"] != true || fEntry["roomName"] != "StudioB" || fEntry["serverId"] != srvBID {
		t.Fatalf("unexpected friend aggregated presence: %+v", fEntry)
	}

	// Send encrypted DM from bridge (while in social mode) -> FriendB on ServerB
	code, dmSent := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/dm/"+friendUUID, map[string]any{
		"text":     "Hey from social mode!",
		"peerName": "FriendB",
	})
	if code != http.StatusOK || dmSent["record"] == nil {
		t.Fatalf("send DM failed: %d %+v", code, dmSent)
	}
	select {
	case rx := <-friendInbox:
		if rx.Text != "Hey from social mode!" {
			t.Fatalf("friend received unexpected DM text: %q", rx.Text)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for FriendB to receive DM")
	}

	// FriendB replies to bridge user via ServerB
	if err := friendClient.SendDirectMessage(b.activeProfileUUID(), "Got it! Come join StudioB!", "f-msg-1"); err != nil {
		t.Fatalf("friend SendDirectMessage: %v", err)
	}
	waitUntil(t, 3*time.Second, "bridge persists incoming DM", func() bool {
		_, hist := bridgeJSONReq(t, http.MethodGet, baseURL+"/bridge/dm/"+friendUUID, nil)
		msgs, _ := hist["messages"].([]any)
		return len(msgs) >= 2
	})

	// Verify DM persistence survives DMStore reload from disk
	reloadedDM := clientcore.NewDMStore(clientcore.DMStorePathForConfig(cfgPath))
	if len(reloadedDM.History(b.activeProfileUUID(), friendUUID)) < 2 {
		t.Fatalf("expected >=2 DMs persisted on disk")
	}

	// Join Lobby on ServerA, then switch to StudioB on ServerB; verify ServerA stays connected in social mode!
	code, joinA := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/rooms/join", map[string]any{
		"serverId": srvAID,
		"roomId":   0,
	})
	if code != http.StatusOK || joinA["inRoom"] != true {
		t.Fatalf("join room on ServerA failed: %d %+v", code, joinA)
	}

	code, joinB := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/rooms/join", map[string]any{
		"serverId": srvBID,
		"roomId":   studioRoomID,
	})
	if code != http.StatusOK || joinB["inRoom"] != true {
		t.Fatalf("join StudioB on ServerB failed: %d %+v", code, joinB)
	}

	// ServerA must still be connected in social mode (inRoom=false) and lobby PlayerCount==0
	_, connsResp := bridgeJSONReq(t, http.MethodGet, baseURL+"/bridge/connections", nil)
	if connsResp["activeRoomServerId"] != srvBID {
		t.Fatalf("expected activeRoomServerId=%s, got %v", srvBID, connsResp["activeRoomServerId"])
	}
	for _, cAny := range connsResp["connections"].([]any) {
		c := cAny.(map[string]any)
		if c["id"] == srvAID && (c["state"] != "connected" || c["inRoom"] != false) {
			t.Fatalf("ServerA should remain connected in social mode, got %+v", c)
		}
	}
	if coreA.GetRoomsResponse().Rooms[0].PlayerCount != 0 {
		t.Fatalf("expected ServerA lobby empty after joining ServerB")
	}

	// Leave room -> returns to social mode while keeping both servers connected
	code, _ = bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/rooms/leave", map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("leave room failed: %d", code)
	}
	_, connsAfterLeave := bridgeJSONReq(t, http.MethodGet, baseURL+"/bridge/connections", nil)
	if connsAfterLeave["activeRoomServerId"] != "" {
		t.Fatalf("expected activeRoomServerId empty after leave, got %v", connsAfterLeave["activeRoomServerId"])
	}
	_, statusAfterLeave := bridgeJSONReq(t, http.MethodGet, baseURL+"/bridge/status", nil)
	if statusAfterLeave["inRoom"] != false || statusAfterLeave["connected"] != false {
		t.Fatalf("expected bridge status inRoom=false after leave, got %+v", statusAfterLeave)
	}
}

func corePortFromAddr(t *testing.T, addr string) int {
	t.Helper()
	var port int
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			for j := i + 1; j < len(addr); j++ {
				port = port*10 + int(addr[j]-'0')
			}
			return port
		}
	}
	t.Fatalf("invalid addr %q", addr)
	return 0
}

func TestEmbeddedServerFloatBodyPartialConfigAndAutoStart(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "client_config.json")
	botCfgPath := filepath.Join(tmp, "bot_config.json")

	b := newLocalBridge(bridgeOptions{
		ConfigPath:    cfgPath,
		BotConfigPath: botCfgPath,
		Edition:       "sidecar",
	})
	bridgeAddr, err := b.Start()
	if err != nil {
		t.Fatalf("bridge start: %v", err)
	}
	baseURL := "http://" + bridgeAddr

	// 1. Partial config update preserves unspecified fields such as avatarCacheTtlDays
	code, cfgResp := bridgeJSONReq(t, http.MethodPut, baseURL+"/bridge/embedded-server/config", map[string]any{
		"autoStart":          true,
		"port":               26592,
		"enableLanDiscovery": false,
	})
	if code != http.StatusOK {
		b.Stop()
		t.Fatalf("PUT embedded config failed: code=%d resp=%+v", code, cfgResp)
	}
	cfgMap, _ := cfgResp["config"].(map[string]any)
	if cfgMap["autoStart"] != true || int(cfgMap["port"].(float64)) != 26592 || int(cfgMap["avatarCacheTtlDays"].(float64)) != 7 {
		b.Stop()
		t.Fatalf("unexpected embedded config after partial update: %+v", cfgMap)
	}

	// 2. Start with raw JSON containing float-encoded numbers (regression guard for Godot JSON.stringify)
	rawFloatReq, err := http.NewRequest(http.MethodPost, baseURL+"/bridge/embedded-server/start",
		bytes.NewBufferString(`{"port": 26592.0, "maxPlayers": 8.0, "defaultRoomLayout": 0.0, "enableLanDiscovery": false}`))
	if err != nil {
		b.Stop()
		t.Fatalf("new float start req: %v", err)
	}
	rawFloatReq.Header.Set("Content-Type", "application/json")
	rawResp, err := http.DefaultClient.Do(rawFloatReq)
	if err != nil {
		b.Stop()
		t.Fatalf("float start req failed: %v", err)
	}
	var startFloatBody map[string]any
	_ = json.NewDecoder(rawResp.Body).Decode(&startFloatBody)
	rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusOK || startFloatBody["running"] != true {
		b.Stop()
		t.Fatalf("float start failed: status=%d body=%+v", rawResp.StatusCode, startFloatBody)
	}
	startCfg, _ := startFloatBody["config"].(map[string]any)
	if startCfg["autoStart"] != true {
		b.Stop()
		t.Fatalf("expected autoStart preserved on partial start, got %+v", startCfg)
	}

	// 3. Stop embedded server
	code, stopResp := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/embedded-server/stop", nil)
	if code != http.StatusOK || stopResp["running"] != false {
		b.Stop()
		t.Fatalf("stop failed: code=%d body=%+v", code, stopResp)
	}

	// 4. Start with empty body using saved config
	reqEmpty, err := http.NewRequest(http.MethodPost, baseURL+"/bridge/embedded-server/start", nil)
	if err != nil {
		b.Stop()
		t.Fatalf("new empty start req: %v", err)
	}
	respEmpty, err := http.DefaultClient.Do(reqEmpty)
	if err != nil {
		b.Stop()
		t.Fatalf("empty start req failed: %v", err)
	}
	var emptyBody map[string]any
	_ = json.NewDecoder(respEmpty.Body).Decode(&emptyBody)
	respEmpty.Body.Close()
	if respEmpty.StatusCode != http.StatusOK || emptyBody["running"] != true || int(emptyBody["port"].(float64)) != 26592 {
		b.Stop()
		t.Fatalf("empty start failed: status=%d body=%+v", respEmpty.StatusCode, emptyBody)
	}

	// 5. Stop first bridge and verify a fresh bridge auto-starts embedded server from persisted config
	b.Stop()

	b2 := newLocalBridge(bridgeOptions{
		ConfigPath:    cfgPath,
		BotConfigPath: botCfgPath,
		Edition:       "sidecar",
	})
	bridgeAddr2, err := b2.Start()
	if err != nil {
		t.Fatalf("second bridge start: %v", err)
	}
	defer b2.Stop()
	baseURL2 := "http://" + bridgeAddr2

	code, status2 := bridgeJSONReq(t, http.MethodGet, baseURL2+"/bridge/embedded-server/status", nil)
	if code != http.StatusOK || status2["running"] != true || int(status2["port"].(float64)) != 26592 {
		t.Fatalf("expected second bridge to auto-start embedded server on port 26592, got code=%d body=%+v", code, status2)
	}

	waitUntil(t, 5*time.Second, "auto-started embedded server social connection", func() bool {
		_, st := bridgeJSONReq(t, http.MethodGet, baseURL2+"/bridge/connections", nil)
		conns, _ := st["connections"].([]any)
		for _, cAny := range conns {
			c := cAny.(map[string]any)
			if c["id"] == "__embedded__" && c["state"] == "connected" && c["inRoom"] == false {
				return true
			}
		}
		return false
	})
}

func TestBridgeAdminRoomEditDeleteUSDRestrictionAndRoomsBroadcast(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "client_config.json")
	b := newLocalBridge(bridgeOptions{
		ConfigPath:    cfgPath,
		BotConfigPath: filepath.Join(tmp, "bot_config.json"),
		Edition:       "sidecar",
	})
	bridgeAddr, err := b.Start()
	if err != nil {
		t.Fatalf("bridge start: %v", err)
	}
	defer b.Stop()
	baseURL := "http://" + bridgeAddr

	myUUID := b.activeProfileUUID()

	// Start remote server where bridge's active profile is an admin, plus short EmptyRoomTTL for live reap verification
	remoteCfg := servercore.DefaultConfig()
	remoteCfg.ListenAddr = "127.0.0.1:0"
	remoteCfg.ServerName = "RemoteAdminSrv"
	remoteCfg.EnableLANDiscovery = false
	remoteCfg.EnableUSDWorlds = true
	remoteCfg.AvatarCacheDir = filepath.Join(tmp, "rem_avatars")
	remoteCfg.WorldCacheDir = filepath.Join(tmp, "rem_worlds")
	remoteCfg.CoverCacheDir = filepath.Join(tmp, "rem_covers")
	remoteCfg.EmptyRoomTTL = 100 * time.Millisecond
	remoteCfg.AdminUUIDs = []string{myUUID}

	usdzPath := filepath.Join(tmp, "Sample.usdz")
	if err := os.WriteFile(usdzPath, []byte("PK\x03\x04sample-usdz-data"), 0o600); err != nil {
		t.Fatalf("write sample usdz: %v", err)
	}

	remoteCore := servercore.NewServer(remoteCfg)
	remoteUSDRoom, err := remoteCore.CreatePersistentRoom(servercore.PersistentRoomConfig{
		Name:      "RemoteUSD",
		WorldType: protocol.WorldTypeUSD,
		USDZPath:  usdzPath,
	})
	if err != nil {
		t.Fatalf("CreatePersistentRoom remote USD: %v", err)
	}
	remoteTr := transport.NewServer(remoteCore)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := remoteTr.Start(ctx); err != nil {
		t.Fatalf("remote transport start: %v", err)
	}
	defer func() {
		_ = remoteTr.Stop(context.Background())
		_ = remoteCore.Stop()
	}()

	// Start local embedded server too
	code, _ := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/embedded-server/start", map[string]any{
		"serverName":         "LocalEmb",
		"port":               0,
		"enableLanDiscovery": false,
	})
	if code != http.StatusOK {
		// port 0 normalizes to default port; find ephemeral free port if busy
		code, _ = bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/embedded-server/start", map[string]any{
			"serverName":         "LocalEmb",
			"port":               26594,
			"enableLanDiscovery": false,
		})
		if code != http.StatusOK {
			t.Fatalf("start embedded server failed: code=%d", code)
		}
	}

	// Add remote server
	_, addRemote := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/servers", map[string]any{
		"name": "RemoteAdmin",
		"host": "127.0.0.1",
		"port": corePortFromAddr(t, remoteTr.Addr()),
	})
	remoteID := addRemote["server"].(map[string]any)["id"].(string)

	// Wait for BOTH __embedded__ and remoteID to connect in social mode with isAdmin == true!
	waitUntil(t, 5*time.Second, "embedded & remote admin social connections", func() bool {
		_, st := bridgeJSONReq(t, http.MethodGet, baseURL+"/bridge/connections", nil)
		conns, _ := st["connections"].([]any)
		var embAdmin, remAdmin bool
		for _, cAny := range conns {
			c := cAny.(map[string]any)
			if c["id"] == "__embedded__" && c["state"] == "connected" && c["isAdmin"] == true {
				embAdmin = true
			}
			if c["id"] == remoteID && c["state"] == "connected" && c["isAdmin"] == true {
				remAdmin = true
			}
		}
		return embAdmin && remAdmin
	})

	// 1. Create a local USD room on __embedded__ and verify PUT /bridge/servers/__embedded__/rooms/{usdId} is REJECTED (403)
	wtUSD := protocol.WorldTypeUSD
	code, localUSDResp := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/servers/__embedded__/rooms", map[string]any{
		"name":      "LocalUSDRoom",
		"worldType": wtUSD,
		"usdzPath":  usdzPath,
	})
	if code != http.StatusOK {
		t.Fatalf("create local USD room failed: %d %+v", code, localUSDResp)
	}
	localUSDRoomID := int(localUSDResp["room"].(map[string]any)["roomId"].(float64))

	code, editLocalUSD := bridgeJSONReq(t, http.MethodPut, baseURL+"/bridge/servers/__embedded__/rooms/"+jsonNumberStr(localUSDRoomID), map[string]any{
		"name":      "AttemptEditLocalUSD",
		"worldType": 0,
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden editing local USD room, got %d %+v", code, editLocalUSD)
	}

	// 1a. Built-in demo room on __embedded__ (including legacy upgrade via SetDemoWorld) MUST NOT be deletable (403 "内置演示世界房间不可删除"),
	//     whereas user-created custom USD rooms on __embedded__ remain deletable!
	code, legacyDemoResp := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/servers/__embedded__/rooms", map[string]any{
		"name":      "春季教室 (演示)",
		"worldType": wtUSD,
		"usdzPath":  usdzPath,
	})
	if code != http.StatusOK {
		t.Fatalf("create legacy demo room failed: %d %+v", code, legacyDemoResp)
	}
	demoRoomID := int(legacyDemoResp["room"].(map[string]any)["roomId"].(float64))
	if _, err := b.embedded.SetDemoWorld(EmbeddedDemoWorldSpec{
		Name:     "春季教室 (演示)",
		USDZPath: usdzPath,
	}); err != nil {
		t.Fatalf("SetDemoWorld upgrade: %v", err)
	}
	code, getDemoResp := bridgeJSONReq(t, http.MethodGet, baseURL+"/bridge/servers/__embedded__/rooms/"+jsonNumberStr(demoRoomID), nil)
	if code != http.StatusOK || getDemoResp["room"].(map[string]any)["isBuiltInDemo"] != true {
		t.Fatalf("expected GET upgraded demo room isBuiltInDemo=true, got code=%d %+v", code, getDemoResp)
	}
	code, delDemoResp := bridgeJSONReq(t, http.MethodDelete, baseURL+"/bridge/servers/__embedded__/rooms/"+jsonNumberStr(demoRoomID), nil)
	if code != http.StatusForbidden || delDemoResp["error"] != "内置演示世界房间不可删除" {
		t.Fatalf("expected 403 内置演示世界房间不可删除 deleting built-in demo room, got code=%d %+v", code, delDemoResp)
	}
	code, delCustomUSD := bridgeJSONReq(t, http.MethodDelete, baseURL+"/bridge/servers/__embedded__/rooms/"+jsonNumberStr(localUSDRoomID), nil)
	if code != http.StatusOK || delCustomUSD["ok"] != true {
		t.Fatalf("expected 200 OK deleting user-created custom local USD room, got code=%d %+v", code, delCustomUSD)
	}

	// 1b. Local __embedded__ non-USD room (Lobby #0) supports setting, preserving, replacing, and clearing coverPath/coverHash!
	localCoverA := filepath.Join(tmp, "LocalCoverA.jpg")
	localCoverB := filepath.Join(tmp, "LocalCoverB.jpg")
	_ = os.WriteFile(localCoverA, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xAA, 0xFF, 0xD9}, 0o600)
	_ = os.WriteFile(localCoverB, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xBB, 0xCC, 0xFF, 0xD9}, 0o600)

	code, setCovResp := bridgeJSONReq(t, http.MethodPut, baseURL+"/bridge/servers/__embedded__/rooms/0", map[string]any{
		"name":      "LocalLobbyCoverA",
		"worldType": 0,
		"coverPath": localCoverA,
	})
	if code != http.StatusOK {
		t.Fatalf("set local Lobby coverA failed: code=%d %+v", code, setCovResp)
	}
	covHashA, _ := setCovResp["room"].(map[string]any)["coverHash"].(string)
	if covHashA == "" {
		t.Fatalf("expected non-empty coverHash after setting localCoverA: %+v", setCovResp)
	}

	// Omitting coverPath/coverHash preserves covHashA
	code, keepCovResp := bridgeJSONReq(t, http.MethodPut, baseURL+"/bridge/servers/__embedded__/rooms/0", map[string]any{
		"name":      "LocalLobbyKeepCoverA",
		"worldType": 0,
	})
	if code != http.StatusOK || keepCovResp["room"].(map[string]any)["coverHash"] != covHashA {
		t.Fatalf("expected coverHash %s preserved when omitted, got code=%d %+v", covHashA, code, keepCovResp)
	}

	// Replacing with localCoverB updates coverHash and GCs covHashA from embedded CoverStore
	code, repCovResp := bridgeJSONReq(t, http.MethodPut, baseURL+"/bridge/servers/__embedded__/rooms/0", map[string]any{
		"name":      "LocalLobbyCoverB",
		"worldType": 0,
		"coverPath": localCoverB,
	})
	covHashB, _ := repCovResp["room"].(map[string]any)["coverHash"].(string)
	if code != http.StatusOK || covHashB == "" || covHashB == covHashA {
		t.Fatalf("replace local Lobby coverB failed: code=%d %+v", code, repCovResp)
	}

	// Clearing cover with coverPath:"" & coverHash:"" removes coverHash
	code, clrCovResp := bridgeJSONReq(t, http.MethodPut, baseURL+"/bridge/servers/__embedded__/rooms/0", map[string]any{
		"name":      "LocalLobbyNoCover",
		"worldType": 0,
		"coverPath": "",
		"coverHash": "",
	})
	if code != http.StatusOK {
		t.Fatalf("clear local Lobby cover failed: code=%d %+v", code, clrCovResp)
	}
	if gotCleared, _ := clrCovResp["room"].(map[string]any)["coverHash"].(string); gotCleared != "" {
		t.Fatalf("expected empty coverHash after clear, got %q", gotCleared)
	}

	// 2. Edit Lobby #0 on remote server via PUT /bridge/servers/{remoteID}/rooms/0 and read via GET
	code, editRemoteLobby := bridgeJSONReq(t, http.MethodPut, baseURL+"/bridge/servers/"+remoteID+"/rooms/0", map[string]any{
		"name":        "RemoteMainHall",
		"maxPlayers":  6,
		"layoutType":  1,
		"roundRadius": 1.75,
		"worldType":   1,
	})
	if code != http.StatusOK || editRemoteLobby["ok"] != true {
		t.Fatalf("edit remote Lobby #0 failed: code=%d %+v", code, editRemoteLobby)
	}
	code, getRemoteLobby := bridgeJSONReq(t, http.MethodGet, baseURL+"/bridge/servers/"+remoteID+"/rooms/0", nil)
	if code != http.StatusOK || getRemoteLobby["room"].(map[string]any)["name"] != "RemoteMainHall" {
		t.Fatalf("GET remote Lobby #0 mismatch: code=%d %+v", code, getRemoteLobby)
	}

	// Remote USD room edit & delete MUST be rejected with 403
	code, _ = bridgeJSONReq(t, http.MethodPut, baseURL+"/bridge/servers/"+remoteID+"/rooms/"+jsonNumberStr(int(remoteUSDRoom.RoomID)), map[string]any{
		"name": "IllegalRemoteUSDEdit",
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 editing remote USD room, got %d", code)
	}
	code, _ = bridgeJSONReq(t, http.MethodDelete, baseURL+"/bridge/servers/"+remoteID+"/rooms/"+jsonNumberStr(int(remoteUSDRoom.RoomID)), nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 deleting remote USD room, got %d", code)
	}

	// Lobby #0 cannot be deleted on either embedded or remote
	if c0, _ := bridgeJSONReq(t, http.MethodDelete, baseURL+"/bridge/servers/__embedded__/rooms/0", nil); c0 == http.StatusOK {
		t.Fatal("expected DELETE __embedded__ Lobby #0 to fail")
	}
	if c0, _ := bridgeJSONReq(t, http.MethodDelete, baseURL+"/bridge/servers/"+remoteID+"/rooms/0", nil); c0 == http.StatusOK {
		t.Fatal("expected DELETE remote Lobby #0 to fail")
	}

	// 3. Create a custom non-USD room on remote server, verify immediate delete removes it, and verify another empty non-USD room auto-reaps after 100ms!
	remoteRoom1, err := remoteCore.CreateRoom("RemoteCustom1", 6)
	if err != nil {
		t.Fatalf("CreateRoom RemoteCustom1: %v", err)
	}
	// Keep RemoteCustom1 occupied briefly or delete right away before 100ms TTL
	code, delResp := bridgeJSONReq(t, http.MethodDelete, baseURL+"/bridge/servers/"+remoteID+"/rooms/"+jsonNumberStr(int(remoteRoom1.RoomID)), nil)
	if code != http.StatusOK || delResp["ok"] != true {
		t.Fatalf("DELETE remote custom room failed: code=%d %+v", code, delResp)
	}

	remoteRoom2, err := remoteCore.CreateRoom("RemoteAutoReap", 6)
	if err != nil {
		t.Fatalf("CreateRoom RemoteAutoReap: %v", err)
	}
	waitUntil(t, 2*time.Second, "RemoteAutoReap removed from bridge connections after 100ms EmptyRoomTTL", func() bool {
		_, st := bridgeJSONReq(t, http.MethodGet, baseURL+"/bridge/connections", nil)
		for _, cAny := range st["connections"].([]any) {
			c := cAny.(map[string]any)
			if c["id"] != remoteID {
				continue
			}
			for _, rAny := range c["rooms"].([]any) {
				rm := rAny.(map[string]any)
				if uint32(rm["roomId"].(float64)) == remoteRoom2.RoomID {
					return false
				}
			}
			return true
		}
		return false
	})
}

func jsonNumberStr(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func buildTestVRMGLBForBridge(jsonDoc string, binPayload []byte) []byte {
	jb := []byte(jsonDoc)
	for len(jb)%4 != 0 {
		jb = append(jb, ' ')
	}
	bb := append([]byte(nil), binPayload...)
	for len(bb)%4 != 0 {
		bb = append(bb, 0)
	}
	total := 12 + 8 + len(jb) + 8 + len(bb)
	buf := make([]byte, 20)
	buf[0], buf[1], buf[2], buf[3] = 'g', 'l', 'T', 'F'
	buf[4] = 2
	buf[8] = byte(total)
	buf[9] = byte(total >> 8)
	buf[10] = byte(total >> 16)
	buf[11] = byte(total >> 24)
	jl := len(jb)
	buf[12] = byte(jl)
	buf[13] = byte(jl >> 8)
	buf[14] = byte(jl >> 16)
	buf[15] = byte(jl >> 24)
	buf[16], buf[17], buf[18], buf[19] = 'J', 'S', 'O', 'N'
	buf = append(buf, jb...)

	bh := make([]byte, 8)
	bl := len(bb)
	bh[0] = byte(bl)
	bh[1] = byte(bl >> 8)
	bh[2] = byte(bl >> 16)
	bh[3] = byte(bl >> 24)
	bh[4], bh[5], bh[6], bh[7] = 'B', 'I', 'N', 0
	buf = append(buf, bh...)
	buf = append(buf, bb...)
	return buf
}

func TestBridgeLocalAvatarThumbnailEndpointAndCaching(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:    filepath.Join(tmp, "client_config.json"),
		BotConfigPath: filepath.Join(tmp, "bot_config.json"),
		Edition:       "sidecar",
	})
	bridgeAddr, err := b.Start()
	if err != nil {
		t.Fatalf("bridge start: %v", err)
	}
	defer b.Stop()
	baseURL := "http://" + bridgeAddr

	// 1. Invalid hash -> 400 Bad Request
	respInvalid, err := http.Get(baseURL + "/bridge/avatar/local/not-a-valid-sha256/thumbnail")
	if err != nil {
		t.Fatalf("GET invalid hash: %v", err)
	}
	_ = respInvalid.Body.Close()
	if respInvalid.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid hash, got %d", respInvalid.StatusCode)
	}

	// 2. Import VRM 1.0 with PNG thumbnail via POST /bridge/models/import -> 200 image/png + memory cache hit
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x11, 0x22, 0x33, 0x44}
	vrmWithThumb := buildTestVRMGLBForBridge(`{
		"asset":{"version":"2.0"},
		"bufferViews":[{"buffer":0,"byteOffset":0,"byteLength":12}],
		"images":[{"bufferView":0,"mimeType":"image/png"}],
		"extensions":{"VRMC_vrm":{"specVersion":"1.0","meta":{"name":"WithThumb","thumbnailImage":0}}}
	}`, pngBytes)

	impReq, _ := http.NewRequest(http.MethodPost, baseURL+"/bridge/models/import?name=WithThumb.vrm", bytes.NewReader(vrmWithThumb))
	impResp, err := http.DefaultClient.Do(impReq)
	if err != nil {
		t.Fatalf("POST /bridge/models/import: %v", err)
	}
	var impBody map[string]any
	_ = json.NewDecoder(impResp.Body).Decode(&impBody)
	_ = impResp.Body.Close()
	hashWithThumb, _ := impBody["plainHash"].(string)
	if hashWithThumb == "" {
		t.Fatalf("expected plainHash from import, got %+v", impBody)
	}

	r1, err := http.Get(baseURL + "/bridge/avatar/local/" + hashWithThumb + "/thumbnail")
	if err != nil {
		t.Fatalf("GET thumbnail 1: %v", err)
	}
	var gotThumb bytes.Buffer
	_, _ = gotThumb.ReadFrom(r1.Body)
	_ = r1.Body.Close()
	if r1.StatusCode != http.StatusOK || r1.Header.Get("Content-Type") != "image/png" || !bytes.Equal(gotThumb.Bytes(), pngBytes) {
		t.Fatalf("unexpected thumbnail response: status=%d ct=%q body=%x", r1.StatusCode, r1.Header.Get("Content-Type"), gotThumb.Bytes())
	}

	// Remove underlying cached file to prove second request serves directly from in-memory thumbCache!
	_ = os.Remove(b.client.AvatarCache().Path(hashWithThumb))
	r2, err := http.Get(baseURL + "/bridge/avatar/local/" + hashWithThumb + "/thumbnail")
	if err != nil {
		t.Fatalf("GET thumbnail 2 (cached): %v", err)
	}
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusOK {
		t.Fatalf("expected cached 200 OK even after file removal, got %d", r2.StatusCode)
	}

	// 3. Import VRM 0.x WITHOUT thumbnail (meta.texture = -1) -> 404 Not Found + negative cache
	vrmNoThumb := buildTestVRMGLBForBridge(`{
		"asset":{"version":"2.0"},
		"bufferViews":[{"buffer":0,"byteOffset":0,"byteLength":12}],
		"images":[{"bufferView":0,"mimeType":"image/png"}],
		"textures":[{"source":0}],
		"extensions":{"VRM":{"meta":{"title":"NoThumb","texture":-1}}}
	}`, pngBytes)
	impReq2, _ := http.NewRequest(http.MethodPost, baseURL+"/bridge/models/import?name=NoThumb.vrm", bytes.NewReader(vrmNoThumb))
	impResp2, err := http.DefaultClient.Do(impReq2)
	if err != nil {
		t.Fatalf("POST /bridge/models/import NoThumb: %v", err)
	}
	var impBody2 map[string]any
	_ = json.NewDecoder(impResp2.Body).Decode(&impBody2)
	_ = impResp2.Body.Close()
	hashNoThumb, _ := impBody2["plainHash"].(string)

	rNo, err := http.Get(baseURL + "/bridge/avatar/local/" + hashNoThumb + "/thumbnail")
	if err != nil {
		t.Fatalf("GET NoThumb: %v", err)
	}
	_ = rNo.Body.Close()
	if rNo.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for VRM without thumbnail, got %d", rNo.StatusCode)
	}

	// 4. Requesting a valid hash BEFORE it is added via /bridge/models/add returns 404,
	//    and MUST NOT block returning 200 image/jpeg once registered via /bridge/models/add (e.g. BuiltInVrmRegistry)!
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0xFF, 0xD9}
	vrmExternal := buildTestVRMGLBForBridge(`{
		"asset":{"version":"2.0"},
		"bufferViews":[{"buffer":0,"byteOffset":0,"byteLength":13}],
		"images":[{"bufferView":0}],
		"textures":[{"source":0}],
		"extensions":{"VRM":{"meta":{"title":"BuiltInLike","texture":0}}}
	}`, jpegBytes)
	extPath := filepath.Join(tmp, "AvatarSample_Test.vrm")
	if err := os.WriteFile(extPath, vrmExternal, 0o600); err != nil {
		t.Fatalf("write ext vrm: %v", err)
	}
	extHash := clientcore.ComputeSHA256(vrmExternal)

	rBefore, err := http.Get(baseURL + "/bridge/avatar/local/" + extHash + "/thumbnail")
	if err != nil {
		t.Fatalf("GET before add: %v", err)
	}
	_ = rBefore.Body.Close()
	if rBefore.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 before /bridge/models/add, got %d", rBefore.StatusCode)
	}

	codeAdd, _ := bridgeJSONReq(t, http.MethodPost, baseURL+"/bridge/models/add", map[string]any{
		"paths": []string{extPath},
	})
	if codeAdd != http.StatusOK {
		t.Fatalf("POST /bridge/models/add failed: %d", codeAdd)
	}

	rAfter, err := http.Get(baseURL + "/bridge/avatar/local/" + extHash + "/thumbnail")
	if err != nil {
		t.Fatalf("GET after add: %v", err)
	}
	var gotJPEG bytes.Buffer
	_, _ = gotJPEG.ReadFrom(rAfter.Body)
	_ = rAfter.Body.Close()
	if rAfter.StatusCode != http.StatusOK || rAfter.Header.Get("Content-Type") != "image/jpeg" || !bytes.Equal(gotJPEG.Bytes(), jpegBytes) {
		t.Fatalf("expected 200 image/jpeg after /bridge/models/add, got status=%d ct=%q body=%x",
			rAfter.StatusCode, rAfter.Header.Get("Content-Type"), gotJPEG.Bytes())
	}
}
