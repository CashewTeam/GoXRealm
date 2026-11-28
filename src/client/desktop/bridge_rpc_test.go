package desktop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"vrmlanserver/src/shared/protocol"
)

func TestBridgeBotToggleAndClientTypeIsolation(t *testing.T) {
	tmp := t.TempDir()
	clientCfg := filepath.Join(tmp, "client_config.json")
	botCfg := filepath.Join(tmp, "bot_config.json")

	humanWin := newLocalBridge(bridgeOptions{
		ConfigPath:      clientCfg,
		BotConfigPath:   botCfg,
		StartInBotMode:  false,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer humanWin.Stop()
	botWin := newLocalBridge(bridgeOptions{
		ConfigPath:      clientCfg,
		BotConfigPath:   botCfg,
		StartInBotMode:  true,
		APIAddrOverride: "127.0.0.1:0",
	})
	defer botWin.Stop()

	if got := humanWin.effectiveClientType(); got != protocol.ClientTypeDesktop {
		t.Fatalf("human window clientType = %v, want ClientTypeDesktop", got)
	}
	if got := botWin.effectiveClientType(); got != protocol.ClientTypeHeadless {
		t.Fatalf("bot window clientType = %v, want ClientTypeHeadless", got)
	}

	// Toggling Bot mode in one window must not alter the other window's ClientType.
	mux := http.NewServeMux()
	mux.HandleFunc("POST /bridge/bot/toggle", humanWin.handleBotToggle)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/bridge/bot/toggle", strings.NewReader(`{"active":true}`))
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("toggle status = %d, want 200", rec.Code)
	}
	if got := humanWin.effectiveClientType(); got != protocol.ClientTypeHeadless {
		t.Fatalf("toggled window clientType = %v, want ClientTypeHeadless", got)
	}
	if got := botWin.effectiveClientType(); got != protocol.ClientTypeHeadless {
		t.Fatalf("bot window clientType = %v, want ClientTypeHeadless", got)
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/bridge/bot/toggle", strings.NewReader(`{"active":false}`))
	mux.ServeHTTP(rec2, req2)
	if got := humanWin.effectiveClientType(); got != protocol.ClientTypeDesktop {
		t.Fatalf("restored window clientType = %v, want ClientTypeDesktop", got)
	}
}

func TestBridgeBidirectionalRPC(t *testing.T) {
	tmp := t.TempDir()
	b := newLocalBridge(bridgeOptions{
		ConfigPath:    filepath.Join(tmp, "client_config.json"),
		BotConfigPath: filepath.Join(tmp, "bot_config.json"),
	})

	srv := httptest.NewServer(http.HandlerFunc(b.handleWS))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws failed: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	// Wait briefly until bridge registers the WebSocket connection.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if b.botStatusSnapshot().RPCConnected {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Responder goroutine simulates the frontend control channel.
	go func() {
		for {
			mt, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if mt != websocket.MessageText {
				continue
			}
			var req struct {
				Type      string `json:"type"`
				RequestID string `json:"requestId"`
				Method    string `json:"method"`
			}
			if err := json.Unmarshal(data, &req); err != nil || req.Type != "rpc_req" {
				continue
			}
			var resp []byte
			if req.Method == "ping" {
				resp, _ = json.Marshal(map[string]any{
					"type":      "rpc_resp",
					"requestId": req.RequestID,
					"ok":        true,
					"data":      map[string]any{"pong": true},
				})
			} else {
				resp, _ = json.Marshal(map[string]any{
					"type":      "rpc_resp",
					"requestId": req.RequestID,
					"ok":        false,
					"error":     "unknown method",
				})
			}
			_ = conn.Write(ctx, websocket.MessageText, resp)
		}
	}()

	data, err := b.CallFrontendRPC(ctx, "ping", map[string]any{"hello": 1})
	if err != nil {
		t.Fatalf("CallFrontendRPC(ping) failed: %v", err)
	}
	if !strings.Contains(string(data), `"pong":true`) {
		t.Fatalf("unexpected RPC response: %s", string(data))
	}

	if _, err := b.CallFrontendRPC(ctx, "missing", nil); err == nil || !strings.Contains(err.Error(), "unknown method") {
		t.Fatalf("expected error from missing method, got: %v", err)
	}
}
