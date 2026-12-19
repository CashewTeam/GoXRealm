package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"

	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

func TestBridgeBrowserControlAndWSEvent(t *testing.T) {
	srvCfg := servercore.DefaultConfig()
	srvCfg.ListenAddr = "127.0.0.1:0"
	srvCfg.AvatarCacheDir = t.TempDir()
	srvCfg.EnableLANDiscovery = false
	srv := servercore.NewServer(srvCfg)
	gw := transport.NewServer(srv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := gw.Start(ctx); err != nil {
		t.Fatalf("start server: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = gw.Stop(stopCtx)
		stopCancel()
	}()

	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:    filepath.Join(tmp, "client_config.json"),
		BotConfigPath: filepath.Join(tmp, "bot_config.json"),
		Edition:       "sidecar",
		AuthToken:     "tok",
	})
	addr, err := b.Start()
	if err != nil {
		t.Fatalf("bridge Start: %v", err)
	}
	defer b.Stop()

	wsCtx, wsCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer wsCancel()
	wsConn, _, err := websocket.Dial(wsCtx, "ws://"+addr+"/bridge/ws?token=tok", nil)
	if err != nil {
		t.Fatalf("dial bridge ws: %v", err)
	}
	defer wsConn.CloseNow()

	// Connect to room #0 via POST /bridge/connect
	connBody, _ := json.Marshal(map[string]any{
		"serverAddr": gw.Addr(),
		"name":       "GodotPeer",
		"roomId":     0,
	})
	reqConn, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/bridge/connect", bytes.NewReader(connBody))
	reqConn.Header.Set("Content-Type", "application/json")
	reqConn.Header.Set("X-Bridge-Token", "tok")
	respConn, err := http.DefaultClient.Do(reqConn)
	if err != nil {
		t.Fatalf("POST /bridge/connect: %v", err)
	}
	respConn.Body.Close()
	if respConn.StatusCode != http.StatusOK {
		t.Fatalf("POST /bridge/connect status=%d", respConn.StatusCode)
	}

	// Send browser_control navigate via POST /bridge/browser/control
	ctrlBody, _ := json.Marshal(protocol.BrowserControlRequest{
		Action:      protocol.BrowserActionNavigate,
		URL:         "https://www.bilibili.com/video/BV1xx411c7mD",
		Title:       "Bridge Video",
		HasVideo:    true,
		Playing:     true,
		PositionSec: 15.0,
		DurationSec: 200.0,
	})
	reqCtrl, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/bridge/browser/control", bytes.NewReader(ctrlBody))
	reqCtrl.Header.Set("Content-Type", "application/json")
	reqCtrl.Header.Set("X-Bridge-Token", "tok")
	respCtrl, err := http.DefaultClient.Do(reqCtrl)
	if err != nil {
		t.Fatalf("POST /bridge/browser/control: %v", err)
	}
	respCtrl.Body.Close()
	if respCtrl.StatusCode != http.StatusOK {
		t.Fatalf("POST /bridge/browser/control status=%d", respCtrl.StatusCode)
	}

	// Expect browser_state WS event
	var gotState protocol.BrowserStateData
	found := false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rCtx, rCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		mt, raw, rErr := wsConn.Read(rCtx)
		rCancel()
		if rErr != nil {
			continue
		}
		if mt != websocket.MessageText {
			continue
		}
		var ev struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.Type == "browser_state" {
			if err := json.Unmarshal(ev.Data, &gotState); err == nil {
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatal("timed out waiting for browser_state WS event on localBridge")
	}
	if !gotState.Active || gotState.URL != "https://www.bilibili.com/video/BV1xx411c7mD" || gotState.PositionSec != 15.0 {
		t.Fatalf("unexpected browser_state WS payload: %+v", gotState)
	}
}
