package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"vrmlanserver/src/shared/protocol"
)

// ConnectOptions configures how Client connects to a VRMLanServer.
type ConnectOptions struct {
	ServerAddr string              // e.g. "127.0.0.1:8080", "http://192.168.1.5:8080", or "ws://..."
	Name       string              // Display name
	ClientType protocol.ClientType // Desktop / Headless / XR
	RoomID     uint32              // Defaults to 0 (Public Lobby)
	AvatarHash string              // Optional initial VRM SHA-256
	Password   string              // Optional room password (Phase 5)
}

// Callbacks receives asynchronous events from Client. All handlers are optional.
type Callbacks struct {
	OnConnected    func(welcome protocol.WelcomeData)
	OnDisconnected func(err error)
	OnPlayerJoin   func(p protocol.PlayerState)
	OnPlayerLeave  func(ev protocol.PlayerLeaveData)
	OnAvatarUpdate func(ev protocol.AvatarUpdatedData)
	OnChat         func(msg protocol.ChatBroadcastData)
	OnBinaryFrame  func(hdr protocol.BinaryHeader, rawFrame []byte, payload []byte)
	OnPong         func(rttMs int64)
	OnServerError  func(ev protocol.ErrorData)
}

// Client is the shared pure-Go networking client used by Desktop (MyGo) and Headless apps.
type Client struct {
	mu          sync.RWMutex
	conn        *websocket.Conn
	cancel      context.CancelFunc
	connected   bool
	serverBase  string // normalized "http(s)://host:port"
	playerID    uint32
	room        protocol.RoomInfo
	players     map[uint32]protocol.PlayerState
	callbacks   Callbacks
	avatarCache *AvatarCache
	rttMs       atomic.Int64
	seqText     atomic.Uint32
	seqTrans    atomic.Uint32
	seqVMC      atomic.Uint32
	seqVoice    atomic.Uint32
	writeMu     sync.Mutex
}

func NewClient(cb Callbacks) *Client {
	cache, _ := NewAvatarCache("")
	return &Client{
		players:     make(map[uint32]protocol.PlayerState),
		callbacks:   cb,
		avatarCache: cache,
	}
}

func (c *Client) SetAvatarCacheDir(dir string) error {
	cache, err := NewAvatarCache(dir)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.avatarCache = cache
	c.mu.Unlock()
	return nil
}

// UploadAndAnnounceAvatar caches the VRM locally, uploads to server if missing (HEAD->PUT),
// and broadcasts avatar_update to the room.
func (c *Client) UploadAndAnnounceAvatar(ctx context.Context, data []byte, fileName string) (hash string, uploaded bool, err error) {
	c.mu.RLock()
	cache := c.avatarCache
	httpBase := c.serverBase
	connected := c.connected
	c.mu.RUnlock()
	if !connected || httpBase == "" {
		return "", false, errors.New("not connected")
	}
	if cache == nil {
		return "", false, errors.New("avatar cache not initialized")
	}
	hash, uploaded, err = cache.EnsureUploaded(ctx, httpBase, data)
	if err != nil {
		return "", false, err
	}
	if err := c.SendAvatarUpdate(hash, fileName, int64(len(data))); err != nil {
		return "", uploaded, err
	}
	return hash, uploaded, nil
}

// GetAvatarFilePath returns the local disk path for a VRM hash, downloading from the server on cache miss.
func (c *Client) GetAvatarFilePath(ctx context.Context, hash string) (path string, cacheHit bool, err error) {
	c.mu.RLock()
	cache := c.avatarCache
	httpBase := c.serverBase
	c.mu.RUnlock()
	if cache == nil {
		return "", false, errors.New("avatar cache not initialized")
	}
	if cache.HasLocal(hash) {
		return cache.Path(hash), true, nil
	}
	if httpBase == "" {
		return "", false, errors.New("not connected")
	}
	return cache.EnsureDownloaded(ctx, httpBase, hash)
}

// NormalizeServerURLs parses user input ("127.0.0.1:8080", "localhost:8080", "ws://...", "https://...")
// into matching HTTP base URL and WebSocket URL.
func NormalizeServerURLs(raw string) (httpBase string, wsURL string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", errors.New("server address is empty")
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", "", fmt.Errorf("invalid server address: %q", raw)
	}
	httpScheme := "http"
	wsScheme := "ws"
	if u.Scheme == "https" || u.Scheme == "wss" {
		httpScheme = "https"
		wsScheme = "wss"
	}
	httpBase = fmt.Sprintf("%s://%s", httpScheme, u.Host)
	wsURL = fmt.Sprintf("%s://%s/ws", wsScheme, u.Host)
	return httpBase, wsURL, nil
}

// Connect establishes the WebSocket session, completes the hello/welcome handshake,
// and starts background read & heartbeat goroutines.
func (c *Client) Connect(ctx context.Context, opts ConnectOptions) (protocol.WelcomeData, error) {
	httpBase, wsURL, err := NormalizeServerURLs(opts.ServerAddr)
	if err != nil {
		return protocol.WelcomeData{}, err
	}

	c.Disconnect()

	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	if err != nil {
		return protocol.WelcomeData{}, fmt.Errorf("dial %s: %w", wsURL, err)
	}
	conn.SetReadLimit(1 << 20)

	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = "Player"
	}
	helloBytes, err := protocol.MarshalEnvelope(protocol.TypeHello, c.seqText.Add(1), protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		Name:            name,
		ClientType:      opts.ClientType,
		RoomID:          opts.RoomID,
		AvatarHash:      opts.AvatarHash,
		RoomAuth:        opts.Password,
	})
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "marshal hello")
		return protocol.WelcomeData{}, err
	}
	if err := conn.Write(dialCtx, websocket.MessageText, helloBytes); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "write hello")
		return protocol.WelcomeData{}, fmt.Errorf("send hello: %w", err)
	}

	mt, raw, err := conn.Read(dialCtx)
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "read welcome")
		return protocol.WelcomeData{}, fmt.Errorf("read welcome: %w", err)
	}
	if mt != websocket.MessageText {
		_ = conn.Close(websocket.StatusProtocolError, "expected text welcome")
		return protocol.WelcomeData{}, errors.New("unexpected binary frame during handshake")
	}
	var env protocol.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		_ = conn.Close(websocket.StatusProtocolError, "invalid welcome json")
		return protocol.WelcomeData{}, err
	}
	if env.Type == protocol.TypeError {
		var srvErr protocol.ErrorData
		_ = json.Unmarshal(env.Data, &srvErr)
		_ = conn.Close(websocket.StatusNormalClosure, srvErr.Code)
		return protocol.WelcomeData{}, fmt.Errorf("server rejected join (%s): %s", srvErr.Code, srvErr.Message)
	}
	if env.Type != protocol.TypeWelcome {
		_ = conn.Close(websocket.StatusProtocolError, "expected welcome")
		return protocol.WelcomeData{}, fmt.Errorf("unexpected handshake message: %s", env.Type)
	}
	var welcome protocol.WelcomeData
	if err := json.Unmarshal(env.Data, &welcome); err != nil {
		_ = conn.Close(websocket.StatusProtocolError, "invalid welcome payload")
		return protocol.WelcomeData{}, err
	}

	runCtx, cancel := context.WithCancel(context.Background())

	c.mu.Lock()
	c.conn = conn
	c.cancel = cancel
	c.connected = true
	c.serverBase = httpBase
	c.playerID = welcome.PlayerID
	c.room = welcome.Room
	c.players = make(map[uint32]protocol.PlayerState, len(welcome.Players))
	for _, p := range welcome.Players {
		c.players[p.PlayerID] = p
	}
	cb := c.callbacks
	c.mu.Unlock()

	if cb.OnConnected != nil {
		cb.OnConnected(welcome)
	}

	go c.readLoop(runCtx, conn)
	go c.pingLoop(runCtx)

	return welcome, nil
}

// Disconnect closes the active session cleanly.
func (c *Client) Disconnect() {
	c.mu.Lock()
	conn := c.conn
	cancel := c.cancel
	c.conn = nil
	c.cancel = nil
	c.connected = false
	c.players = make(map[uint32]protocol.PlayerState)
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "client_disconnect")
	}
}

func (c *Client) IsConnected() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.connected
}

func (c *Client) PlayerID() uint32 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.playerID
}

func (c *Client) ServerHTTPBase() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.serverBase
}

func (c *Client) RTTMs() int64 {
	return c.rttMs.Load()
}

func (c *Client) Players() []protocol.PlayerState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	list := make([]protocol.PlayerState, 0, len(c.players))
	for _, p := range c.players {
		list = append(list, p)
	}
	return list
}

func (c *Client) SendTransform(t protocol.Transform) error {
	pid := c.PlayerID()
	frame := protocol.EncodeTransformFrame(pid, c.seqTrans.Add(1), t)
	return c.SendRawBinary(frame)
}

func (c *Client) SendVMC(oscPayload []byte) error {
	frame := protocol.EncodeBinaryFrame(protocol.BinaryHeader{
		Version:  protocol.ProtocolVersion,
		MsgType:  protocol.MsgVMCOSC,
		Flags:    protocol.FlagNone,
		PlayerID: c.PlayerID(),
		SeqNum:   c.seqVMC.Add(1),
	}, oscPayload)
	return c.SendRawBinary(frame)
}

func (c *Client) SendVoice(flags uint16, audioPayload []byte) error {
	frame := protocol.EncodeBinaryFrame(protocol.BinaryHeader{
		Version:  protocol.ProtocolVersion,
		MsgType:  protocol.MsgVoice,
		Flags:    flags,
		PlayerID: c.PlayerID(),
		SeqNum:   c.seqVoice.Add(1),
	}, audioPayload)
	return c.SendRawBinary(frame)
}

// SendRawBinary forwards an already-framed 12-byte-header binary packet to the server.
func (c *Client) SendRawBinary(frame []byte) error {
	c.mu.RLock()
	conn := c.conn
	connected := c.connected
	c.mu.RUnlock()
	if !connected || conn == nil {
		return errors.New("not connected")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageBinary, frame)
}

func (c *Client) SendChat(text string) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeChat, c.seqText.Add(1), protocol.ChatRequestData{
		Text: text,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

func (c *Client) SendAvatarUpdate(hash, fileName string, fileSize int64) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeAvatarUpdate, c.seqText.Add(1), protocol.AvatarUpdateData{
		AvatarHash: hash,
		FileName:   fileName,
		FileSize:   fileSize,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

func (c *Client) sendText(raw []byte) error {
	c.mu.RLock()
	conn := c.conn
	connected := c.connected
	c.mu.RUnlock()
	if !connected || conn == nil {
		return errors.New("not connected")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, raw)
}

func (c *Client) pingLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			raw, err := protocol.MarshalEnvelope(protocol.TypePing, c.seqText.Add(1), protocol.PingData{
				T: time.Now().UnixMilli(),
			})
			if err == nil {
				_ = c.sendText(raw)
			}
		}
	}
}

func (c *Client) readLoop(ctx context.Context, conn *websocket.Conn) {
	var readErr error
	defer func() {
		c.mu.Lock()
		wasSame := c.conn == conn
		if wasSame {
			c.conn = nil
			c.connected = false
		}
		cb := c.callbacks
		c.mu.Unlock()

		if wasSame && cb.OnDisconnected != nil {
			cb.OnDisconnected(readErr)
		}
	}()

	for {
		mt, data, err := conn.Read(ctx)
		if err != nil {
			readErr = err
			return
		}
		switch mt {
		case websocket.MessageText:
			c.handleText(data)
		case websocket.MessageBinary:
			hdr, payload, err := protocol.DecodeBinaryFrame(data)
			if err != nil {
				continue
			}
			if hdr.MsgType == protocol.MsgTransform {
				if tf, err := protocol.DecodeTransformPayload(payload); err == nil {
					c.mu.Lock()
					if p, ok := c.players[hdr.PlayerID]; ok {
						p.Transform = tf
						c.players[hdr.PlayerID] = p
					}
					c.mu.Unlock()
				}
			}
			c.mu.RLock()
			cb := c.callbacks
			c.mu.RUnlock()
			if cb.OnBinaryFrame != nil {
				cb.OnBinaryFrame(hdr, data, payload)
			}
		}
	}
}

func (c *Client) handleText(raw []byte) {
	var env protocol.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}
	c.mu.RLock()
	cb := c.callbacks
	c.mu.RUnlock()

	switch env.Type {
	case protocol.TypePlayerJoin:
		var p protocol.PlayerState
		if json.Unmarshal(env.Data, &p) == nil {
			c.mu.Lock()
			c.players[p.PlayerID] = p
			c.mu.Unlock()
			if cb.OnPlayerJoin != nil {
				cb.OnPlayerJoin(p)
			}
		}
	case protocol.TypePlayerLeave:
		var ev protocol.PlayerLeaveData
		if json.Unmarshal(env.Data, &ev) == nil {
			c.mu.Lock()
			delete(c.players, ev.PlayerID)
			c.mu.Unlock()
			if cb.OnPlayerLeave != nil {
				cb.OnPlayerLeave(ev)
			}
		}
	case protocol.TypeAvatarUpdated:
		var ev protocol.AvatarUpdatedData
		if json.Unmarshal(env.Data, &ev) == nil {
			c.mu.Lock()
			if p, ok := c.players[ev.PlayerID]; ok {
				p.AvatarHash = ev.AvatarHash
				c.players[ev.PlayerID] = p
			}
			c.mu.Unlock()
			if cb.OnAvatarUpdate != nil {
				cb.OnAvatarUpdate(ev)
			}
		}
	case protocol.TypeChat:
		var msg protocol.ChatBroadcastData
		if json.Unmarshal(env.Data, &msg) == nil && cb.OnChat != nil {
			cb.OnChat(msg)
		}
	case protocol.TypePong:
		var pong protocol.PongData
		if json.Unmarshal(env.Data, &pong) == nil && pong.T > 0 {
			rtt := time.Now().UnixMilli() - pong.T
			if rtt < 0 {
				rtt = 0
			}
			c.rttMs.Store(rtt)
			if cb.OnPong != nil {
				cb.OnPong(rtt)
			}
		}
	case protocol.TypeError:
		var ev protocol.ErrorData
		if json.Unmarshal(env.Data, &ev) == nil && cb.OnServerError != nil {
			cb.OnServerError(ev)
		}
	}
}
