package desktop

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/apppath"
	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/protocol"
)

// FilePicker abstracts native file dialog selection so localBridge can run both
// inside the MyGo desktop UI shell and inside the headless vrm-bridge Sidecar.
type FilePicker interface {
	PickVRMFiles(title string, multiple bool) ([]string, error)
}

type botAutoConnect struct {
	ServerAddr string `json:"serverAddr"`
	Password   string `json:"password,omitempty"`
	RoomID     uint32 `json:"roomId"`
}

type bridgeOptions struct {
	PublicServers   []clientcore.SavedServer
	ConfigPath      string
	BotConfigPath   string
	Edition         string // "", "desktop", "bot", "sidecar", or "quest"
	StartInBotMode  bool
	APIAddrOverride string
	AutoConnect     *botAutoConnect
	ListenAddr      string
	AuthToken       string
	FilePicker      FilePicker
}

type rpcResponse struct {
	Ok    bool            `json:"ok"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
}

type botRuntimeStatus struct {
	Edition             string               `json:"edition,omitempty"`
	Active              bool                 `json:"active"`
	ManualTakeover      bool                 `json:"manualTakeover"`
	Config              clientcore.BotConfig `json:"config"`
	EffectiveListenAddr string               `json:"effectiveListenAddr"`
	MCPURL              string               `json:"mcpUrl"`
	RPCConnected        bool                 `json:"rpcConnected"`
	AutoConnect         *botAutoConnect      `json:"autoConnect,omitempty"`
	ASR                 botASRStatus         `json:"asr"`
}

// localBridge runs on 127.0.0.1:<ephemeralPort> so the Three.js WebView talks
// directly to the shared Go client/core for profiles, models, signaling, VRM cache, and realtime binary frames.
type localBridge struct {
	publicServers    []clientcore.SavedServer
	client           *clientcore.Client
	activeClientMu   sync.RWMutex
	activeRoomClient *clientcore.Client
	activeRoomSrvID  string
	multiMgr         *multiServerManager
	dmStore          *clientcore.DMStore
	configPath       string
	embedded         *embeddedServerHost
	edition          string

	pickerMu    sync.RWMutex
	filePicker  FilePicker
	listenAddr  string
	authToken   string
	pointerLock *nativePointerLockManager

	cfgMu      sync.Mutex
	activeUUID string // per-window selected profile UUID (allows dual-window testing with 2 profiles!)

	botMu              sync.RWMutex
	botConfigPath      string
	botConfig          clientcore.BotConfig
	botActive          bool // per-window runtime Bot toggle (never leaked across dual-window instances)
	botManualTakeover  bool
	botAPIAddrOverride string
	autoConnect        *botAutoConnect
	botGateway         *botAPIGateway
	botAudio           *botAudioPipeline
	botASR             *botASRManager
	botVMC             *botVMCReceiver

	rpcMu          sync.Mutex
	rpcPending     map[string]chan rpcResponse
	rpcSeq         atomic.Uint64
	lastAsrRmsEmit atomic.Int64

	localTfMu  sync.RWMutex
	localTf    protocol.Transform
	hasLocalTf bool

	worldMu     sync.Mutex
	worldCancel context.CancelFunc
	worldSeq    uint64

	mu       sync.Mutex
	listener net.Listener
	httpSrv  *http.Server
	addr     string

	wsMu    sync.Mutex
	wsConns map[*bridgeWS]struct{}

	thumbMu    sync.RWMutex
	thumbCache map[string]avatarThumbCacheEntry
}

type avatarThumbCacheEntry struct {
	notFound    bool
	contentType string
	data        []byte
}

type bridgeWS struct {
	conn   *websocket.Conn
	textCh chan []byte
	binCh  chan []byte
	done   chan struct{}
	once   sync.Once
}

func newBridgeWS(conn *websocket.Conn) *bridgeWS {
	conn.SetReadLimit(4 << 20)
	return &bridgeWS{
		conn:   conn,
		textCh: make(chan []byte, 512),
		binCh:  make(chan []byte, 64),
		done:   make(chan struct{}),
	}
}

func (b *bridgeWS) sendText(data []byte) {
	cp := append([]byte(nil), data...)
	select {
	case <-b.done:
		return
	case b.textCh <- cp:
		return
	default:
	}
	// Backpressure up to 2s so multi-batch XR mesh snapshots are never silently dropped on bursts.
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-b.done:
	case b.textCh <- cp:
	case <-timer.C:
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
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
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

func newLocalBridge(opts bridgeOptions) *localBridge {
	configPath := apppath.ConfigPath(opts.ConfigPath, "client_config.json")
	botConfigPath := apppath.ConfigPath(opts.BotConfigPath, "bot_config.json")
	store, err := clientcore.LoadOrCreateProfileStore(configPath)
	if err != nil {
		store = clientcore.ClientProfileStore{}
		store.Normalize()
	}
	botCfg, err := clientcore.LoadOrCreateBotConfig(botConfigPath)
	if err != nil {
		botCfg = clientcore.DefaultBotConfig()
		botCfg.Normalize()
	}

	edition := strings.ToLower(strings.TrimSpace(opts.Edition))
	startBot := opts.StartInBotMode
	if edition == "bot" {
		startBot = true
	} else if edition == "desktop" {
		startBot = false
	}

	b := &localBridge{
		configPath:         configPath,
		publicServers:      opts.PublicServers,
		edition:            edition,
		botConfigPath:      botConfigPath,
		botConfig:          botCfg,
		botActive:          startBot,
		botAPIAddrOverride: strings.TrimSpace(opts.APIAddrOverride),
		autoConnect:        opts.AutoConnect,
		rpcPending:         make(map[string]chan rpcResponse),
		activeUUID:         store.ActiveUUID,
		thumbCache:         make(map[string]avatarThumbCacheEntry),
		wsConns:            make(map[*bridgeWS]struct{}),
		filePicker:         opts.FilePicker,
		listenAddr:         strings.TrimSpace(opts.ListenAddr),
		authToken:          strings.TrimSpace(opts.AuthToken),
	}
	b.botGateway = newBotAPIGateway(b)
	b.pointerLock = newNativePointerLockManager(
		func(dx, dy float64) {
			b.emitEvent("native_pointer_delta", map[string]float64{
				"dx": dx,
				"dy": dy,
			})
		},
		func(locked bool) {
			b.emitEvent("native_pointer_lock", map[string]bool{
				"locked": locked,
			})
		},
	)
	b.botASR = newBotASRManager(
		func(tr botVoiceTranscript) {
			b.botGateway.RecordTranscript(tr)
			b.emitEvent("bot_asr_transcript", tr)
		},
		func(p botVoicePartial) {
			b.botGateway.PublishVoicePartial(p)
			b.emitEvent("bot_asr_partial", p)
		},
	)
	b.botASR.SetOnStatusChange(func() {
		b.emitEvent("bot_state_changed", b.botStatusSnapshot())
	})
	b.botAudio = newBotAudioPipeline(botAudioOptions{
		VADThreshold:      botCfg.AsrVadThreshold,
		VADMinSpeech:      time.Duration(botCfg.AsrMinSpeechMs) * time.Millisecond,
		VADSilenceTimeout: time.Duration(botCfg.AsrVadSilenceMs) * time.Millisecond,
		OnLocalRMSFn: func(rms float64, speaking bool) {
			b.emitEvent("bot_voice_rms", map[string]any{
				"rms":      rms,
				"speaking": speaking,
			})
		},
		OnVoicePCMFn: func(playerID uint32, seq uint32, pcm []byte, rms float64) {
			b.botGateway.PublishVoicePCM(playerID, seq, pcm, rms)
			if b.botASR != nil && b.botASR.IsRunning() {
				cl := b.activeClient()
				roomID := cl.Room().RoomID
				name := fmt.Sprintf("Player #%d", playerID)
				seatIndex := 0
				for _, p := range cl.Players() {
					if p.PlayerID == playerID {
						if p.Name != "" {
							name = p.Name
						}
						seatIndex = p.SeatIndex
						break
					}
				}
				thresh := b.botASR.Threshold()
				nowMs := time.Now().UnixMilli()
				prevMs := b.lastAsrRmsEmit.Load()
				if nowMs-prevMs >= 120 && b.lastAsrRmsEmit.CompareAndSwap(prevMs, nowMs) {
					b.emitEvent("bot_asr_rms", map[string]any{
						"playerId":  playerID,
						"name":      name,
						"rms":       math.Round(rms*10000) / 10000,
						"threshold": math.Round(thresh*10000) / 10000,
						"voiced":    rms >= thresh,
					})
				}
				b.botASR.IngestVoiceFrame(playerID, name, roomID, seatIndex, pcm, rms)
			}
		},
		OnUtteranceFn: func(meta botUtteranceMeta) {
			b.botGateway.RecordUtterance(meta)
		},
	})
	b.botVMC = newBotVMCReceiver(b.forwardExternalVMC)
	b.dmStore = clientcore.NewDMStore(clientcore.DMStorePathForConfig(configPath))
	b.client = clientcore.NewClientLazyCache(b.makeClientCallbacks("", func() *clientcore.Client {
		return b.client
	}))
	// Keep Quest caches alongside the app-private profile.
	cacheDir := apppath.CacheDir
	if edition == "quest" {
		cacheDir = func(subdir string) string {
			return filepath.Join(filepath.Dir(configPath), "bridge_cache", subdir)
		}
	}
	_ = b.client.SetAvatarCacheDir(cacheDir("client_avatars"))
	b.botAudio.sendVoiceFn = func(flags uint16, audioPayload []byte) error {
		return b.activeClient().SendVoice(flags, audioPayload)
	}
	b.botAudio.lookupPlayerNameFn = func(playerID uint32) string {
		for _, p := range b.activeClient().Players() {
			if p.PlayerID == playerID {
				return p.Name
			}
		}
		return ""
	}
	var embCfg clientcore.EmbeddedServerConfig
	if store.EmbeddedServer != nil {
		embCfg = *store.EmbeddedServer
	} else {
		embCfg = clientcore.DefaultEmbeddedServerConfig()
	}
	b.embedded = newEmbeddedServerHost(
		b.client.AvatarCache(),
		cacheDir("embedded_server_avatars"),
		embCfg,
		func() []string {
			b.cfgMu.Lock()
			defer b.cfgMu.Unlock()
			st := b.loadStoreLocked()
			paths := make([]string, 0, len(st.Models))
			for _, m := range st.Models {
				if m.SourcePath != "" {
					paths = append(paths, m.SourcePath)
				}
			}
			return paths
		},
	)
	if cache := b.client.AvatarCache(); cache != nil {
		for _, m := range store.Models {
			if m.SourcePath != "" && m.PlainHash != "" {
				cache.RegisterExternalPath(m.PlainHash, m.SourcePath)
			}
		}
	}
	b.multiMgr = newMultiServerManager(b)
	return b
}

func (b *localBridge) activeClient() *clientcore.Client {
	b.activeClientMu.RLock()
	cl := b.activeRoomClient
	b.activeClientMu.RUnlock()
	if cl != nil {
		return cl
	}
	return b.client
}

func (b *localBridge) setActiveRoomClient(cl *clientcore.Client, serverID string) {
	b.activeClientMu.Lock()
	b.activeRoomClient = cl
	b.activeRoomSrvID = serverID
	b.activeClientMu.Unlock()
}

// Room IDs are local to one server. Tag websocket events so a late frame from
// another server's room with the same number cannot replace the current page.
func (b *localBridge) emitBrowserState(serverID string, state protocol.BrowserStateData) {
	b.emitEvent("browser_state", struct {
		protocol.BrowserStateData
		ServerID string `json:"serverId,omitempty"`
	}{state, serverID})
}

func (b *localBridge) makeClientCallbacks(serverID string, ownerFn func() *clientcore.Client) clientcore.Callbacks {
	isActive := func() bool {
		if ownerFn == nil {
			return false
		}
		cl := ownerFn()
		return cl != nil && cl == b.activeClient()
	}
	return clientcore.Callbacks{
		OnConnected: func(welcome protocol.WelcomeData) {
			if cl := ownerFn(); cl == nil || !cl.InRoom() || !isActive() {
				return
			}
			b.setLocalTransform(welcome.SpawnTransform)
			b.botGateway.SetRoomWorld(welcome.Room.RoomID, welcome.Room.WorldType, welcome.Room.WorldOwnerPlayerID, welcome.Room.WorldOwnerName)
			if b.isBotActive() {
				cl := ownerFn()
				go func() {
					_ = cl.SetWorldSubscribed(true)
				}()
			}
			b.botGateway.PublishEvent("lifecycle", "connected", map[string]any{
				"playerId":  welcome.PlayerID,
				"room":      welcome.Room,
				"seatIndex": welcome.SeatIndex,
			})
		},
		OnPlayerJoin: func(p protocol.PlayerState) {
			if !isActive() {
				return
			}
			b.emitEvent("player_join", p)
			b.botGateway.PublishEvent("players", "player_join", p)
		},
		OnPlayerLeave: func(ev protocol.PlayerLeaveData) {
			if !isActive() {
				return
			}
			b.emitEvent("player_leave", ev)
			b.botGateway.PublishEvent("players", "player_leave", ev)
		},
		OnAvatarUpload: func(fileName string, sent, total, speed int64) {
			b.emitUploadProgress(serverID, "avatar", fileName, sent, total, speed)
		},
		OnAvatarUpdate: func(ev protocol.AvatarUpdatedData) {
			if !isActive() {
				return
			}
			b.emitEvent("avatar_updated", ev)
			b.botGateway.PublishEvent("players", "avatar_updated", ev)
		},
		OnRoomSwitched: func(ev protocol.RoomSwitchedData) {
			if !isActive() {
				return
			}
			b.setLocalTransform(ev.SpawnTransform)
			b.botGateway.SetRoomWorld(ev.Room.RoomID, ev.Room.WorldType, ev.Room.WorldOwnerPlayerID, ev.Room.WorldOwnerName)
			if b.isBotActive() {
				cl := ownerFn()
				go func() {
					_ = cl.SetWorldSubscribed(true)
				}()
			}
			b.emitEvent("room_switched", ev)
			b.botGateway.PublishEvent("lifecycle", "room_switched", ev)
		},
		OnSeatUpdated: func(ev protocol.SeatUpdatedData) {
			if !isActive() {
				return
			}
			if cl := ownerFn(); cl != nil && ev.PlayerID != 0 && ev.PlayerID == cl.PlayerID() {
				b.setLocalTransform(ev.Transform)
			}
			b.emitEvent("seat_updated", ev)
			b.botGateway.PublishEvent("players", "seat_updated", ev)
		},
		OnRoomLayoutUpdated: func(ev protocol.RoomLayoutUpdatedData) {
			if !isActive() {
				return
			}
			if cl := ownerFn(); cl != nil {
				selfID := cl.PlayerID()
				if selfID != 0 {
					for _, s := range ev.Seats {
						if s.PlayerID == selfID {
							b.setLocalTransform(s.Transform)
							break
						}
					}
				}
			}
			b.emitEvent("room_layout_updated", ev)
			b.botGateway.PublishEvent("lifecycle", "room_layout_updated", ev)
		},
		OnRoomWorldUpdated: func(ev protocol.RoomWorldUpdatedData) {
			if !isActive() {
				return
			}
			b.botGateway.SetRoomWorld(ev.RoomID, ev.WorldType, ev.WorldOwnerPlayerID, ev.WorldOwnerName)
			if cl := ownerFn(); cl != nil {
				selfID := cl.PlayerID()
				if selfID != 0 {
					for _, s := range ev.Seats {
						if s.PlayerID == selfID {
							b.setLocalTransform(s.Transform)
							break
						}
					}
				}
				if b.isBotActive() && ev.WorldType == protocol.WorldTypeXR {
					go func() {
						_ = cl.SetWorldSubscribed(true)
					}()
				}
			}
			b.emitEvent("room_world_updated", ev)
			b.botGateway.PublishEvent("lifecycle", "room_world_updated", ev)
		},
		OnXRWorldSync: func(ev protocol.XRWorldSyncData) {
			if !isActive() {
				return
			}
			b.botGateway.ApplyXRWorldSync(ev)
			b.emitEvent("xr_world_sync", ev)
		},
		OnPlayerRoleUpdated: func(ev protocol.PlayerRoleUpdatedData) {
			if !isActive() {
				return
			}
			b.emitEvent("player_role_updated", ev)
		},
		OnRoomsUpdated: func(ev protocol.RoomsUpdatedData) {
			if serverID != "" || !isActive() {
				return
			}
			rooms := ev.Rooms
			if rooms == nil {
				rooms = []protocol.RoomInfo{}
			}
			b.emitEvent("rooms_updated", map[string]any{
				"rooms":         rooms,
				"deletedRoomId": ev.DeletedRoomID,
			})
		},
		OnChat: func(msg protocol.ChatBroadcastData) {
			if !isActive() {
				return
			}
			b.emitEvent("chat", msg)
			b.botGateway.RecordChat(msg)
		},
		OnPlayerPhoto: func(photo protocol.PlayerPhotoBroadcastData) {
			if !isActive() {
				return
			}
			b.emitEvent("player_photo", photo)
			b.botGateway.RecordPhoto(photo)
		},
		OnPlayerStatus: func(ev protocol.PlayerStatusBroadcastData) {
			if !isActive() {
				return
			}
			b.emitEvent("player_status", ev)
		},
		OnBrowserState: func(ev protocol.BrowserStateData) {
			if !isActive() {
				return
			}
			b.emitBrowserState(serverID, ev)
		},
		OnPong: func(rttMs int64) {
			if !isActive() {
				return
			}
			b.emitEvent("pong", map[string]int64{"rttMs": rttMs})
		},
		OnServerError: func(ev protocol.ErrorData) {
			if !isActive() {
				return
			}
			b.emitEvent("server_error", ev)
			b.botGateway.PublishEvent("lifecycle", "server_error", ev)
		},
		OnDisconnected: func(err error) {
			if !isActive() {
				return
			}
			b.botAudio.StopSpeaking()
			b.clearLocalTransform()
			b.botGateway.ClearWorldSemantics()
			b.botGateway.thinkingActive.Store(false)
			if serverID == "" {
				msg := ""
				if err != nil {
					msg = err.Error()
				}
				b.emitEvent("disconnected", map[string]string{"reason": msg})
				b.botGateway.PublishEvent("lifecycle", "disconnected", map[string]string{"reason": msg})
			}
		},
		OnBinaryFrame: func(hdr protocol.BinaryHeader, rawFrame []byte, payload []byte) {
			if !isActive() {
				return
			}
			if hdr.MsgType == protocol.MsgVoice {
				b.botGateway.MarkPlayerSpeaking(hdr.PlayerID)
				if b.isBotActive() {
					b.botAudio.IngestRemoteVoice(hdr.PlayerID, hdr.SeqNum, hdr.Flags, payload)
				}
			}
			b.broadcastBinary(rawFrame)
		},
	}
}

func (b *localBridge) setLocalTransform(tf protocol.Transform) {
	b.localTfMu.Lock()
	b.localTf = tf
	b.hasLocalTf = true
	b.localTfMu.Unlock()
}

func (b *localBridge) clearLocalTransform() {
	b.localTfMu.Lock()
	b.localTf = protocol.Transform{}
	b.hasLocalTf = false
	b.localTfMu.Unlock()
}

func (b *localBridge) localTransform() (protocol.Transform, bool) {
	b.localTfMu.RLock()
	tf := b.localTf
	has := b.hasLocalTf
	b.localTfMu.RUnlock()
	if has {
		return tf, true
	}
	if cl := b.activeClient(); cl != nil && cl.IsConnected() {
		return cl.SpawnTransform(), true
	}
	return protocol.DefaultTransform(), false
}

func (b *localBridge) SetFilePicker(p FilePicker) {
	b.pickerMu.Lock()
	b.filePicker = p
	b.pickerMu.Unlock()
}

func (b *localBridge) releaseNativePointerLock(notify bool) {
	if b.pointerLock != nil {
		b.pointerLock.Unlock(notify)
	}
}

func (b *localBridge) getFilePicker() FilePicker {
	b.pickerMu.RLock()
	defer b.pickerMu.RUnlock()
	return b.filePicker
}

func (b *localBridge) Start() (string, error) {
	listenAddr := b.listenAddr
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return "", err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /bridge/profiles", b.handleProfilesGet)
	mux.HandleFunc("POST /bridge/profiles/select", b.handleProfileSelect)
	mux.HandleFunc("POST /bridge/profiles/create", b.handleProfileCreate)
	mux.HandleFunc("PUT /bridge/profiles/{uuid}", b.handleProfileUpdate)
	mux.HandleFunc("PUT /bridge/preferences", b.handlePreferencesUpdate)
	mux.HandleFunc("DELETE /bridge/profiles/{uuid}", b.handleProfileDelete)
	mux.HandleFunc("POST /bridge/profiles/{uuid}/avatar", b.handleProfileAvatarSave)
	mux.HandleFunc("DELETE /bridge/profiles/{uuid}/avatar", b.handleProfileAvatarClear)

	mux.HandleFunc("GET /bridge/models", b.handleModelsGet)
	mux.HandleFunc("POST /bridge/models/pick", b.handleModelsPick)
	mux.HandleFunc("POST /bridge/models/add", b.handleModelsAdd)
	mux.HandleFunc("POST /bridge/models/import", b.handleModelImport)
	mux.HandleFunc("PUT /bridge/models/{id}", b.handleModelRename)
	mux.HandleFunc("POST /bridge/models/{id}/relocate", b.handleModelRelocate)
	mux.HandleFunc("POST /bridge/models/{id}/select", b.handleModelSelect)
	mux.HandleFunc("DELETE /bridge/models/{id}", b.handleModelRemove)

	mux.HandleFunc("GET /bridge/servers", b.handleServersGet)
	mux.HandleFunc("POST /bridge/servers", b.handleServerCreate)
	mux.HandleFunc("PUT /bridge/servers/{id}", b.handleServerUpdate)
	mux.HandleFunc("DELETE /bridge/servers/{id}", b.handleServerDelete)
	mux.HandleFunc("POST /bridge/servers/ping", b.handleServersPing)
	mux.HandleFunc("GET /bridge/servers/{id}/worlds", b.handleServerWorldsGet)
	mux.HandleFunc("POST /bridge/servers/{id}/worlds", b.handleServerWorldCreate)
	mux.HandleFunc("PUT /bridge/servers/{id}/worlds/{worldId}", b.handleServerWorldUpdate)
	mux.HandleFunc("DELETE /bridge/servers/{id}/worlds/{worldId}", b.handleServerWorldDelete)
	mux.HandleFunc("POST /bridge/servers/{id}/world-admin-auth", b.handleServerWorldAdminAuth)
	mux.HandleFunc("GET /bridge/servers/{id}/rooms", b.handleServerRoomsGet)
	mux.HandleFunc("POST /bridge/servers/{id}/rooms", b.handleServerRoomCreate)
	mux.HandleFunc("GET /bridge/servers/{id}/rooms/{roomId}", b.handleServerRoomDetailGet)
	mux.HandleFunc("PUT /bridge/servers/{id}/rooms/{roomId}", b.handleServerRoomUpdate)
	mux.HandleFunc("DELETE /bridge/servers/{id}/rooms/{roomId}", b.handleServerRoomDelete)

	mux.HandleFunc("GET /bridge/connections", b.handleConnectionsGet)
	mux.HandleFunc("POST /bridge/connections/{id}/connect", b.handleConnectionConnect)
	mux.HandleFunc("POST /bridge/connections/{id}/disconnect", b.handleConnectionDisconnect)

	mux.HandleFunc("GET /bridge/friends", b.handleFriendsGet)
	mux.HandleFunc("POST /bridge/friends", b.handleFriendAdd)
	mux.HandleFunc("DELETE /bridge/friends/{uuid}", b.handleFriendDelete)
	mux.HandleFunc("POST /bridge/friends/refresh", b.handleFriendsRefresh)

	mux.HandleFunc("GET /bridge/dm/conversations", b.handleDMConversationsGet)
	mux.HandleFunc("GET /bridge/dm/{peerUuid}", b.handleDMHistoryGet)
	mux.HandleFunc("POST /bridge/dm/{peerUuid}", b.handleDMSend)
	mux.HandleFunc("POST /bridge/dm/{peerUuid}/read", b.handleDMReadMark)

	mux.HandleFunc("GET /bridge/embedded-server/status", b.handleEmbeddedServerStatus)
	mux.HandleFunc("PUT /bridge/embedded-server/config", b.handleEmbeddedServerConfig)
	mux.HandleFunc("POST /bridge/embedded-server/start", b.handleEmbeddedServerStart)
	mux.HandleFunc("POST /bridge/embedded-server/stop", b.handleEmbeddedServerStop)
	mux.HandleFunc("POST /bridge/embedded-server/demo-world", b.handleEmbeddedServerDemoWorld)

	mux.HandleFunc("GET /bridge/bot/status", b.handleBotStatus)
	mux.HandleFunc("PUT /bridge/bot/config", b.handleBotConfigSave)
	mux.HandleFunc("POST /bridge/bot/toggle", b.handleBotToggle)
	mux.HandleFunc("POST /bridge/bot/takeover", b.handleBotTakeover)
	mux.HandleFunc("GET /bridge/bot/vrma/{token}", b.handleBotVrmaGet)

	mux.HandleFunc("POST /bridge/connect", b.handleConnect)
	mux.HandleFunc("POST /bridge/disconnect", b.handleDisconnect)
	mux.HandleFunc("POST /bridge/chat", b.handleChat)
	mux.HandleFunc("GET /bridge/status", b.handleStatus)
	mux.HandleFunc("GET /bridge/discover", b.handleDiscover)
	mux.HandleFunc("GET /bridge/rooms", b.handleRooms)
	mux.HandleFunc("POST /bridge/rooms/create", b.handleRoomCreate)
	mux.HandleFunc("POST /bridge/rooms/join", b.handleRoomJoin)
	mux.HandleFunc("POST /bridge/rooms/join-by-code", b.handleRoomJoinByCode)
	mux.HandleFunc("POST /bridge/rooms/leave", b.handleRoomLeave)
	mux.HandleFunc("POST /bridge/rooms/switch", b.handleRoomSwitch)
	mux.HandleFunc("POST /bridge/rooms/layout", b.handleRoomLayoutUpdate)
	mux.HandleFunc("POST /bridge/rooms/world", b.handleRoomWorldUpdate)
	mux.HandleFunc("POST /bridge/xr/world-sync", b.handleXRWorldSync)
	mux.HandleFunc("POST /bridge/world/subscribe", b.handleWorldSubscribe)
	mux.HandleFunc("POST /bridge/world/ensure", b.handleWorldEnsure)
	mux.HandleFunc("POST /bridge/browser/control", b.handleBrowserControl)
	mux.HandleFunc("POST /bridge/players/role", b.handlePlayerRoleUpdate)
	mux.HandleFunc("POST /bridge/seat/select", b.handleSeatSelect)
	mux.HandleFunc("POST /bridge/uploads/cancel", b.handleCancelUpload)
	mux.HandleFunc("POST /bridge/avatar/upload", b.handleAvatarUpload)
	mux.HandleFunc("POST /bridge/avatar/restore", b.handleAvatarRestore)
	mux.HandleFunc("GET /bridge/avatar/local/{hash}/thumbnail", b.handleAvatarLocalThumbnailGet)
	mux.HandleFunc("GET /bridge/avatar/local/{hash}", b.handleAvatarLocalGet)
	mux.HandleFunc("GET /bridge/avatar/{hash}", b.handleAvatarGet)
	mux.HandleFunc("GET /bridge/pointer-lock", b.handlePointerLockGet)
	mux.HandleFunc("POST /bridge/pointer-lock", b.handlePointerLockSet)
	mux.HandleFunc("/bridge/ws", b.handleWS)

	srv := &http.Server{
		Handler:           withLoopbackCORS(b.withAuthToken(mux)),
		ReadHeaderTimeout: 5 * time.Second,
	}

	b.mu.Lock()
	b.listener = ln
	b.httpSrv = srv
	b.addr = ln.Addr().String()
	b.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "local bridge stopped: %v\n", err)
		}
	}()

	if b.isBotActive() && b.botGateway != nil {
		if _, err := b.botGateway.Start(b.effectiveBotListenAddr()); err != nil {
			_ = srv.Close()
			return "", err
		}
		b.botAudio.Start()
		cfg := b.botConfigCopy()
		if cfg.AsrEnabled && b.botASR != nil {
			_ = b.botASR.Start(cfg)
		}
		if cfg.VmcUdpEnabled {
			if _, err := b.botVMC.Start(cfg.VmcUdpAddr); err != nil {
				if b.botASR != nil {
					b.botASR.Stop()
				}
				_ = b.botGateway.Stop()
				b.botAudio.Stop()
				_ = srv.Close()
				return "", err
			}
		}
	}

	if b.embedded != nil {
		embCfg := b.embedded.Status().Config
		if embCfg.AutoStart {
			b.cfgMu.Lock()
			hostUUID := b.activeUUID
			b.cfgMu.Unlock()
			if _, startErr := b.embedded.Start(embCfg, hostUUID); startErr != nil {
				fmt.Fprintf(os.Stderr, "auto-start embedded server failed: %v\n", startErr)
			}
		}
	}

	if b.multiMgr != nil {
		b.multiMgr.Start()
	}

	return b.addr, nil
}

func (b *localBridge) Stop() {
	if b.pointerLock != nil {
		b.pointerLock.Close()
	}
	if b.botVMC != nil {
		_ = b.botVMC.Stop()
	}
	if b.botASR != nil {
		b.botASR.Stop()
	}
	if b.botAudio != nil {
		b.botAudio.Stop()
	}
	if b.botGateway != nil {
		_ = b.botGateway.Stop()
	}
	if b.multiMgr != nil {
		b.multiMgr.Stop()
	}
	b.client.Disconnect()
	if b.embedded != nil {
		_ = b.embedded.Stop()
	}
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

type profileView struct {
	UUID            string `json:"uuid"`
	Name            string `json:"name"`
	LastServerAddr  string `json:"lastServerAddr"`
	AvatarModelID   string `json:"avatarModelId,omitempty"`
	AvatarAlias     string `json:"avatarAlias,omitempty"`
	AvatarPlainHash string `json:"avatarPlainHash,omitempty"`
	AvatarFileName  string `json:"avatarFileName,omitempty"`
	HasCachedAvatar bool   `json:"hasCachedAvatar"`
	UpdatedAt       int64  `json:"updatedAt,omitempty"`
}

type modelView struct {
	ID         string `json:"id"`
	Alias      string `json:"alias"`
	FileName   string `json:"fileName"`
	SourcePath string `json:"sourcePath,omitempty"`
	PlainHash  string `json:"plainHash"`
	FileSize   int64  `json:"fileSize,omitempty"`
	AddedAt    int64  `json:"addedAt,omitempty"`
	Available  bool   `json:"available"`
}

func (b *localBridge) modelAvailable(m clientcore.SavedModel) bool {
	if m.SourcePath != "" {
		if info, err := os.Stat(m.SourcePath); err == nil && !info.IsDir() {
			return true
		}
	}
	if cache := b.client.AvatarCache(); cache != nil && m.PlainHash != "" {
		return cache.HasLocal(m.PlainHash)
	}
	return false
}

func (b *localBridge) readModelBytes(store clientcore.ClientProfileStore, modelID, plainHash string) ([]byte, string, error) {
	var m clientcore.SavedModel
	found := false
	if modelID != "" {
		if idx := store.FindModelIndex(modelID); idx >= 0 {
			m = store.Models[idx]
			found = true
		}
	}
	if !found && plainHash != "" {
		if idx := store.FindModelByPlainHash(plainHash); idx >= 0 {
			m = store.Models[idx]
			found = true
		}
	}
	cache := b.client.AvatarCache()
	if cache != nil {
		data, err := cache.ReadPlainByPathOrHash(plainHash, m.SourcePath)
		if err == nil {
			name := m.FileName
			if name == "" {
				name = "avatar.vrm"
			}
			return data, name, nil
		}
	}
	return nil, "", os.ErrNotExist
}

func (b *localBridge) loadStoreLocked() clientcore.ClientProfileStore {
	store, err := clientcore.LoadOrCreateProfileStore(b.configPath)
	if err != nil {
		store = clientcore.ClientProfileStore{}
		store.Normalize()
	}
	return store
}

func (b *localBridge) buildStoreResponseLocked(store clientcore.ClientProfileStore) map[string]any {
	// Keep this window's selected profile UUID if it still exists; otherwise fall back to store.ActiveUUID.
	if store.FindIndex(b.activeUUID) < 0 {
		b.activeUUID = store.ActiveUUID
	}
	modelViews := make([]modelView, 0, len(store.Models))
	modelAliasMap := make(map[string]string, len(store.Models))
	modelAvailMap := make(map[string]bool, len(store.Models))
	for _, m := range store.Models {
		avail := b.modelAvailable(m)
		modelViews = append(modelViews, modelView{
			ID:         m.ID,
			Alias:      m.Alias,
			FileName:   m.FileName,
			SourcePath: m.SourcePath,
			PlainHash:  m.PlainHash,
			FileSize:   m.FileSize,
			AddedAt:    m.AddedAt,
			Available:  avail,
		})
		modelAliasMap[m.ID] = m.Alias
		modelAvailMap[m.ID] = avail
	}

	views := make([]profileView, 0, len(store.Profiles))
	for _, p := range store.Profiles {
		hasCached := false
		if p.AvatarModelID != "" && modelAvailMap[p.AvatarModelID] {
			hasCached = true
		} else if p.AvatarPlainHash != "" {
			if cache := b.client.AvatarCache(); cache != nil {
				hasCached = cache.HasPlainAccessible(p.AvatarPlainHash)
			}
		}
		views = append(views, profileView{
			UUID:            p.UUID,
			Name:            p.Name,
			LastServerAddr:  p.LastServerAddr,
			AvatarModelID:   p.AvatarModelID,
			AvatarAlias:     modelAliasMap[p.AvatarModelID],
			AvatarPlainHash: p.AvatarPlainHash,
			AvatarFileName:  p.AvatarFileName,
			HasCachedAvatar: hasCached,
			UpdatedAt:       p.UpdatedAt,
		})
	}
	servers := store.Servers
	if servers == nil {
		servers = []clientcore.SavedServer{}
	}
	friends := store.Friends
	if friends == nil {
		friends = []clientcore.FriendEntry{}
	}
	return map[string]any{
		"activeUuid": b.activeUUID,
		"profiles":   views,
		"models":     modelViews,
		"servers":    servers,
		"friends":    friends,
		"cameraMode": clientcore.NormalizeCameraMode(store.CameraMode),
	}
}

func (b *localBridge) handleProfilesGet(w http.ResponseWriter, r *http.Request) {
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleProfileSelect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UUID string `json:"uuid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	p, ok := store.SelectProfile(req.UUID)
	if !ok {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "profile not found"})
		return
	}
	b.activeUUID = p.UUID
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	if b.multiMgr != nil {
		b.multiMgr.OnProfileChanged()
	}
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleProfileCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if !validateBridgeName(w, moderation.Nickname, req.Name) {
		return
	}
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	created := store.CreateProfile(req.Name)
	b.activeUUID = created.UUID
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	if b.multiMgr != nil {
		b.multiMgr.OnProfileChanged()
	}
	writeBridgeJSON(w, http.StatusCreated, resp)
}

func (b *localBridge) handleProfileUpdate(w http.ResponseWriter, r *http.Request) {
	targetUUID := protocol.NormalizeUUID(r.PathValue("uuid"))
	var req struct {
		Name           *string `json:"name"`
		LastServerAddr *string `json:"lastServerAddr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}

	if req.Name != nil && !validateBridgeName(w, moderation.Nickname, *req.Name) {
		return
	}
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	idx := store.FindIndex(targetUUID)
	if idx < 0 {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "profile not found"})
		return
	}
	p := store.Profiles[idx]
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		p.Name = strings.TrimSpace(*req.Name)
	}
	if req.LastServerAddr != nil && strings.TrimSpace(*req.LastServerAddr) != "" {
		p.LastServerAddr = strings.TrimSpace(*req.LastServerAddr)
	}
	store.UpsertProfile(p)
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	if b.multiMgr != nil {
		b.multiMgr.OnProfileChanged()
	}
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handlePreferencesUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CameraMode *string `json:"cameraMode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	if req.CameraMode != nil {
		store.CameraMode = clientcore.NormalizeCameraMode(*req.CameraMode)
	}
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleProfileDelete(w http.ResponseWriter, r *http.Request) {
	targetUUID := protocol.NormalizeUUID(r.PathValue("uuid"))
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	if !store.DeleteProfile(targetUUID) {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "profile not found"})
		return
	}
	if b.activeUUID == targetUUID {
		b.activeUUID = store.ActiveUUID
	}
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	if b.multiMgr != nil {
		b.multiMgr.OnProfileChanged()
	}
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleProfileAvatarSave(w http.ResponseWriter, r *http.Request) {
	const maxUploadBytes = 100 * 1024 * 1024
	targetUUID := protocol.NormalizeUUID(r.PathValue("uuid"))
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

	plainHash, err := b.client.SaveLocalPlainAvatar(data)
	if err != nil {
		writeBridgeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	savedModel := store.UpsertModel(clientcore.SavedModel{
		FileName:  fileName,
		PlainHash: plainHash,
		FileSize:  int64(len(data)),
	})
	idx := store.FindIndex(targetUUID)
	if idx < 0 {
		idx = store.FindIndex(b.activeUUID)
	}
	if idx >= 0 {
		p := store.Profiles[idx]
		p.AvatarModelID = savedModel.ID
		p.AvatarPlainHash = plainHash
		p.AvatarFileName = fileName
		store.UpsertProfile(p)
	}
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()

	resp["plainHash"] = plainHash
	resp["modelId"] = savedModel.ID
	resp["fileName"] = fileName
	resp["size"] = len(data)
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleProfileAvatarClear(w http.ResponseWriter, r *http.Request) {
	targetUUID := protocol.NormalizeUUID(r.PathValue("uuid"))
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	if idx := store.FindIndex(targetUUID); idx >= 0 {
		p := store.Profiles[idx]
		p.AvatarModelID = ""
		p.AvatarPlainHash = ""
		p.AvatarFileName = ""
		store.UpsertProfile(p)
		_ = clientcore.SaveProfileStore(b.configPath, store)
	}
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleModelsGet(w http.ResponseWriter, r *http.Request) {
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleModelsPick(w http.ResponseWriter, r *http.Request) {
	picker := b.getFilePicker()
	if picker == nil {
		writeBridgeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "native file picker unavailable in headless bridge mode",
		})
		return
	}
	paths, err := picker.PickVRMFiles("选择 VRM 模型添加到模型库（保留原位置不复制）", true)
	if err != nil {
		writeBridgeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if len(paths) == 0 {
		b.cfgMu.Lock()
		store := b.loadStoreLocked()
		resp := b.buildStoreResponseLocked(store)
		b.cfgMu.Unlock()
		resp["canceled"] = true
		resp["addedCount"] = 0
		writeBridgeJSON(w, http.StatusOK, resp)
		return
	}

	resp := b.addModelPaths(paths)
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleModelsAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Paths) == 0 {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "paths is required"})
		return
	}
	resp := b.addModelPaths(req.Paths)
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) addModelPaths(paths []string) map[string]any {
	const maxModelBytes = 100 * 1024 * 1024

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	addedCount := 0
	var skipped []string
	cache := b.client.AvatarCache()

	for _, rawPath := range paths {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			continue
		}
		info, statErr := os.Stat(p)
		if statErr != nil || info.IsDir() {
			skipped = append(skipped, filepath.Base(p)+": 无法读取文件")
			continue
		}
		if info.Size() > maxModelBytes {
			skipped = append(skipped, filepath.Base(p)+": 超过 100MB 限制")
			continue
		}
		data, readErr := os.ReadFile(p)
		if readErr != nil {
			skipped = append(skipped, filepath.Base(p)+": 读取失败")
			continue
		}
		plainHash := clientcore.ComputeSHA256(data)
		fileName := filepath.Base(p)
		store.UpsertModel(clientcore.SavedModel{
			Alias:      clientcore.DefaultModelAlias(fileName),
			FileName:   fileName,
			SourcePath: p,
			PlainHash:  plainHash,
			FileSize:   info.Size(),
		})
		if cache != nil {
			cache.RegisterExternalPath(plainHash, p)
		}
		addedCount++
	}
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()

	resp["canceled"] = false
	resp["addedCount"] = addedCount
	if len(skipped) > 0 {
		resp["skipped"] = skipped
	}
	return resp
}

func (b *localBridge) handleModelImport(w http.ResponseWriter, r *http.Request) {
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
	plainHash, err := b.client.SaveLocalPlainAvatar(data)
	if err != nil {
		writeBridgeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	saved := store.UpsertModel(clientcore.SavedModel{
		Alias:     clientcore.DefaultModelAlias(fileName),
		FileName:  fileName,
		PlainHash: plainHash,
		FileSize:  int64(len(data)),
	})
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()

	resp["modelId"] = saved.ID
	resp["plainHash"] = plainHash
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleModelRename(w http.ResponseWriter, r *http.Request) {
	id := protocol.NormalizeUUID(r.PathValue("id"))
	var req struct {
		Alias string `json:"alias"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	if _, ok := store.RenameModel(id, req.Alias); !ok {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "model not found"})
		return
	}
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleModelRelocate(w http.ResponseWriter, r *http.Request) {
	const maxModelBytes = 100 * 1024 * 1024
	id := protocol.NormalizeUUID(r.PathValue("id"))

	var req struct {
		Path string `json:"path"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}
	}

	p := strings.TrimSpace(req.Path)
	if p == "" {
		picker := b.getFilePicker()
		if picker == nil {
			writeBridgeJSON(w, http.StatusNotImplemented, map[string]string{
				"error": "path is required in headless bridge mode",
			})
			return
		}
		paths, err := picker.PickVRMFiles("重新定位本地 VRM 模型文件", false)
		if err != nil {
			writeBridgeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if len(paths) == 0 {
			b.cfgMu.Lock()
			store := b.loadStoreLocked()
			resp := b.buildStoreResponseLocked(store)
			b.cfgMu.Unlock()
			resp["canceled"] = true
			writeBridgeJSON(w, http.StatusOK, resp)
			return
		}
		p = paths[0]
	}
	info, statErr := os.Stat(p)
	if statErr != nil || info.IsDir() {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法读取所选文件"})
		return
	}
	if info.Size() > maxModelBytes {
		writeBridgeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "vrm file exceeds 100MB limit"})
		return
	}
	data, readErr := os.ReadFile(p)
	if readErr != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": readErr.Error()})
		return
	}
	plainHash := clientcore.ComputeSHA256(data)
	fileName := filepath.Base(p)

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	updated, ok := store.RelocateModel(id, p, fileName, plainHash, info.Size())
	if !ok {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "model not found"})
		return
	}
	if cache := b.client.AvatarCache(); cache != nil {
		cache.RegisterExternalPath(updated.PlainHash, updated.SourcePath)
	}
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()

	resp["canceled"] = false
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleModelRemove(w http.ResponseWriter, r *http.Request) {
	id := protocol.NormalizeUUID(r.PathValue("id"))
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	removed, ok := store.RemoveModel(id)
	if !ok {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "model not found"})
		return
	}
	_ = clientcore.SaveProfileStore(b.configPath, store)
	if cache := b.client.AvatarCache(); cache != nil && removed.SourcePath != "" {
		// Remove only from in-memory index; NEVER delete the user's file on disk.
		cache.UnindexExternalPath(removed.SourcePath)
	}
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleModelSelect(w http.ResponseWriter, r *http.Request) {
	id := protocol.NormalizeUUID(r.PathValue("id"))
	wearNow := r.URL.Query().Get("wear") == "1" || r.URL.Query().Get("wear") == "true"

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	mIdx := store.FindModelIndex(id)
	if mIdx < 0 {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "model not found"})
		return
	}
	m := store.Models[mIdx]
	data, _, readErr := b.readModelBytes(store, m.ID, m.PlainHash)
	if readErr != nil {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "原模型文件已缺失，请先重新定位或移除"})
		return
	}
	if m.SourcePath != "" {
		if cache := b.client.AvatarCache(); cache != nil {
			cache.RegisterExternalPath(m.PlainHash, m.SourcePath)
		}
	}
	if idx := store.FindIndex(b.activeUUID); idx >= 0 {
		p := store.Profiles[idx]
		p.AvatarModelID = m.ID
		p.AvatarPlainHash = m.PlainHash
		p.AvatarFileName = m.FileName
		store.UpsertProfile(p)
		_ = clientcore.SaveProfileStore(b.configPath, store)
	}
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()

	if cl := b.activeClient(); wearNow && cl != nil && cl.IsConnected() && cl.InRoom() {
		hash, uploaded, upErr := cl.UploadAndAnnounceAvatar(r.Context(), data, m.FileName)
		if upErr != nil {
			writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": upErr.Error()})
			return
		}
		resp["hash"] = hash
		resp["uploaded"] = uploaded
	}
	resp["plainHash"] = m.PlainHash
	resp["modelId"] = m.ID
	resp["alias"] = m.Alias
	resp["fileName"] = m.FileName
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleServersGet(w http.ResponseWriter, r *http.Request) {
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleServerCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		Host        string `json:"host"`
		Port        int    `json:"port"`
		Password    string `json:"password"`
		AutoConnect *bool  `json:"autoConnect"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if strings.TrimSpace(req.Host) == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "服务器地址不能为空"})
		return
	}

	autoConn := true
	if req.AutoConnect != nil {
		autoConn = *req.AutoConnect
	}

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	saved := store.UpsertServer(clientcore.SavedServer{
		Name:        req.Name,
		Host:        req.Host,
		Port:        req.Port,
		Password:    req.Password,
		AutoConnect: autoConn,
	})
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	if b.multiMgr != nil {
		b.multiMgr.SyncFromStore()
	}
	resp["server"] = saved
	writeBridgeJSON(w, http.StatusCreated, resp)
}

func (b *localBridge) handleServerUpdate(w http.ResponseWriter, r *http.Request) {
	id := protocol.NormalizeUUID(r.PathValue("id"))
	var req struct {
		Name        string  `json:"name"`
		Host        string  `json:"host"`
		Port        int     `json:"port"`
		Password    *string `json:"password"`
		AutoConnect *bool   `json:"autoConnect"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	// Packaged servers only allow a local auto-connect preference. The
	// address and password must never be copied into the editable list.
	if strings.HasPrefix(id, "public-") && req.Host == "" && req.AutoConnect != nil {
		for _, srv := range b.publicServers {
			if srv.ID != id {
				continue
			}
			b.cfgMu.Lock()
			store := b.loadStoreLocked()
			disabled := store.DisabledPublicServers
			if i := slices.Index(disabled, id); i >= 0 {
				if *req.AutoConnect {
					store.DisabledPublicServers = slices.Delete(disabled, i, i+1)
				}
			} else if !*req.AutoConnect {
				store.DisabledPublicServers = append(disabled, id)
			}
			if err := clientcore.SaveProfileStore(b.configPath, store); err != nil {
				b.cfgMu.Unlock()
				writeBridgeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法保存自动连接设置"})
				return
			}
			resp := b.buildStoreResponseLocked(store)
			b.cfgMu.Unlock()
			if b.multiMgr != nil {
				b.multiMgr.SyncFromStore()
			}
			writeBridgeJSON(w, http.StatusOK, resp)
			return
		}
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "public server not found"})
		return
	}
	if strings.TrimSpace(req.Host) == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "服务器地址不能为空"})
		return
	}

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	idx := store.FindServerIndex(id)
	if idx < 0 {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "server not found"})
		return
	}
	existing := store.Servers[idx]
	pwd := existing.Password
	if req.Password != nil {
		pwd = *req.Password
	}
	autoConn := existing.AutoConnect
	if req.AutoConnect != nil {
		autoConn = *req.AutoConnect
	}
	saved := store.UpsertServer(clientcore.SavedServer{
		ID:          id,
		Name:        req.Name,
		Host:        req.Host,
		Port:        req.Port,
		Password:    pwd,
		AutoConnect: autoConn,
	})
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	if b.multiMgr != nil {
		b.multiMgr.SyncFromStore()
	}
	resp["server"] = saved
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleServerDelete(w http.ResponseWriter, r *http.Request) {
	id := protocol.NormalizeUUID(r.PathValue("id"))
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	if !store.DeleteServer(id) {
		b.cfgMu.Unlock()
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "server not found"})
		return
	}
	_ = clientcore.SaveProfileStore(b.configPath, store)
	resp := b.buildStoreResponseLocked(store)
	b.cfgMu.Unlock()
	if b.multiMgr != nil {
		b.multiMgr.SyncFromStore()
	}
	writeBridgeJSON(w, http.StatusOK, resp)
}

type serverPingTarget struct {
	ID   string `json:"id"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

type serverPingResult struct {
	ID              string `json:"id"`
	Online          bool   `json:"online"`
	RTTMs           int64  `json:"rttMs"`
	ServerName      string `json:"serverName,omitempty"`
	Version         string `json:"version,omitempty"`
	PasswordEnabled bool   `json:"passwordEnabled"`
	OnlinePlayers   int    `json:"onlinePlayers"`
	Error           string `json:"error,omitempty"`
}

func buildHealthURL(host string, port int) string {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		trimmed = "127.0.0.1"
	}
	if port < 1 || port > 65535 {
		port = 25545
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		if u, err := url.Parse(trimmed); err == nil {
			if u.Port() == "" {
				u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
			}
			u.Path = "/api/v1/health"
			u.RawQuery = ""
			return u.String()
		}
	}
	cleanHost := strings.Trim(trimmed, "[]")
	return "http://" + net.JoinHostPort(cleanHost, strconv.Itoa(port)) + "/api/v1/health"
}

func (b *localBridge) handleServersPing(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Targets []serverPingTarget `json:"targets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}

	results := make([]serverPingResult, len(req.Targets))
	httpClient := clientcore.NewServerHTTPClient(1500 * time.Millisecond)

	var wg sync.WaitGroup
	for i, target := range req.Targets {
		wg.Add(1)
		go func(idx int, t serverPingTarget) {
			defer wg.Done()
			res := serverPingResult{ID: t.ID}
			targetURL := buildHealthURL(t.Host, t.Port)
			pCtx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
			defer cancel()

			httpReq, err := http.NewRequestWithContext(pCtx, http.MethodGet, targetURL, nil)
			if err != nil {
				res.Error = err.Error()
				results[idx] = res
				return
			}
			start := time.Now()
			httpResp, err := httpClient.Do(httpReq)
			if err != nil {
				res.Error = err.Error()
				results[idx] = res
				return
			}
			defer httpResp.Body.Close()

			rtt := time.Since(start).Milliseconds()
			if rtt < 1 {
				rtt = 1
			}
			if httpResp.StatusCode != http.StatusOK {
				res.Error = fmt.Sprintf("HTTP %d", httpResp.StatusCode)
				results[idx] = res
				return
			}
			var health protocol.HealthResponse
			if err := json.NewDecoder(io.LimitReader(httpResp.Body, 64*1024)).Decode(&health); err != nil {
				res.Error = "invalid health json"
				results[idx] = res
				return
			}
			res.Online = true
			res.RTTMs = rtt
			res.ServerName = health.ServerName
			res.Version = health.Version
			res.PasswordEnabled = health.PasswordEnabled
			res.OnlinePlayers = health.OnlinePlayers
			results[idx] = res
		}(i, target)
	}
	wg.Wait()

	writeBridgeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func decodeEmbeddedConfigOverlay(raw []byte, dst *clientcore.EmbeddedServerConfig) error {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return errors.New("invalid embedded config json")
	}
	for k, v := range m {
		switch k {
		case "serverName":
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid serverName")
			}
			dst.ServerName = s
		case "port":
			f, ok := v.(float64)
			if !ok {
				return fmt.Errorf("invalid port")
			}
			dst.Port = int(math.Round(f))
		case "maxPlayers":
			f, ok := v.(float64)
			if !ok {
				return fmt.Errorf("invalid maxPlayers")
			}
			dst.MaxPlayers = int(math.Round(f))
		case "defaultRoomLayout":
			f, ok := v.(float64)
			if !ok {
				return fmt.Errorf("invalid defaultRoomLayout")
			}
			dst.DefaultRoomLayout = protocol.RoomLayoutType(int(math.Round(f)))
		case "roomPassword":
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid roomPassword")
			}
			dst.RoomPassword = s
		case "adminPassword":
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("invalid adminPassword")
			}
			dst.AdminPassword = s
		case "voiceMaxDistance":
			f, ok := v.(float64)
			if !ok {
				return fmt.Errorf("invalid voiceMaxDistance")
			}
			dst.VoiceMaxDistance = float32(f)
		case "enableLanDiscovery":
			b, ok := v.(bool)
			if !ok {
				return fmt.Errorf("invalid enableLanDiscovery")
			}
			dst.EnableLANDiscovery = b
		case "autoStart":
			b, ok := v.(bool)
			if !ok {
				return fmt.Errorf("invalid autoStart")
			}
			dst.AutoStart = b
		case "avatarCacheTtlDays":
			f, ok := v.(float64)
			if !ok {
				return fmt.Errorf("invalid avatarCacheTtlDays")
			}
			dst.AvatarCacheTTLDays = int(math.Round(f))
		}
	}
	return nil
}

func (b *localBridge) handleEmbeddedServerStatus(w http.ResponseWriter, r *http.Request) {
	writeBridgeJSON(w, http.StatusOK, b.embedded.Status())
}

func (b *localBridge) handleEmbeddedServerConfig(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	cfg := b.embedded.Status().Config
	if err := decodeEmbeddedConfigOverlay(raw, &cfg); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	cfg.Normalize()
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	cfgCopy := cfg
	store.EmbeddedServer = &cfgCopy
	_ = clientcore.SaveProfileStore(b.configPath, store)
	b.cfgMu.Unlock()

	b.embedded.SetConfig(cfg)
	status := b.embedded.Status()
	b.emitEvent("embedded_status_updated", status)
	writeBridgeJSON(w, http.StatusOK, status)
}

func (b *localBridge) handleEmbeddedServerStart(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	cfg := b.embedded.Status().Config
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := decodeEmbeddedConfigOverlay(raw, &cfg); err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
			return
		}
	}
	cfg.Normalize()

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	cfgCopy := cfg
	store.EmbeddedServer = &cfgCopy
	_ = clientcore.SaveProfileStore(b.configPath, store)
	hostUUID := b.activeUUID
	b.cfgMu.Unlock()

	status, err := b.embedded.Start(cfg, hostUUID)
	if err != nil {
		b.emitEvent("embedded_status_updated", status)
		writeBridgeJSON(w, http.StatusBadRequest, map[string]any{
			"error":  err.Error(),
			"status": status,
		})
		return
	}
	if b.multiMgr != nil {
		b.multiMgr.SyncFromStore()
	}
	b.emitEvent("embedded_status_updated", status)
	writeBridgeJSON(w, http.StatusOK, status)
}

func (b *localBridge) handleEmbeddedServerStop(w http.ResponseWriter, r *http.Request) {
	if err := b.embedded.Stop(); err != nil {
		writeBridgeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if b.multiMgr != nil {
		b.multiMgr.SyncFromStore()
	}
	status := b.embedded.Status()
	b.emitEvent("embedded_status_updated", status)
	writeBridgeJSON(w, http.StatusOK, status)
}

func (b *localBridge) handleEmbeddedServerDemoWorld(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	var req EmbeddedDemoWorldSpec
	if err := json.Unmarshal(raw, &req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	status, err := b.embedded.SetDemoWorld(req)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]any{
			"error":  err.Error(),
			"status": status,
		})
		return
	}
	b.emitEvent("embedded_status_updated", status)
	writeBridgeJSON(w, http.StatusOK, status)
}

type connectRequest struct {
	ServerAddr string  `json:"serverAddr"`
	Name       string  `json:"name"`
	UUID       string  `json:"uuid,omitempty"`
	Password   string  `json:"password,omitempty"`
	RoomID     *uint32 `json:"roomId,omitempty"`
	ClientType *int    `json:"clientType,omitempty"`
}

func (b *localBridge) isBotActive() bool {
	b.botMu.RLock()
	defer b.botMu.RUnlock()
	return b.botActive
}

func (b *localBridge) effectiveClientType() protocol.ClientType {
	if b.isBotActive() {
		return protocol.ClientTypeHeadless
	}
	if b.edition == "quest" {
		return protocol.ClientTypeXR
	}
	return protocol.ClientTypeDesktop
}

func (b *localBridge) effectiveBotListenAddr() string {
	b.botMu.RLock()
	defer b.botMu.RUnlock()
	if b.botAPIAddrOverride != "" {
		return b.botAPIAddrOverride
	}
	return b.botConfig.ListenAddr
}

func (b *localBridge) botAuthToken() string {
	b.botMu.RLock()
	defer b.botMu.RUnlock()
	return b.botConfig.AuthToken
}

func (b *localBridge) botConfigCopy() clientcore.BotConfig {
	b.botMu.RLock()
	defer b.botMu.RUnlock()
	return b.botConfig
}

func (b *localBridge) forwardExternalVMC(rawOSC []byte) {
	if !isValidVMCPacket(rawOSC) {
		return
	}
	frame := protocol.EncodeBinaryFrame(protocol.BinaryHeader{
		Version:  protocol.ProtocolVersion,
		MsgType:  protocol.MsgVMCOSC,
		Flags:    flagBridgeExternalVMC,
		PlayerID: 0,
		SeqNum:   0,
	}, rawOSC)
	b.broadcastBinary(frame)
}

func (b *localBridge) botStatusSnapshot() botRuntimeStatus {
	b.wsMu.Lock()
	rpcReady := len(b.wsConns) > 0
	b.wsMu.Unlock()

	var boundAddr string
	if b.botGateway != nil {
		boundAddr = b.botGateway.Addr()
	}

	var asrStatus botASRStatus
	if b.botASR != nil {
		asrStatus = b.botASR.Status()
	}

	b.botMu.RLock()
	defer b.botMu.RUnlock()
	effAddr := b.botConfig.ListenAddr
	if b.botAPIAddrOverride != "" {
		effAddr = b.botAPIAddrOverride
	}
	if boundAddr != "" {
		effAddr = boundAddr
	}
	var autoCopy *botAutoConnect
	if b.autoConnect != nil {
		cp := *b.autoConnect
		autoCopy = &cp
	}
	return botRuntimeStatus{
		Edition:             b.edition,
		Active:              b.botActive,
		ManualTakeover:      b.botManualTakeover,
		Config:              b.botConfig,
		EffectiveListenAddr: effAddr,
		MCPURL:              fmt.Sprintf("http://%s/mcp", effAddr),
		RPCConnected:        rpcReady,
		AutoConnect:         autoCopy,
		ASR:                 asrStatus,
	}
}

func (b *localBridge) handleBotVrmaGet(w http.ResponseWriter, r *http.Request) {
	if b.botGateway == nil {
		http.Error(w, "bot gateway unavailable", http.StatusNotFound)
		return
	}
	ent, ok := b.botGateway.lookupTempVRMA(strings.TrimSpace(r.PathValue("token")))
	if !ok {
		http.Error(w, "vrma token not found", http.StatusNotFound)
		return
	}
	data, err := os.ReadFile(ent.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (b *localBridge) handleBotStatus(w http.ResponseWriter, r *http.Request) {
	writeBridgeJSON(w, http.StatusOK, b.botStatusSnapshot())
}

func (b *localBridge) handleBotConfigSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ListenAddr      *string  `json:"listenAddr"`
		AuthToken       *string  `json:"authToken"`
		VmcUdpEnabled   *bool    `json:"vmcUdpEnabled"`
		VmcUdpAddr      *string  `json:"vmcUdpAddr"`
		VmcBlendMode    *string  `json:"vmcBlendMode"`
		MuteOutputAudio *bool    `json:"muteOutputAudio"`
		LowPowerRender  *bool    `json:"lowPowerRender"`
		AsrEnabled      *bool    `json:"asrEnabled"`
		AsrWsUrl        *string  `json:"asrWsUrl"`
		AsrBinPath      *string  `json:"asrBinPath"`
		AsrModelDir     *string  `json:"asrModelDir"`
		AsrNumThreads   *int     `json:"asrNumThreads"`
		AsrVadSilenceMs *int     `json:"asrVadSilenceMs"`
		AsrVadThreshold *float64 `json:"asrVadThreshold"`
		AsrMinSpeechMs  *int     `json:"asrMinSpeechMs"`
		RegenerateToken bool     `json:"regenerateToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}

	b.botMu.Lock()
	prevCfg := b.botConfig
	cfg := b.botConfig
	if req.ListenAddr != nil {
		normAddr, err := validateLoopbackListenAddr(*req.ListenAddr)
		if err != nil {
			b.botMu.Unlock()
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		cfg.ListenAddr = normAddr
	}
	if req.AuthToken != nil {
		cfg.AuthToken = *req.AuthToken
	}
	if req.RegenerateToken {
		cfg.AuthToken = clientcore.GenerateBotAuthToken()
	}
	if req.VmcUdpEnabled != nil {
		cfg.VmcUdpEnabled = *req.VmcUdpEnabled
	}
	if req.VmcUdpAddr != nil {
		normVmcAddr, err := validateLoopbackListenAddr(*req.VmcUdpAddr)
		if err != nil {
			b.botMu.Unlock()
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		cfg.VmcUdpAddr = normVmcAddr
	}
	if req.VmcBlendMode != nil {
		cfg.VmcBlendMode = *req.VmcBlendMode
	}
	if req.MuteOutputAudio != nil {
		cfg.MuteOutputAudio = *req.MuteOutputAudio
	}
	if req.LowPowerRender != nil {
		cfg.LowPowerRender = *req.LowPowerRender
	}
	if req.AsrEnabled != nil {
		cfg.AsrEnabled = *req.AsrEnabled
	}
	if req.AsrWsUrl != nil {
		cfg.AsrWsUrl = *req.AsrWsUrl
	}
	if req.AsrBinPath != nil {
		cfg.AsrBinPath = *req.AsrBinPath
	}
	if req.AsrModelDir != nil {
		cfg.AsrModelDir = *req.AsrModelDir
	}
	if req.AsrNumThreads != nil {
		cfg.AsrNumThreads = *req.AsrNumThreads
	}
	if req.AsrVadSilenceMs != nil {
		cfg.AsrVadSilenceMs = *req.AsrVadSilenceMs
	}
	if req.AsrVadThreshold != nil {
		cfg.AsrVadThreshold = *req.AsrVadThreshold
	}
	if req.AsrMinSpeechMs != nil {
		cfg.AsrMinSpeechMs = *req.AsrMinSpeechMs
	}
	cfg.Normalize()
	if err := clientcore.SaveBotConfig(b.botConfigPath, cfg); err != nil {
		b.botMu.Unlock()
		writeBridgeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	b.botConfig = cfg
	active := b.botActive
	override := b.botAPIAddrOverride
	b.botMu.Unlock()

	if active && override == "" && cfg.ListenAddr != prevCfg.ListenAddr && b.botGateway != nil {
		_ = b.botGateway.Stop()
		if _, err := b.botGateway.Start(cfg.ListenAddr); err != nil {
			// Restore previous config & running listener so gateway isn't left broken
			b.botMu.Lock()
			b.botConfig = prevCfg
			_ = clientcore.SaveBotConfig(b.botConfigPath, prevCfg)
			b.botMu.Unlock()
			_, _ = b.botGateway.Start(prevCfg.ListenAddr)
			writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
	}

	if active && b.botVMC != nil {
		if !cfg.VmcUdpEnabled {
			_ = b.botVMC.Stop()
		} else if !prevCfg.VmcUdpEnabled || cfg.VmcUdpAddr != prevCfg.VmcUdpAddr || !b.botVMC.IsRunning() {
			_ = b.botVMC.Stop()
			if _, err := b.botVMC.Start(cfg.VmcUdpAddr); err != nil {
				b.botMu.Lock()
				b.botConfig = prevCfg
				_ = clientcore.SaveBotConfig(b.botConfigPath, prevCfg)
				b.botMu.Unlock()
				if prevCfg.VmcUdpEnabled {
					_, _ = b.botVMC.Start(prevCfg.VmcUdpAddr)
				}
				writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
		}
	}

	if b.botAudio != nil {
		b.botAudio.SetVADParams(
			cfg.AsrVadThreshold,
			time.Duration(cfg.AsrMinSpeechMs)*time.Millisecond,
			time.Duration(cfg.AsrVadSilenceMs)*time.Millisecond,
		)
	}
	if active && b.botASR != nil {
		needRestart := !cfg.AsrEnabled ||
			cfg.AsrEnabled != prevCfg.AsrEnabled ||
			cfg.AsrWsUrl != prevCfg.AsrWsUrl ||
			cfg.AsrBinPath != prevCfg.AsrBinPath ||
			cfg.AsrModelDir != prevCfg.AsrModelDir ||
			cfg.AsrNumThreads != prevCfg.AsrNumThreads ||
			cfg.AsrVadSilenceMs != prevCfg.AsrVadSilenceMs ||
			!b.botASR.IsRunning()
		if needRestart {
			_ = b.botASR.Reconfigure(cfg)
		} else {
			b.botASR.UpdateVADSettings(cfg)
		}
	}

	snap := b.botStatusSnapshot()
	b.emitEvent("bot_state_changed", snap)
	writeBridgeJSON(w, http.StatusOK, snap)
}

func (b *localBridge) handleBotToggle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Active bool `json:"active"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}

	if b.edition == "desktop" && req.Active {
		botBinName := "vrm-bot"
		if runtime.GOOS == "windows" {
			botBinName = "vrm-bot.exe"
		} else if runtime.GOOS == "darwin" {
			botBinName = "VRMLanBot.app / vrm-bot"
		}
		writeBridgeJSON(w, http.StatusForbidden, map[string]string{"error": "当前为普通桌面端，请运行独立 Bot 客户端 " + botBinName})
		return
	}
	if b.edition == "bot" && !req.Active {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "独立 Bot 端始终运行于 Bot 模式，不可关闭"})
		return
	}

	if req.Active {
		if b.botGateway != nil && !b.botGateway.IsRunning() {
			if _, err := b.botGateway.Start(b.effectiveBotListenAddr()); err != nil {
				writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
		}
		if b.botAudio != nil {
			b.botAudio.Start()
		}
		cfg := b.botConfigCopy()
		if cfg.AsrEnabled && b.botASR != nil {
			_ = b.botASR.Reconfigure(cfg)
		}
		if cfg.VmcUdpEnabled && b.botVMC != nil && !b.botVMC.IsRunning() {
			if _, err := b.botVMC.Start(cfg.VmcUdpAddr); err != nil {
				if b.botASR != nil {
					b.botASR.Stop()
				}
				_ = b.botGateway.Stop()
				if b.botAudio != nil {
					b.botAudio.Stop()
				}
				writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
		}
		b.botMu.Lock()
		b.botActive = true
		b.botMu.Unlock()
	} else {
		if b.botVMC != nil {
			_ = b.botVMC.Stop()
		}
		if b.botASR != nil {
			b.botASR.Stop()
		}
		if b.botAudio != nil {
			b.botAudio.Stop()
		}
		if b.botGateway != nil {
			_ = b.botGateway.Stop()
		}
		b.botMu.Lock()
		b.botActive = false
		b.botManualTakeover = false
		b.botMu.Unlock()
	}

	snap := b.botStatusSnapshot()
	b.emitEvent("bot_state_changed", snap)
	writeBridgeJSON(w, http.StatusOK, snap)
}

func (b *localBridge) handleBotTakeover(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ManualTakeover bool `json:"manualTakeover"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}

	b.botMu.Lock()
	if b.botActive {
		b.botManualTakeover = req.ManualTakeover
	} else {
		b.botManualTakeover = false
	}
	b.botMu.Unlock()

	snap := b.botStatusSnapshot()
	b.emitEvent("bot_state_changed", snap)
	writeBridgeJSON(w, http.StatusOK, snap)
}

// CallFrontendRPC invokes a method on the active WebView control channel and awaits its response.
func (b *localBridge) CallFrontendRPC(ctx context.Context, method string, params any) (json.RawMessage, error) {
	b.wsMu.Lock()
	var target *bridgeWS
	for c := range b.wsConns {
		target = c
		break
	}
	b.wsMu.Unlock()
	if target == nil {
		return nil, errors.New("frontend bridge control channel not connected")
	}

	reqID := fmt.Sprintf("rpc-%d", b.rpcSeq.Add(1))
	payloadBytes, err := json.Marshal(struct {
		Type      string `json:"type"`
		RequestID string `json:"requestId"`
		Method    string `json:"method"`
		Params    any    `json:"params,omitempty"`
	}{
		Type:      "rpc_req",
		RequestID: reqID,
		Method:    method,
		Params:    params,
	})
	if err != nil {
		return nil, err
	}

	ch := make(chan rpcResponse, 1)
	b.rpcMu.Lock()
	b.rpcPending[reqID] = ch
	b.rpcMu.Unlock()
	defer func() {
		b.rpcMu.Lock()
		delete(b.rpcPending, reqID)
		b.rpcMu.Unlock()
	}()

	target.sendText(payloadBytes)

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-target.done:
		return nil, errors.New("frontend bridge control channel closed")
	case resp := <-ch:
		if !resp.Ok {
			msg := strings.TrimSpace(resp.Error)
			if msg == "" {
				msg = "frontend rpc failed"
			}
			return nil, errors.New(msg)
		}
		return resp.Data, nil
	}
}

func (b *localBridge) handleConnect(w http.ResponseWriter, r *http.Request) {
	var req connectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	if !validateBridgeName(w, moderation.Nickname, req.Name) {
		return
	}
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	targetUUID := protocol.NormalizeUUID(req.UUID)
	if targetUUID == "" {
		targetUUID = b.activeUUID
	}
	idx := store.FindIndex(targetUUID)
	var profile clientcore.ClientProfile
	if idx >= 0 {
		profile = store.Profiles[idx]
	} else {
		profile = store.ActiveProfile()
	}
	if strings.TrimSpace(req.Name) != "" {
		profile.Name = strings.TrimSpace(req.Name)
	}
	if strings.TrimSpace(req.ServerAddr) != "" {
		profile.LastServerAddr = strings.TrimSpace(req.ServerAddr)
	}
	profile = store.UpsertProfile(profile)
	b.activeUUID = profile.UUID
	store.ActiveUUID = profile.UUID
	_ = clientcore.SaveProfileStore(b.configPath, store)
	b.cfgMu.Unlock()

	if b.embedded != nil {
		b.embedded.EnsureHostAdminForTarget(profile.LastServerAddr, profile.UUID)
	}
	if b.multiMgr != nil {
		b.multiMgr.DisconnectMatchingAddr(profile.LastServerAddr)
	}
	b.setActiveRoomClient(nil, "")

	roomID := protocol.LobbyRoomID
	if req.RoomID != nil {
		roomID = *req.RoomID
	}
	clientType := b.effectiveClientType()
	if req.ClientType != nil && !b.isBotActive() {
		ct := protocol.ClientType(*req.ClientType)
		if ct == protocol.ClientTypeXR || ct == protocol.ClientTypeDesktop {
			clientType = ct
		}
	}

	welcome, err := b.client.Connect(r.Context(), clientcore.ConnectOptions{
		ServerAddr: profile.LastServerAddr,
		UUID:       profile.UUID,
		Name:       profile.Name,
		ClientType: clientType,
		RoomID:     roomID,
		Password:   req.Password,
	})
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	resp := map[string]any{
		"playerId":       welcome.PlayerID,
		"uuid":           welcome.UUID,
		"clientType":     int(clientType),
		"isAdmin":        welcome.IsAdmin,
		"room":           welcome.Room,
		"seatIndex":      welcome.SeatIndex,
		"spawnTransform": welcome.SpawnTransform,
		"players":        welcome.Players,
		"encrypted":      b.client.IsEncrypted(),
	}
	if welcome.Browser != nil {
		resp["browser"] = welcome.Browser
		b.emitEvent("browser_state", *welcome.Browser)
	}
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleDiscover(w http.ResponseWriter, r *http.Request) {
	port := 25545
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
	rooms, err := b.activeClient().FetchRooms(r.Context())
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
	if err := b.activeClient().CreateRoomWithOptions(req.Name, req.MaxPlayers, req.LayoutType, req.WorldType, req.RoundRadius); err != nil {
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
	if err := b.activeClient().SwitchRoom(req.RoomID); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleSeatSelect(w http.ResponseWriter, r *http.Request) {
	var req protocol.SeatSelectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if err := b.activeClient().SelectSeat(req.SeatIndex); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleRoomLayoutUpdate(w http.ResponseWriter, r *http.Request) {
	var req protocol.RoomLayoutUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if err := b.activeClient().UpdateRoomLayoutWithRadius(req.LayoutType, req.RoundRadius); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleRoomWorldUpdate(w http.ResponseWriter, r *http.Request) {
	var req protocol.RoomWorldUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if err := b.activeClient().UpdateRoomWorld(req.Action, req.WorldType, req.WorldAssetHash); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleXRWorldSync(w http.ResponseWriter, r *http.Request) {
	var req protocol.XRWorldSyncData
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid xr_world_sync body"})
		return
	}
	if err := b.activeClient().SendXRWorldSync(req); err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleWorldSubscribe(w http.ResponseWriter, r *http.Request) {
	var req protocol.WorldSubscribeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if err := b.activeClient().SetWorldSubscribed(req.Subscribed); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleBrowserControl(w http.ResponseWriter, r *http.Request) {
	var req struct {
		protocol.BrowserControlRequest
		ServerID string `json:"serverId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid browser_control body"})
		return
	}
	b.activeClientMu.RLock()
	client, serverID := b.activeRoomClient, b.activeRoomSrvID
	b.activeClientMu.RUnlock()
	if client == nil {
		client = b.client
	}
	if req.ServerID != "" && req.ServerID != serverID {
		writeBridgeJSON(w, http.StatusConflict, map[string]string{"error": "room server changed"})
		return
	}
	if err := client.SendBrowserControl(req.BrowserControlRequest); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) cancelWorldEnsure() {
	b.worldMu.Lock()
	cancel := b.worldCancel
	b.worldCancel = nil
	b.worldSeq++
	b.worldMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (b *localBridge) handleWorldEnsure(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash string `json:"hash"`
		IV   string `json:"iv"`
		Size int64  `json:"size"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	hash := strings.ToLower(strings.TrimSpace(req.Hash))
	if hash == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "hash is required"})
		return
	}
	c := b.activeClient()
	if _, plainPath, hit, err := c.CheckLocalWorldGLB(hash, req.IV); err == nil && hit {
		b.cancelWorldEnsure()
		st, _ := os.Stat(plainPath)
		sz := int64(0)
		if st != nil {
			sz = st.Size()
		}
		b.emitEvent("world_asset_progress", clientcore.WorldAssetProgress{
			Hash:       hash,
			Phase:      "ready",
			BytesDone:  sz,
			BytesTotal: sz,
			Percent:    100,
			LocalPath:  plainPath,
			CacheHit:   true,
		})
		writeBridgeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"ready":     true,
			"cacheHit":  true,
			"localPath": plainPath,
			"hash":      hash,
		})
		return
	}

	b.worldMu.Lock()
	if b.worldCancel != nil {
		b.worldCancel()
	}
	dlCtx, cancel := context.WithCancel(context.Background())
	b.worldCancel = cancel
	b.worldSeq++
	mySeq := b.worldSeq
	b.worldMu.Unlock()

	go func(seq uint64) {
		defer func() {
			b.worldMu.Lock()
			if b.worldSeq == seq {
				b.worldCancel = nil
			}
			b.worldMu.Unlock()
			cancel()
		}()
		_, _, _ = c.EnsureWorldAsset(dlCtx, hash, req.IV, req.Size, func(p clientcore.WorldAssetProgress) {
			b.emitEvent("world_asset_progress", p)
		})
	}(mySeq)

	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"ready": false,
		"hash":  hash,
	})
}

func (b *localBridge) handlePlayerRoleUpdate(w http.ResponseWriter, r *http.Request) {
	var req protocol.PlayerRoleUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if err := b.activeClient().UpdatePlayerRole(req.PlayerID, req.UUID, req.IsAdmin); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleDisconnect(w http.ResponseWriter, r *http.Request) {
	b.cancelWorldEnsure()
	if b.multiMgr != nil && b.multiMgr.ActiveRoomServerID() != "" {
		if err := b.multiMgr.LeaveRoom(r.Context()); err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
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
	if err := b.activeClient().SendChat(req.Text); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleStatus(w http.ResponseWriter, r *http.Request) {
	cl := b.activeClient()
	srvID := ""
	if b.multiMgr != nil {
		srvID = b.multiMgr.ActiveRoomServerID()
	}
	inRoom := cl != nil && cl.IsConnected() && cl.InRoom()
	resp := map[string]any{
		"connected": inRoom,
		"inRoom":    inRoom,
		"isAdmin":   cl != nil && cl.IsAdmin(),
		"serverId":  srvID,
		"room":      cl.Room(),
		"playerId":  cl.PlayerID(),
		"uuid":      cl.PlayerUUID(),
		"rttMs":     cl.RTTMs(),
		"players":   cl.Players(),
	}
	if cl != nil {
		if bs := cl.BrowserState(); bs != nil {
			resp["browser"] = bs
		}
	}
	writeBridgeJSON(w, http.StatusOK, resp)
}

func (b *localBridge) handleCancelUpload(w http.ResponseWriter, r *http.Request) {
	serverID := r.URL.Query().Get("serverId")
	avatar := r.URL.Query().Get("stage") == "avatar"
	var cl *clientcore.Client
	if serverID == "" && avatar {
		cl = b.activeClient()
	} else if b.multiMgr != nil {
		b.multiMgr.mu.RLock()
		if mc := b.multiMgr.conns[serverID]; mc != nil {
			cl = mc.client
		}
		b.multiMgr.mu.RUnlock()
	}
	if cl == nil {
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "server not connected"})
		return
	}
	cl.CancelUpload(avatar)
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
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

	cl := b.activeClient()
	plainHash, saveErr := cl.SaveLocalPlainAvatar(data)
	if saveErr == nil && plainHash != "" {
		b.cfgMu.Lock()
		store := b.loadStoreLocked()
		savedModel := store.UpsertModel(clientcore.SavedModel{
			FileName:  fileName,
			PlainHash: plainHash,
			FileSize:  int64(len(data)),
		})
		if idx := store.FindIndex(b.activeUUID); idx >= 0 {
			p := store.Profiles[idx]
			p.AvatarModelID = savedModel.ID
			p.AvatarPlainHash = plainHash
			p.AvatarFileName = fileName
			store.UpsertProfile(p)
		}
		_ = clientcore.SaveProfileStore(b.configPath, store)
		b.cfgMu.Unlock()
	}

	hash, uploaded, err := cl.UploadAndAnnounceAvatar(r.Context(), data, fileName)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"hash":      hash,
		"plainHash": plainHash,
		"fileName":  fileName,
		"size":      len(data),
		"uploaded":  uploaded,
	})
}

func (b *localBridge) handleAvatarRestore(w http.ResponseWriter, r *http.Request) {
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	var modelID, plainHash, fileName string
	if idx := store.FindIndex(b.activeUUID); idx >= 0 {
		modelID = store.Profiles[idx].AvatarModelID
		plainHash = store.Profiles[idx].AvatarPlainHash
		fileName = store.Profiles[idx].AvatarFileName
	}
	data, foundName, err := b.readModelBytes(store, modelID, plainHash)
	b.cfgMu.Unlock()

	if plainHash == "" && modelID == "" {
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "no saved avatar"})
		return
	}
	if err != nil {
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "saved avatar cache missing"})
		return
	}
	if fileName == "" {
		fileName = foundName
	}
	if fileName == "" {
		fileName = "saved_avatar.vrm"
	}
	hash, uploaded, err := b.activeClient().UploadAndAnnounceAvatar(r.Context(), data, fileName)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"hash":      hash,
		"plainHash": plainHash,
		"fileName":  fileName,
		"size":      len(data),
		"uploaded":  uploaded,
	})
}

func (b *localBridge) handleAvatarLocalThumbnailGet(w http.ResponseWriter, r *http.Request) {
	plainHash := strings.ToLower(strings.TrimSpace(r.PathValue("hash")))
	if !clientcore.IsValidSHA256(plainHash) {
		http.Error(w, "invalid avatar hash", http.StatusBadRequest)
		return
	}

	b.thumbMu.RLock()
	cached, hit := b.thumbCache[plainHash]
	b.thumbMu.RUnlock()
	if hit {
		if cached.notFound {
			http.Error(w, "vrm thumbnail not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", cached.contentType)
		w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
		w.Header().Set("Content-Length", strconv.Itoa(len(cached.data)))
		_, _ = w.Write(cached.data)
		return
	}

	var sourcePath string
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	if idx := store.FindModelByPlainHash(plainHash); idx >= 0 {
		sourcePath = store.Models[idx].SourcePath
	}
	b.cfgMu.Unlock()

	cache := b.client.AvatarCache()
	if cache == nil {
		http.Error(w, "avatar cache unavailable", http.StatusNotFound)
		return
	}
	f, err := cache.OpenPlainByPathOrHash(plainHash, sourcePath)
	if err != nil {
		// Do not memoize missing VRM file as a permanent negative thumbnail entry,
		// so importing or relocating the model later works immediately.
		http.Error(w, "local avatar not found", http.StatusNotFound)
		return
	}
	imgBytes, contentType, ok := clientcore.ExtractVRMThumbnail(f)
	_ = f.Close()

	const maxThumbCacheEntries = 256
	b.thumbMu.Lock()
	if len(b.thumbCache) >= maxThumbCacheEntries {
		for k := range b.thumbCache {
			delete(b.thumbCache, k)
			break
		}
	}
	if !ok || len(imgBytes) == 0 {
		b.thumbCache[plainHash] = avatarThumbCacheEntry{notFound: true}
		b.thumbMu.Unlock()
		http.Error(w, "vrm thumbnail not found", http.StatusNotFound)
		return
	}
	b.thumbCache[plainHash] = avatarThumbCacheEntry{
		contentType: contentType,
		data:        imgBytes,
	}
	b.thumbMu.Unlock()

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	w.Header().Set("Content-Length", strconv.Itoa(len(imgBytes)))
	_, _ = w.Write(imgBytes)
}

func (b *localBridge) handleAvatarLocalGet(w http.ResponseWriter, r *http.Request) {
	plainHash := strings.ToLower(r.PathValue("hash"))
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	data, _, err := b.readModelBytes(store, "", plainHash)
	b.cfgMu.Unlock()
	if err != nil {
		http.Error(w, "local avatar not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (b *localBridge) handleAvatarGet(w http.ResponseWriter, r *http.Request) {
	hash := strings.ToLower(r.PathValue("hash"))
	encrypted := r.URL.Query().Get("encrypted") == "1" || r.URL.Query().Get("encrypted") == "true"
	iv := r.URL.Query().Get("iv")
	data, _, err := b.activeClient().GetAvatarBytes(r.Context(), hash, encrypted, iv)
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
		remaining := len(b.wsConns)
		b.wsMu.Unlock()
		if remaining == 0 {
			b.releaseNativePointerLock(false)
		}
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
		if mt == websocket.MessageBinary {
			if cl := b.activeClient(); cl != nil && cl.IsConnected() && cl.InRoom() {
				if hdr, payload, decErr := protocol.DecodeBinaryFrame(data); decErr == nil && hdr.MsgType == protocol.MsgTransform {
					if tf, tfErr := protocol.DecodeTransformPayload(payload); tfErr == nil {
						b.setLocalTransform(tf)
					}
				}
				_ = cl.SendRawBinary(data)
			}
			continue
		}
		if mt == websocket.MessageText {
			var msg struct {
				Type      string          `json:"type"`
				RequestID string          `json:"requestId"`
				Ok        bool            `json:"ok"`
				Data      json.RawMessage `json:"data"`
				Error     string          `json:"error"`
			}
			if err := json.Unmarshal(data, &msg); err == nil && msg.Type == "rpc_resp" && msg.RequestID != "" {
				b.rpcMu.Lock()
				ch, exists := b.rpcPending[msg.RequestID]
				if exists {
					delete(b.rpcPending, msg.RequestID)
				}
				b.rpcMu.Unlock()
				if exists {
					ch <- rpcResponse{
						Ok:    msg.Ok,
						Data:  msg.Data,
						Error: msg.Error,
					}
				}
			}
		}
	}
}

var errPointerLockWindowNotReady = errors.New("window not ready")

func (b *localBridge) withAuthToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b.authToken == "" || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		provided := strings.TrimSpace(r.Header.Get("X-Bridge-Token"))
		if provided == "" {
			provided = strings.TrimSpace(r.URL.Query().Get("token"))
		}
		if subtle.ConstantTimeCompare([]byte(provided), []byte(b.authToken)) != 1 {
			writeBridgeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (b *localBridge) handlePointerLockGet(w http.ResponseWriter, r *http.Request) {
	supported := b.pointerLock != nil && b.pointerLock.Supported()
	locked := b.pointerLock != nil && b.pointerLock.IsLocked()
	writeBridgeJSON(w, http.StatusOK, map[string]bool{
		"supported": supported,
		"locked":    locked,
	})
}

func (b *localBridge) handlePointerLockSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Locked bool `json:"locked"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	supported := b.pointerLock != nil && b.pointerLock.Supported()
	if !supported {
		writeBridgeJSON(w, http.StatusOK, map[string]any{
			"supported": false,
			"locked":    false,
		})
		return
	}
	if req.Locked {
		locked, err := b.pointerLock.LockBoundWindow()
		if errors.Is(err, errPointerLockWindowNotReady) {
			writeBridgeJSON(w, http.StatusConflict, map[string]any{
				"supported": true,
				"locked":    false,
				"error":     err.Error(),
			})
			return
		}
		if err != nil {
			writeBridgeJSON(w, http.StatusInternalServerError, map[string]any{
				"supported": true,
				"locked":    false,
				"error":     err.Error(),
			})
			return
		}
		writeBridgeJSON(w, http.StatusOK, map[string]bool{
			"supported": true,
			"locked":    locked,
		})
		return
	}
	b.pointerLock.Unlock(false)
	writeBridgeJSON(w, http.StatusOK, map[string]bool{
		"supported": true,
		"locked":    false,
	})
}

func withLoopbackCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Bridge-Token")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (b *localBridge) activeProfileUUID() string {
	b.cfgMu.Lock()
	defer b.cfgMu.Unlock()
	if b.activeUUID != "" {
		return b.activeUUID
	}
	return b.loadStoreLocked().ActiveUUID
}

func (b *localBridge) handleConnectionsGet(w http.ResponseWriter, r *http.Request) {
	if b.multiMgr == nil {
		writeBridgeJSON(w, http.StatusOK, map[string]any{
			"connections":        []serverConnView{},
			"activeRoomServerId": "",
		})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"connections":        b.multiMgr.SnapshotConnections(),
		"activeRoomServerId": b.multiMgr.ActiveRoomServerID(),
	})
}

func (b *localBridge) handleConnectionConnect(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if norm := protocol.NormalizeUUID(id); norm != "" {
		id = norm
	}
	var req struct {
		Password string `json:"password"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := b.multiMgr.ConnectServer(r.Context(), id, req.Password); err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]any{
			"error":       err.Error(),
			"connections": b.multiMgr.SnapshotConnections(),
		})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"connections":        b.multiMgr.SnapshotConnections(),
		"activeRoomServerId": b.multiMgr.ActiveRoomServerID(),
	})
}

func (b *localBridge) handleConnectionDisconnect(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if norm := protocol.NormalizeUUID(id); norm != "" {
		id = norm
	}
	if err := b.multiMgr.DisconnectServer(id); err != nil {
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"connections":        b.multiMgr.SnapshotConnections(),
		"activeRoomServerId": b.multiMgr.ActiveRoomServerID(),
	})
}

func (b *localBridge) handleServerRoomsGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if norm := protocol.NormalizeUUID(id); norm != "" {
		id = norm
	}
	rooms, err := b.multiMgr.RefreshServerRooms(r.Context(), id)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if rooms == nil {
		rooms = []protocol.RoomInfo{}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"serverId": id,
		"rooms":    rooms,
	})
}

func (b *localBridge) handleServerRoomCreate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if norm := protocol.NormalizeUUID(id); norm != "" {
		id = norm
	}
	var req LocalRoomCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if !validateBridgeName(w, moderation.Room, req.Name) {
		return
	}

	var created protocol.RoomInfo
	var err error
	hasLocalRawFiles := strings.TrimSpace(req.USDZPath) != "" || strings.TrimSpace(req.GLBPath) != "" || strings.TrimSpace(req.CoverPath) != ""
	if id == embeddedServerConnID && hasLocalRawFiles {
		if b.embedded == nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "本地内置服务器不可用"})
			return
		}
		created, err = b.embedded.CreateLocalRoom(req)
		if err == nil && b.multiMgr != nil {
			_, _ = b.multiMgr.RefreshServerRooms(r.Context(), id)
			_, _ = b.multiMgr.RefreshServerWorlds(r.Context(), id)
		}
	} else {
		if id != embeddedServerConnID && strings.TrimSpace(req.WorldID) == "" &&
			((req.WorldType != nil && *req.WorldType == protocol.WorldTypeUSD) ||
				strings.TrimSpace(req.USDZPath) != "" ||
				strings.TrimSpace(req.GLBPath) != "") {
			writeBridgeJSON(w, http.StatusForbidden, map[string]string{
				"error": "请先在世界管理中添加自定义 3D 世界，再选择对应世界创建房间",
			})
			return
		}
		var persPtr *bool
		if req.Persistent {
			p := true
			persPtr = &p
		}
		created, err = b.multiMgr.CreateServerRoom(r.Context(), id, protocol.RoomCreateRequest{
			WorldID:     strings.TrimSpace(req.WorldID),
			Name:        req.Name,
			Visibility:  req.Visibility,
			Persistent:  persPtr,
			MaxPlayers:  req.MaxPlayers,
			LayoutType:  req.LayoutType,
			RoundRadius: req.RoundRadius,
			WorldType:   req.WorldType,
		})
	}
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	rooms := []protocol.RoomInfo{}
	for _, c := range b.multiMgr.SnapshotConnections() {
		if c.ID == id {
			rooms = c.Rooms
			break
		}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"serverId": id,
		"room":     created,
		"rooms":    rooms,
	})
}

func normalizeBridgeServerID(raw string) string {
	id := strings.TrimSpace(raw)
	if norm := protocol.NormalizeUUID(id); norm != "" {
		return norm
	}
	return id
}

func roomAdminHTTPStatus(err error) int {
	switch {
	case errors.Is(err, servercore.ErrUSDWorldLocked),
		errors.Is(err, servercore.ErrAdminRequired),
		errors.Is(err, servercore.ErrBuiltInDemoRoomProtected):
		return http.StatusForbidden
	case errors.Is(err, servercore.ErrRoomNotFound):
		return http.StatusNotFound
	default:
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "not found") {
			return http.StatusNotFound
		}
		if strings.Contains(msg, "forbidden") || strings.Contains(msg, "locked") {
			return http.StatusForbidden
		}
		return http.StatusBadRequest
	}
}

func (b *localBridge) handleServerRoomDetailGet(w http.ResponseWriter, r *http.Request) {
	id := normalizeBridgeServerID(r.PathValue("id"))
	rid64, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("roomId")), 10, 32)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid roomId"})
		return
	}
	if id == embeddedServerConnID {
		if b.embedded == nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "本地内置服务器不可用"})
			return
		}
		snap, err := b.embedded.GetLocalRoom(uint32(rid64))
		if err != nil {
			writeBridgeJSON(w, roomAdminHTTPStatus(err), map[string]string{"error": err.Error()})
			return
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"serverId": id,
			"room":     snap,
		})
		return
	}
	if b.multiMgr == nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": "multi-server manager unavailable"})
		return
	}
	info, err := b.multiMgr.GetServerRoomInfo(r.Context(), id, uint32(rid64))
	if err != nil {
		writeBridgeJSON(w, roomAdminHTTPStatus(err), map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"serverId": id,
		"room":     info,
	})
}

func (b *localBridge) handleServerRoomUpdate(w http.ResponseWriter, r *http.Request) {
	id := normalizeBridgeServerID(r.PathValue("id"))
	rid64, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("roomId")), 10, 32)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid roomId"})
		return
	}
	var req LocalRoomUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if !validateBridgeName(w, moderation.Room, req.Name) {
		return
	}
	if (req.WorldType != nil && protocol.NormalizeRoomWorldType(*req.WorldType) == protocol.WorldTypeUSD) ||
		strings.TrimSpace(req.USDZPath) != "" ||
		strings.TrimSpace(req.GLBPath) != "" ||
		strings.TrimSpace(req.WorldAssetHash) != "" ||
		strings.TrimSpace(req.WorldGlbHash) != "" {
		writeBridgeJSON(w, http.StatusForbidden, map[string]string{"error": servercore.ErrUSDWorldLocked.Error()})
		return
	}

	if id == embeddedServerConnID {
		if b.embedded == nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "本地内置服务器不可用"})
			return
		}
		updated, err := b.embedded.UpdateLocalRoom(uint32(rid64), req)
		if err != nil {
			writeBridgeJSON(w, roomAdminHTTPStatus(err), map[string]string{"error": err.Error()})
			return
		}
		rooms := []protocol.RoomInfo{}
		if b.multiMgr != nil {
			if refreshed, rErr := b.multiMgr.RefreshServerRooms(r.Context(), id); rErr == nil && refreshed != nil {
				rooms = refreshed
			}
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"serverId": id,
			"room":     updated,
			"rooms":    rooms,
		})
		return
	}

	if b.multiMgr == nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": "multi-server manager unavailable"})
		return
	}
	updated, rooms, err := b.multiMgr.UpdateServerRoom(r.Context(), id, protocol.RoomUpdateRequest{
		RoomID:      uint32(rid64),
		Name:        strings.TrimSpace(req.Name),
		Visibility:  req.Visibility,
		MaxPlayers:  req.MaxPlayers,
		LayoutType:  req.LayoutType,
		RoundRadius: req.RoundRadius,
		WorldType:   req.WorldType,
	})
	if err != nil {
		writeBridgeJSON(w, roomAdminHTTPStatus(err), map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"serverId": id,
		"room":     updated,
		"rooms":    rooms,
	})
}

func (b *localBridge) handleServerRoomDelete(w http.ResponseWriter, r *http.Request) {
	id := normalizeBridgeServerID(r.PathValue("id"))
	rid64, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("roomId")), 10, 32)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid roomId"})
		return
	}
	if uint32(rid64) == protocol.LobbyRoomID {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "默认公共大厅不可删除"})
		return
	}

	if id == embeddedServerConnID {
		if b.embedded == nil {
			writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "本地内置服务器不可用"})
			return
		}
		if err := b.embedded.DeleteLocalRoom(uint32(rid64)); err != nil {
			writeBridgeJSON(w, roomAdminHTTPStatus(err), map[string]string{"error": err.Error()})
			return
		}
		rooms := []protocol.RoomInfo{}
		if b.multiMgr != nil {
			if refreshed, rErr := b.multiMgr.RefreshServerRooms(r.Context(), id); rErr == nil && refreshed != nil {
				rooms = refreshed
			}
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"serverId":      id,
			"deletedRoomId": uint32(rid64),
			"rooms":         rooms,
		})
		return
	}

	if b.multiMgr == nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": "multi-server manager unavailable"})
		return
	}
	rooms, err := b.multiMgr.DeleteServerRoom(r.Context(), id, uint32(rid64))
	if err != nil {
		writeBridgeJSON(w, roomAdminHTTPStatus(err), map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"serverId":      id,
		"deletedRoomId": uint32(rid64),
		"rooms":         rooms,
	})
}

func (b *localBridge) handleRoomJoin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServerID   string `json:"serverId"`
		RoomID     uint32 `json:"roomId"`
		ServerAddr string `json:"serverAddr"`
		Password   string `json:"password"`
		InviteCode string `json:"inviteCode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	var (
		res map[string]any
		err error
	)
	if strings.TrimSpace(req.InviteCode) != "" {
		res, err = b.multiMgr.JoinRoomByInviteCode(r.Context(), normalizeBridgeServerID(req.ServerID), req.InviteCode)
	} else {
		res, err = b.multiMgr.JoinRoom(r.Context(), req.ServerID, req.RoomID, req.ServerAddr, req.Password)
	}
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, res)
}

func (b *localBridge) handleRoomLeave(w http.ResponseWriter, r *http.Request) {
	if err := b.multiMgr.LeaveRoom(r.Context()); err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (b *localBridge) handleFriendsGet(w http.ResponseWriter, r *http.Request) {
	writeBridgeJSON(w, http.StatusOK, b.multiMgr.BuildFriendsPayload())
}

func (b *localBridge) handleFriendAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UUID           string `json:"uuid"`
		Nickname       string `json:"nickname"`
		Note           string `json:"note"`
		LastServerAddr string `json:"lastServerAddr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	normUUID := protocol.NormalizeUUID(req.UUID)
	if normUUID == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "uuid is required"})
		return
	}

	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	store.UpsertFriend(clientcore.FriendEntry{
		UUID:           normUUID,
		Nickname:       req.Nickname,
		Note:           req.Note,
		LastServerAddr: req.LastServerAddr,
	})
	_ = clientcore.SaveProfileStore(b.configPath, store)
	b.cfgMu.Unlock()

	if b.multiMgr != nil {
		b.multiMgr.OnFriendsChanged()
	}
	payload := b.multiMgr.BuildFriendsPayload()
	b.emitEvent("friends_updated", payload)
	writeBridgeJSON(w, http.StatusOK, payload)
}

func (b *localBridge) handleFriendDelete(w http.ResponseWriter, r *http.Request) {
	targetUUID := protocol.NormalizeUUID(r.PathValue("uuid"))
	if targetUUID == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "uuid is required"})
		return
	}
	b.cfgMu.Lock()
	store := b.loadStoreLocked()
	removed := store.RemoveFriend(targetUUID)
	if removed {
		_ = clientcore.SaveProfileStore(b.configPath, store)
	}
	b.cfgMu.Unlock()
	if !removed {
		writeBridgeJSON(w, http.StatusNotFound, map[string]string{"error": "friend not found"})
		return
	}

	if b.multiMgr != nil {
		b.multiMgr.OnFriendsChanged()
	}
	payload := b.multiMgr.BuildFriendsPayload()
	b.emitEvent("friends_updated", payload)
	writeBridgeJSON(w, http.StatusOK, payload)
}

func (b *localBridge) handleFriendsRefresh(w http.ResponseWriter, r *http.Request) {
	if b.multiMgr != nil {
		b.multiMgr.RefreshAllPresence(r.Context())
	}
	writeBridgeJSON(w, http.StatusOK, b.multiMgr.BuildFriendsPayload())
}

func (b *localBridge) handleDMConversationsGet(w http.ResponseWriter, r *http.Request) {
	ownerUUID := b.activeProfileUUID()
	list := b.dmStore.Conversations(ownerUUID)
	if list == nil {
		list = []clientcore.DMConversationSummary{}
	}
	totalUnread := 0
	for _, c := range list {
		totalUnread += c.UnreadCount
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"conversations": list,
		"totalUnread":   totalUnread,
	})
}

func (b *localBridge) handleDMHistoryGet(w http.ResponseWriter, r *http.Request) {
	peerUUID := protocol.NormalizeUUID(r.PathValue("peerUuid"))
	if peerUUID == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "peerUuid is required"})
		return
	}
	ownerUUID := b.activeProfileUUID()
	msgs := b.dmStore.History(ownerUUID, peerUUID)
	if msgs == nil {
		msgs = []clientcore.DMRecord{}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"peerUuid": peerUUID,
		"messages": msgs,
	})
}

func (b *localBridge) handleDMSend(w http.ResponseWriter, r *http.Request) {
	peerUUID := protocol.NormalizeUUID(r.PathValue("peerUuid"))
	if peerUUID == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "peerUuid is required"})
		return
	}
	var req struct {
		Text     string `json:"text"`
		ServerID string `json:"serverId"`
		PeerName string `json:"peerName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	rec, err := b.multiMgr.SendDirectMessage(r.Context(), peerUUID, req.Text, req.ServerID, req.PeerName)
	if err != nil {
		writeBridgeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"record": rec,
	})
}

func (b *localBridge) handleDMReadMark(w http.ResponseWriter, r *http.Request) {
	peerUUID := protocol.NormalizeUUID(r.PathValue("peerUuid"))
	if peerUUID == "" {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": "peerUuid is required"})
		return
	}
	ownerUUID := b.activeProfileUUID()
	b.dmStore.MarkRead(ownerUUID, peerUUID)
	b.emitEvent("dm_read", map[string]string{"peerUuid": peerUUID})
	writeBridgeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writeBridgeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func validateBridgeName(w http.ResponseWriter, kind moderation.Kind, name string) bool {
	if err := moderation.Validate(kind, name); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return false
	}
	return true
}
