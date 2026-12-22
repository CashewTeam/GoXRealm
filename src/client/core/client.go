package core

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/netutil"
	"vrmlanserver/src/shared/protocol"
)

// AssetDownloadTimeout bounds a complete avatar or world transfer on a shared uplink.
const AssetDownloadTimeout = 600 * time.Second

const (
	defaultRealtimeSendInterval = 40 * time.Millisecond
	defaultHeartbeatTimeout     = 15 * time.Second
	defaultPingInterval         = 5 * time.Second
	clientTextQueueSize         = 256
	clientBinaryQueueSize       = 32
	maxVoiceQueueFrames         = 192
)

type queuedVoiceFrame struct {
	playerID uint32
	seqNum   uint32
	flags    uint16
	payload  []byte
}

// ErrHeartbeatTimeout indicates no WebSocket frame/pong was received from the server within HeartbeatTimeout.
var ErrHeartbeatTimeout = errors.New("server heartbeat timeout")

// ConnectOptions configures how Client connects to a VRMLanServer.
type ConnectOptions struct {
	ServerAddr  string              // e.g. "127.0.0.1:8080", "http://192.168.1.5:8080", or "wss://..."
	UUID        string              // Persistent player UUID (auto-generated if empty)
	Name        string              // Display name
	ClientType  protocol.ClientType // Desktop / Headless / XR
	RoomID      uint32              // Defaults to 0 (Public Lobby)
	AvatarHash  string              // Optional initial VRM SHA-256
	Password    string              // Optional room password for auth + session key binding
	SocialOnly  bool                // Connect in social-only mode without joining a room seat
	FriendUUIDs []string            // Optional local friend UUID list for mutual-friend private room visibility
	InviteCode  string              // Optional 6-char invite code when joining a private room directly
}

// Callbacks receives asynchronous events from Client. All handlers are optional.
type Callbacks struct {
	OnConnected           func(welcome protocol.WelcomeData)
	OnDisconnected        func(err error)
	OnPlayerJoin          func(p protocol.PlayerState)
	OnPlayerLeave         func(ev protocol.PlayerLeaveData)
	OnAvatarUpload        func(fileName string, sent, total, bytesPerSecond int64)
	OnAvatarUpdate        func(ev protocol.AvatarUpdatedData)
	OnRoomSwitched        func(ev protocol.RoomSwitchedData)
	OnRoomLeft            func(ev protocol.RoomLeftData)
	OnRoomList            func(ev protocol.RoomsResponse)
	OnAnnouncementChanged func()
	OnRoomsUpdated        func(ev protocol.RoomsUpdatedData)
	OnWorldList           func(ev protocol.WorldsResponse)
	OnWorldsUpdated       func(ev protocol.WorldsUpdatedData)
	OnSeatUpdated         func(ev protocol.SeatUpdatedData)
	OnRoomLayoutUpdated   func(ev protocol.RoomLayoutUpdatedData)
	OnRoomWorldUpdated    func(ev protocol.RoomWorldUpdatedData)
	OnXRWorldSync         func(ev protocol.XRWorldSyncData)
	OnPlayerRoleUpdated   func(ev protocol.PlayerRoleUpdatedData)
	OnChat                func(msg protocol.ChatBroadcastData)
	OnDirectMessage       func(msg protocol.DMMessageData)
	OnDirectMessageAck    func(ack protocol.DMAckData)
	OnPresenceResult      func(ev protocol.PresenceResultData)
	OnPresenceUpdate      func(ev protocol.PresenceUpdateData)
	OnPlayerPhoto         func(photo protocol.PlayerPhotoBroadcastData)
	OnPlayerStatus        func(ev protocol.PlayerStatusBroadcastData)
	OnBrowserState        func(ev protocol.BrowserStateData)
	OnBinaryFrame         func(hdr protocol.BinaryHeader, rawFrame []byte, payload []byte)
	OnPong                func(rttMs int64)
	OnServerError         func(ev protocol.ErrorData)
}

type remotePlayerState struct {
	playerID     uint32
	transformSeq uint32
	poseSeq      uint32
	timestampMs  int64
	hasTransform bool
	hasPose      bool
	transform    protocol.Transform
	pose         protocol.HumanoidPoseFrame
	version      uint64
}

type clientSession struct {
	voiceEncoder  opusSender
	voiceDecoders opusReceivers
	poseDecoders  map[uint32]protocol.PoseDecoder
	poseEncoder   protocol.PoseEncoder
	movement      transformPacer
	conn          *websocket.Conn
	textCh        chan []byte
	binFIFOCh     chan []byte
	latestMu      sync.Mutex
	latestTF      []byte
	latestVMC     []byte
	rtNotify      chan struct{}
	done          chan struct{}
	closeOnce     sync.Once
	errMu         sync.Mutex
	closeErr      error
}

func newClientSession(conn *websocket.Conn) *clientSession {
	return &clientSession{
		conn:         conn,
		poseDecoders: make(map[uint32]protocol.PoseDecoder),
		textCh:       make(chan []byte, clientTextQueueSize),
		binFIFOCh:    make(chan []byte, clientBinaryQueueSize),
		rtNotify:     make(chan struct{}, 1),
		done:         make(chan struct{}),
	}
}

func (s *clientSession) closeWith(reason string, err error) {
	s.closeOnce.Do(func() {
		if err != nil {
			s.errMu.Lock()
			s.closeErr = err
			s.errMu.Unlock()
		}
		close(s.done)
		if err != nil {
			_ = s.conn.CloseNow()
		} else {
			_ = s.conn.Close(websocket.StatusNormalClosure, reason)
		}
	})
}

func (s *clientSession) getCloseErr() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.closeErr
}

func (s *clientSession) enqueueText(data []byte) error {
	cp := append([]byte(nil), data...)
	select {
	case <-s.done:
		return errors.New("not connected")
	case s.textCh <- cp:
		return nil
	default:
		return errors.New("text send queue full")
	}
}

func (s *clientSession) enqueueBinaryFIFO(data []byte) error {
	cp := append([]byte(nil), data...)
	select {
	case <-s.done:
		return errors.New("not connected")
	case s.binFIFOCh <- cp:
		return nil
	default:
		// Drop oldest realtime voice/custom frame rather than blocking XR render thread.
		return nil
	}
}

// Reset on membership or avatar changes. The next sample is independent
// even if a room switch raced a queued pose or a stationary heartbeat.
func (s *clientSession) resetMotion(discardQueued bool) {
	s.latestMu.Lock()
	defer s.latestMu.Unlock()
	s.poseEncoder = protocol.PoseEncoder{}
	s.movement = transformPacer{}
	if discardQueued {
		s.latestTF = nil
		s.latestVMC = nil
	}
}

func (s *clientSession) enqueueLatestTransform(frame []byte) error {
	cp := append([]byte(nil), frame...)
	select {
	case <-s.done:
		return errors.New("not connected")
	default:
	}
	s.latestMu.Lock()
	s.latestTF = cp
	s.latestMu.Unlock()
	select {
	case s.rtNotify <- struct{}{}:
	default:
	}
	return nil
}

func (s *clientSession) enqueueLatestVMC(frame []byte) error {
	cp := append([]byte(nil), frame...)
	select {
	case <-s.done:
		return errors.New("not connected")
	default:
	}
	s.latestMu.Lock()
	s.latestVMC = cp
	s.latestMu.Unlock()
	select {
	case s.rtNotify <- struct{}{}:
	default:
	}
	return nil
}

// Client is the shared pure-Go networking client used by Desktop (MyGo), Headless, and Android/PICO apps.
// It transparently handles X25519 key exchange and AES-256-GCM encryption for VRM, voice, and chat.
type Client struct {
	mu                   sync.RWMutex
	conn                 *websocket.Conn
	sess                 *clientSession
	cancel               context.CancelFunc
	connected            bool
	serverBase           string // normalized "http(s)://host:port"
	playerID             uint32
	playerUUID           string
	isAdmin              bool
	announcement         *protocol.Announcement
	adminPasswordEnabled bool
	worldAdminUnlocked   bool
	room                 protocol.RoomInfo
	seatIndex            int
	spawnTransform       protocol.Transform
	players              map[uint32]protocol.PlayerState
	browserState         *protocol.BrowserStateData
	sessionKey           []byte
	sessionToken         string
	roomKey              []byte
	avatarUpload         uploadSlot
	worldUpload          uploadSlot
	callbacks            Callbacks
	avatarCache          *AvatarCache
	httpClient           *http.Client
	rttMs                atomic.Int64
	lastRxUnixMs         atomic.Int64
	rtIntervalNs         atomic.Int64
	hbTimeoutNs          atomic.Int64
	seqText              atomic.Uint32
	seqTrans             atomic.Uint32
	seqVMC               atomic.Uint32
	seqVoice             atomic.Uint32

	remoteMu      sync.RWMutex
	remoteStates  map[uint32]*remotePlayerState
	remoteVersion atomic.Uint64

	voiceMu    sync.Mutex
	voiceQueue []queuedVoiceFrame

	inRoom     atomic.Bool
	waitMu     sync.Mutex
	seqWaiters map[uint32]chan protocol.Envelope
}

func newBaseClient(cb Callbacks, cache *AvatarCache) *Client {
	c := &Client{
		players:      make(map[uint32]protocol.PlayerState),
		remoteStates: make(map[uint32]*remotePlayerState),
		callbacks:    cb,
		avatarCache:  cache,
		httpClient:   NewServerHTTPClient(10 * time.Second),
		seqWaiters:   make(map[uint32]chan protocol.Envelope),
	}
	c.rtIntervalNs.Store(int64(defaultRealtimeSendInterval))
	c.hbTimeoutNs.Store(int64(defaultHeartbeatTimeout))
	return c
}

func NewClient(cb Callbacks) *Client {
	cache, _ := NewAvatarCache("")
	return newBaseClient(cb, cache)
}

// NewClientWithCache creates a Client sharing an existing AvatarCache instance.
func NewClientWithCache(cb Callbacks, cache *AvatarCache) *Client {
	return newBaseClient(cb, cache)
}

// NewClientLazyCache creates a Client without touching "./cache" on disk.
// Mobile/Android callers should call SetAvatarCacheDir before Connect/avatar operations.
func NewClientLazyCache(cb Callbacks) *Client {
	return newBaseClient(cb, nil)
}

// NewClientWithCacheDir creates a Client initialized with an explicit avatar cache directory.
func NewClientWithCacheDir(cb Callbacks, dir string) (*Client, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("avatar cache dir is empty")
	}
	cache, err := NewAvatarCache(dir)
	if err != nil {
		return nil, err
	}
	return newBaseClient(cb, cache), nil
}

// SetRealtimeSendInterval configures the conflation send interval for Transform and VMC frames.
// Default is 40ms (25 Hz). Values <= 0 disable throttling and flush updates immediately.
func (c *Client) SetRealtimeSendInterval(d time.Duration) {
	if d < 0 {
		d = 0
	}
	c.rtIntervalNs.Store(int64(d))
}

func (c *Client) RealtimeSendInterval() time.Duration {
	return time.Duration(c.rtIntervalNs.Load())
}

// SetHeartbeatTimeout configures client-side read-activity timeout for detecting silent disconnects.
// Default is 15s. Values <= 0 disable client-side timeout detection.
func (c *Client) SetHeartbeatTimeout(d time.Duration) {
	if d < 0 {
		d = 0
	}
	c.hbTimeoutNs.Store(int64(d))
}

func (c *Client) HeartbeatTimeout() time.Duration {
	return time.Duration(c.hbTimeoutNs.Load())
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
	if err := moderation.Validate(moderation.Nickname, opts.Name); err != nil {
		return protocol.WelcomeData{}, err
	}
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
	wsHTTPClient := &http.Client{
		Transport: withServerRoutes(&http.Transport{
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 15 * time.Second,
				Control:   netutil.LowLatencyControl,
			}).DialContext,
		}),
	}
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPClient:      wsHTTPClient,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return protocol.WelcomeData{}, fmt.Errorf("dial %s: %w", wsURL, err)
	}
	conn.SetReadLimit(4 << 20)

	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = "Player"
	}
	clientUUID := protocol.NormalizeUUID(opts.UUID)
	if clientUUID == "" {
		clientUUID = protocol.NewUUIDv4()
	}
	mode := protocol.SessionModeRoom
	if opts.SocialOnly {
		mode = protocol.SessionModeSocial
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
		Mode:            mode,
		FriendUUIDs:     opts.FriendUUIDs,
		InviteCode:      strings.TrimSpace(opts.InviteCode),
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
		if srvErr.Message == moderation.ErrNickname.Error() {
			return protocol.WelcomeData{}, moderation.ErrNickname
		}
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
	if welcome.ServerPubKey != "" {
		sessionKey, err = vrmcrypto.DeriveSessionKey(clientPriv, welcome.ServerPubKey, opts.Password)
		if err != nil {
			_ = conn.Close(websocket.StatusInternalError, "derive session key")
			return protocol.WelcomeData{}, fmt.Errorf("derive session key: %w", err)
		}
		if welcome.RoomKeyEnc != "" {
			roomKey, err = vrmcrypto.OpenBox(sessionKey, welcome.RoomKeyEnc)
			if err != nil {
				_ = conn.Close(websocket.StatusPolicyViolation, "decrypt room key")
				return protocol.WelcomeData{}, fmt.Errorf("decrypt room key failed (wrong password?): %w", err)
			}
		}
	}

	inRoom := welcome.InRoom
	if !inRoom && !opts.SocialOnly {
		// Backward compatibility with servers omitting inRoom
		inRoom = true
	}

	runCtx, cancel := context.WithCancel(context.Background())
	sess := newClientSession(conn)
	sess.voiceDecoders = make(opusReceivers)

	c.mu.Lock()
	c.conn = conn
	c.sess = sess
	c.cancel = cancel
	c.connected = true
	c.serverBase = httpBase
	c.playerID = welcome.PlayerID
	c.playerUUID = welcome.UUID
	if c.playerUUID == "" {
		c.playerUUID = clientUUID
	}
	c.isAdmin = welcome.IsAdmin
	c.announcement = welcome.Announcement
	c.adminPasswordEnabled = welcome.AdminPasswordEnabled
	c.worldAdminUnlocked = false
	c.room = welcome.Room
	c.seatIndex = welcome.SeatIndex
	c.spawnTransform = welcome.SpawnTransform
	c.sessionKey = sessionKey
	c.sessionToken = strings.TrimSpace(welcome.SessionToken)
	c.roomKey = roomKey
	c.players = make(map[uint32]protocol.PlayerState, len(welcome.Players))
	for _, p := range welcome.Players {
		c.players[p.PlayerID] = p
	}
	if welcome.Browser != nil {
		cp := *welcome.Browser
		c.browserState = &cp
	} else {
		c.browserState = nil
	}
	cb := c.callbacks
	c.mu.Unlock()
	c.inRoom.Store(inRoom)

	c.lastRxUnixMs.Store(time.Now().UnixMilli())
	c.resetRemoteStates(welcome.PlayerID, welcome.Players)

	if cb.OnConnected != nil {
		cb.OnConnected(welcome)
	}

	go c.writeLoop(runCtx, sess)
	go c.readLoop(runCtx, conn, sess)
	go c.pingLoop(runCtx, sess)

	return welcome, nil
}

// Disconnect closes the active session cleanly.
func (c *Client) Disconnect() {
	c.mu.Lock()
	conn := c.conn
	sess := c.sess
	cancel := c.cancel
	c.conn = nil
	c.sess = nil
	c.cancel = nil
	c.connected = false
	c.isAdmin = false
	c.announcement = nil
	c.adminPasswordEnabled = false
	c.worldAdminUnlocked = false
	c.sessionKey = nil
	c.sessionToken = ""
	c.roomKey = nil
	c.players = make(map[uint32]protocol.PlayerState)
	c.browserState = nil
	c.mu.Unlock()
	c.inRoom.Store(false)

	c.clearSeqWaiters()
	c.clearRemoteStates()

	if cancel != nil {
		cancel()
	}
	if sess != nil {
		sess.closeWith("client_disconnect", nil)
	} else if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "client_disconnect")
	}
}

func (c *Client) IsConnected() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.connected
}

func (c *Client) InRoom() bool {
	return c.IsConnected() && c.inRoom.Load()
}

func (c *Client) HasSessionKey() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.sessionKey) == vrmcrypto.KeySize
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

func (c *Client) Announcement() *protocol.Announcement {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.connected || c.announcement == nil || !c.announcement.Enabled {
		return nil
	}
	notice := *c.announcement
	return &notice
}

func (c *Client) AdminPasswordEnabled() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.adminPasswordEnabled
}

func (c *Client) WorldAdminUnlocked() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.worldAdminUnlocked
}

// CanManageWorlds reports whether this client session can currently perform remote world management.
// When the server configures an admin password, password verification on this session is required;
// otherwise it falls back to UUID-based admin status.
func (c *Client) CanManageWorlds() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.connected {
		return false
	}
	if c.adminPasswordEnabled {
		return c.worldAdminUnlocked
	}
	return c.isAdmin
}

func (c *Client) SessionToken() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.sessionToken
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

// BrowserState returns a copy of the latest cached room shared-browser state, or nil if inactive/unset.
func (c *Client) BrowserState() *protocol.BrowserStateData {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.browserState == nil {
		return nil
	}
	cp := *c.browserState
	return &cp
}

// ProbeServerHealth queries GET /api/v1/health on serverAddr and returns server metadata plus HTTP RTT in ms.
func ProbeServerHealth(ctx context.Context, serverAddr string) (protocol.HealthResponse, int64, error) {
	httpBase, _, err := NormalizeServerURLs(serverAddr)
	if err != nil {
		return protocol.HealthResponse{}, 0, err
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		reqCtx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, httpBase+"/api/v1/health", nil)
	if err != nil {
		return protocol.HealthResponse{}, 0, err
	}
	hc := NewServerHTTPClient(5 * time.Second)
	start := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		return protocol.HealthResponse{}, 0, err
	}
	defer resp.Body.Close()
	rttMs := time.Since(start).Milliseconds()
	if rttMs < 0 {
		rttMs = 0
	}
	if resp.StatusCode != http.StatusOK {
		return protocol.HealthResponse{}, rttMs, fmt.Errorf("GET /api/v1/health returned %d", resp.StatusCode)
	}
	var out protocol.HealthResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return protocol.HealthResponse{}, rttMs, err
	}
	return out, rttMs, nil
}

// FetchRooms returns the viewer-filtered room list over WS when connected (including visible private rooms),
// falling back to unauthenticated GET /api/v1/rooms if WS room_list fails.
func (c *Client) FetchRooms(ctx context.Context) ([]protocol.RoomInfo, error) {
	if c.IsConnected() {
		if rooms, err := c.RequestRoomList(ctx); err == nil {
			return rooms, nil
		}
	}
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
	return c.CreateRoomWithOptions(name, maxPlayers, layoutType, nil)
}

// CreateRoomWithOptions creates a room with optional explicit layout, worldType, and roundRadius overrides.
func (c *Client) CreateRoomWithOptions(
	name string,
	maxPlayers int,
	layoutType *protocol.RoomLayoutType,
	worldType *protocol.RoomWorldType,
	roundRadius ...*float32,
) error {
	if err := moderation.Validate(moderation.Room, name); err != nil {
		return err
	}
	var rr *float32
	if len(roundRadius) > 0 && roundRadius[0] != nil && *roundRadius[0] > 0 {
		v := protocol.NormalizeRoundRadius(*roundRadius[0])
		rr = &v
	}
	raw, err := protocol.MarshalEnvelope(protocol.TypeRoomCreate, c.seqText.Add(1), protocol.RoomCreateRequest{
		Name:        name,
		MaxPlayers:  maxPlayers,
		LayoutType:  layoutType,
		RoundRadius: rr,
		WorldType:   worldType,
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

func (c *Client) clearSeqWaiters() {
	c.waitMu.Lock()
	waiters := c.seqWaiters
	c.seqWaiters = make(map[uint32]chan protocol.Envelope)
	c.waitMu.Unlock()
	for _, ch := range waiters {
		close(ch)
	}
}

func (c *Client) sendRequestAndWait(ctx context.Context, msgType string, payload any) (protocol.Envelope, error) {
	c.mu.RLock()
	sess := c.sess
	connected := c.connected
	c.mu.RUnlock()
	if !connected || sess == nil {
		return protocol.Envelope{}, errors.New("not connected")
	}

	if cause := context.Cause(ctx); cause != nil {
		return protocol.Envelope{}, cause
	}
	seq := c.seqText.Add(1)
	raw, err := protocol.MarshalEnvelope(msgType, seq, payload)
	if err != nil {
		return protocol.Envelope{}, err
	}

	ch := make(chan protocol.Envelope, 1)
	c.waitMu.Lock()
	if c.seqWaiters == nil {
		c.seqWaiters = make(map[uint32]chan protocol.Envelope)
	}
	c.seqWaiters[seq] = ch
	c.waitMu.Unlock()

	defer func() {
		c.waitMu.Lock()
		delete(c.seqWaiters, seq)
		c.waitMu.Unlock()
	}()

	if err := sess.enqueueText(raw); err != nil {
		return protocol.Envelope{}, err
	}

	select {
	case env, ok := <-ch:
		if !ok {
			return protocol.Envelope{}, errors.New("disconnected while awaiting response")
		}
		if env.Type == protocol.TypeError {
			var srvErr protocol.ErrorData
			_ = json.Unmarshal(env.Data, &srvErr)
			if srvErr.Message != "" {
				return protocol.Envelope{}, fmt.Errorf("%s: %s", srvErr.Code, srvErr.Message)
			}
			return protocol.Envelope{}, errors.New("server returned error")
		}
		return env, nil
	case <-sess.done:
		return protocol.Envelope{}, errors.New("disconnected")
	case <-ctx.Done():
		return protocol.Envelope{}, ctx.Err()
	}
}

// JoinRoom enters roomID on the currently connected server (upgrading from social mode if needed).
func (c *Client) JoinRoom(ctx context.Context, roomID uint32) (protocol.RoomSwitchedData, error) {
	env, err := c.sendRequestAndWait(ctx, protocol.TypeRoomJoin, protocol.RoomJoinRequest{
		RoomID: roomID,
	})
	if err != nil {
		return protocol.RoomSwitchedData{}, err
	}
	var switched protocol.RoomSwitchedData
	if err := json.Unmarshal(env.Data, &switched); err != nil {
		return protocol.RoomSwitchedData{}, err
	}
	return switched, nil
}

// LeaveRoom exits the current 3D room back into social online mode without disconnecting.
func (c *Client) LeaveRoom(ctx context.Context) error {
	if !c.InRoom() {
		return nil
	}
	_, err := c.sendRequestAndWait(ctx, protocol.TypeRoomLeave, struct{}{})
	return err
}

// SendDirectMessage encrypts text with sessionKey (when available) and sends a DM to targetUUID.
func (c *Client) SendDirectMessage(targetUUID, text, clientMsgID string) error {
	norm := protocol.NormalizeUUID(targetUUID)
	if norm == "" {
		return errors.New("invalid targetUuid")
	}
	req := protocol.DMSendRequest{
		ClientMsgID: clientMsgID,
		TargetUUID:  norm,
		Text:        text,
	}

	c.mu.RLock()
	sessionKey := append([]byte(nil), c.sessionKey...)
	c.mu.RUnlock()

	if len(sessionKey) == vrmcrypto.KeySize {
		nonce, err := vrmcrypto.GenerateNonce()
		if err != nil {
			return err
		}
		ct, err := vrmcrypto.EncryptWithNonce(sessionKey, nonce, []byte(text))
		if err != nil {
			return err
		}
		req.Text = base64.StdEncoding.EncodeToString(ct)
		req.Encrypted = true
		req.IV = base64.StdEncoding.EncodeToString(nonce)
	}

	raw, err := protocol.MarshalEnvelope(protocol.TypeDMSend, c.seqText.Add(1), req)
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// QueryPresence queries online/room status for the requested UUIDs on this server.
func (c *Client) QueryPresence(ctx context.Context, uuids []string) ([]protocol.UserPresence, error) {
	env, err := c.sendRequestAndWait(ctx, protocol.TypePresenceQuery, protocol.PresenceQueryRequest{
		UUIDs: uuids,
	})
	if err != nil {
		return nil, err
	}
	var res protocol.PresenceResultData
	if err := json.Unmarshal(env.Data, &res); err != nil {
		return nil, err
	}
	return res.Users, nil
}

// SubscribePresence registers target UUIDs on this server for live presence_update pushes.
func (c *Client) SubscribePresence(uuids []string) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypePresenceSubscribe, c.seqText.Add(1), protocol.PresenceSubscribeRequest{
		UUIDs: uuids,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// RequestRoomList requests a fresh room list over WS (or HTTP fallback via FetchRooms).
func (c *Client) RequestRoomList(ctx context.Context) ([]protocol.RoomInfo, error) {
	env, err := c.sendRequestAndWait(ctx, protocol.TypeRoomList, struct{}{})
	if err != nil {
		return nil, err
	}
	var res protocol.RoomsResponse
	if err := json.Unmarshal(env.Data, &res); err != nil {
		return nil, err
	}
	return res.Rooms, nil
}

// UpdateRoom edits a non-USD room (roomId >= 0) on the connected server via authenticated admin WS signaling.
// Rejects WorldTypeUSD targets or switching any room to WorldTypeUSD.
func (c *Client) UpdateRoom(ctx context.Context, req protocol.RoomUpdateRequest) (protocol.RoomInfo, error) {
	if err := moderation.Validate(moderation.Room, req.Name); err != nil {
		return protocol.RoomInfo{}, err
	}
	if req.WorldType != nil && protocol.NormalizeRoomWorldType(*req.WorldType) == protocol.WorldTypeUSD {
		return protocol.RoomInfo{}, errors.New("WORLD_TYPE_LOCKED: USD worlds are locked and can only be managed on standalone server")
	}
	env, err := c.sendRequestAndWait(ctx, protocol.TypeRoomUpdate, req)
	if err != nil {
		return protocol.RoomInfo{}, err
	}
	var res protocol.RoomUpdatedData
	if err := json.Unmarshal(env.Data, &res); err != nil {
		return protocol.RoomInfo{}, err
	}
	return res.Room, nil
}

// DeleteRoom deletes a custom non-USD room (roomId >= 1) on the connected server via authenticated admin WS signaling.
func (c *Client) DeleteRoom(ctx context.Context, roomID uint32) error {
	if roomID == protocol.LobbyRoomID {
		return errors.New("cannot delete Public Lobby #0")
	}
	_, err := c.sendRequestAndWait(ctx, protocol.TypeRoomDelete, protocol.RoomDeleteRequest{
		RoomID: roomID,
	})
	return err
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
	return c.UpdateRoomLayoutWithRadius(layoutType, nil)
}

// UpdateRoomLayoutWithRadius switches the current room's seating layout and optional round seating radius.
func (c *Client) UpdateRoomLayoutWithRadius(layoutType protocol.RoomLayoutType, roundRadius *float32) error {
	var rr *float32
	if roundRadius != nil && *roundRadius > 0 {
		v := protocol.NormalizeRoundRadius(*roundRadius)
		rr = &v
	}
	raw, err := protocol.MarshalEnvelope(protocol.TypeRoomLayoutUpdate, c.seqText.Add(1), protocol.RoomLayoutUpdateRequest{
		LayoutType:  protocol.NormalizeRoomLayout(layoutType),
		RoundRadius: rr,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// UpdateRoomWorld requests changing room worldType, XR takeover/release, or resetting room world origin.
func (c *Client) UpdateRoomWorld(action string, worldType protocol.RoomWorldType, assetHash string) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdate, c.seqText.Add(1), protocol.RoomWorldUpdateRequest{
		Action:         action,
		WorldType:      protocol.NormalizeRoomWorldType(worldType),
		WorldAssetHash: assetHash,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// SendXRWorldSync uploads an XR scanned-plane snapshot or delta batch to the room.
func (c *Client) SendXRWorldSync(sync protocol.XRWorldSyncData) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, c.seqText.Add(1), sync)
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// SetWorldSubscribed toggles XR world sync subscription for this client session.
func (c *Client) SetWorldSubscribed(subscribed bool) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypeWorldSubscribe, c.seqText.Add(1), protocol.WorldSubscribeRequest{
		Subscribed: subscribed,
	})
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// SendBrowserControl sends a room shared-browser control action to the server.
func (c *Client) SendBrowserControl(req protocol.BrowserControlRequest) error {
	if req.RoomID != nil && (!c.InRoom() || *req.RoomID != c.Room().RoomID) {
		return errors.New("browser room changed")
	}
	raw, err := protocol.MarshalEnvelope(protocol.TypeBrowserControl, c.seqText.Add(1), req)
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// UpdatePlayerRole grants or revokes administrator permissions for a room member (requires admin).
func (c *Client) UpdatePlayerRole(playerID uint32, uuid string, isAdmin bool) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypePlayerRoleUpdate, c.seqText.Add(1), protocol.PlayerRoleUpdateRequest{
		PlayerID: playerID,
		UUID:     protocol.NormalizeUUID(uuid),
		IsAdmin:  isAdmin,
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

	ctx, finish, err := c.beginUpload(ctx, &c.avatarUpload)
	if err != nil {
		return "", false, err
	}
	defer finish()
	progress := func(sent, total, speed int64) {
		if cb := c.callbacks.OnAvatarUpload; cb != nil {
			cb(fileName, sent, total, speed)
		}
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
		hash, uploaded, err = cache.ensureUploadedHash(ctx, httpBase, ComputeSHA256(ct), ct, progress)
		if err != nil {
			return "", false, err
		}
		if cause := context.Cause(ctx); cause != nil {
			return "", false, cause
		}
		if err := c.sendAvatarUpdate(hash, fileName, int64(len(ct)), true, sealedMeta); err != nil {
			return "", uploaded, err
		}
		return hash, uploaded, nil
	}

	hash, uploaded, err = cache.ensureUploadedHash(ctx, httpBase, plainHash, data, progress)
	if err != nil {
		return "", false, err
	}
	if cause := context.Cause(ctx); cause != nil {
		return "", false, cause
	}
	if err := c.sendAvatarUpdate(hash, fileName, int64(len(data)), false, ""); err != nil {
		return "", uploaded, err
	}
	return hash, uploaded, nil
}

// UploadAndAnnounceAvatarFromFile reads a local file on disk, encrypts/uploads it (HEAD->PUT),
// and broadcasts avatar_update without requiring callers to duplicate large byte slices across FFI/JNI.
func (c *Client) UploadAndAnnounceAvatarFromFile(ctx context.Context, filePath string, fileName string) (hash string, uploaded bool, err error) {
	cleanPath := strings.TrimSpace(filePath)
	if cleanPath == "" {
		return "", false, errors.New("avatar file path is empty")
	}
	data, err := os.ReadFile(cleanPath)
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(fileName) == "" {
		fileName = filepath.Base(cleanPath)
	}
	return c.UploadAndAnnounceAvatar(ctx, data, fileName)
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

// EnsurePlainAvatarFile ensures the decrypted plaintext blob for hash exists in local cache
// and returns its filesystem path, avoiding large byte-array copies across JNI/FFI.
func (c *Client) EnsurePlainAvatarFile(ctx context.Context, hash string, encrypted bool, ivB64 string) (localPlainPath string, cacheHit bool, err error) {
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
			return "", false, errors.New("avatar cache not initialized")
		}
		if len(roomKey) != vrmcrypto.KeySize {
			return "", false, errors.New("room key unavailable to decrypt avatar")
		}
		plainSum, plainHash, _, err := vrmcrypto.UnsealConvergentAvatarPlainHash(roomKey, ivB64)
		if err != nil {
			return "", false, fmt.Errorf("unseal avatar key failed: %w", err)
		}
		// Instant local plaintext cache hit (no HTTP download needed!)
		if cache.HasLocal(plainHash) {
			return cache.Path(plainHash), true, nil
		}
		if httpBase == "" {
			return "", false, errors.New("not connected")
		}
		ct, err := cache.FetchBytes(ctx, httpBase, hash)
		if err != nil {
			return "", false, err
		}
		plain, err := vrmcrypto.DecryptAvatarConvergent(plainSum, ct)
		if err != nil {
			return "", false, fmt.Errorf("decrypt convergent avatar failed: %w", err)
		}
		_, savedPath, err := cache.SaveLocal(plain)
		if err != nil {
			return "", false, err
		}
		return savedPath, false, nil
	}

	path, cacheHit, err := c.GetAvatarFilePath(ctx, hash)
	if err != nil {
		return "", false, err
	}
	if !encrypted {
		return path, cacheHit, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return "", cacheHit, err
	}
	c.mu.RLock()
	cache := c.avatarCache
	roomKey := append([]byte(nil), c.roomKey...)
	c.mu.RUnlock()
	if cache == nil {
		return "", cacheHit, errors.New("avatar cache not initialized")
	}
	if len(roomKey) != vrmcrypto.KeySize {
		return "", cacheHit, errors.New("room key unavailable to decrypt avatar")
	}
	nonce, err := base64.StdEncoding.DecodeString(ivB64)
	if err != nil {
		return "", cacheHit, fmt.Errorf("invalid avatar iv: %w", err)
	}
	plain, err := vrmcrypto.DecryptWithNonce(roomKey, nonce, raw)
	if err != nil {
		return "", cacheHit, fmt.Errorf("decrypt avatar failed: %w", err)
	}
	_, savedPath, err := cache.SaveLocal(plain)
	if err != nil {
		return "", cacheHit, err
	}
	return savedPath, cacheHit, nil
}

// GetAvatarBytes downloads/reads the cached VRM by hash and automatically decrypts it
// if encrypted==true. For convergent v2 avatars, it unseals plainHash first and hits the
// local plaintext cache directly with zero HTTP download whenever possible.
func (c *Client) GetAvatarBytes(ctx context.Context, hash string, encrypted bool, ivB64 string) ([]byte, bool, error) {
	path, cacheHit, err := c.EnsurePlainAvatarFile(ctx, hash, encrypted, ivB64)
	if err != nil {
		return nil, cacheHit, err
	}
	plain, err := os.ReadFile(path)
	if err != nil {
		return nil, cacheHit, err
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

// SendPoseFrame converts a right-handed HumanoidPoseFrame into a Unity Left-Handed
// VMC/OSC #bundle at the network boundary and queues it for transmission.
func (c *Client) SendPoseFrame(frame protocol.HumanoidPoseFrame) error {
	osc := protocol.EncodePoseToVMCBundle(frame)
	return c.SendVMC(osc)
}

// SendPoseCompact decodes a Little-Endian JNI compact pose buffer and sends it via SendPoseFrame.
func (c *Client) SendPoseCompact(compact []byte) error {
	frame, err := protocol.DecodeCompactPoseFrame(compact)
	if err != nil {
		return err
	}
	return c.SendPoseFrame(frame)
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

// SendRawBinary queues a 12-byte-header binary packet for asynchronous transmission,
// encrypting Voice frames with AES-256-GCM when a room key is active and conflating
// Transform/VMC frames to always send the latest state without blocking callers.
func (c *Client) SendRawBinary(frame []byte) error {
	c.mu.RLock()
	sess := c.sess
	connected := c.connected
	pid := c.playerID
	roomKey := c.roomKey
	hdr, payload, err := protocol.DecodeBinaryFrame(frame)
	c.mu.RUnlock()
	if !connected || sess == nil {
		return errors.New("not connected")
	}
	out := frame
	if err == nil {
		if hdr.MsgType == protocol.MsgVMCOSC && hdr.Flags == protocol.FlagNone {
			if packed, ok := protocol.PackVMC(payload); ok {
				hdr.Flags = protocol.FlagPackedVMC
				out = protocol.EncodeBinaryFrame(hdr, packed)
			}
		}
		if hdr.MsgType == protocol.MsgVoice && hdr.Flags == protocol.FlagVoicePCM16 {
			if packet := sess.voiceEncoder.encode(payload); packet != nil {
				hdr.Flags = protocol.FlagVoiceOpus
				payload = packet
				if len(roomKey) != vrmcrypto.KeySize {
					out = protocol.EncodeBinaryFrame(hdr, packet)
				}
			}
		}
		if hdr.MsgType == protocol.MsgVoice && len(roomKey) == vrmcrypto.KeySize && (hdr.Flags&protocol.FlagEncrypted == 0) {
			hdr.PlayerID = pid
			hdr.Flags |= protocol.FlagEncrypted
			nonce := vrmcrypto.BinaryFrameNonce(hdr)
			ct, encErr := vrmcrypto.EncryptWithNonce(roomKey, nonce[:], payload)
			if encErr != nil {
				return encErr
			}
			out = protocol.EncodeBinaryFrame(hdr, ct)
		}
		switch hdr.MsgType {
		case protocol.MsgTransform:
			return sess.enqueueLatestTransform(out)
		case protocol.MsgVMCOSC:
			return sess.enqueueLatestVMC(out)
		default:
			return sess.enqueueBinaryFIFO(out)
		}
	}
	return sess.enqueueBinaryFIFO(out)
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

// SendPlayerPhoto encrypts (when room encryption is active) and broadcasts a captured JPEG photo
// to other players in the current room without server caching.
func (c *Client) SendPlayerPhoto(jpegBytes []byte, width, height int) error {
	if len(jpegBytes) == 0 {
		return errors.New("photo payload is empty")
	}
	if len(jpegBytes) > protocol.MaxPlayerPhotoBytes {
		return fmt.Errorf("photo payload %d exceeds %d byte limit", len(jpegBytes), protocol.MaxPlayerPhotoBytes)
	}

	c.mu.RLock()
	roomKey := append([]byte(nil), c.roomKey...)
	selfID := c.playerID
	c.mu.RUnlock()

	seq := c.seqText.Add(1)
	req := protocol.PlayerPhotoRequestData{
		PhotoID:  fmt.Sprintf("photo-%d-%d-%d", selfID, time.Now().UnixMilli(), seq),
		MimeType: "image/jpeg",
		Width:    width,
		Height:   height,
	}

	if len(roomKey) == vrmcrypto.KeySize {
		nonce, err := vrmcrypto.GenerateNonce()
		if err != nil {
			return err
		}
		ct, err := vrmcrypto.EncryptWithNonce(roomKey, nonce, jpegBytes)
		if err != nil {
			return err
		}
		req.ImageB64 = base64.StdEncoding.EncodeToString(ct)
		req.Encrypted = true
		req.IV = base64.StdEncoding.EncodeToString(nonce)
	} else {
		req.ImageB64 = base64.StdEncoding.EncodeToString(jpegBytes)
	}

	raw, err := protocol.MarshalEnvelope(protocol.TypePlayerPhoto, seq, req)
	if err != nil {
		return err
	}
	return c.sendText(raw)
}

// SendPlayerStatus broadcasts an ephemeral player status (such as "thinking" or "" to clear)
// to the current room without persisting it in chat history.
func (c *Client) SendPlayerStatus(status, text string, ttlMs int64) error {
	raw, err := protocol.MarshalEnvelope(protocol.TypePlayerStatus, c.seqText.Add(1), protocol.PlayerStatusRequestData{
		Status: status,
		Text:   text,
		TTLMs:  ttlMs,
	})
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
	sess := c.sess
	connected := c.connected
	c.mu.RUnlock()
	if !connected || sess == nil {
		return errors.New("not connected")
	}
	return sess.enqueueText(raw)
}

func (c *Client) writeLoop(ctx context.Context, sess *clientSession) {
	var (
		tfTimer    *time.Timer
		tfTimerCh  <-chan time.Time
		vmcTimer   *time.Timer
		vmcTimerCh <-chan time.Time

		lastVMCSent time.Time
	)
	stopTimers := func() {
		if tfTimer != nil {
			tfTimer.Stop()
			tfTimer = nil
			tfTimerCh = nil
		}
		if vmcTimer != nil {
			vmcTimer.Stop()
			vmcTimer = nil
			vmcTimerCh = nil
		}
	}
	defer stopTimers()

	writeFrame := func(typ websocket.MessageType, data []byte) bool {
		wctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := sess.conn.Write(wctx, typ, data)
		cancel()
		if err != nil {
			sess.closeWith("write_error", err)
			return false
		}
		return true
	}

	flushRealtime := func() bool {
		interval := c.RealtimeSendInterval()
		now := time.Now()

		var tfData, vmcData []byte
		sess.latestMu.Lock()
		if sess.latestTF != nil {
			rem := sess.movement.wait(sess.latestTF, now, interval)
			if rem <= 0 {
				tfData = sess.latestTF
				sess.latestTF = nil
				sess.movement.sent(tfData, now)
			} else {
				if tfTimer == nil {
					tfTimer = time.NewTimer(rem)
				} else {
					tfTimer.Reset(rem)
				}
				tfTimerCh = tfTimer.C
			}
		}
		if sess.latestVMC != nil {
			if interval <= 0 || lastVMCSent.IsZero() || now.Sub(lastVMCSent) >= interval {
				vmcData = sess.poseEncoder.Encode(sess.latestVMC, now)
				sess.latestVMC = nil
			} else if vmcTimer == nil {
				rem := interval - now.Sub(lastVMCSent)
				vmcTimer = time.NewTimer(rem)
				vmcTimerCh = vmcTimer.C
			}
		}
		sess.latestMu.Unlock()

		if tfData != nil {
			if tfTimer != nil {
				tfTimer.Stop()
				tfTimer = nil
				tfTimerCh = nil
			}
			if !writeFrame(websocket.MessageBinary, tfData) {
				return false
			}
		}
		if vmcData != nil {
			if vmcTimer != nil {
				vmcTimer.Stop()
				vmcTimer = nil
				vmcTimerCh = nil
			}
			if !writeFrame(websocket.MessageBinary, vmcData) {
				return false
			}
			lastVMCSent = time.Now()
		}
		return true
	}

	for {
		// Prioritize reliable text signaling frames over realtime binary frames.
		select {
		case <-ctx.Done():
			return
		case <-sess.done:
			return
		case data := <-sess.textCh:
			if !writeFrame(websocket.MessageText, data) {
				return
			}
			continue
		default:
		}

		select {
		case <-ctx.Done():
			return
		case <-sess.done:
			return
		case data := <-sess.binFIFOCh:
			if !writeFrame(websocket.MessageBinary, data) {
				return
			}
			continue
		default:
		}

		if !flushRealtime() {
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-sess.done:
			return
		case data := <-sess.textCh:
			if !writeFrame(websocket.MessageText, data) {
				return
			}
		case data := <-sess.binFIFOCh:
			if !writeFrame(websocket.MessageBinary, data) {
				return
			}
		case <-sess.rtNotify:
			if !flushRealtime() {
				return
			}
		case <-tfTimerCh:
			tfTimer = nil
			tfTimerCh = nil
			if !flushRealtime() {
				return
			}
		case <-vmcTimerCh:
			vmcTimer = nil
			vmcTimerCh = nil
			if !flushRealtime() {
				return
			}
		}
	}
}

func (c *Client) pingLoop(ctx context.Context, sess *clientSession) {
	hbTimeout := c.HeartbeatTimeout()
	pingInterval := defaultPingInterval
	if hbTimeout > 0 && hbTimeout/3 < pingInterval {
		pingInterval = hbTimeout / 3
		if pingInterval < 50*time.Millisecond {
			pingInterval = 50 * time.Millisecond
		}
	}
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-sess.done:
			return
		case <-ticker.C:
			if hbTimeout > 0 {
				lastRx := c.lastRxUnixMs.Load()
				if lastRx > 0 && time.Since(time.UnixMilli(lastRx)) > hbTimeout {
					sess.closeWith("heartbeat_timeout", ErrHeartbeatTimeout)
					return
				}
			}
			raw, err := protocol.MarshalEnvelope(protocol.TypePing, c.seqText.Add(1), protocol.PingData{
				T: time.Now().UnixMilli(),
			})
			if err == nil {
				_ = c.sendText(raw)
			}
		}
	}
}

func (c *Client) readLoop(ctx context.Context, conn *websocket.Conn, sess *clientSession) {
	var readErr error
	defer func() {
		if closeErr := sess.getCloseErr(); closeErr != nil {
			readErr = closeErr
		}
		sess.closeWith("read_loop_exit", nil)

		c.mu.Lock()
		wasSame := c.conn == conn
		if wasSame {
			c.conn = nil
			c.sess = nil
			c.connected = false
		}
		cb := c.callbacks
		c.mu.Unlock()

		if wasSame {
			c.inRoom.Store(false)
			c.clearSeqWaiters()
			c.clearRemoteStates()
			if cb.OnDisconnected != nil {
				cb.OnDisconnected(readErr)
			}
		}
	}()

	for {
		mt, data, err := conn.Read(ctx)
		if err != nil {
			readErr = err
			return
		}
		c.lastRxUnixMs.Store(time.Now().UnixMilli())

		switch mt {
		case websocket.MessageText:
			c.handleText(data, sess)
		case websocket.MessageBinary:
			hdr, payload, err := protocol.DecodeBinaryFrame(data)
			if err != nil {
				continue
			}

			outFrame := data
			outPayload := payload

			if hdr.MsgType == protocol.MsgVMCOSC && hdr.Flags&protocol.FlagPackedVMC != 0 {
				decoder := sess.poseDecoders[hdr.PlayerID]
				var ok bool
				outPayload, ok = decoder.Decode(hdr, payload)
				if !ok {
					continue
				}
				if hdr.Flags == protocol.FlagPackedVMC {
					sess.poseDecoders[hdr.PlayerID] = decoder
				}
				hdr.Flags &^= protocol.FlagPackedVMC | protocol.FlagPoseDelta
				outFrame = protocol.EncodeBinaryFrame(hdr, outPayload)
			}
			if hdr.MsgType == protocol.MsgVoice {
				if hdr.Flags&protocol.FlagEncrypted != 0 {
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
				}
				if hdr.Flags == protocol.FlagVoiceOpus {
					outPayload = sess.voiceDecoders.decode(hdr.PlayerID, outPayload)
					if outPayload == nil {
						continue
					}
					hdr.Flags = protocol.FlagVoicePCM16
					outFrame = protocol.EncodeBinaryFrame(hdr, outPayload)
				}
				if hdr.PlayerID != c.PlayerID() && len(outPayload) > 0 && len(outPayload) <= 0xFFFF {
					c.enqueueVoiceFrame(hdr.PlayerID, hdr.SeqNum, hdr.Flags, outPayload)
				}
			} else if hdr.MsgType == protocol.MsgTransform {
				if tf, err := protocol.DecodeTransformPayload(payload); err == nil {
					c.mu.Lock()
					if p, ok := c.players[hdr.PlayerID]; ok {
						p.Transform = tf
						c.players[hdr.PlayerID] = p
					}
					selfID := c.playerID
					c.mu.Unlock()
					if hdr.PlayerID != selfID {
						c.updateRemoteTransform(hdr.PlayerID, hdr.SeqNum, tf, time.Now().UnixMilli())
					}
				}
			} else if hdr.MsgType == protocol.MsgVMCOSC {
				nowMs := time.Now().UnixMilli()
				if pose, err := protocol.DecodeVMCBundleToPose(outPayload, nowMs); err == nil {
					if len(pose.Bones) > 0 || len(pose.Blends) > 0 || len(pose.CustomBlends) > 0 || pose.ApplyBlend {
						if hdr.PlayerID != c.PlayerID() {
							c.updateRemotePose(hdr.PlayerID, hdr.SeqNum, pose)
						}
					}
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

func (c *Client) handleText(raw []byte, sess *clientSession) {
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
			sess.resetMotion(false)
			selfID := c.playerID
			c.mu.Unlock()
			if p.PlayerID != selfID {
				c.updateRemoteTransform(p.PlayerID, 0, p.Transform, time.Now().UnixMilli())
			}
			if cb.OnPlayerJoin != nil {
				cb.OnPlayerJoin(p)
			}
		}
	case protocol.TypePlayerLeave:
		var ev protocol.PlayerLeaveData
		if json.Unmarshal(env.Data, &ev) == nil {
			c.mu.Lock()
			delete(c.players, ev.PlayerID)
			delete(sess.voiceDecoders, ev.PlayerID)
			delete(sess.poseDecoders, ev.PlayerID)
			c.mu.Unlock()
			c.deleteRemoteState(ev.PlayerID)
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
			if ev.PlayerID == c.PlayerID() {
				sess.resetMotion(true)
			} else {
				delete(sess.poseDecoders, ev.PlayerID)
			}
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
			if ev.IsAdmin != nil {
				c.isAdmin = *ev.IsAdmin
			}
			if ev.SeatIndex > 0 {
				c.seatIndex = ev.SeatIndex
				c.spawnTransform = ev.SpawnTransform
			}
			if len(nextKey) == vrmcrypto.KeySize {
				c.roomKey = nextKey
			}
			clear(sess.voiceDecoders)
			clear(sess.poseDecoders)
			sess.resetMotion(true)
			c.players = make(map[uint32]protocol.PlayerState, len(ev.Players))
			for _, p := range ev.Players {
				c.players[p.PlayerID] = p
			}
			if ev.Browser != nil {
				cp := *ev.Browser
				c.browserState = &cp
			} else {
				c.browserState = nil
			}
			selfID := c.playerID
			c.mu.Unlock()
			c.inRoom.Store(true)
			c.resetRemoteStates(selfID, ev.Players)
			if cb.OnRoomSwitched != nil {
				cb.OnRoomSwitched(ev)
			}
		}
	case protocol.TypeRoomLeft:
		var ev protocol.RoomLeftData
		if json.Unmarshal(env.Data, &ev) == nil {
			c.inRoom.Store(false)
			c.mu.Lock()
			c.room = protocol.RoomInfo{}
			c.seatIndex = 0
			c.spawnTransform = protocol.DefaultTransform()
			c.roomKey = nil
			clear(sess.voiceDecoders)
			clear(sess.poseDecoders)
			sess.resetMotion(true)
			c.players = make(map[uint32]protocol.PlayerState)
			c.browserState = nil
			c.mu.Unlock()
			c.clearRemoteStates()
			if cb.OnRoomLeft != nil {
				cb.OnRoomLeft(ev)
			}
		}
	case protocol.TypeRoomList:
		var ev protocol.RoomsResponse
		if json.Unmarshal(env.Data, &ev) == nil && cb.OnRoomList != nil {
			cb.OnRoomList(ev)
		}
	case protocol.TypeWorldList:
		var ev protocol.WorldsResponse
		if json.Unmarshal(env.Data, &ev) == nil && cb.OnWorldList != nil {
			cb.OnWorldList(ev)
		}
	case protocol.TypeWorldsUpdated:
		var ev protocol.WorldsUpdatedData
		if json.Unmarshal(env.Data, &ev) == nil {
			if ev.Worlds == nil {
				ev.Worlds = []protocol.WorldInfo{}
			}
			if cb.OnWorldsUpdated != nil {
				cb.OnWorldsUpdated(ev)
			}
		}
	case protocol.TypeAnnouncement:
		var notice protocol.Announcement
		if json.Unmarshal(env.Data, &notice) == nil {
			c.mu.Lock()
			c.announcement = &notice
			c.mu.Unlock()
			if cb.OnAnnouncementChanged != nil {
				cb.OnAnnouncementChanged()
			}
		}
	case protocol.TypeRoomsUpdated:
		var ev protocol.RoomsUpdatedData
		if json.Unmarshal(env.Data, &ev) == nil {
			if ev.Rooms == nil {
				ev.Rooms = []protocol.RoomInfo{}
			}
			if c.inRoom.Load() {
				c.mu.Lock()
				curID := c.room.RoomID
				for _, ri := range ev.Rooms {
					if ri.RoomID == curID {
						c.room.Name = ri.Name
						c.room.WorldID = ri.WorldID
						c.room.WorldName = ri.WorldName
						c.room.Visibility = ri.Visibility
						if ri.InviteCode != "" {
							c.room.InviteCode = ri.InviteCode
						}
						c.room.MaxPlayers = ri.MaxPlayers
						c.room.LayoutType = ri.LayoutType
						if ri.RoundRadius > 0 {
							c.room.RoundRadius = ri.RoundRadius
						}
						c.room.WorldType = ri.WorldType
						c.room.CoverHash = ri.CoverHash
						c.room.CoverURL = ri.CoverURL
						c.room.Persistent = ri.Persistent
						break
					}
				}
				c.mu.Unlock()
			}
			if cb.OnRoomsUpdated != nil {
				cb.OnRoomsUpdated(ev)
			}
		}
	case protocol.TypeDMMessage:
		var msg protocol.DMMessageData
		if json.Unmarshal(env.Data, &msg) == nil {
			if msg.Encrypted && len(sessionKey) == vrmcrypto.KeySize {
				ct, err1 := base64.StdEncoding.DecodeString(msg.Text)
				iv, err2 := base64.StdEncoding.DecodeString(msg.IV)
				if err1 == nil && err2 == nil {
					if pt, err := vrmcrypto.DecryptWithNonce(sessionKey, iv, ct); err == nil {
						msg.Text = string(pt)
						msg.Encrypted = false
						msg.IV = ""
					}
				}
			}
			if cb.OnDirectMessage != nil {
				cb.OnDirectMessage(msg)
			}
		}
	case protocol.TypeDMAck:
		var ack protocol.DMAckData
		if json.Unmarshal(env.Data, &ack) == nil && cb.OnDirectMessageAck != nil {
			cb.OnDirectMessageAck(ack)
		}
	case protocol.TypePresenceResult:
		var ev protocol.PresenceResultData
		if json.Unmarshal(env.Data, &ev) == nil && cb.OnPresenceResult != nil {
			cb.OnPresenceResult(ev)
		}
	case protocol.TypePresenceUpdate:
		var ev protocol.PresenceUpdateData
		if json.Unmarshal(env.Data, &ev) == nil && cb.OnPresenceUpdate != nil {
			cb.OnPresenceUpdate(ev)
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
			selfID := c.playerID
			c.mu.Unlock()
			if ev.PlayerID != selfID {
				c.updateRemoteTransform(ev.PlayerID, 0, ev.Transform, time.Now().UnixMilli())
			}
			if cb.OnSeatUpdated != nil {
				cb.OnSeatUpdated(ev)
			}
		}
	case protocol.TypeRoomLayoutUpdated:
		var ev protocol.RoomLayoutUpdatedData
		if json.Unmarshal(env.Data, &ev) == nil {
			nowMs := time.Now().UnixMilli()
			c.mu.Lock()
			c.room.LayoutType = ev.LayoutType
			if ev.RoundRadius > 0 {
				c.room.RoundRadius = ev.RoundRadius
			}
			selfID := c.applySeatsLocked(ev.Seats)
			c.mu.Unlock()
			c.syncRemoteSeats(selfID, ev.Seats, nowMs)
			if cb.OnRoomLayoutUpdated != nil {
				cb.OnRoomLayoutUpdated(ev)
			}
		}
	case protocol.TypeRoomWorldUpdated:
		var ev protocol.RoomWorldUpdatedData
		if json.Unmarshal(env.Data, &ev) == nil {
			nowMs := time.Now().UnixMilli()
			c.mu.Lock()
			c.room.WorldType = ev.WorldType
			c.room.WorldOwnerPlayerID = ev.WorldOwnerPlayerID
			c.room.WorldOwnerName = ev.WorldOwnerName
			c.room.WorldAssetHash = ev.WorldAssetHash
			selfID := c.applySeatsLocked(ev.Seats)
			c.mu.Unlock()
			c.syncRemoteSeats(selfID, ev.Seats, nowMs)
			if cb.OnRoomWorldUpdated != nil {
				cb.OnRoomWorldUpdated(ev)
			}
		}
	case protocol.TypeXRWorldSync:
		var ev protocol.XRWorldSyncData
		if json.Unmarshal(env.Data, &ev) == nil {
			if cb.OnXRWorldSync != nil {
				cb.OnXRWorldSync(ev)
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
	case protocol.TypePlayerPhoto:
		var photo protocol.PlayerPhotoBroadcastData
		if json.Unmarshal(env.Data, &photo) == nil {
			if photo.Encrypted && len(roomKey) == vrmcrypto.KeySize {
				ct, err1 := base64.StdEncoding.DecodeString(photo.ImageB64)
				iv, err2 := base64.StdEncoding.DecodeString(photo.IV)
				if err1 == nil && err2 == nil {
					if pt, err := vrmcrypto.DecryptWithNonce(roomKey, iv, ct); err == nil {
						photo.ImageB64 = base64.StdEncoding.EncodeToString(pt)
						photo.Encrypted = false
						photo.IV = ""
					}
				}
			}
			if cb.OnPlayerPhoto != nil {
				cb.OnPlayerPhoto(photo)
			}
		}
	case protocol.TypePlayerStatus:
		var ev protocol.PlayerStatusBroadcastData
		if json.Unmarshal(env.Data, &ev) == nil {
			if cb.OnPlayerStatus != nil {
				cb.OnPlayerStatus(ev)
			}
		}
	case protocol.TypeBrowserState:
		var ev protocol.BrowserStateData
		if json.Unmarshal(env.Data, &ev) == nil {
			c.mu.Lock()
			if !c.inRoom.Load() || ev.RoomID != c.room.RoomID {
				c.mu.Unlock()
				return
			}
			if ev.Active {
				cp := ev
				c.browserState = &cp
			} else {
				c.browserState = nil
			}
			c.mu.Unlock()
			if cb.OnBrowserState != nil {
				cb.OnBrowserState(ev)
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

	if env.Seq != 0 {
		c.waitMu.Lock()
		ch := c.seqWaiters[env.Seq]
		if ch != nil {
			delete(c.seqWaiters, env.Seq)
		}
		c.waitMu.Unlock()
		if ch != nil {
			select {
			case ch <- env:
			default:
			}
		}
	}
}

func (c *Client) applySeatsLocked(seats []protocol.PlayerSeatAssignment) uint32 {
	for _, s := range seats {
		if s.PlayerID == c.playerID {
			c.seatIndex = s.SeatIndex
			c.spawnTransform = s.Transform
		} else if p, ok := c.players[s.PlayerID]; ok {
			p.SeatIndex = s.SeatIndex
			p.Transform = s.Transform
			c.players[s.PlayerID] = p
		}
	}
	return c.playerID
}

func (c *Client) syncRemoteSeats(selfID uint32, seats []protocol.PlayerSeatAssignment, nowMs int64) {
	for _, s := range seats {
		if s.PlayerID != selfID {
			c.updateRemoteTransform(s.PlayerID, 0, s.Transform, nowMs)
		}
	}
}

func (c *Client) clearRemoteStates() {
	c.remoteMu.Lock()
	c.remoteStates = make(map[uint32]*remotePlayerState)
	c.remoteMu.Unlock()
	c.clearVoiceQueue()
}

func (c *Client) resetRemoteStates(selfID uint32, players []protocol.PlayerState) {
	nowMs := time.Now().UnixMilli()
	c.remoteMu.Lock()
	c.remoteStates = make(map[uint32]*remotePlayerState, len(players))
	for _, p := range players {
		if p.PlayerID == selfID {
			continue
		}
		ver := c.remoteVersion.Add(1)
		c.remoteStates[p.PlayerID] = &remotePlayerState{
			playerID:     p.PlayerID,
			timestampMs:  nowMs,
			hasTransform: true,
			transform:    p.Transform,
			version:      ver,
		}
	}
	c.remoteMu.Unlock()
	c.clearVoiceQueue()
}

func (c *Client) deleteRemoteState(playerID uint32) {
	c.remoteMu.Lock()
	delete(c.remoteStates, playerID)
	c.remoteMu.Unlock()
}

func (c *Client) updateRemoteTransform(playerID uint32, seq uint32, tf protocol.Transform, nowMs int64) {
	c.remoteMu.Lock()
	st, ok := c.remoteStates[playerID]
	if !ok {
		st = &remotePlayerState{playerID: playerID}
		c.remoteStates[playerID] = st
	}
	st.transform = tf
	if seq > 0 {
		st.transformSeq = seq
	} else {
		st.transformSeq++
	}
	st.hasTransform = true
	if nowMs > st.timestampMs {
		st.timestampMs = nowMs
	}
	st.version = c.remoteVersion.Add(1)
	c.remoteMu.Unlock()
}

func (c *Client) updateRemotePose(playerID uint32, seq uint32, pose protocol.HumanoidPoseFrame) {
	c.remoteMu.Lock()
	st, ok := c.remoteStates[playerID]
	if !ok {
		st = &remotePlayerState{playerID: playerID}
		c.remoteStates[playerID] = st
	}
	st.pose = pose
	if seq > 0 {
		st.poseSeq = seq
	} else {
		st.poseSeq++
	}
	st.hasPose = true
	if pose.TimestampMs > st.timestampMs {
		st.timestampMs = pose.TimestampMs
	}
	st.version = c.remoteVersion.Add(1)
	c.remoteMu.Unlock()
}

// PollRemoteSnapshots returns deep-copied right-handed Transform and HumanoidPoseFrame snapshots
// for all remote players whose state changed since lastVersion, sorted by PlayerID.
func (c *Client) PollRemoteSnapshots(lastVersion uint64) (uint64, []protocol.RemotePlayerSnapshot) {
	c.remoteMu.RLock()
	latest := c.remoteVersion.Load()
	var out []protocol.RemotePlayerSnapshot
	for _, st := range c.remoteStates {
		if st.version <= lastVersion {
			continue
		}
		snap := protocol.RemotePlayerSnapshot{
			PlayerID:     st.playerID,
			TransformSeq: st.transformSeq,
			PoseSeq:      st.poseSeq,
			TimestampMs:  st.timestampMs,
			HasTransform: st.hasTransform,
			HasPose:      st.hasPose,
			Transform:    st.transform,
		}
		if st.hasPose {
			snap.Pose = st.pose.Clone()
		}
		out = append(out, snap)
	}
	c.remoteMu.RUnlock()

	if len(out) > 1 {
		sort.Slice(out, func(i, j int) bool {
			return out[i].PlayerID < out[j].PlayerID
		})
	}
	return latest, out
}

// RemoteTransform returns the latest cached Transform for a connected remote player.
func (c *Client) RemoteTransform(playerID uint32) (protocol.Transform, bool) {
	if playerID == 0 {
		return protocol.Transform{}, false
	}
	c.remoteMu.RLock()
	st, ok := c.remoteStates[playerID]
	var tf protocol.Transform
	has := ok && st != nil && st.hasTransform
	if has {
		tf = st.transform
	}
	c.remoteMu.RUnlock()
	return tf, has
}

// PollRemoteStatesCompact encodes all updated remote states since lastVersion into the
// Little-Endian JNI compact byte slice. Returns (latestVersion, nil) when nothing changed.
func (c *Client) PollRemoteStatesCompact(lastVersion uint64) (uint64, []byte) {
	latest, snaps := c.PollRemoteSnapshots(lastVersion)
	if len(snaps) == 0 {
		return latest, nil
	}
	return latest, protocol.EncodeRemoteStatesSnapshot(latest, snaps)
}

func (c *Client) enqueueVoiceFrame(playerID, seqNum uint32, flags uint16, payload []byte) {
	cp := append([]byte(nil), payload...)
	c.voiceMu.Lock()
	if len(c.voiceQueue) >= maxVoiceQueueFrames {
		copy(c.voiceQueue, c.voiceQueue[1:])
		c.voiceQueue[len(c.voiceQueue)-1] = queuedVoiceFrame{
			playerID: playerID,
			seqNum:   seqNum,
			flags:    flags,
			payload:  cp,
		}
	} else {
		c.voiceQueue = append(c.voiceQueue, queuedVoiceFrame{
			playerID: playerID,
			seqNum:   seqNum,
			flags:    flags,
			payload:  cp,
		})
	}
	c.voiceMu.Unlock()
}

func (c *Client) clearVoiceQueue() {
	c.voiceMu.Lock()
	c.voiceQueue = nil
	c.voiceMu.Unlock()
}

// PollVoiceFramesCompact dequeues up to maxFrames decoded remote voice frames and packs them
// into a Little-Endian byte slice: [count(u16)] + N * [playerID(u32), seqNum(u32), flags(u16), dataLen(u16), payload].
// Returns nil when the downlink voice queue is empty.
func (c *Client) PollVoiceFramesCompact(maxFrames int) []byte {
	if maxFrames <= 0 {
		maxFrames = 64
	}
	c.voiceMu.Lock()
	n := len(c.voiceQueue)
	if n == 0 {
		c.voiceMu.Unlock()
		return nil
	}
	if n > maxFrames {
		n = maxFrames
	}
	if n > 0xFFFF {
		n = 0xFFFF
	}
	frames := make([]queuedVoiceFrame, n)
	copy(frames, c.voiceQueue[:n])
	rem := len(c.voiceQueue) - n
	if rem > 0 {
		copy(c.voiceQueue, c.voiceQueue[n:])
		for i := rem; i < len(c.voiceQueue); i++ {
			c.voiceQueue[i].payload = nil
		}
		c.voiceQueue = c.voiceQueue[:rem]
	} else {
		c.voiceQueue = nil
	}
	c.voiceMu.Unlock()

	totalLen := 2
	for _, f := range frames {
		totalLen += 12 + len(f.payload)
	}
	buf := make([]byte, totalLen)
	binary.LittleEndian.PutUint16(buf[0:2], uint16(len(frames)))
	off := 2
	for _, f := range frames {
		binary.LittleEndian.PutUint32(buf[off:off+4], f.playerID)
		binary.LittleEndian.PutUint32(buf[off+4:off+8], f.seqNum)
		binary.LittleEndian.PutUint16(buf[off+8:off+10], f.flags)
		binary.LittleEndian.PutUint16(buf[off+10:off+12], uint16(len(f.payload)))
		off += 12
		copy(buf[off:off+len(f.payload)], f.payload)
		off += len(f.payload)
	}
	return buf
}
