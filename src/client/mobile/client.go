// Package mobile provides a gomobile-bind-compatible facade over client/core
// so Android / PICO XR apps can integrate VRMLanServer networking via .aar:
//
//	gomobile bind -target=android/arm64 -androidapi 26 -o vrmclient.aar ./src/client/mobile
//
// Exported methods deliberately restrict parameter and return types to those
// supported by gomobile (primitives, string, []byte, error, and simple interfaces).
package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	clientcore "vrmlanserver/src/client/core"
	"vrmlanserver/src/shared/protocol"
)

// ClientListener receives low-frequency asynchronous lifecycle & signaling events on Android/PICO.
// High-frequency Transform / HumanoidPose frames should be pulled once per frame via PollRemoteStates.
type ClientListener interface {
	OnConnected(welcomeJSON string)
	OnDisconnected(reason string)
	OnPlayerJoin(playerJSON string)
	OnPlayerLeave(playerID int64, reason string)
	OnAvatarUpdated(eventJSON string)
	OnSeatUpdated(eventJSON string)
	OnRoomSwitched(eventJSON string)
	OnRoomLayoutUpdated(eventJSON string)
	OnRoomWorldUpdated(eventJSON string)
	OnXRWorldSync(syncJSON string)
	OnPlayerRoleUpdated(eventJSON string)
	OnChat(chatJSON string)
	OnPlayerStatus(eventJSON string)
	OnBrowserState(stateJSON string)
	OnServerError(code string, message string)
}

// MobileClient wraps clientcore.Client for Android / PICO gomobile embedding.
type MobileClient struct {
	mu       sync.RWMutex
	listener ClientListener
	core     *clientcore.Client
}

// NewMobileClient creates a MobileClient with lazy cache initialization.
// Call SetCacheDir with Android's private cache directory before Connect or file operations.
func NewMobileClient() *MobileClient {
	m := &MobileClient{}
	m.core = clientcore.NewClientLazyCache(clientcore.Callbacks{
		OnConnected: func(welcome protocol.WelcomeData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(welcome); err == nil {
				l.OnConnected(string(b))
			}
		},
		OnDisconnected: func(err error) {
			l := m.getListener()
			if l == nil {
				return
			}
			reason := ""
			if err != nil {
				reason = err.Error()
			}
			l.OnDisconnected(reason)
		},
		OnPlayerJoin: func(p protocol.PlayerState) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(p); err == nil {
				l.OnPlayerJoin(string(b))
			}
		},
		OnPlayerLeave: func(ev protocol.PlayerLeaveData) {
			l := m.getListener()
			if l == nil {
				return
			}
			l.OnPlayerLeave(int64(ev.PlayerID), ev.Reason)
		},
		OnAvatarUpdate: func(ev protocol.AvatarUpdatedData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnAvatarUpdated(string(b))
			}
		},
		OnSeatUpdated: func(ev protocol.SeatUpdatedData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnSeatUpdated(string(b))
			}
		},
		OnRoomSwitched: func(ev protocol.RoomSwitchedData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnRoomSwitched(string(b))
			}
		},
		OnRoomLayoutUpdated: func(ev protocol.RoomLayoutUpdatedData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnRoomLayoutUpdated(string(b))
			}
		},
		OnRoomWorldUpdated: func(ev protocol.RoomWorldUpdatedData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnRoomWorldUpdated(string(b))
			}
		},
		OnXRWorldSync: func(ev protocol.XRWorldSyncData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnXRWorldSync(string(b))
			}
		},
		OnPlayerRoleUpdated: func(ev protocol.PlayerRoleUpdatedData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnPlayerRoleUpdated(string(b))
			}
		},
		OnChat: func(ev protocol.ChatBroadcastData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnChat(string(b))
			}
		},
		OnPlayerStatus: func(ev protocol.PlayerStatusBroadcastData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnPlayerStatus(string(b))
			}
		},
		OnBrowserState: func(ev protocol.BrowserStateData) {
			l := m.getListener()
			if l == nil {
				return
			}
			if b, err := json.Marshal(ev); err == nil {
				l.OnBrowserState(string(b))
			}
		},
		OnServerError: func(ev protocol.ErrorData) {
			l := m.getListener()
			if l == nil {
				return
			}
			l.OnServerError(ev.Code, ev.Message)
		},
	})
	return m
}

func (m *MobileClient) getListener() ClientListener {
	m.mu.RLock()
	l := m.listener
	m.mu.RUnlock()
	return l
}

// SetListener registers or replaces the asynchronous signaling listener.
func (m *MobileClient) SetListener(l ClientListener) {
	m.mu.Lock()
	m.listener = l
	m.mu.Unlock()
}

// SetCacheDir sets the writable Android cache directory for downloaded/decrypted files.
func (m *MobileClient) SetCacheDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("cache dir is empty")
	}
	return m.core.SetAvatarCacheDir(dir)
}

// SetRealtimeSendIntervalMs configures the conflation send interval for Transform and Pose frames.
func (m *MobileClient) SetRealtimeSendIntervalMs(intervalMs int) {
	if intervalMs <= 0 {
		m.core.SetRealtimeSendInterval(0)
		return
	}
	m.core.SetRealtimeSendInterval(time.Duration(intervalMs) * time.Millisecond)
}

// SetHeartbeatTimeoutMs configures client-side read-activity timeout in milliseconds.
func (m *MobileClient) SetHeartbeatTimeoutMs(timeoutMs int) {
	if timeoutMs <= 0 {
		m.core.SetHeartbeatTimeout(0)
		return
	}
	m.core.SetHeartbeatTimeout(time.Duration(timeoutMs) * time.Millisecond)
}

// Connect connects to VRMLanServer as ClientTypeXR (1) and returns WelcomeData serialized as JSON.
func (m *MobileClient) Connect(serverAddr, uuid, name, password, avatarHash string, roomID int, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 10000
	}
	if roomID < 0 {
		roomID = 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	welcome, err := m.core.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr: serverAddr,
		UUID:       uuid,
		Name:       name,
		ClientType: protocol.ClientTypeXR,
		RoomID:     uint32(roomID),
		AvatarHash: avatarHash,
		Password:   password,
	})
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(welcome)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Disconnect closes the active WebSocket session cleanly.
func (m *MobileClient) Disconnect() {
	m.core.Disconnect()
}

func (m *MobileClient) IsConnected() bool {
	return m.core.IsConnected()
}

func (m *MobileClient) IsEncrypted() bool {
	return m.core.IsEncrypted()
}

func (m *MobileClient) PlayerID() int64 {
	return int64(m.core.PlayerID())
}

func (m *MobileClient) PlayerUUID() string {
	return m.core.PlayerUUID()
}

func (m *MobileClient) IsAdmin() bool {
	return m.core.IsAdmin()
}

func (m *MobileClient) RTTMs() int64 {
	return m.core.RTTMs()
}

func (m *MobileClient) SeatIndex() int {
	return m.core.SeatIndex()
}

// SelectSeat requests the server to move the local player to seatIndex (>= 1).
func (m *MobileClient) SelectSeat(seatIndex int) error {
	return m.core.SelectSeat(seatIndex)
}

// FetchRoomsJSON queries GET /api/v1/rooms and returns the active room list serialized as JSON.
func (m *MobileClient) FetchRoomsJSON(timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	rooms, err := m.core.FetchRooms(ctx)
	if err != nil {
		return "", err
	}
	if len(rooms) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(rooms)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CreateRoom creates a custom room with optional layoutType/worldType (< 0 leaves default) and joins it.
func (m *MobileClient) CreateRoom(name string, maxPlayers int, layoutType int, worldType int) error {
	return m.CreateRoomWithRadius(name, maxPlayers, layoutType, worldType, 0)
}

// CreateRoomWithRadius creates a custom room with optional layoutType/worldType/roundRadius (<= 0 leaves default).
func (m *MobileClient) CreateRoomWithRadius(name string, maxPlayers int, layoutType int, worldType int, roundRadius float64) error {
	var layoutPtr *protocol.RoomLayoutType
	if layoutType >= 0 {
		lt := protocol.NormalizeRoomLayout(protocol.RoomLayoutType(layoutType))
		layoutPtr = &lt
	}
	var worldPtr *protocol.RoomWorldType
	if worldType >= 0 {
		wt := protocol.NormalizeRoomWorldType(protocol.RoomWorldType(worldType))
		worldPtr = &wt
	}
	var radiusPtr *float32
	if roundRadius > 0 {
		rr := protocol.NormalizeRoundRadius(float32(roundRadius))
		radiusPtr = &rr
	}
	return m.core.CreateRoomWithOptions(name, maxPlayers, layoutPtr, worldPtr, radiusPtr)
}

// SwitchRoom requests the server to switch the local player into roomID.
func (m *MobileClient) SwitchRoom(roomID int) error {
	if roomID < 0 {
		return errors.New("roomId must be >= 0")
	}
	return m.core.SwitchRoom(uint32(roomID))
}

// UpdateRoomLayout switches the current room seating layout (0=Round, 1=Side by side; admin only).
func (m *MobileClient) UpdateRoomLayout(layoutType int) error {
	return m.core.UpdateRoomLayout(protocol.RoomLayoutType(layoutType))
}

// UpdateRoomLayoutWithRadius switches the current room seating layout and round radius (<= 0 preserves current).
func (m *MobileClient) UpdateRoomLayoutWithRadius(layoutType int, roundRadius float64) error {
	var radiusPtr *float32
	if roundRadius > 0 {
		rr := protocol.NormalizeRoundRadius(float32(roundRadius))
		radiusPtr = &rr
	}
	return m.core.UpdateRoomLayoutWithRadius(protocol.RoomLayoutType(layoutType), radiusPtr)
}

// UpdatePlayerRole grants or revokes admin role for a room member (admin only).
func (m *MobileClient) UpdatePlayerRole(playerID int64, uuid string, isAdmin bool) error {
	var pid uint32
	if playerID > 0 {
		pid = uint32(playerID)
	}
	return m.core.UpdatePlayerRole(pid, uuid, isAdmin)
}

// SendChat encrypts (when room encryption is active) and sends a chat message to the current room.
func (m *MobileClient) SendChat(text string) error {
	return m.core.SendChat(text)
}

// SendPlayerPhoto encrypts (when room encryption is active) and broadcasts a captured JPEG photo
// to other players in the current room.
func (m *MobileClient) SendPlayerPhoto(jpegBytes []byte, width int, height int) error {
	return m.core.SendPlayerPhoto(jpegBytes, width, height)
}

// SendVoicePCM16 sends a 16 kHz Mono PCM16 voice slice (encrypted by roomKey in client/core).
func (m *MobileClient) SendVoicePCM16(pcm16 []byte) error {
	if len(pcm16) == 0 {
		return errors.New("voice payload is empty")
	}
	return m.core.SendVoice(protocol.FlagVoicePCM16, pcm16)
}

// PollVoiceFrames pops up to maxFrames decoded remote voice packets in Little-Endian format
// (returns nil when no remote voice frames are buffered).
func (m *MobileClient) PollVoiceFrames(maxFrames int) ([]byte, error) {
	return m.core.PollVoiceFramesCompact(maxFrames), nil
}

// UpdateRoomWorld requests updating the room world mode, XR takeover/release, or resetting world origin.
func (m *MobileClient) UpdateRoomWorld(action string, worldType int) error {
	return m.core.UpdateRoomWorld(action, protocol.RoomWorldType(worldType), "")
}

// SendXRWorldSyncJSON decodes an XRWorldSyncData JSON payload and uploads it to the active room.
func (m *MobileClient) SendXRWorldSyncJSON(syncJSON string) error {
	var sync protocol.XRWorldSyncData
	if err := json.Unmarshal([]byte(syncJSON), &sync); err != nil {
		return err
	}
	return m.core.SendXRWorldSync(sync)
}

// SetWorldSubscribed toggles downlink XR world mesh snapshot & delta reception for this client.
func (m *MobileClient) SetWorldSubscribed(subscribed bool) error {
	return m.core.SetWorldSubscribed(subscribed)
}

// GetRoomInfoJSON returns the current room metadata serialized as JSON.
func (m *MobileClient) GetRoomInfoJSON() (string, error) {
	b, err := json.Marshal(m.core.Room())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// GetPlayersJSON returns all players in the current room serialized as a JSON array.
func (m *MobileClient) GetPlayersJSON() (string, error) {
	players := m.core.Players()
	if len(players) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(players)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// DiscoverLANServersJSON broadcasts UDP discovery probes and returns discovered servers as a JSON array.
func (m *MobileClient) DiscoverLANServersJSON(port int, timeoutMs int) (string, error) {
	if port <= 0 {
		port = 25545
	}
	if timeoutMs <= 0 {
		timeoutMs = 1200
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	list, err := clientcore.DiscoverLANServers(ctx, port, time.Duration(timeoutMs)*time.Millisecond)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(list)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type healthProbeResult struct {
	Health protocol.HealthResponse `json:"health"`
	RTTMs  int64                   `json:"rttMs"`
}

// ProbeServerHealthJSON queries GET /api/v1/health and returns {"health":..., "rttMs":...} JSON.
func (m *MobileClient) ProbeServerHealthJSON(serverAddr string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	health, rttMs, err := clientcore.ProbeServerHealth(ctx, serverAddr)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(healthProbeResult{
		Health: health,
		RTTMs:  rttMs,
	})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// SendTransform queues a right-handed Y-up local transform for asynchronous conflated transmission.
func (m *MobileClient) SendTransform(px, py, pz, rx, ry, rz, rw float32) error {
	return m.core.SendTransform(protocol.Transform{
		Pos: [3]float32{px, py, pz},
		Rot: [4]float32{rx, ry, rz, rw},
	})
}

// SendPoseCompact sends a Little-Endian right-handed compact HumanoidPoseFrame buffer.
func (m *MobileClient) SendPoseCompact(compactFrame []byte) error {
	return m.core.SendPoseCompact(compactFrame)
}

// SendVMCRaw forwards an already-encoded Unity Left-Handed VMC/OSC packet.
func (m *MobileClient) SendVMCRaw(oscBundle []byte) error {
	return m.core.SendVMC(oscBundle)
}

// SendPlayerStatus broadcasts an ephemeral player status (such as "thinking" or "" to clear).
func (m *MobileClient) SendPlayerStatus(status, text string, ttlMs int64) error {
	return m.core.SendPlayerStatus(status, text, ttlMs)
}

// SendBrowserControl decodes a BrowserControlRequest JSON payload and sends it to the active room.
func (m *MobileClient) SendBrowserControl(reqJSON string) error {
	var req protocol.BrowserControlRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return err
	}
	return m.core.SendBrowserControl(req)
}

// PollRemoteStates returns all remote Transform and right-handed HumanoidPoseFrame updates
// newer than lastSeq encoded in Little-Endian compact format (returns nil when unchanged).
func (m *MobileClient) PollRemoteStates(lastSeq int64) ([]byte, error) {
	if lastSeq < 0 {
		lastSeq = 0
	}
	_, compact := m.core.PollRemoteStatesCompact(uint64(lastSeq))
	return compact, nil
}

// EnsurePlainAvatarFile downloads/decrypts an encrypted blob into the local cache and returns its file path.
func (m *MobileClient) EnsurePlainAvatarFile(hash string, encrypted bool, iv string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = int(clientcore.AssetDownloadTimeout.Milliseconds())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	plainPath, _, err := m.core.EnsurePlainAvatarFile(ctx, hash, encrypted, iv)
	if err != nil {
		return "", err
	}
	return plainPath, nil
}

// UploadAvatarFile reads a local file, encrypts & uploads it (HEAD->PUT), broadcasts avatar_update,
// and returns the resulting blob hash.
func (m *MobileClient) UploadAvatarFile(filePath string, fileName string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = int(clientcore.AssetUploadTimeout.Milliseconds())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	hash, _, err := m.core.UploadAndAnnounceAvatarFromFile(ctx, filePath, fileName)
	if err != nil {
		return "", err
	}
	return hash, nil
}
