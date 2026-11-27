package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	clientcore "vrmlanserver/src/client/core"
	"vrmlanserver/src/shared/protocol"
)

// localBridge runs on 127.0.0.1:<ephemeralPort> so the Three.js WebView talks
// directly to the shared Go client/core for both signaling and high-frequency binary frames.
type localBridge struct {
	client *clientcore.Client

	mu       sync.Mutex
	listener net.Listener
	httpSrv  *http.Server
	addr     string

	wsMu    sync.Mutex
	wsConns map[*bridgeWS]struct{}
}

type bridgeWS struct {
	conn   *websocket.Conn
	textCh chan []byte
	binCh  chan []byte
	done   chan struct{}
	once   sync.Once
}

func newBridgeWS(conn *websocket.Conn) *bridgeWS {
	conn.SetReadLimit(1 << 20)
	return &bridgeWS{
		conn:   conn,
		textCh: make(chan []byte, 64),
		binCh:  make(chan []byte, 64),
		done:   make(chan struct{}),
	}
}

func (b *bridgeWS) sendText(data []byte) {
	cp := append([]byte(nil), data...)
	select {
	case <-b.done:
	case b.textCh <- cp:
	default:
	}
}

func (b *bridgeWS) sendBinary(data []byte) {
	cp := append([]byte(nil), data...)
	select {
	case <-b.done:
	case b.binCh <- cp:
	default:
	}
}

func (b *bridgeWS) close() {
	b.once.Do(func() {
		close(b.done)
		_ = b.conn.Close(websocket.StatusNormalClosure, "bridge_close")
	})
}

func (b *bridgeWS) writeLoop(ctx context.Context) {
	defer b.close()
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.done:
			return
		case data := <-b.textCh:
			wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := b.conn.Write(wctx, websocket.MessageText, data)
			cancel()
			if err != nil {
				return
			}
		case data := <-b.binCh:
			wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := b.conn.Write(wctx, websocket.MessageBinary, data)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func newLocalBridge() *localBridge {
	b := &localBridge{
		wsConns: make(map[*bridgeWS]struct{}),
	}
	b.client = clientcore.NewClient(clientcore.Callbacks{
		OnPlayerJoin: func(p protocol.PlayerState) {
			b.emitEvent("player_join", p)
		},
		OnPlayerLeave: func(ev protocol.PlayerLeaveData) {
			b.emitEvent("player_leave", ev)
		},
		OnAvatarUpdate: func(ev protocol.AvatarUpdatedData) {
			b.emitEvent("avatar_updated", ev)
		},
		OnRoomSwitched: func(ev protocol.RoomSwitchedData) {
			b.emitEvent("room_switched", ev)
		},
		OnChat: func(msg protocol.ChatBroadcastData) {
			b.emitEvent("chat", msg)
		},
		OnPong: func(rttMs int64) {
			b.emitEvent("pong", map[string]int64{"rttMs": rttMs})
		},
		OnServerError: func(ev protocol.ErrorData) {
			b.emitEvent("server_error", ev)
		},
		OnDisconnected: func(err error) {
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			b.emitEvent("disconnected", map[string]string{"reason": msg})
		},
		OnBinaryFrame: func(_ protocol.BinaryHeader, rawFrame []byte, _ []byte) {
			b.broadcastBinary(rawFrame)
		},
	})
	return b
}

func (b *localBridge) Start() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /bridge/connect", b.handleConnect)
	mux.HandleFunc("POST /bridge/disconnect", b.handleDisconnect)
	mux.HandleFunc("POST /bridge/chat", b.handleChat)
	mux.HandleFunc("GET /bridge/status", b.handleStatus)
	mux.HandleFunc("GET /bridge/discover", b.handleDiscover)
	mux.HandleFunc("GET /bridge/rooms", b.handleRooms)
	mux.HandleFunc("POST /bridge/rooms/create", b.handleRoomCreate)
	mux.HandleFunc("POST /bridge/rooms/switch", b.handleRoomSwitch)
	mux.HandleFunc("POST /bridge/avatar/upload", b.handleAvatarUpload)
	mux.HandleFunc("GET /bridge/avatar/{hash}", b.handleAvatarGet)
	mux.HandleFunc("/bridge/ws", b.handleWS)

	srv := &http.Server{
		Handler:           withLoopbackCORS(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	b.mu.Lock()
	b.listener = ln
	b.httpSrv = srv
	b.addr = ln.Addr().String()
	b.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Printf("local bridge stopped: %v\n", err)
		}
	}()

	return b.addr, nil
}

func (b *localBridge) Stop() {
	b.client.Disconnect()
	b.mu.Lock()
	srv := b.httpSrv
	b.httpSrv = nil
	b.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

func (b *localBridge) emitEvent(typ string, data any) {
	raw, err := protocol.MarshalEnvelope(typ, 0, data)
	if err != nil {
		return
	}
	b.wsMu.Lock()
	defer b.wsMu.Unlock()
	for c := range b.wsConns {
		c.sendText(raw)
	}
}

func (b *localBridge) broadcastBinary(frame []byte) {
	b.wsMu.Lock()
	defer b.wsMu.Unlock()
	for c := range b.wsConns {
		c.sendBinary(frame)
	}
}

type connectRequest struct {
	ServerAddr string `json:"serverAddr"`
	Name       string `json:"name"`
	Password   string `json:"password,omitempty"`
}

func (b *localBridge) handleConnect(w http.ResponseWriter, r *http.Request) {
	var req connectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	welcome, err := b.client.Connect(r.Context(), clientcore.ConnectOptions{
		ServerAddr: req.ServerAddr,
		Name:       req.Name,
		ClientType: protocol.ClientTypeDesktop,
		RoomID:     protocol.LobbyRoomID,
		Password:   req.Password,
	})
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"playerId":  welcome.PlayerID,
		"room":      welcome.Room,
		"players":   welcome.Players,
		"encrypted": b.client.IsEncrypted(),
	})
}

func (b *localBridge) handleDiscover(w http.ResponseWriter, r *http.Request) {
	port := 8080
	if pStr := r.URL.Query().Get("port"); pStr != "" {
		if p, err := strconv.Atoi(pStr); err == nil && p > 0 {
			port = p
		}
	}
	servers, err := clientcore.DiscoverLANServers(r.Context(), port, 1000*time.Millisecond)
	if err != nil {
		writeBridgeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if servers == nil {
		servers = []protocol.DiscoveryInfo{}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

func (b *localBridge) handleRooms(w http.ResponseWriter, r *http.Request) {
	rooms, err := b.client.FetchRooms(r.Context())
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"rooms": rooms})
}

func (b *localBridge) handleRoomCreate(w http.ResponseWriter, r *http.Request) {
	var req protocol.RoomCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if err := b.client.CreateRoom(req.Name, req.MaxPlayers); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleRoomSwitch(w http.ResponseWriter, r *http.Request) {
	var req protocol.RoomSwitchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if err := b.client.SwitchRoom(req.RoomID); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	b.client.Disconnect()
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleChat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Text == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "text is required"})
		return
	}
	if err := b.client.SendChat(req.Text); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"connected": b.client.IsConnected(),
		"playerId":  b.client.PlayerID(),
		"rttMs":     b.client.RTTMs(),
		"players":   b.client.Players(),
	})
}

func (b *localBridge) handleAvatarUpload(w http.ResponseWriter, r *http.Request) {
	const maxUploadBytes = 100 * 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(r.Body, maxUploadBytes+1))
	if err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed reading vrm body"})
		return
	}
	if int64(len(data)) > maxUploadBytes {
		writeBridgeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "vrm file exceeds 100MB limit"})
		return
	}
	fileName := r.URL.Query().Get("name")
	if fileName == "" {
		fileName = "avatar.vrm"
	}
	hash, uploaded, err := b.client.UploadAndAnnounceAvatar(r.Context(), data, fileName)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"hash":     hash,
		"fileName": fileName,
		"size":     len(data),
		"uploaded": uploaded,
	})
}

func (b *localBridge) handleAvatarGet(w http.ResponseWriter, r *http.Request) {
	hash := strings.ToLower(r.PathValue("hash"))
	encrypted := r.URL.Query().Get("encrypted") == "1" || r.URL.Query().Get("encrypted") == "true"
	iv := r.URL.Query().Get("iv")
	data, _, err := b.client.GetAvatarBytes(r.Context(), hash, encrypted, iv)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (b *localBridge) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws := newBridgeWS(conn)
	b.wsMu.Lock()
	b.wsConns[ws] = struct{}{}
	b.wsMu.Unlock()

	defer func() {
		b.wsMu.Lock()
		delete(b.wsConns, ws)
		b.wsMu.Unlock()
		ws.close()
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go ws.writeLoop(ctx)

	for {
		mt, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if mt == websocket.MessageBinary && b.client.IsConnected() {
			_ = b.client.SendRawBinary(data)
		}
	}
}

func withLoopbackCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeBridgeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
