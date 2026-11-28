package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/protocol"
)

// ConnectOptions configures how Client connects to a VRMLanServer.
type ConnectOptions struct {
	ServerAddr string              // e.g. "127.0.0.1:8080", "http://192.168.1.5:8080", or "wss://..."
	UUID       string              // Persistent player UUID (auto-generated if empty)
	Name       string              // Display name
	ClientType protocol.ClientType // Desktop / Headless / XR
	RoomID     uint32              // Defaults to 0 (Public Lobby)
	AvatarHash string              // Optional initial VRM SHA-256
	Password   string              // Optional room password for auth + session key binding
}

// Callbacks receives asynchronous events from Client. All handlers are optional.
type Callbacks struct {
	OnConnected         func(welcome protocol.WelcomeData)
	OnDisconnected      func(err error)
	OnPlayerJoin        func(p protocol.PlayerState)
	OnPlayerLeave       func(ev protocol.PlayerLeaveData)
	OnAvatarUpdate      func(ev protocol.AvatarUpdatedData)
	OnRoomSwitched      func(ev protocol.RoomSwitchedData)
	OnSeatUpdated       func(ev protocol.SeatUpdatedData)
	OnRoomLayoutUpdated func(ev protocol.RoomLayoutUpdatedData)
	OnPlayerRoleUpdated func(ev protocol.PlayerRoleUpdatedData)
	OnChat              func(msg protocol.ChatBroadcastData)
	OnBinaryFrame       func(hdr protocol.BinaryHeader, rawFrame []byte, payload []byte)
	OnPong              func(rttMs int64)
	OnServerError       func(ev protocol.ErrorData)
}

// Client is the shared pure-Go networking client used by Desktop (MyGo) and Headless apps.
// It transparently handles X25519 key exchange and AES-256-GCM encryption for VRM, voice, and chat.
type Client struct {
	mu             sync.RWMutex
	conn           *websocket.Conn
	cancel         context.CancelFunc
	connected      bool
	serverBase     string // normalized "http(s)://host:port"
	playerID       uint32
	playerUUID     string
	isAdmin        bool
	room           protocol.RoomInfo
	seatIndex      int
	spawnTransform protocol.Transform
	players        map[uint32]protocol.PlayerState
	sessionKey  []byte
	roomKey     []byte
	callbacks   Callbacks
	avatarCache *AvatarCache
	httpClient  *http.Client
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
		httpClient:  &http.Client{Timeout: 10 * time.Second},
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

func (c *Client) AvatarCache() *AvatarCache {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.avatarCache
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

// Connect establishes the WebSocket session, completes the hello/welcome handshake
// (including zero-cert X25519 key exchange & optional room password auth),
// and starts background read & heartbeat goroutines.
func (c *Client) Connect(ctx context.Context, opts ConnectOptions) (protocol.WelcomeData, error) {
	httpBase, wsURL, err := NormalizeServerURLs(opts.ServerAddr)
	if err != nil {
		return protocol.WelcomeData{}, err
	}

	c.Disconnect()

	clientPriv, clientPubB64, err := vrmcrypto.GenerateKeyPair()
	if err != nil {
		return protocol.WelcomeData{}, fmt.Errorf("generate X25519 key: %w", err)
	}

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
	clientUUID := protocol.NormalizeUUID(opts.UUID)
	if clientUUID == "" {
		clientUUID = protocol.NewUUIDv4()
	}
	roomAuth := vrmcrypto.ComputeRoomAuth(opts.Password, clientPubB64)
	helloBytes, err := protocol.MarshalEnvelope(protocol.TypeHello, c.seqText.Add(1), protocol.HelloData{
		ProtocolVersion: protocol.ProtocolVersion,
		UUID:            clientUUID,
		Name:            name,
		ClientType:      opts.ClientType,
		RoomID:          opts.RoomID,
		AvatarHash:      opts.AvatarHash,
		ClientPubKey:    clientPubB64,
		RoomAuth:        roomAuth,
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

	var sessionKey, roomKey []byte
	if welcome.ServerPubKey != "" && welcome.RoomKeyEnc != "" {
		sessionKey, err = vrmcrypto.DeriveSessionKey(clientPriv, welcome.ServerPubKey, opts.Password)
		if err != nil {
			_ = conn.Close(websocket.StatusInternalError, "derive session key")
			return protocol.WelcomeData{}, fmt.Errorf("derive session key: %w", err)
		}
		roomKey, err = vrmcrypto.OpenBox(sessionKey, welcome.RoomKeyEnc)
		if err != nil {
			_ = conn.Close(websocket.StatusPolicyViolation, "decrypt room key")
			return protocol.WelcomeData{}, fmt.Errorf("decrypt room key failed (wrong password?): %w", err)
		}
	}

	runCtx, cancel := context.WithCancel(context.Background())

	c.mu.Lock()
	c.conn = conn
	c.cancel = cancel
	c.connected = true
	c.serverBase = httpBase
	c.playerID = welcome.PlayerID
	c.playerUUID = welcome.UUID
	if c.playerUUID == "" {
		c.playerUUID = clientUUID
	}
	c.isAdmin = welcome.IsAdmin
	c.room = welcome.Room
	c.seatIndex = welcome.SeatIndex
	c.spawnTransform = welcome.SpawnTransform
	c.sessionKey = sessionKey
	c.roomKey = roomKey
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
	c.sessionKey = nil
	c.roomKey = nil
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

func (c *Client) IsEncrypted() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.roomKey) == vrmcrypto.KeySize
}

func (c *Client) PlayerID() uint32 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.playerID
}

func (c *Client) PlayerUUID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.playerUUID
}

func (c *Client) IsAdmin() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.isAdmin
}

// SaveLocalPlainAvatar stores an unencrypted VRM in local client cache and returns its SHA-256 hash.
func (c *Client) SaveLocalPlainAvatar(data []byte) (string, error) {
	c.mu.RLock()
	cache := c.avatarCache
	c.mu.RUnlock()
	if cache == nil {
		return "", errors.New("avatar cache not initialized")
	}
	hash, _, err := cache.SaveLocal(data)
	return hash, err
}

// ReadLocalPlainAvatar loads a previously saved local plaintext VRM by its SHA-256 hash.
func (c *Client) ReadLocalPlainAvatar(plainHash string) ([]byte, error) {
	c.mu.RLock()
	cache := c.avatarCache
	c.mu.RUnlock()
	if cache == nil {
		return nil, errors.New("avatar cache not initialized")
	}
	if !cache.HasLocal(plainHash) {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(cache.Path(plainHash))
}

func (c *Client) Room() protocol.RoomInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.room
}

func (c *Client) SeatIndex() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.seatIndex
}

func (c *Client) SpawnTransform() protocol.Transform {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.spawnTransform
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

// FetchRooms queries GET /api/v1/rooms on the connected server.
func (c *Client) FetchRooms(ctx context.Context) ([]protocol.RoomInfo, error) {
	httpBase := c.ServerHTTPBase()
	if httpBase == "" {
		return nil, errors.New("not connected")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpBase+"/api/v1/rooms", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET /api/v1/rooms returned %d", resp.StatusCode)
	}
	var out protocol.RoomsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Rooms, nil
}

// CreateRoom requests the server to create a new room and switch this player into it.
func (c *Client) CreateRoom(name string, maxPlayers int) error {
	return c.CreateRoomWithLayout(name, maxPlayers, nil)
}

// CreateRoomWithLayout creates a room with an optional explicit RoomLayoutType.
func (c *Client) CreateRoomWithLayout(name string, maxPlayers int, layoutType *protocol.RoomLayoutType) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeRoomCreate, c.seqText.Add(1), protocol.RoomCreateRequest{
		Name:       name,
		MaxPlayers: maxPlayers,
		LayoutType: layoutType,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// SwitchRoom requests the server to move this player into roomID.
func (c *Client) SwitchRoom(roomID uint32) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeRoomSwitch, c.seqText.Add(1), protocol.RoomSwitchRequest{
		RoomID: roomID,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// SelectSeat requests to move this player into another unoccupied seat in the current room.
func (c *Client) SelectSeat(seatIndex int) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeSeatSelect, c.seqText.Add(1), protocol.SeatSelectRequest{
		SeatIndex: seatIndex,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// UpdateRoomLayout switches the current room's seating layout (0=Round, 1=Side by side).
func (c *Client) UpdateRoomLayout(layoutType protocol.RoomLayoutType) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeRoomLayoutUpdate, c.seqText.Add(1), protocol.RoomLayoutUpdateRequest{
		LayoutType: protocol.NormalizeRoomLayout(layoutType),
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// UploadAndAnnounceAvatar encrypts the VRM using deterministic convergent encryption (when room
// encryption is active), uploads the opaque ciphertext to the server cache (HEAD->PUT) without
// storing redundant ciphertext on the client, and broadcasts avatar_update.
func (c *Client) UploadAndAnnounceAvatar(ctx context.Context, data []byte, fileName string) (hash string, uploaded bool, err error) {
	c.mu.RLock()
	cache := c.avatarCache
	httpBase := c.serverBase
	connected := c.connected
	roomKey := append([]byte(nil), c.roomKey...)
	c.mu.RUnlock()
	if !connected || httpBase == "" {
		return "", false, errors.New("not connected")
	}
	if cache == nil {
		return "", false, errors.New("avatar cache not initialized")
	}

	// Keep one deduplicated plaintext copy locally indexed by plain SHA-256
	// (skip writing to cache dir if caller already registered an external sourcePath on disk).
	plainHash := ComputeSHA256(data)
	if !cache.HasPlainAccessible(plainHash) {
		if _, _, err := cache.SaveLocal(data); err != nil {
			return "", false, err
		}
	}

	if len(roomKey) == vrmcrypto.KeySize {
		ct, _, sealedMeta, eErr := vrmcrypto.EncryptAvatarConvergent(data, roomKey)
		if eErr != nil {
			return "", false, eErr
		}
		hash, uploaded, err = cache.EnsureUploadedRemoteOnly(ctx, httpBase, ct)
		if err != nil {
			return "", false, err
		}
		if err := c.sendAvatarUpdate(hash, fileName, int64(len(ct)), true, sealedMeta); err != nil {
			return "", uploaded, err
		}
		return hash, uploaded, nil
	}

	hash, uploaded, err = cache.EnsureUploaded(ctx, httpBase, data)
	if err != nil {
		return "", false, err
	}
	if err := c.sendAvatarUpdate(hash, fileName, int64(len(data)), false, ""); err != nil {
		return "", uploaded, err
	}
	return hash, uploaded, nil
}

// GetAvatarFilePath returns the local disk path for a raw (possibly encrypted) cached VRM hash.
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

// GetAvatarBytes downloads/reads the cached VRM by hash and automatically decrypts it
// if encrypted==true. For convergent v2 avatars, it unseals plainHash first and hits the
// local plaintext cache directly with zero HTTP download whenever possible.
func (c *Client) GetAvatarBytes(ctx context.Context, hash string, encrypted bool, ivB64 string) ([]byte, bool, error) {
	// If caller did not pass encrypted/iv explicitly, look up metadata from room players.
	if !encrypted && ivB64 == "" {
		c.mu.RLock()
		for _, p := range c.players {
			if strings.EqualFold(p.AvatarHash, hash) && p.AvatarEncrypted && p.AvatarIV != "" {
				encrypted = true
				ivB64 = p.AvatarIV
				break
			}
		}
		c.mu.RUnlock()
	}

	if encrypted && strings.HasPrefix(ivB64, vrmcrypto.ConvergentAvatarIVPrefix) {
		c.mu.RLock()
		cache := c.avatarCache
		httpBase := c.serverBase
		roomKey := append([]byte(nil), c.roomKey...)
		c.mu.RUnlock()
		if cache == nil {
			return nil, false, errors.New("avatar cache not initialized")
		}
		if len(roomKey) != vrmcrypto.KeySize {
			return nil, false, errors.New("room key unavailable to decrypt avatar")
		}
		plainSum, plainHash, _, err := vrmcrypto.UnsealConvergentAvatarPlainHash(roomKey, ivB64)
		if err != nil {
			return nil, false, fmt.Errorf("unseal avatar key failed: %w", err)
		}
		// Instant local plaintext cache hit (no HTTP download needed!)
		if cache.HasLocal(plainHash) {
			if plain, rErr := os.ReadFile(cache.Path(plainHash)); rErr == nil {
				return plain, true, nil
			}
		}
		if httpBase == "" {
			return nil, false, errors.New("not connected")
		}
		ct, err := cache.FetchBytes(ctx, httpBase, hash)
		if err != nil {
			return nil, false, err
		}
		plain, err := vrmcrypto.DecryptAvatarConvergent(plainSum, ct)
		if err != nil {
			return nil, false, fmt.Errorf("decrypt convergent avatar failed: %w", err)
		}
		_, _, _ = cache.SaveLocal(plain)
		return plain, false, nil
	}

	path, cacheHit, err := c.GetAvatarFilePath(ctx, hash)
	if err != nil {
		return nil, false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, cacheHit, err
	}

	if !encrypted {
		return raw, cacheHit, nil
	}
	c.mu.RLock()
	roomKey := append([]byte(nil), c.roomKey...)
	c.mu.RUnlock()
	if len(roomKey) != vrmcrypto.KeySize {
		return nil, cacheHit, errors.New("room key unavailable to decrypt avatar")
	}
	nonce, err := base64.StdEncoding.DecodeString(ivB64)
	if err != nil {
		return nil, cacheHit, fmt.Errorf("invalid avatar iv: %w", err)
	}
	plain, err := vrmcrypto.DecryptWithNonce(roomKey, nonce, raw)
	if err != nil {
		return nil, cacheHit, fmt.Errorf("decrypt avatar failed: %w", err)
	}
	return plain, cacheHit, nil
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

// SendRawBinary forwards a 12-byte-header binary packet to the server, transparently
// encrypting Voice frames with AES-256-GCM when a room key is active.
func (c *Client) SendRawBinary(frame []byte) error {
	c.mu.RLock()
	conn := c.conn
	connected := c.connected
	pid := c.playerID
	roomKey := c.roomKey
	c.mu.RUnlock()
	if !connected || conn == nil {
		return errors.New("not connected")
	}

	out := frame
	if len(roomKey) == vrmcrypto.KeySize {
		if hdr, payload, err := protocol.DecodeBinaryFrame(frame); err == nil {
			if hdr.MsgType == protocol.MsgVoice && (hdr.Flags&protocol.FlagEncrypted == 0) {
				hdr.PlayerID = pid
				hdr.Flags |= protocol.FlagEncrypted
				nonce := vrmcrypto.BinaryFrameNonce(hdr)
				if ct, err := vrmcrypto.EncryptWithNonce(roomKey, nonce[:], payload); err == nil {
					out = protocol.EncodeBinaryFrame(hdr, ct)
				}
			}
		}
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageBinary, out)
}

func (c *Client) SendChat(text string) error {
	req := protocol.ChatRequestData{Text: text}

	c.mu.RLock()
	roomKey := append([]byte(nil), c.roomKey...)
	c.mu.RUnlock()

	if len(roomKey) == vrmcrypto.KeySize {
		nonce, err := vrmcrypto.GenerateNonce()
		if err != nil {
			return err
		}
		ct, err := vrmcrypto.EncryptWithNonce(roomKey, nonce, []byte(text))
		if err != nil {
			return err
		}
		req.Text = base64.StdEncoding.EncodeToString(ct)
		req.Encrypted = true
		req.IV = base64.StdEncoding.EncodeToString(nonce)
	}

	raw, err := protocol.MarshalEnvelope(protocol.TypeChat, c.seqText.Add(1), req)
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

func (c *Client) SendAvatarUpdate(hash, fileName string, fileSize int64) error {
	return c.sendAvatarUpdate(hash, fileName, fileSize, false, "")
}

func (c *Client) sendAvatarUpdate(hash, fileName string, fileSize int64, encrypted bool, iv string) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeAvatarUpdate, c.seqText.Add(1), protocol.AvatarUpdateData{
		AvatarHash: hash,
		FileName:   fileName,
		FileSize:   fileSize,
		Encrypted:  encrypted,
		IV:         iv,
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

			outFrame := data
			outPayload := payload

			if hdr.MsgType == protocol.MsgVoice && (hdr.Flags&protocol.FlagEncrypted != 0) {
				c.mu.RLock()
				roomKey := c.roomKey
				c.mu.RUnlock()
				if len(roomKey) != vrmcrypto.KeySize {
					continue
				}
				nonce := vrmcrypto.BinaryFrameNonce(hdr)
				plain, err := vrmcrypto.DecryptWithNonce(roomKey, nonce[:], payload)
				if err != nil {
					continue
				}
				hdr.Flags &^= protocol.FlagEncrypted
				outFrame = protocol.EncodeBinaryFrame(hdr, plain)
				outPayload = plain
			} else if hdr.MsgType == protocol.MsgTransform {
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
				cb.OnBinaryFrame(hdr, outFrame, outPayload)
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
	roomKey := append([]byte(nil), c.roomKey...)
	sessionKey := append([]byte(nil), c.sessionKey...)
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
				p.AvatarEncrypted = ev.Encrypted
				p.AvatarIV = ev.IV
				c.players[ev.PlayerID] = p
			}
			c.mu.Unlock()
			if cb.OnAvatarUpdate != nil {
				cb.OnAvatarUpdate(ev)
			}
		}
	case protocol.TypeRoomSwitched:
		var ev protocol.RoomSwitchedData
		if json.Unmarshal(env.Data, &ev) == nil {
			var nextKey []byte
			if ev.RoomKeyEnc != "" && len(sessionKey) == vrmcrypto.KeySize {
				if unwrapped, err := vrmcrypto.OpenBox(sessionKey, ev.RoomKeyEnc); err == nil {
					nextKey = unwrapped
				}
			}
			c.mu.Lock()
			c.room = ev.Room
			if ev.SeatIndex > 0 {
				c.seatIndex = ev.SeatIndex
				c.spawnTransform = ev.SpawnTransform
			}
			if len(nextKey) == vrmcrypto.KeySize {
				c.roomKey = nextKey
			}
			c.players = make(map[uint32]protocol.PlayerState, len(ev.Players))
			for _, p := range ev.Players {
				c.players[p.PlayerID] = p
			}
			c.mu.Unlock()
			if cb.OnRoomSwitched != nil {
				cb.OnRoomSwitched(ev)
			}
		}
	case protocol.TypeSeatUpdated:
		var ev protocol.SeatUpdatedData
		if json.Unmarshal(env.Data, &ev) == nil {
			c.mu.Lock()
			if ev.PlayerID == c.playerID {
				c.seatIndex = ev.SeatIndex
				c.spawnTransform = ev.Transform
			} else if p, ok := c.players[ev.PlayerID]; ok {
				p.SeatIndex = ev.SeatIndex
				p.Transform = ev.Transform
				c.players[ev.PlayerID] = p
			}
			c.mu.Unlock()
			if cb.OnSeatUpdated != nil {
				cb.OnSeatUpdated(ev)
			}
		}
	case protocol.TypeRoomLayoutUpdated:
		var ev protocol.RoomLayoutUpdatedData
		if json.Unmarshal(env.Data, &ev) == nil {
			c.mu.Lock()
			c.room.LayoutType = ev.LayoutType
			for _, s := range ev.Seats {
				if s.PlayerID == c.playerID {
					c.seatIndex = s.SeatIndex
					c.spawnTransform = s.Transform
				} else if p, ok := c.players[s.PlayerID]; ok {
					p.SeatIndex = s.SeatIndex
					p.Transform = s.Transform
					c.players[s.PlayerID] = p
				}
			}
			c.mu.Unlock()
			if cb.OnRoomLayoutUpdated != nil {
				cb.OnRoomLayoutUpdated(ev)
			}
		}
	case protocol.TypePlayerRoleUpdated:
		var ev protocol.PlayerRoleUpdatedData
		if json.Unmarshal(env.Data, &ev) == nil {
			c.mu.Lock()
			if ev.PlayerID == c.playerID || (ev.UUID != "" && ev.UUID == c.playerUUID) {
				c.isAdmin = ev.IsAdmin
			}
			if p, ok := c.players[ev.PlayerID]; ok {
				p.IsAdmin = ev.IsAdmin
				c.players[ev.PlayerID] = p
			}
			c.mu.Unlock()
			if cb.OnPlayerRoleUpdated != nil {
				cb.OnPlayerRoleUpdated(ev)
			}
		}
	case protocol.TypeChat:
		var msg protocol.ChatBroadcastData
		if json.Unmarshal(env.Data, &msg) == nil {
			if msg.Encrypted && len(roomKey) == vrmcrypto.KeySize {
				ct, err1 := base64.StdEncoding.DecodeString(msg.Text)
				iv, err2 := base64.StdEncoding.DecodeString(msg.IV)
				if err1 == nil && err2 == nil {
					if pt, err := vrmcrypto.DecryptWithNonce(roomKey, iv, ct); err == nil {
						msg.Text = string(pt)
						msg.Encrypted = false
						msg.IV = ""
					}
				}
			}
			if cb.OnChat != nil {
				cb.OnChat(msg)
			}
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
