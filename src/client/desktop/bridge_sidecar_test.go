package desktop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

func TestSidecarAuthTokenEnforcement(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:    filepath.Join(tmp, "client_config.json"),
		BotConfigPath: filepath.Join(tmp, "bot_config.json"),
		Edition:       "sidecar",
		AuthToken:     "secret-token-123",
	})
	addr, err := b.Start()
	if err != nil {
		t.Fatalf("bridge Start failed: %v", err)
	}
	defer b.Stop()

	baseURL := "http://" + addr

	// 1. Missing token -> 401
	resp, err := http.Get(baseURL + "/bridge/profiles")
	if err != nil {
		t.Fatalf("GET without token failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET without token status = %d, want 401", resp.StatusCode)
	}

	// 2. Wrong token -> 401
	reqBad, _ := http.NewRequest(http.MethodGet, baseURL+"/bridge/profiles", nil)
	reqBad.Header.Set("X-Bridge-Token", "wrong-token")
	respBad, err := http.DefaultClient.Do(reqBad)
	if err != nil {
		t.Fatalf("GET with wrong token failed: %v", err)
	}
	respBad.Body.Close()
	if respBad.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET with wrong token status = %d, want 401", respBad.StatusCode)
	}

	// 3. Valid X-Bridge-Token -> 200
	reqOk, _ := http.NewRequest(http.MethodGet, baseURL+"/bridge/profiles", nil)
	reqOk.Header.Set("X-Bridge-Token", "secret-token-123")
	respOk, err := http.DefaultClient.Do(reqOk)
	if err != nil {
		t.Fatalf("GET with valid token failed: %v", err)
	}
	respOk.Body.Close()
	if respOk.StatusCode != http.StatusOK {
		t.Fatalf("GET with valid token status = %d, want 200", respOk.StatusCode)
	}

	// 4. WebSocket without token -> rejected; with ?token= -> upgraded
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if c, _, err := websocket.Dial(ctx, "ws://"+addr+"/bridge/ws", nil); err == nil {
		c.CloseNow()
		t.Fatal("expected WS dial without token to fail")
	}
	c, _, err := websocket.Dial(ctx, "ws://"+addr+"/bridge/ws?token=secret-token-123", nil)
	if err != nil {
		t.Fatalf("WS dial with token failed: %v", err)
	}
	_ = c.Close(websocket.StatusNormalClosure, "ok")
}

func TestSidecarModelsAddAndRelocate(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:    filepath.Join(tmp, "client_config.json"),
		BotConfigPath: filepath.Join(tmp, "bot_config.json"),
		Edition:       "sidecar",
		AuthToken:     "tok",
	})
	addr, err := b.Start()
	if err != nil {
		t.Fatalf("bridge Start failed: %v", err)
	}
	defer b.Stop()

	baseURL := "http://" + addr
	doJSON := func(method, path string, body any) *http.Response {
		var r io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			r = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, baseURL+path, r)
		req.Header.Set("X-Bridge-Token", "tok")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	// 1. Headless bridge without FilePicker returns 501 on /bridge/models/pick
	pickResp := doJSON(http.MethodPost, "/bridge/models/pick", nil)
	pickResp.Body.Close()
	if pickResp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("models/pick without FilePicker = %d, want 501", pickResp.StatusCode)
	}

	// 2. Write two temporary .vrm files and register via /bridge/models/add
	vrm1 := filepath.Join(tmp, "AvatarOne.vrm")
	vrm2 := filepath.Join(tmp, "AvatarTwo.vrm")
	if err := os.WriteFile(vrm1, []byte("dummy-vrm-payload-1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vrm2, []byte("dummy-vrm-payload-2-updated"), 0o644); err != nil {
		t.Fatal(err)
	}

	addResp := doJSON(http.MethodPost, "/bridge/models/add", map[string]any{
		"paths": []string{vrm1, filepath.Join(tmp, "missing.vrm")},
	})
	defer addResp.Body.Close()
	if addResp.StatusCode != http.StatusOK {
		t.Fatalf("models/add status = %d, want 200", addResp.StatusCode)
	}
	var addBody struct {
		AddedCount int                     `json:"addedCount"`
		Skipped    []string                `json:"skipped"`
		Models     []clientcore.SavedModel `json:"models"`
	}
	if err := json.NewDecoder(addResp.Body).Decode(&addBody); err != nil {
		t.Fatal(err)
	}
	if addBody.AddedCount != 1 || len(addBody.Skipped) != 1 || len(addBody.Models) != 1 {
		t.Fatalf("unexpected models/add response: %+v", addBody)
	}
	modelID := addBody.Models[0].ID
	plainHash := addBody.Models[0].PlainHash

	// 3. Verify /bridge/avatar/local/{hash} serves the plaintext bytes
	localResp := doJSON(http.MethodGet, "/bridge/avatar/local/"+plainHash, nil)
	localBytes, _ := io.ReadAll(localResp.Body)
	localResp.Body.Close()
	if localResp.StatusCode != http.StatusOK || string(localBytes) != "dummy-vrm-payload-1" {
		t.Fatalf("local avatar mismatch: status=%d body=%q", localResp.StatusCode, string(localBytes))
	}

	// 4. Relocate via JSON {"path": vrm2} without invoking native file dialog
	relocResp := doJSON(http.MethodPost, "/bridge/models/"+modelID+"/relocate", map[string]string{
		"path": vrm2,
	})
	defer relocResp.Body.Close()
	if relocResp.StatusCode != http.StatusOK {
		t.Fatalf("relocate status = %d, want 200", relocResp.StatusCode)
	}
	var relocBody struct {
		Canceled bool                    `json:"canceled"`
		Models   []clientcore.SavedModel `json:"models"`
	}
	if err := json.NewDecoder(relocResp.Body).Decode(&relocBody); err != nil {
		t.Fatal(err)
	}
	if relocBody.Canceled || len(relocBody.Models) != 1 || relocBody.Models[0].SourcePath != vrm2 {
		t.Fatalf("unexpected relocate response: %+v", relocBody)
	}
}

func TestSidecarConnectClientTypeAndXRWorldSync(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:    filepath.Join(tmp, "client_config.json"),
		BotConfigPath: filepath.Join(tmp, "bot_config.json"),
		Edition:       "sidecar",
		AuthToken:     "tok",
	})
	addr, err := b.Start()
	if err != nil {
		t.Fatalf("bridge Start failed: %v", err)
	}
	defer b.Stop()

	// Query activeUuid from bridge store so we can grant it server admin in config.
	profReq, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/bridge/profiles", nil)
	profReq.Header.Set("X-Bridge-Token", "tok")
	profResp, err := http.DefaultClient.Do(profReq)
	if err != nil {
		t.Fatalf("GET /bridge/profiles failed: %v", err)
	}
	var profStore struct {
		ActiveUUID string `json:"activeUuid"`
	}
	_ = json.NewDecoder(profResp.Body).Decode(&profStore)
	profResp.Body.Close()

	cfg := servercore.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.AvatarCacheDir = t.TempDir()
	cfg.AdminUUIDs = []string{profStore.ActiveUUID}
	srvCore := servercore.NewServer(cfg)
	gw := transport.NewServer(srvCore)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start server gateway: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		_ = gw.Stop(stopCtx)
	}()

	postJSON := func(path string, payload any) (*http.Response, []byte) {
		raw, _ := json.Marshal(payload)
		req, _ := http.NewRequest(http.MethodPost, "http://"+addr+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Bridge-Token", "tok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s failed: %v", path, err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp, out
	}

	// 1. Connect with clientType = 1 (XR)
	ctXR := int(protocol.ClientTypeXR)
	connResp, connRaw := postJSON("/bridge/connect", map[string]any{
		"serverAddr": gw.Addr(),
		"name":       "GodotXR",
		"uuid":       profStore.ActiveUUID,
		"clientType": ctXR,
	})
	if connResp.StatusCode != http.StatusOK {
		t.Fatalf("connect XR status=%d body=%s", connResp.StatusCode, string(connRaw))
	}
	var welcome struct {
		PlayerID   uint32 `json:"playerId"`
		UUID       string `json:"uuid"`
		ClientType int    `json:"clientType"`
		IsAdmin    bool   `json:"isAdmin"`
	}
	if err := json.Unmarshal(connRaw, &welcome); err != nil {
		t.Fatal(err)
	}
	if welcome.ClientType != int(protocol.ClientTypeXR) || !welcome.IsAdmin {
		t.Fatalf("unexpected welcome payload: %+v", welcome)
	}

	// 2. Takeover XR world as admin XR player and push a mesh chunk via /bridge/xr/world-sync
	tkResp, tkRaw := postJSON("/bridge/rooms/world", map[string]any{
		"action":    "takeover",
		"worldType": protocol.WorldTypeXR,
	})
	if tkResp.StatusCode != http.StatusOK {
		t.Fatalf("world takeover status=%d body=%s", tkResp.StatusCode, string(tkRaw))
	}

	// Attach an observer client subscribed to XR world updates to verify end-to-end mesh relay.
	syncCh := make(chan protocol.XRWorldSyncData, 2)
	observer := clientcore.NewClient(clientcore.Callbacks{
		OnXRWorldSync: func(ev protocol.XRWorldSyncData) {
			syncCh <- ev
		},
	})
	if _, err := observer.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: gw.Addr(),
		Name:       "ObserverDesktop",
		UUID:       "33333333-3333-4333-8333-333333333333",
		ClientType: protocol.ClientTypeDesktop,
	}); err != nil {
		t.Fatalf("observer connect failed: %v", err)
	}
	defer observer.Disconnect()
	if err := observer.SetWorldSubscribed(true); err != nil {
		t.Fatalf("observer subscribe failed: %v", err)
	}

	chunk := encodeQuadMeshChunk(t, "godot-chunk-1", protocol.DefaultTransform(), -1000, 1000, 0, -1000, 1000, 1)
	syncResp, syncRaw := postJSON("/bridge/xr/world-sync", protocol.XRWorldSyncData{
		RoomID:      0,
		Revision:    1,
		Reset:       true,
		MeshUpserts: []protocol.XRMeshChunkData{chunk},
	})
	if syncResp.StatusCode != http.StatusOK {
		t.Fatalf("xr/world-sync status=%d body=%s", syncResp.StatusCode, string(syncRaw))
	}

	select {
	case got := <-syncCh:
		if len(got.MeshUpserts) != 1 || got.MeshUpserts[0].ID != "godot-chunk-1" {
			t.Fatalf("unexpected xr_world_sync payload: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for observer to receive xr_world_sync from /bridge/xr/world-sync")
	}

	// 3. Reconnect with clientType = 2 (Desktop)
	ctDesk := int(protocol.ClientTypeDesktop)
	connResp2, connRaw2 := postJSON("/bridge/connect", map[string]any{
		"serverAddr": gw.Addr(),
		"name":       "GodotDesktop",
		"uuid":       "22222222-2222-4222-8222-222222222222",
		"clientType": ctDesk,
	})
	if connResp2.StatusCode != http.StatusOK {
		t.Fatalf("connect Desktop status=%d body=%s", connResp2.StatusCode, string(connRaw2))
	}
	if err := json.Unmarshal(connRaw2, &welcome); err != nil {
		t.Fatal(err)
	}
	if welcome.ClientType != int(protocol.ClientTypeDesktop) {
		t.Fatalf("expected ClientTypeDesktop (2), got %d", welcome.ClientType)
	}
}

func TestRunSidecarHandshakeAndStdinEOFExit(t *testing.T) {
	tmp := t.TempDir()
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- RunSidecar(ctx, SidecarOptions{
			ConfigPath:     filepath.Join(tmp, "client_config.json"),
			BotConfigPath:  filepath.Join(tmp, "bot_config.json"),
			ExitOnStdinEOF: true,
			Stdout:         stdoutW,
			Stdin:          stdinR,
		})
	}()

	lineCh := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdoutR).ReadString('\n')
		lineCh <- line
	}()

	var line string
	select {
	case line = <-lineCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for sidecar stdout handshake")
	}

	var hs SidecarHandshake
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &hs); err != nil {
		t.Fatalf("invalid handshake JSON %q: %v", line, err)
	}
	if hs.Addr == "" || len(hs.Token) != 32 || hs.PID == 0 {
		t.Fatalf("unexpected handshake fields: %+v", hs)
	}

	// Verify bridge responds with generated token
	req, _ := http.NewRequest(http.MethodGet, "http://"+hs.Addr+"/bridge/profiles", nil)
	req.Header.Set("X-Bridge-Token", hs.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP probe to sidecar failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sidecar /bridge/profiles status = %d, want 200", resp.StatusCode)
	}

	// Closing stdin must trigger graceful exit within 2s (anti-zombie)
	_ = stdinW.Close()
	select {
	case runErr := <-errCh:
		if runErr != nil {
			t.Fatalf("RunSidecar returned error: %v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunSidecar did not exit promptly on stdin EOF")
	}
}

func TestRunSidecarBotModeAndAutoConnect(t *testing.T) {
	tmp := t.TempDir()
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- RunSidecar(ctx, SidecarOptions{
			ConfigPath:      filepath.Join(tmp, "bot_client_config.json"),
			BotConfigPath:   filepath.Join(tmp, "bot_config.json"),
			Edition:         "bot",
			StartInBotMode:  true,
			APIAddrOverride: "127.0.0.1:0",
			AutoConnect: &SidecarAutoConnect{
				ServerAddr: "127.0.0.1:25545",
				Password:   "pass123",
				RoomID:     2,
			},
			ExitOnStdinEOF: true,
			Stdout:         stdoutW,
			Stdin:          stdinR,
		})
	}()

	lineCh := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdoutR).ReadString('\n')
		lineCh <- line
	}()

	var line string
	select {
	case line = <-lineCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for bot sidecar handshake")
	}

	var hs SidecarHandshake
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &hs); err != nil {
		t.Fatalf("invalid handshake JSON %q: %v", line, err)
	}

	req, _ := http.NewRequest(http.MethodGet, "http://"+hs.Addr+"/bridge/bot/status", nil)
	req.Header.Set("X-Bridge-Token", hs.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /bridge/bot/status failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/bridge/bot/status = %d, want 200", resp.StatusCode)
	}

	var st botRuntimeStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.Edition != "bot" || !st.Active {
		t.Fatalf("expected active bot status, got edition=%q active=%v", st.Edition, st.Active)
	}
	if st.EffectiveListenAddr == "" || !strings.Contains(st.MCPURL, "/mcp") {
		t.Fatalf("expected active bot gateway addr/mcpUrl, got addr=%q mcp=%q", st.EffectiveListenAddr, st.MCPURL)
	}
	if st.AutoConnect == nil || st.AutoConnect.ServerAddr != "127.0.0.1:25545" || st.AutoConnect.Password != "pass123" || st.AutoConnect.RoomID != 2 {
		t.Fatalf("unexpected autoConnect: %+v", st.AutoConnect)
	}

	// Verify bot HTTP API responds using Bearer token from bot_config.json
	botReq, _ := http.NewRequest(http.MethodGet, "http://"+st.EffectiveListenAddr+"/api/v1/bot/state", nil)
	botReq.Header.Set("Authorization", "Bearer "+st.Config.AuthToken)
	botResp, err := http.DefaultClient.Do(botReq)
	if err != nil {
		t.Fatalf("GET /api/v1/bot/state failed: %v", err)
	}
	botResp.Body.Close()
	if botResp.StatusCode != http.StatusOK {
		t.Fatalf("/api/v1/bot/state status = %d, want 200", botResp.StatusCode)
	}

	_ = stdinW.Close()
	select {
	case runErr := <-errCh:
		if runErr != nil {
			t.Fatalf("RunSidecar returned error: %v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunSidecar did not exit promptly on stdin EOF")
	}
}
