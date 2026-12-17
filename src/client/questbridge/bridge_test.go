package questbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"

	clientcore "vrmlanserver/src/client/core"
	"vrmlanserver/src/client/desktop"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

// The server browser connects in social mode before joining. Unlike /bridge/connect,
// this route derives the peer type from the bridge edition, not the JSON request.
func TestQuestRoomWithDesktopPeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cfg := servercore.DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.EnableLANDiscovery = false
	cfg.AvatarCacheDir = t.TempDir()
	cfg.WorldCacheDir = t.TempDir()
	cfg.CoverCacheDir = t.TempDir()
	server := transport.NewServer(servercore.NewServer(cfg))
	if err := server.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer server.Stop(context.Background())

	ready, err := Start(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer Stop()
	var hs desktop.SidecarHandshake
	if err := json.Unmarshal([]byte(ready), &hs); err != nil || hs.Token == "" {
		t.Fatal("missing authenticated handshake", err)
	}
	ws, _, err := websocket.Dial(ctx, "ws://"+hs.Addr+"/bridge/ws?token="+hs.Token, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	payload, err := json.Marshal(map[string]any{"serverAddr": server.Addr(), "roomId": 0})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+hs.Addr+"/bridge/rooms/join", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Bridge-Token", hs.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var joined struct {
		protocol.WelcomeData
		ClientType protocol.ClientType
		Encrypted  bool
	}
	if err := json.NewDecoder(resp.Body).Decode(&joined); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !joined.InRoom || !joined.Encrypted || joined.ClientType != protocol.ClientTypeXR || joined.PlayerID == 0 {
		t.Fatalf("unexpected Quest join: HTTP %d, player %d, type %d, in room %t, encrypted %t",
			resp.StatusCode, joined.PlayerID, joined.ClientType, joined.InRoom, joined.Encrypted)
	}

	positions := make(chan protocol.Transform, 1)
	peer, err := clientcore.NewClientWithCacheDir(clientcore.Callbacks{
		OnBinaryFrame: func(h protocol.BinaryHeader, _ []byte, data []byte) {
			if h.MsgType == protocol.MsgTransform && h.PlayerID == joined.PlayerID {
				if pose, err := protocol.DecodeTransformPayload(data); err == nil {
					positions <- pose
				}
			}
		},
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	welcome, err := peer.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: server.Addr(), Name: "Desktop", ClientType: protocol.ClientTypeDesktop,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Disconnect()
	foundXR := false
	for _, player := range welcome.Players {
		if player.PlayerID == joined.PlayerID && player.ClientType == protocol.ClientTypeXR {
			foundXR = true
		}
	}
	if !foundXR {
		t.Fatal("desktop peer did not see Quest as an XR player")
	}
	if err := peer.SendChat("hello Quest"); err != nil {
		t.Fatal(err)
	}
	for {
		kind, raw, err := ws.Read(ctx)
		if err != nil {
			t.Fatal("Quest did not receive desktop chat", err)
		}
		var event struct {
			Type string
			Data protocol.ChatBroadcastData
		}
		if kind == websocket.MessageText && json.Unmarshal(raw, &event) == nil && event.Type == "chat" && event.Data.Text == "hello Quest" {
			break
		}
	}
	pose := protocol.Transform{Pos: [3]float32{1, 0, -2}, Rot: [4]float32{0, 0, 0, 1}}
	if err := ws.Write(ctx, websocket.MessageBinary, protocol.EncodeTransformFrame(joined.PlayerID, 1, pose)); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-positions:
		if got != pose {
			t.Fatalf("unexpected Quest transform: %v", got)
		}
	case <-ctx.Done():
		t.Fatal("desktop did not receive Quest transform")
	}
}
