package mobile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/protocol"
)

const embeddedServerConnID = "__embedded__"

// HubListener receives asynchronous multi-server social events and active-room signaling events.
type HubListener interface {
	OnConnectionsChanged(snapshotJSON string)
	OnServerRoomsUpdated(serverID string, roomsJSON string)
	OnServerWorldsUpdated(serverID string, worldsJSON string)
	OnUploadProgress(serverID string, stage string, fileName string, sentBytes int64, totalBytes int64, bytesPerSecond int64)
	OnPresenceUpdated(presenceJSON string)
	OnDirectMessage(payloadJSON string)
	OnDirectMessageAck(payloadJSON string)
	OnRoomJoined(serverID string, payloadJSON string)
	OnRoomLeft(serverID string, reason string)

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
	OnDisconnected(reason string)
}

type hubServerInput struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Address     string `json:"address"`
	Password    string `json:"password"`
	AutoConnect bool   `json:"autoConnect"`
}

type hubServerConnView struct {
	ID                   string                 `json:"id"`
	Name                 string                 `json:"name"`
	Addr                 string                 `json:"addr"`
	AutoConnect          bool                   `json:"autoConnect"`
	HasPassword          bool                   `json:"hasPassword"`
	IsEmbedded           bool                   `json:"isEmbedded"`
	IsAdmin              bool                   `json:"isAdmin"`
	Announcement         *protocol.Announcement `json:"announcement,omitempty"`
	AdminPasswordEnabled bool                   `json:"adminPasswordEnabled"`
	WorldAdminUnlocked   bool                   `json:"worldAdminUnlocked"`
	CanManageWorlds      bool                   `json:"canManageWorlds"`
	State                string                 `json:"state"`
	InRoom               bool                   `json:"inRoom"`
	RoomID               uint32                 `json:"roomId,omitempty"`
	RoomName             string                 `json:"roomName,omitempty"`
	RTTMs                int64                  `json:"rttMs"`
	LastError            string                 `json:"lastError,omitempty"`
	Rooms                []protocol.RoomInfo    `json:"rooms"`
	Worlds               []protocol.WorldInfo   `json:"worlds"`
}

type hubConnectionsSnapshot struct {
	ActiveRoomServerID string              `json:"activeRoomServerId"`
	Connections        []hubServerConnView `json:"connections"`
}

type hubAggregatedPresence struct {
	UUID          string              `json:"uuid"`
	Online        bool                `json:"online"`
	Name          string              `json:"name,omitempty"`
	ClientType    protocol.ClientType `json:"clientType,omitempty"`
	InRoom        bool                `json:"inRoom"`
	ServerID      string              `json:"serverId,omitempty"`
	ServerName    string              `json:"serverName,omitempty"`
	ServerAddr    string              `json:"serverAddr,omitempty"`
	RoomID        uint32              `json:"roomId,omitempty"`
	RoomName      string              `json:"roomName,omitempty"`
	WorldID       string              `json:"worldId,omitempty"`
	WorldName     string              `json:"worldName,omitempty"`
	IsPrivateRoom bool                `json:"isPrivateRoom,omitempty"`
	CanDirectJoin bool                `json:"canDirectJoin,omitempty"`
}

type managedHubConn struct {
	id           string
	name         string
	addr         string
	httpBase     string
	password     string
	autoConnect  bool
	isEmbedded   bool
	transient    bool
	state        string
	lastError    string
	rttMs        int64
	manualClosed bool
	connectMu    sync.Mutex
	client       *clientcore.Client
	rooms        []protocol.RoomInfo
	worlds       []protocol.WorldInfo
	presence     map[string]protocol.UserPresence
	connCancel   context.CancelFunc
	loopGen      uint64
}

// MobileHub manages multiple simultaneous persistent social connections plus at most one active
// XR 3D room session for Android / PICO clients.
type MobileHub struct {
	publicServers    []clientcore.SavedServer
	mu               sync.RWMutex
	listener         HubListener
	rootCtx          context.Context
	rootCancel       context.CancelFunc
	stopped          bool
	conns            map[string]*managedHubConn
	order            []string
	activeRoomSrvID  string
	cacheDir         string
	dmStore          *clientcore.DMStore
	identityUUID     string
	identityName     string
	identityAvatar   string
	friendUUIDs      []string
	realtimeInterval time.Duration
	heartbeatTimeout time.Duration
	loopSeq          atomic.Uint64
	dmSeq            atomic.Uint64
}

func NewMobileHub() *MobileHub {
	ctx, cancel := context.WithCancel(context.Background())
	return &MobileHub{
		rootCtx:          ctx,
		rootCancel:       cancel,
		conns:            make(map[string]*managedHubConn),
		identityName:     "PICO-XR",
		realtimeInterval: 40 * time.Millisecond,
		heartbeatTimeout: 15 * time.Second,
	}
}

func (h *MobileHub) SetListener(l HubListener) {
	h.mu.Lock()
	h.listener = l
	h.mu.Unlock()
}

func (h *MobileHub) getListener() HubListener {
	h.mu.RLock()
	l := h.listener
	h.mu.RUnlock()
	return l
}

func (h *MobileHub) SetDataDir(filesDir string, cacheDir string) error {
	fd := strings.TrimSpace(filesDir)
	cd := strings.TrimSpace(cacheDir)
	if cd == "" {
		return errors.New("cacheDir is empty")
	}
	var store *clientcore.DMStore
	if fd != "" {
		store = clientcore.NewDMStore(filepath.Join(fd, "dm_history.json"))
	}
	h.mu.Lock()
	h.cacheDir = cd
	if store != nil {
		h.dmStore = store
	}
	clients := make([]*clientcore.Client, 0, len(h.conns))
	for _, mc := range h.conns {
		if mc != nil && mc.client != nil {
			clients = append(clients, mc.client)
		}
	}
	h.mu.Unlock()

	for _, cl := range clients {
		_ = cl.SetAvatarCacheDir(cd)
	}
	return nil
}

func (h *MobileHub) SetRealtimeSendIntervalMs(intervalMs int) {
	d := time.Duration(0)
	if intervalMs > 0 {
		d = time.Duration(intervalMs) * time.Millisecond
	}
	h.mu.Lock()
	h.realtimeInterval = d
	clients := make([]*clientcore.Client, 0, len(h.conns))
	for _, mc := range h.conns {
		if mc != nil && mc.client != nil {
			clients = append(clients, mc.client)
		}
	}
	h.mu.Unlock()
	for _, cl := range clients {
		cl.SetRealtimeSendInterval(d)
	}
}

func (h *MobileHub) SetHeartbeatTimeoutMs(timeoutMs int) {
	d := time.Duration(0)
	if timeoutMs > 0 {
		d = time.Duration(timeoutMs) * time.Millisecond
	}
	h.mu.Lock()
	h.heartbeatTimeout = d
	clients := make([]*clientcore.Client, 0, len(h.conns))
	for _, mc := range h.conns {
		if mc != nil && mc.client != nil {
			clients = append(clients, mc.client)
		}
	}
	h.mu.Unlock()
	for _, cl := range clients {
		cl.SetHeartbeatTimeout(d)
	}
}

func (h *MobileHub) SetIdentity(uuid string, name string, avatarHash string) {
	normUUID := protocol.NormalizeUUID(uuid)
	if normUUID == "" {
		normUUID = protocol.NewUUIDv4()
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "PICO-XR"
	}

	h.mu.Lock()
	changed := (h.identityUUID != "" && h.identityUUID != normUUID) || (h.identityName != "" && h.identityName != cleanName)
	h.identityUUID = normUUID
	h.identityName = cleanName
	h.identityAvatar = strings.TrimSpace(avatarHash)

	var toReconnect []*managedHubConn
	if changed {
		for _, id := range h.order {
			mc := h.conns[id]
			if mc != nil && mc.client != nil && mc.client.IsConnected() && !mc.client.InRoom() {
				if mc.connCancel != nil {
					mc.connCancel()
					mc.connCancel = nil
				}
				toReconnect = append(toReconnect, mc)
			}
		}
	}
	h.mu.Unlock()

	if emb := currentActiveEmbeddedServer(); emb != nil && normUUID != "" {
		emb.SetPlayerAdmin(normUUID, true)
	}

	if len(toReconnect) > 0 {
		go func() {
			for _, mc := range toReconnect {
				mc.client.Disconnect()
				if mc.autoConnect || mc.isEmbedded {
					h.startAutoLoop(mc.id)
				}
			}
		}()
	}
}

func (h *MobileHub) SetFriendUUIDsJSON(uuidsJSON string) error {
	var raw []string
	if strings.TrimSpace(uuidsJSON) != "" {
		if err := json.Unmarshal([]byte(uuidsJSON), &raw); err != nil {
			return err
		}
	}
	seen := make(map[string]struct{}, len(raw))
	clean := make([]string, 0, len(raw))
	for _, u := range raw {
		norm := protocol.NormalizeUUID(u)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		clean = append(clean, norm)
	}

	h.mu.Lock()
	h.friendUUIDs = clean
	for _, mc := range h.conns {
		if mc == nil {
			continue
		}
		for k := range mc.presence {
			if _, ok := seen[k]; !ok {
				delete(mc.presence, k)
			}
		}
	}
	clients := h.connectedClientsLocked()
	h.mu.Unlock()

	for _, cl := range clients {
		_ = cl.SyncFriends(clean)
		_ = cl.SubscribePresence(clean)
	}
	h.emitPresenceUpdated()
	return nil
}

// SetPublicServersJSON installs packaged defaults before the first SyncServersJSON.
func (h *MobileHub) SetPublicServersJSON(raw string) error {
	servers, err := clientcore.ParsePublicServers(raw)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.publicServers = servers
	h.mu.Unlock()
	return nil
}

// PublicWorldPassword lets the native PICO world loader decrypt assets without
// copying a packaged password into profile preferences or UI state.
func (h *MobileHub) PublicWorldPassword(serverID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, srv := range h.publicServers {
		if srv.ID == serverID {
			return srv.Password
		}
	}
	return ""
}

func (h *MobileHub) SyncServersJSON(
	serversJSON string,
	embeddedRunning bool,
	embeddedAddr string,
	embeddedName string,
	embeddedPassword string,
) error {
	return h.SyncServersWithPreferencesJSON(serversJSON, "[]", embeddedRunning, embeddedAddr, embeddedName, embeddedPassword)
}

func (h *MobileHub) SyncServersWithPreferencesJSON(
	serversJSON, disabledPublicServersJSON string,
	embeddedRunning bool,
	embeddedAddr, embeddedName, embeddedPassword string,
) error {
	var disabled []string
	if err := json.Unmarshal([]byte(disabledPublicServersJSON), &disabled); err != nil {
		return err
	}
	var inputs []hubServerInput
	if strings.TrimSpace(serversJSON) != "" {
		if err := json.Unmarshal([]byte(serversJSON), &inputs); err != nil {
			return err
		}
	}

	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return errors.New("hub closed")
	}

	if len(h.publicServers) > 0 {
		occupied := make(map[string]bool)
		if embeddedRunning {
			occupied[normalizeMobileHTTPKey(embeddedAddr)] = true
		}
		for _, srv := range inputs {
			occupied[normalizeMobileHTTPKey(srv.Address)] = true
			occupied[srv.ID] = true
		}
		for _, srv := range h.publicServers {
			addr := net.JoinHostPort(srv.Host, strconv.Itoa(srv.Port))
			if !occupied[normalizeMobileHTTPKey(addr)] && !occupied[srv.ID] {
				inputs = append(inputs, hubServerInput{
					ID: srv.ID, Name: srv.Name, Address: addr, Password: srv.Password,
					AutoConnect: !slices.Contains(disabled, srv.ID),
				})
			}
		}
	}

	keepIDs := make(map[string]struct{})
	newOrder := make([]string, 0, len(inputs)+1)

	if embeddedRunning && strings.TrimSpace(embeddedAddr) != "" {
		hb := normalizeMobileHTTPKey(embeddedAddr)
		keepIDs[embeddedServerConnID] = struct{}{}
		newOrder = append(newOrder, embeddedServerConnID)
		mc := h.conns[embeddedServerConnID]
		if mc == nil {
			mc = &managedHubConn{
				id:          embeddedServerConnID,
				isEmbedded:  true,
				autoConnect: true,
				state:       "disconnected",
				presence:    make(map[string]protocol.UserPresence),
			}
			mc.client = h.newManagedClientLocked(embeddedServerConnID)
			h.conns[embeddedServerConnID] = mc
		}
		mc.name = strings.TrimSpace(embeddedName)
		if mc.name == "" {
			mc.name = "PICO-LAN-Server (本地服)"
		} else if !strings.Contains(mc.name, "本地") {
			mc.name += " (本地)"
		}
		mc.addr = strings.TrimSpace(embeddedAddr)
		mc.httpBase = hb
		mc.password = embeddedPassword
		mc.autoConnect = true
		mc.isEmbedded = true
		mc.manualClosed = false
	}

	for _, srv := range inputs {
		id := strings.TrimSpace(srv.ID)
		addr := strings.TrimSpace(srv.Address)
		if id == "" || addr == "" {
			continue
		}
		hb := normalizeMobileHTTPKey(addr)
		keepIDs[id] = struct{}{}
		newOrder = append(newOrder, id)

		mc := h.conns[id]
		if mc == nil {
			mc = &managedHubConn{
				id:       id,
				state:    "disconnected",
				presence: make(map[string]protocol.UserPresence),
			}
			mc.client = h.newManagedClientLocked(id)
			h.conns[id] = mc
		}
		addrChanged := mc.httpBase != "" && mc.httpBase != hb
		mc.name = strings.TrimSpace(srv.Name)
		if mc.name == "" {
			mc.name = addr
		}
		mc.addr = addr
		mc.httpBase = hb
		mc.password = srv.Password
		if srv.AutoConnect && !mc.autoConnect && strings.HasPrefix(srv.ID, "public-") {
			mc.manualClosed = false
		}
		mc.autoConnect = srv.AutoConnect
		mc.isEmbedded = false
		if addrChanged && mc.client != nil && mc.client.IsConnected() {
			go mc.client.Disconnect()
		}
	}

	var removed []*managedHubConn
	for id, mc := range h.conns {
		if _, ok := keepIDs[id]; ok {
			continue
		}
		if mc.transient {
			newOrder = append(newOrder, id)
			continue
		}
		if mc.connCancel != nil {
			mc.connCancel()
			mc.connCancel = nil
		}
		if h.activeRoomSrvID == id {
			h.activeRoomSrvID = ""
		}
		delete(h.conns, id)
		removed = append(removed, mc)
	}
	h.order = newOrder

	var autoStartIDs []string
	var stopAutoIDs []*managedHubConn
	for _, id := range h.order {
		mc := h.conns[id]
		if mc == nil {
			continue
		}
		if (mc.autoConnect || mc.isEmbedded) && !mc.manualClosed {
			if (mc.client == nil || !mc.client.IsConnected()) && mc.connCancel == nil {
				autoStartIDs = append(autoStartIDs, id)
			}
		} else if mc.connCancel != nil {
			mc.connCancel()
			mc.connCancel = nil
			if strings.HasPrefix(mc.id, "public-") {
				// Keep an established login, but cancel an unfinished auto-dial.
				if !mc.client.IsConnected() {
					mc.manualClosed = true
					mc.state = "disconnected"
					mc.lastError = ""
				}
				continue
			}
			if !mc.autoConnect && !mc.isEmbedded && mc.client != nil && mc.client.IsConnected() && !mc.client.InRoom() {
				stopAutoIDs = append(stopAutoIDs, mc)
			}
		}
	}
	h.mu.Unlock()

	for _, mc := range removed {
		if mc.client != nil {
			go mc.client.Disconnect()
		}
	}
	for _, mc := range stopAutoIDs {
		if mc.client != nil {
			go mc.client.Disconnect()
		}
	}
	for _, id := range autoStartIDs {
		h.startAutoLoop(id)
	}
	h.emitConnectionsChanged()
	return nil
}

func (h *MobileHub) ConnectServer(serverID string, passwordOverride string, timeoutMs int) error {
	return h.connectServer(h.rootCtx, serverID, passwordOverride, timeoutMs)
}

func (h *MobileHub) connectServer(parent context.Context, serverID string, passwordOverride string, timeoutMs int) error {
	if timeoutMs <= 0 {
		timeoutMs = 8000
	}
	h.mu.RLock()
	if h.stopped {
		h.mu.RUnlock()
		return errors.New("hub closed")
	}
	mc := h.conns[serverID]
	h.mu.RUnlock()
	if mc == nil {
		return errors.New("server not found")
	}

	mc.connectMu.Lock()
	defer mc.connectMu.Unlock()

	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return errors.New("hub closed")
	}
	if parent.Err() != nil {
		h.mu.Unlock()
		return parent.Err()
	}
	if h.conns[serverID] != mc {
		h.mu.Unlock()
		return errors.New("server not found")
	}
	if mc.client != nil && mc.client.IsConnected() {
		h.mu.Unlock()
		return nil
	}
	if strings.TrimSpace(passwordOverride) != "" {
		mc.password = passwordOverride
	}
	mc.manualClosed = false
	mc.state = "connecting"
	mc.lastError = ""
	addr := mc.addr
	pwd := mc.password
	cl := mc.client
	isEmbedded := mc.isEmbedded || serverID == embeddedServerConnID
	uuid := h.identityUUID
	name := h.identityName
	avatar := h.identityAvatar
	initialFriends := append([]string(nil), h.friendUUIDs...)
	h.mu.Unlock()

	if isEmbedded && uuid != "" {
		if emb := currentActiveEmbeddedServer(); emb != nil {
			emb.SetPlayerAdmin(uuid, true)
		}
	}

	h.emitConnectionsChanged()

	ctx, cancel := context.WithTimeout(parent, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	_, err := cl.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr:  addr,
		UUID:        uuid,
		Name:        name,
		ClientType:  protocol.ClientTypeXR,
		AvatarHash:  avatar,
		Password:    pwd,
		SocialOnly:  true,
		FriendUUIDs: initialFriends,
	})
	if err != nil {
		h.mu.Lock()
		if mc2 := h.conns[serverID]; mc2 == mc && !mc.manualClosed {
			mc2.state = "error"
			mc2.lastError = err.Error()
		}
		h.mu.Unlock()
		h.emitConnectionsChanged()
		return err
	}

	h.mu.Lock()
	if h.conns[serverID] != mc || mc.manualClosed {
		h.mu.Unlock()
		cl.Disconnect()
		return context.Canceled
	}
	mc.state = "connected"
	mc.lastError = ""
	mc.rttMs = cl.RTTMs()
	friends := append([]string(nil), h.friendUUIDs...)
	h.mu.Unlock()

	go func() {
		fCtx, fCancel := context.WithTimeout(h.rootCtx, 5*time.Second)
		defer fCancel()
		if worlds, wErr := cl.FetchWorlds(fCtx); wErr == nil {
			h.mu.Lock()
			if mc2 := h.conns[serverID]; mc2 != nil {
				mc2.worlds = worlds
			}
			h.mu.Unlock()
			h.emitWorldsUpdated(serverID, worlds)
		}
		if rooms, rErr := cl.FetchRooms(fCtx); rErr == nil {
			h.mu.Lock()
			if mc2 := h.conns[serverID]; mc2 != nil {
				mc2.rooms = rooms
			}
			h.mu.Unlock()
			h.emitRoomsUpdated(serverID, rooms)
		}
		if len(friends) > 0 {
			_ = cl.SubscribePresence(friends)
		}
		h.emitConnectionsChanged()
	}()

	h.emitConnectionsChanged()
	return nil
}

func (h *MobileHub) DisconnectServer(serverID string) error {
	h.mu.Lock()
	mc := h.conns[serverID]
	if mc == nil {
		h.mu.Unlock()
		return errors.New("server not found")
	}
	mc.manualClosed = true
	if mc.connCancel != nil {
		mc.connCancel()
		mc.connCancel = nil
	}
	wasActive := h.activeRoomSrvID == serverID
	if wasActive {
		h.activeRoomSrvID = ""
	}
	mc.state = "disconnected"
	mc.lastError = ""
	mc.rooms = nil
	mc.worlds = nil
	mc.presence = make(map[string]protocol.UserPresence)
	cl := mc.client
	h.mu.Unlock()

	if cl != nil {
		cl.Disconnect()
	}
	if wasActive {
		if l := h.getListener(); l != nil {
			l.OnRoomLeft(serverID, "server_disconnect")
		}
	}
	h.emitConnectionsChanged()
	h.emitPresenceUpdated()
	return nil
}

func (h *MobileHub) GetConnectionsJSON() string {
	snap := h.snapshotConnections()
	b, err := json.Marshal(snap)
	if err != nil {
		return "{\"activeRoomServerId\":\"\",\"connections\":[]}"
	}
	return string(b)
}

func (h *MobileHub) FetchServerRoomsJSON(serverID string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	if strings.TrimSpace(serverID) == "" {
		h.mu.RLock()
		ids := make([]string, 0, len(h.order))
		for _, id := range h.order {
			if mc := h.conns[id]; mc != nil && mc.client != nil && mc.client.IsConnected() {
				ids = append(ids, id)
			}
		}
		h.mu.RUnlock()

		var lastErr error
		for _, id := range ids {
			if _, err := h.FetchServerRoomsJSON(id, timeoutMs); err != nil {
				lastErr = err
			}
		}
		if lastErr != nil && len(ids) == 1 {
			return "[]", lastErr
		}
		return "[]", nil
	}

	h.mu.RLock()
	mc := h.conns[serverID]
	if mc == nil {
		h.mu.RUnlock()
		return "", errors.New("server not found")
	}
	cl := mc.client
	connected := cl != nil && cl.IsConnected()
	h.mu.RUnlock()

	if !connected {
		return "", errors.New("server not connected")
	}
	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	rooms, err := cl.FetchRooms(ctx)
	if err != nil {
		return "", err
	}

	h.mu.Lock()
	if mc2 := h.conns[serverID]; mc2 != nil {
		mc2.rooms = rooms
		mc2.rttMs = cl.RTTMs()
	}
	h.mu.Unlock()

	h.emitRoomsUpdated(serverID, rooms)
	h.emitConnectionsChanged()
	if len(rooms) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(rooms)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (h *MobileHub) CreateServerRoomJSON(serverID string, reqJSON string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 8000
	}
	var req protocol.RoomCreateRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "", err
	}
	if err := moderation.Validate(moderation.Room, req.Name); err != nil {
		return "", err
	}
	if strings.TrimSpace(req.WorldID) == "" && req.WorldType != nil && *req.WorldType == protocol.WorldTypeUSD {
		return "", errors.New("请先在世界管理中添加自定义 3D 世界，再选择该世界创建房间")
	}
	h.mu.RLock()
	mc := h.conns[serverID]
	if mc == nil {
		h.mu.RUnlock()
		return "", errors.New("server not found")
	}
	addr := mc.addr
	cl := mc.client
	h.mu.RUnlock()

	httpBase, _, err := clientcore.NormalizeServerURLs(addr)
	if err != nil {
		return "", err
	}
	if cl != nil && cl.IsConnected() && cl.ServerHTTPBase() != "" {
		httpBase = cl.ServerHTTPBase()
	}

	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, httpBase+"/api/v1/rooms", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if cl != nil && cl.SessionToken() != "" {
		httpReq.Header.Set("X-Session-Token", cl.SessionToken())
	}
	hc := clientcore.NewServerHTTPClient(time.Duration(timeoutMs) * time.Millisecond)
	resp, err := hc.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errObj map[string]any
		if json.Unmarshal(rawResp, &errObj) == nil {
			if msg, ok := errObj["error"].(string); ok && msg != "" {
				return "", errors.New(msg)
			}
		}
		return "", fmt.Errorf("POST /api/v1/rooms returned %d", resp.StatusCode)
	}
	var created protocol.RoomInfo
	if err := json.Unmarshal(rawResp, &created); err != nil {
		return "", err
	}
	_, _ = h.FetchServerRoomsJSON(serverID, 4000)
	_, _ = h.FetchServerWorldsJSON(serverID, 4000)
	b, _ := json.Marshal(created)
	return string(b), nil
}

// UpdateServerRoomJSON edits a non-USD room (roomId >= 0) on serverID (works seamlessly for both
// "__embedded__" and remote servers where this client holds admin privileges).
// Strictly rejects USD rooms and requests attempting to switch worldType to WorldTypeUSD.
func (h *MobileHub) UpdateServerRoomJSON(serverID string, roomID int, reqJSON string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	if roomID < 0 {
		return "", servercore.ErrRoomNotFound
	}
	var req localEmbeddedRoomUpdateReq
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "", err
	}
	if err := moderation.Validate(moderation.Room, req.Name); err != nil {
		return "", err
	}
	if (req.WorldType != nil && protocol.NormalizeRoomWorldType(*req.WorldType) == protocol.WorldTypeUSD) ||
		strings.TrimSpace(req.USDZPath) != "" ||
		strings.TrimSpace(req.GLBPath) != "" ||
		strings.TrimSpace(req.WorldAssetHash) != "" ||
		strings.TrimSpace(req.WorldGlbHash) != "" {
		return "", servercore.ErrUSDWorldLocked
	}

	h.mu.RLock()
	mc := h.conns[serverID]
	identityUUID := h.identityUUID
	var cl *clientcore.Client
	isEmbedded := serverID == embeddedServerConnID
	if mc != nil {
		cl = mc.client
		isEmbedded = isEmbedded || mc.isEmbedded
	}
	h.mu.RUnlock()

	if isEmbedded {
		if emb := currentActiveEmbeddedServer(); emb != nil && emb.IsRunning() {
			if identityUUID != "" {
				emb.SetPlayerAdmin(identityUUID, true)
			}
			outJSON, err := emb.UpdateLocalRoomJSON(roomID, reqJSON)
			if err != nil {
				return "", err
			}
			var updated protocol.RoomInfo
			if json.Unmarshal([]byte(outJSON), &updated) == nil {
				h.upsertCachedRoom(serverID, updated)
			}
			return outJSON, nil
		}
	}

	if mc == nil {
		return "", errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return "", errors.New("server not connected")
	}
	if !isEmbedded && !cl.IsAdmin() {
		return "", servercore.ErrAdminRequired
	}

	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	updated, err := cl.UpdateRoom(ctx, protocol.RoomUpdateRequest{
		RoomID:      uint32(roomID),
		Name:        strings.TrimSpace(req.Name),
		Visibility:  req.Visibility,
		MaxPlayers:  req.MaxPlayers,
		LayoutType:  req.LayoutType,
		RoundRadius: req.RoundRadius,
		WorldType:   req.WorldType,
	})
	if err != nil {
		return "", err
	}
	h.upsertCachedRoom(serverID, updated)
	b, err := json.Marshal(updated)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// DeleteServerRoom deletes a custom room (roomId >= 1) on serverID (works seamlessly for both
// "__embedded__" and remote servers where this client holds admin privileges).
func (h *MobileHub) DeleteServerRoom(serverID string, roomID int, timeoutMs int) error {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	if roomID <= 0 {
		return errors.New("默认公共大厅不可删除")
	}

	h.mu.RLock()
	mc := h.conns[serverID]
	var cl *clientcore.Client
	isEmbedded := serverID == embeddedServerConnID
	if mc != nil {
		cl = mc.client
		isEmbedded = isEmbedded || mc.isEmbedded
	}
	h.mu.RUnlock()

	if isEmbedded {
		if emb := currentActiveEmbeddedServer(); emb != nil && emb.IsRunning() {
			if err := emb.DeleteLocalRoom(roomID); err != nil {
				return err
			}
			h.removeCachedRoom(serverID, uint32(roomID))
			return nil
		}
	}

	if mc == nil {
		return errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return errors.New("server not connected")
	}
	if !isEmbedded && !cl.IsAdmin() {
		return servercore.ErrAdminRequired
	}

	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	if err := cl.DeleteRoom(ctx, uint32(roomID)); err != nil {
		return err
	}
	h.removeCachedRoom(serverID, uint32(roomID))
	return nil
}

func (h *MobileHub) upsertCachedRoom(serverID string, updated protocol.RoomInfo) {
	var roomsCopy []protocol.RoomInfo
	h.mu.Lock()
	if mc := h.conns[serverID]; mc != nil {
		found := false
		next := make([]protocol.RoomInfo, 0, len(mc.rooms)+1)
		for _, r := range mc.rooms {
			if r.RoomID == updated.RoomID {
				next = append(next, updated)
				found = true
			} else {
				next = append(next, r)
			}
		}
		if !found {
			next = append(next, updated)
		}
		mc.rooms = next
		roomsCopy = append([]protocol.RoomInfo(nil), next...)
	}
	h.mu.Unlock()
	if roomsCopy != nil {
		h.emitRoomsUpdated(serverID, roomsCopy)
	}
	h.emitConnectionsChanged()
}

func (h *MobileHub) removeCachedRoom(serverID string, roomID uint32) {
	var roomsCopy []protocol.RoomInfo
	h.mu.Lock()
	if mc := h.conns[serverID]; mc != nil {
		next := make([]protocol.RoomInfo, 0, len(mc.rooms))
		for _, r := range mc.rooms {
			if r.RoomID != roomID {
				next = append(next, r)
			}
		}
		mc.rooms = next
		roomsCopy = append([]protocol.RoomInfo(nil), next...)
	}
	h.mu.Unlock()
	if roomsCopy != nil {
		h.emitRoomsUpdated(serverID, roomsCopy)
	}
	h.emitConnectionsChanged()
}

func (h *MobileHub) JoinServerRoomJSON(
	serverID string,
	roomID int,
	addrFallback string,
	passwordOverride string,
	timeoutMs int,
) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 10000
	}
	if roomID < 0 {
		roomID = 0
	}

	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return "", errors.New("hub closed")
	}
	if serverID == "" && strings.TrimSpace(addrFallback) != "" {
		serverID = h.ensureAdhocServerLocked(strings.TrimSpace(addrFallback), passwordOverride)
	}
	mc := h.conns[serverID]
	if mc == nil && strings.TrimSpace(addrFallback) != "" {
		serverID = h.ensureAdhocServerLocked(strings.TrimSpace(addrFallback), passwordOverride)
		mc = h.conns[serverID]
	}
	if mc == nil {
		h.mu.Unlock()
		return "", errors.New("target server not found")
	}
	oldSrvID := h.activeRoomSrvID
	var oldCl *clientcore.Client
	if oldSrvID != "" && oldSrvID != serverID {
		if oldMc := h.conns[oldSrvID]; oldMc != nil {
			oldCl = oldMc.client
		}
	}
	cl := mc.client
	srvAddr := mc.addr
	h.mu.Unlock()

	if oldCl != nil && oldCl.InRoom() {
		lCtx, lCancel := context.WithTimeout(h.rootCtx, 5*time.Second)
		_ = oldCl.LeaveRoom(lCtx)
		lCancel()
	}

	if cl == nil || !cl.IsConnected() {
		if err := h.ConnectServer(serverID, passwordOverride, timeoutMs); err != nil {
			return "", err
		}
	}

	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	switched, err := cl.JoinRoom(ctx, uint32(roomID))
	if err != nil {
		return "", err
	}

	h.mu.Lock()
	h.activeRoomSrvID = serverID
	h.mu.Unlock()

	payload := map[string]any{
		"serverId":       serverID,
		"serverAddr":     srvAddr,
		"playerId":       cl.PlayerID(),
		"uuid":           cl.PlayerUUID(),
		"clientType":     int(protocol.ClientTypeXR),
		"isAdmin":        cl.IsAdmin(),
		"inRoom":         true,
		"room":           switched.Room,
		"seatIndex":      switched.SeatIndex,
		"spawnTransform": switched.SpawnTransform,
		"players":        switched.Players,
		"encrypted":      cl.IsEncrypted(),
	}
	if switched.Browser != nil {
		payload["browser"] = switched.Browser
	}
	raw, _ := json.Marshal(payload)
	h.emitConnectionsChanged()
	if l := h.getListener(); l != nil {
		l.OnRoomJoined(serverID, string(raw))
	}
	return string(raw), nil
}

func (h *MobileHub) LeaveRoom(timeoutMs int) error {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	h.mu.Lock()
	srvID := h.activeRoomSrvID
	var cl *clientcore.Client
	if srvID != "" {
		if mc := h.conns[srvID]; mc != nil {
			cl = mc.client
		}
	}
	h.activeRoomSrvID = ""
	h.mu.Unlock()

	var err error
	if cl != nil && cl.InRoom() {
		ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
		err = cl.LeaveRoom(ctx)
		cancel()
	}
	if srvID != "" {
		if l := h.getListener(); l != nil {
			l.OnRoomLeft(srvID, "room_leave")
		}
	}
	h.emitConnectionsChanged()
	return err
}

func (h *MobileHub) QueryPresenceJSON(uuidsJSON string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	var uuids []string
	if err := json.Unmarshal([]byte(uuidsJSON), &uuids); err != nil {
		return "", err
	}
	clean := make([]string, 0, len(uuids))
	for _, u := range uuids {
		if norm := protocol.NormalizeUUID(u); norm != "" {
			clean = append(clean, norm)
		}
	}
	if len(clean) == 0 {
		return h.GetPresenceSnapshotJSON(), nil
	}

	h.mu.RLock()
	type srvCl struct {
		id string
		cl *clientcore.Client
	}
	targets := make([]srvCl, 0, len(h.order))
	for _, id := range h.order {
		if mc := h.conns[id]; mc != nil && mc.client != nil && mc.client.IsConnected() {
			targets = append(targets, srvCl{id: id, cl: mc.client})
		}
	}
	h.mu.RUnlock()

	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func(srvID string, cl *clientcore.Client) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
			defer cancel()
			users, err := cl.QueryPresence(ctx, clean)
			if err != nil {
				return
			}
			h.mu.Lock()
			if mc := h.conns[srvID]; mc != nil {
				if mc.presence == nil {
					mc.presence = make(map[string]protocol.UserPresence)
				}
				for _, u := range users {
					if norm := protocol.NormalizeUUID(u.UUID); norm != "" {
						mc.presence[norm] = u
					}
				}
			}
			h.mu.Unlock()
		}(t.id, t.cl)
	}
	wg.Wait()
	h.emitPresenceUpdated()
	return h.GetPresenceSnapshotJSON(), nil
}

func (h *MobileHub) GetPresenceSnapshotJSON() string {
	agg := h.aggregatedPresence()
	b, err := json.Marshal(agg)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func (h *MobileHub) SendDirectMessageJSON(
	targetUUID string,
	text string,
	preferredServerID string,
	peerName string,
) (string, error) {
	norm := protocol.NormalizeUUID(targetUUID)
	if norm == "" {
		return "", errors.New("invalid targetUuid")
	}
	cleanText := strings.TrimSpace(text)
	if cleanText == "" {
		return "", errors.New("message text is empty")
	}

	srvID, srvAddr, _, cl := h.pickServerForDM(norm, preferredServerID)
	if cl == nil {
		return "", errors.New("no connected server available")
	}

	h.mu.RLock()
	ownerUUID := h.identityUUID
	ownerName := h.identityName
	dmStore := h.dmStore
	h.mu.RUnlock()

	nowMs := time.Now().UnixMilli()
	clientMsgID := fmt.Sprintf("cmsg-%d-%d", nowMs, h.dmSeq.Add(1))
	rec := clientcore.DMRecord{
		ClientMsgID: clientMsgID,
		PeerUUID:    norm,
		FromUUID:    ownerUUID,
		FromName:    ownerName,
		Text:        cleanText,
		Timestamp:   nowMs,
		ServerID:    srvID,
		ServerAddr:  srvAddr,
		Outgoing:    true,
		Delivered:   false,
	}
	if strings.TrimSpace(peerName) == "" {
		agg := h.aggregatedPresence()
		if ap, ok := agg[norm]; ok && ap.Name != "" {
			peerName = ap.Name
		}
	}
	if err := cl.SendDirectMessage(norm, cleanText, clientMsgID); err != nil {
		return "", err
	}
	if dmStore != nil {
		saved, _ := dmStore.Append(ownerUUID, rec, peerName, false)
		rec = saved
	}
	b, _ := json.Marshal(rec)
	return string(b), nil
}

func (h *MobileHub) GetDMConversationsJSON() string {
	h.mu.RLock()
	dmStore := h.dmStore
	ownerUUID := h.identityUUID
	h.mu.RUnlock()
	if dmStore == nil {
		return "{\"totalUnread\":0,\"conversations\":[]}"
	}
	convs := dmStore.Conversations(ownerUUID)
	if convs == nil {
		convs = []clientcore.DMConversationSummary{}
	}
	totalUnread := 0
	for _, c := range convs {
		totalUnread += c.UnreadCount
	}
	b, _ := json.Marshal(map[string]any{
		"totalUnread":   totalUnread,
		"conversations": convs,
	})
	return string(b)
}

func (h *MobileHub) GetDMHistoryJSON(peerUUID string) string {
	h.mu.RLock()
	dmStore := h.dmStore
	ownerUUID := h.identityUUID
	h.mu.RUnlock()
	if dmStore == nil {
		return "[]"
	}
	hist := dmStore.History(ownerUUID, peerUUID)
	if len(hist) == 0 {
		return "[]"
	}
	b, err := json.Marshal(hist)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func (h *MobileHub) MarkDMRead(peerUUID string) string {
	h.mu.RLock()
	dmStore := h.dmStore
	ownerUUID := h.identityUUID
	h.mu.RUnlock()
	if dmStore != nil {
		dmStore.MarkRead(ownerUUID, peerUUID)
	}
	return h.GetDMConversationsJSON()
}

// --- Active Room Pass-Throughs ---

func (h *MobileHub) activeRoomClient() *clientcore.Client {
	h.mu.RLock()
	srvID := h.activeRoomSrvID
	var cl *clientcore.Client
	if srvID != "" {
		if mc := h.conns[srvID]; mc != nil {
			cl = mc.client
		}
	}
	h.mu.RUnlock()
	return cl
}

func (h *MobileHub) ActiveServerID() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.activeRoomSrvID
}

func (h *MobileHub) IsInRoom() bool {
	cl := h.activeRoomClient()
	return cl != nil && cl.InRoom()
}

func (h *MobileHub) IsEncrypted() bool {
	cl := h.activeRoomClient()
	return cl != nil && cl.IsEncrypted()
}

func (h *MobileHub) PlayerID() int64 {
	cl := h.activeRoomClient()
	if cl == nil {
		return 0
	}
	return int64(cl.PlayerID())
}

func (h *MobileHub) PlayerUUID() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.identityUUID
}

func (h *MobileHub) IsAdmin() bool {
	cl := h.activeRoomClient()
	return cl != nil && cl.IsAdmin()
}

func (h *MobileHub) RTTMs() int64 {
	cl := h.activeRoomClient()
	if cl == nil {
		return 0
	}
	return cl.RTTMs()
}

func (h *MobileHub) SeatIndex() int {
	cl := h.activeRoomClient()
	if cl == nil {
		return 0
	}
	return cl.SeatIndex()
}

func (h *MobileHub) SendTransform(px, py, pz, rx, ry, rz, rw float32) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	return cl.SendTransform(protocol.Transform{
		Pos: [3]float32{px, py, pz},
		Rot: [4]float32{rx, ry, rz, rw},
	})
}

func (h *MobileHub) SendPoseCompact(compactFrame []byte) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	return cl.SendPoseCompact(compactFrame)
}

func (h *MobileHub) CancelUpload(serverID string, avatar bool) {
	h.mu.RLock()
	mc := h.conns[serverID]
	var cl *clientcore.Client
	if mc != nil {
		cl = mc.client
	}
	h.mu.RUnlock()
	if cl != nil {
		cl.CancelUpload(avatar)
	}
}

func (h *MobileHub) UploadAvatarFile(filePath string, fileName string, timeoutMs int) (string, error) {
	cl := h.activeRoomClient()
	if cl == nil {
		return "", errors.New("not in room")
	}
	if timeoutMs <= 0 {
		timeoutMs = int(clientcore.AssetUploadTimeout.Milliseconds())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	hash, _, err := cl.UploadAndAnnounceAvatarFromFile(ctx, filePath, fileName)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	h.identityAvatar = hash
	h.mu.Unlock()
	return hash, nil
}

func (h *MobileHub) EnsurePlainAvatarFile(hash string, encrypted bool, iv string, timeoutMs int) (string, error) {
	cl := h.activeRoomClient()
	if cl == nil {
		return "", errors.New("not in room")
	}
	if timeoutMs <= 0 {
		timeoutMs = int(clientcore.AssetDownloadTimeout.Milliseconds())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	plainPath, _, err := cl.EnsurePlainAvatarFile(ctx, hash, encrypted, iv)
	return plainPath, err
}

func (h *MobileHub) ClearAvatar() error {
	h.mu.Lock()
	h.identityAvatar = ""
	h.mu.Unlock()
	cl := h.activeRoomClient()
	if cl == nil {
		return nil
	}
	return cl.SendAvatarUpdate("", "", 0)
}

func (h *MobileHub) SendVoicePCM16(pcm16 []byte) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	if len(pcm16) == 0 {
		return errors.New("voice payload is empty")
	}
	return cl.SendVoice(protocol.FlagVoicePCM16, pcm16)
}

func (h *MobileHub) PollRemoteStates(lastSeq int64) ([]byte, error) {
	cl := h.activeRoomClient()
	if cl == nil {
		return nil, nil
	}
	if lastSeq < 0 {
		lastSeq = 0
	}
	_, compact := cl.PollRemoteStatesCompact(uint64(lastSeq))
	return compact, nil
}

func (h *MobileHub) PollVoiceFrames(maxFrames int) ([]byte, error) {
	cl := h.activeRoomClient()
	if cl == nil {
		return nil, nil
	}
	return cl.PollVoiceFramesCompact(maxFrames), nil
}

func (h *MobileHub) SendChat(text string) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	return cl.SendChat(text)
}

func (h *MobileHub) SendPlayerPhoto(jpegBytes []byte, width int, height int) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	return cl.SendPlayerPhoto(jpegBytes, width, height)
}

func (h *MobileHub) SendPlayerStatus(status, text string, ttlMs int64) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	return cl.SendPlayerStatus(status, text, ttlMs)
}

func (h *MobileHub) SelectSeat(seatIndex int) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	return cl.SelectSeat(seatIndex)
}

func (h *MobileHub) SwitchRoom(roomID int) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	if roomID < 0 {
		return errors.New("roomId must be >= 0")
	}
	return cl.SwitchRoom(uint32(roomID))
}

func (h *MobileHub) UpdateRoomLayoutWithRadius(layoutType int, roundRadius float64) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	var radiusPtr *float32
	if roundRadius > 0 {
		rr := protocol.NormalizeRoundRadius(float32(roundRadius))
		radiusPtr = &rr
	}
	return cl.UpdateRoomLayoutWithRadius(protocol.RoomLayoutType(layoutType), radiusPtr)
}

func (h *MobileHub) UpdatePlayerRole(playerID int64, uuid string, isAdmin bool) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	var pid uint32
	if playerID > 0 {
		pid = uint32(playerID)
	}
	return cl.UpdatePlayerRole(pid, uuid, isAdmin)
}

func (h *MobileHub) UpdateRoomWorld(action string, worldType int) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	return cl.UpdateRoomWorld(action, protocol.RoomWorldType(worldType), "")
}

func (h *MobileHub) SendXRWorldSyncJSON(syncJSON string) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	var sync protocol.XRWorldSyncData
	if err := json.Unmarshal([]byte(syncJSON), &sync); err != nil {
		return err
	}
	return cl.SendXRWorldSync(sync)
}

func (h *MobileHub) SetWorldSubscribed(subscribed bool) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	return cl.SetWorldSubscribed(subscribed)
}

func (h *MobileHub) SendBrowserControl(reqJSON string) error {
	cl := h.activeRoomClient()
	if cl == nil {
		return errors.New("not in room")
	}
	var req protocol.BrowserControlRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return err
	}
	return cl.SendBrowserControl(req)
}

func (h *MobileHub) DiscoverLANServersJSON(port int, timeoutMs int) (string, error) {
	if port <= 0 {
		port = 25545
	}
	if timeoutMs <= 0 {
		timeoutMs = 1200
	}
	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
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

func (h *MobileHub) ProbeServerHealthJSON(serverAddr string, timeoutMs int) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	ctx, cancel := context.WithTimeout(h.rootCtx, time.Duration(timeoutMs)*time.Millisecond)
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

func (h *MobileHub) Close() {
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return
	}
	h.stopped = true
	cancel := h.rootCancel
	clients := make([]*clientcore.Client, 0, len(h.conns))
	cancels := make([]context.CancelFunc, 0, len(h.conns))
	for _, mc := range h.conns {
		if mc == nil {
			continue
		}
		if mc.connCancel != nil {
			cancels = append(cancels, mc.connCancel)
			mc.connCancel = nil
		}
		if mc.client != nil {
			clients = append(clients, mc.client)
		}
	}
	h.activeRoomSrvID = ""
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, fn := range cancels {
		fn()
	}
	for _, cl := range clients {
		cl.Disconnect()
	}
}

// --- Internal Helpers ---

func normalizeMobileHTTPKey(addr string) string {
	hb, _, err := clientcore.NormalizeServerURLs(addr)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(addr))
	}
	hb = strings.ToLower(hb)
	hb = strings.Replace(hb, "://localhost:", "://127.0.0.1:", 1)
	return hb
}

func (h *MobileHub) connectedClientsLocked() []*clientcore.Client {
	out := make([]*clientcore.Client, 0, len(h.conns))
	for _, id := range h.order {
		mc := h.conns[id]
		if mc != nil && mc.client != nil && mc.client.IsConnected() {
			out = append(out, mc.client)
		}
	}
	return out
}

func (h *MobileHub) ensureAdhocServerLocked(addr string, password string) string {
	hb := normalizeMobileHTTPKey(addr)
	for _, id := range h.order {
		mc := h.conns[id]
		if mc != nil && mc.httpBase == hb {
			if strings.TrimSpace(password) != "" {
				mc.password = password
			}
			return id
		}
	}
	id := "adhoc-" + hb
	name := addr
	if hHost, pStr, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(addr, "http://"), "https://")); err == nil {
		if p, pErr := strconv.Atoi(pStr); pErr == nil && p > 0 {
			name = fmt.Sprintf("%s:%d", hHost, p)
		}
	}
	mc := &managedHubConn{
		id:        id,
		name:      name,
		addr:      addr,
		httpBase:  hb,
		password:  password,
		transient: true,
		state:     "disconnected",
		presence:  make(map[string]protocol.UserPresence),
	}
	mc.client = h.newManagedClientLocked(id)
	h.conns[id] = mc
	h.order = append(h.order, id)
	return id
}

func (h *MobileHub) newManagedClientLocked(serverID string) *clientcore.Client {
	var clRef *clientcore.Client
	isActiveRoom := func() bool {
		h.mu.RLock()
		active := h.activeRoomSrvID == serverID && clRef != nil
		h.mu.RUnlock()
		return active
	}
	cb := clientcore.Callbacks{
		OnConnected: func(_ protocol.WelcomeData) {
			h.emitConnectionsChanged()
		},
		OnDisconnected: func(err error) {
			h.handleServerDisconnected(serverID, clRef, err)
		},
		OnRoomLeft: func(ev protocol.RoomLeftData) {
			h.handleServerRoomLeft(serverID, clRef, ev)
		},
		OnRoomList: func(ev protocol.RoomsResponse) {
			rooms := append([]protocol.RoomInfo(nil), ev.Rooms...)
			if rooms == nil {
				rooms = []protocol.RoomInfo{}
			}
			h.mu.Lock()
			if mc := h.conns[serverID]; mc != nil {
				mc.rooms = rooms
			}
			h.mu.Unlock()
			h.emitRoomsUpdated(serverID, rooms)
			h.emitConnectionsChanged()
		},
		OnAnnouncementChanged: h.emitConnectionsChanged,
		OnRoomsUpdated: func(ev protocol.RoomsUpdatedData) {
			rooms := append([]protocol.RoomInfo(nil), ev.Rooms...)
			if rooms == nil {
				rooms = []protocol.RoomInfo{}
			}
			h.mu.Lock()
			if mc := h.conns[serverID]; mc != nil {
				mc.rooms = rooms
			}
			h.mu.Unlock()
			h.emitRoomsUpdated(serverID, rooms)
			h.emitConnectionsChanged()
		},
		OnWorldList: func(ev protocol.WorldsResponse) {
			worlds := append([]protocol.WorldInfo(nil), ev.Worlds...)
			if worlds == nil {
				worlds = []protocol.WorldInfo{}
			}
			h.mu.Lock()
			if mc := h.conns[serverID]; mc != nil {
				mc.worlds = worlds
			}
			h.mu.Unlock()
			h.emitWorldsUpdated(serverID, worlds)
			h.emitConnectionsChanged()
		},
		OnWorldsUpdated: func(ev protocol.WorldsUpdatedData) {
			worlds := append([]protocol.WorldInfo(nil), ev.Worlds...)
			if worlds == nil {
				worlds = []protocol.WorldInfo{}
			}
			h.mu.Lock()
			if mc := h.conns[serverID]; mc != nil {
				mc.worlds = worlds
			}
			h.mu.Unlock()
			h.emitWorldsUpdated(serverID, worlds)
			h.emitConnectionsChanged()
		},
		OnPresenceResult: func(ev protocol.PresenceResultData) {
			h.mu.Lock()
			if mc := h.conns[serverID]; mc != nil {
				if mc.presence == nil {
					mc.presence = make(map[string]protocol.UserPresence)
				}
				for _, u := range ev.Users {
					if norm := protocol.NormalizeUUID(u.UUID); norm != "" {
						mc.presence[norm] = u
					}
				}
			}
			h.mu.Unlock()
			h.emitPresenceUpdated()
		},
		OnPresenceUpdate: func(ev protocol.PresenceUpdateData) {
			norm := protocol.NormalizeUUID(ev.User.UUID)
			if norm == "" {
				return
			}
			h.mu.Lock()
			if mc := h.conns[serverID]; mc != nil {
				if mc.presence == nil {
					mc.presence = make(map[string]protocol.UserPresence)
				}
				mc.presence[norm] = ev.User
			}
			h.mu.Unlock()
			h.emitPresenceUpdated()
		},
		OnDirectMessage: func(msg protocol.DMMessageData) {
			h.handleIncomingDM(serverID, msg)
		},
		OnDirectMessageAck: func(ack protocol.DMAckData) {
			h.handleDMAck(serverID, ack)
		},
		OnPlayerJoin: func(p protocol.PlayerState) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(p); err == nil {
					l.OnPlayerJoin(string(b))
				}
			}
		},
		OnPlayerLeave: func(ev protocol.PlayerLeaveData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				l.OnPlayerLeave(int64(ev.PlayerID), ev.Reason)
			}
		},
		OnAvatarUpload: func(fileName string, sent, total, speed int64) {
			h.emitUploadProgress(serverID, "avatar", fileName, sent, total, speed)
		},
		OnAvatarUpdate: func(ev protocol.AvatarUpdatedData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnAvatarUpdated(string(b))
				}
			}
		},
		OnSeatUpdated: func(ev protocol.SeatUpdatedData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnSeatUpdated(string(b))
				}
			}
		},
		OnRoomSwitched: func(ev protocol.RoomSwitchedData) {
			h.emitConnectionsChanged()
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnRoomSwitched(string(b))
				}
			}
		},
		OnRoomLayoutUpdated: func(ev protocol.RoomLayoutUpdatedData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnRoomLayoutUpdated(string(b))
				}
			}
		},
		OnRoomWorldUpdated: func(ev protocol.RoomWorldUpdatedData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnRoomWorldUpdated(string(b))
				}
			}
		},
		OnXRWorldSync: func(ev protocol.XRWorldSyncData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnXRWorldSync(string(b))
				}
			}
		},
		OnPlayerRoleUpdated: func(ev protocol.PlayerRoleUpdatedData) {
			h.emitConnectionsChanged()
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnPlayerRoleUpdated(string(b))
				}
			}
		},
		OnChat: func(ev protocol.ChatBroadcastData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnChat(string(b))
				}
			}
		},
		OnPlayerStatus: func(ev protocol.PlayerStatusBroadcastData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnPlayerStatus(string(b))
				}
			}
		},
		OnBrowserState: func(ev protocol.BrowserStateData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				if b, err := json.Marshal(ev); err == nil {
					l.OnBrowserState(string(b))
				}
			}
		},
		OnServerError: func(ev protocol.ErrorData) {
			if !isActiveRoom() {
				return
			}
			if l := h.getListener(); l != nil {
				l.OnServerError(ev.Code, ev.Message)
			}
		},
	}

	clRef = clientcore.NewClientLazyCache(cb)
	if h.cacheDir != "" {
		_ = clRef.SetAvatarCacheDir(h.cacheDir)
	}
	clRef.SetRealtimeSendInterval(h.realtimeInterval)
	clRef.SetHeartbeatTimeout(h.heartbeatTimeout)
	return clRef
}

func (h *MobileHub) startAutoLoop(serverID string) {
	h.mu.Lock()
	mc := h.conns[serverID]
	if mc == nil || h.stopped || mc.connCancel != nil {
		h.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(h.rootCtx)
	gen := h.loopSeq.Add(1)
	mc.connCancel = cancel
	mc.loopGen = gen
	h.mu.Unlock()

	go func() {
		backoffs := []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second}
		attempt := 0
		for {
			if loopCtx.Err() != nil {
				return
			}
			h.mu.RLock()
			cur := h.conns[serverID]
			shouldConnect := cur != nil && !cur.manualClosed && (cur.autoConnect || cur.isEmbedded) && cur.loopGen == gen
			alreadyConn := cur != nil && cur.client != nil && cur.client.IsConnected()
			h.mu.RUnlock()
			if !shouldConnect || alreadyConn {
				h.mu.Lock()
				if mc2 := h.conns[serverID]; mc2 != nil && mc2.loopGen == gen {
					mc2.connCancel = nil
				}
				h.mu.Unlock()
				return
			}

			err := h.connectServer(loopCtx, serverID, "", 6000)
			if err == nil {
				h.mu.Lock()
				if mc2 := h.conns[serverID]; mc2 != nil && mc2.loopGen == gen {
					mc2.connCancel = nil
				}
				h.mu.Unlock()
				return
			}
			if errors.Is(err, moderation.ErrNickname) || strings.Contains(strings.ToLower(err.Error()), "invalid room password") {
				h.mu.Lock()
				if mc2 := h.conns[serverID]; mc2 != nil && mc2.loopGen == gen {
					mc2.connCancel = nil
				}
				h.mu.Unlock()
				return
			}

			waitDur := backoffs[attempt]
			if attempt < len(backoffs)-1 {
				attempt++
			}
			h.mu.Lock()
			if mc2 := h.conns[serverID]; mc2 != nil && mc2.loopGen == gen && !mc2.manualClosed && mc2.state != "connected" {
				mc2.state = "reconnecting"
			}
			h.mu.Unlock()
			h.emitConnectionsChanged()

			timer := time.NewTimer(waitDur)
			select {
			case <-loopCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
}

func (h *MobileHub) handleServerDisconnected(serverID string, cl *clientcore.Client, err error) {
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	isDup := strings.Contains(strings.ToLower(errMsg), "duplicate_login")

	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return
	}
	mc := h.conns[serverID]
	if mc == nil || mc.client != cl {
		h.mu.Unlock()
		return
	}
	wasActive := h.activeRoomSrvID == serverID
	if wasActive {
		h.activeRoomSrvID = ""
	}
	shouldRetry := !mc.manualClosed && (mc.autoConnect || mc.isEmbedded) && !isDup
	if mc.manualClosed {
		mc.state = "disconnected"
	} else if shouldRetry {
		mc.state = "reconnecting"
	} else {
		mc.state = "error"
	}
	mc.lastError = errMsg
	mc.rooms = nil
	mc.worlds = nil
	mc.presence = make(map[string]protocol.UserPresence)
	h.mu.Unlock()

	if wasActive {
		if l := h.getListener(); l != nil {
			l.OnDisconnected(errMsg)
		}
	}
	h.emitConnectionsChanged()
	h.emitPresenceUpdated()

	if shouldRetry {
		time.AfterFunc(2*time.Second, func() {
			h.startAutoLoop(serverID)
		})
	}
}

func (h *MobileHub) handleServerRoomLeft(serverID string, cl *clientcore.Client, ev protocol.RoomLeftData) {
	h.mu.Lock()
	wasActive := h.activeRoomSrvID == serverID && h.conns[serverID] != nil && h.conns[serverID].client == cl
	if wasActive {
		h.activeRoomSrvID = ""
	}
	h.mu.Unlock()

	if wasActive {
		if l := h.getListener(); l != nil {
			l.OnRoomLeft(serverID, ev.Reason)
		}
	}
	h.emitConnectionsChanged()
}

func (h *MobileHub) snapshotConnections() hubConnectionsSnapshot {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]hubServerConnView, 0, len(h.order))
	for _, id := range h.order {
		mc := h.conns[id]
		if mc == nil {
			continue
		}
		rooms := append([]protocol.RoomInfo(nil), mc.rooms...)
		if rooms == nil {
			rooms = []protocol.RoomInfo{}
		}
		worlds := append([]protocol.WorldInfo(nil), mc.worlds...)
		if worlds == nil {
			worlds = []protocol.WorldInfo{}
		}
		inRoom := mc.client != nil && mc.client.InRoom()
		var roomID uint32
		var roomName string
		if inRoom {
			r := mc.client.Room()
			roomID = r.RoomID
			roomName = r.Name
		}
		rtt := mc.rttMs
		if mc.client != nil && mc.client.IsConnected() && mc.client.RTTMs() > 0 {
			rtt = mc.client.RTTMs()
		}
		isEmbedded := mc.isEmbedded || mc.id == embeddedServerConnID
		connected := mc.client != nil && mc.client.IsConnected()
		isAdmin := isEmbedded || (connected && mc.client.IsAdmin())
		adminPwdEnabled := !isEmbedded && connected && mc.client.AdminPasswordEnabled()
		worldAdminUnlocked := isEmbedded || (connected && mc.client.WorldAdminUnlocked())
		canManageWorlds := isEmbedded || (connected && mc.client.CanManageWorlds())
		out = append(out, hubServerConnView{
			ID:                   mc.id,
			Name:                 mc.name,
			Addr:                 mc.addr,
			AutoConnect:          mc.autoConnect,
			HasPassword:          mc.password != "",
			IsEmbedded:           mc.isEmbedded,
			IsAdmin:              isAdmin,
			Announcement:         mc.client.Announcement(),
			AdminPasswordEnabled: adminPwdEnabled,
			WorldAdminUnlocked:   worldAdminUnlocked,
			CanManageWorlds:      canManageWorlds,
			State:                mc.state,
			InRoom:               inRoom,
			RoomID:               roomID,
			RoomName:             roomName,
			RTTMs:                rtt,
			LastError:            mc.lastError,
			Rooms:                rooms,
			Worlds:               worlds,
		})
	}
	return hubConnectionsSnapshot{
		ActiveRoomServerID: h.activeRoomSrvID,
		Connections:        out,
	}
}

func (h *MobileHub) aggregatedPresence() map[string]hubAggregatedPresence {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make(map[string]hubAggregatedPresence)
	for _, u := range h.friendUUIDs {
		result[u] = hubAggregatedPresence{UUID: u, Online: false}
	}
	for _, id := range h.order {
		mc := h.conns[id]
		if mc == nil || mc.client == nil || !mc.client.IsConnected() {
			continue
		}
		for uuid, up := range mc.presence {
			if !up.Online {
				continue
			}
			cur, exists := result[uuid]
			if !exists || !cur.Online || (up.InRoom && !cur.InRoom) {
				name := strings.TrimSpace(up.Name)
				if name == "" {
					name = cur.Name
				}
				result[uuid] = hubAggregatedPresence{
					UUID:          uuid,
					Online:        true,
					Name:          name,
					ClientType:    up.ClientType,
					InRoom:        up.InRoom,
					ServerID:      mc.id,
					ServerName:    mc.name,
					ServerAddr:    mc.addr,
					RoomID:        up.RoomID,
					RoomName:      up.RoomName,
					WorldID:       up.WorldID,
					WorldName:     up.WorldName,
					IsPrivateRoom: up.IsPrivateRoom,
					CanDirectJoin: up.CanDirectJoin,
				}
			}
		}
	}
	return result
}

func (h *MobileHub) pickServerForDM(targetUUID, preferredServerID string) (id, addr, name string, cl *clientcore.Client) {
	norm := protocol.NormalizeUUID(targetUUID)
	h.mu.RLock()
	defer h.mu.RUnlock()

	if preferredServerID != "" {
		if mc := h.conns[preferredServerID]; mc != nil && mc.client != nil && mc.client.IsConnected() {
			return mc.id, mc.addr, mc.name, mc.client
		}
	}
	if h.activeRoomSrvID != "" {
		if mc := h.conns[h.activeRoomSrvID]; mc != nil && mc.client != nil && mc.client.IsConnected() {
			for _, p := range mc.client.Players() {
				if protocol.NormalizeUUID(p.UUID) == norm {
					return mc.id, mc.addr, mc.name, mc.client
				}
			}
			if up, ok := mc.presence[norm]; ok && up.Online {
				return mc.id, mc.addr, mc.name, mc.client
			}
		}
	}
	for _, cid := range h.order {
		mc := h.conns[cid]
		if mc != nil && mc.client != nil && mc.client.IsConnected() {
			if up, ok := mc.presence[norm]; ok && up.Online {
				return mc.id, mc.addr, mc.name, mc.client
			}
		}
	}
	if h.activeRoomSrvID != "" {
		if mc := h.conns[h.activeRoomSrvID]; mc != nil && mc.client != nil && mc.client.IsConnected() {
			return mc.id, mc.addr, mc.name, mc.client
		}
	}
	for _, cid := range h.order {
		mc := h.conns[cid]
		if mc != nil && mc.client != nil && mc.client.IsConnected() {
			return mc.id, mc.addr, mc.name, mc.client
		}
	}
	return "", "", "", nil
}

func (h *MobileHub) handleIncomingDM(serverID string, msg protocol.DMMessageData) {
	fromUUID := protocol.NormalizeUUID(msg.FromUUID)
	if fromUUID == "" {
		return
	}
	h.mu.RLock()
	mc := h.conns[serverID]
	srvAddr := ""
	srvName := serverID
	if mc != nil {
		srvAddr = mc.addr
		srvName = mc.name
	}
	ownerUUID := h.identityUUID
	dmStore := h.dmStore
	h.mu.RUnlock()

	rec := clientcore.DMRecord{
		MessageID:   msg.MessageID,
		ClientMsgID: msg.ClientMsgID,
		PeerUUID:    fromUUID,
		FromUUID:    fromUUID,
		FromName:    msg.FromName,
		Text:        msg.Text,
		Timestamp:   msg.Timestamp,
		ServerID:    serverID,
		ServerAddr:  srvAddr,
		Outgoing:    false,
		Delivered:   true,
	}
	if dmStore != nil {
		saved, _ := dmStore.Append(ownerUUID, rec, msg.FromName, true)
		rec = saved
	}
	if l := h.getListener(); l != nil {
		b, _ := json.Marshal(map[string]any{
			"serverId":   serverID,
			"serverName": srvName,
			"record":     rec,
		})
		l.OnDirectMessage(string(b))
	}
}

func (h *MobileHub) handleDMAck(serverID string, ack protocol.DMAckData) {
	h.mu.RLock()
	ownerUUID := h.identityUUID
	dmStore := h.dmStore
	h.mu.RUnlock()

	var updated clientcore.DMRecord
	var matched bool
	if dmStore != nil {
		updated, matched = dmStore.UpdateAck(ownerUUID, ack.TargetUUID, ack.ClientMsgID, ack.MessageID, ack.Delivered, ack.Reason)
	}
	if l := h.getListener(); l != nil {
		b, _ := json.Marshal(map[string]any{
			"serverId": serverID,
			"ack":      ack,
			"record":   updated,
			"matched":  matched,
		})
		l.OnDirectMessageAck(string(b))
	}
}

func (h *MobileHub) emitConnectionsChanged() {
	if l := h.getListener(); l != nil {
		l.OnConnectionsChanged(h.GetConnectionsJSON())
	}
}

func (h *MobileHub) emitRoomsUpdated(serverID string, rooms []protocol.RoomInfo) {
	if l := h.getListener(); l != nil {
		if rooms == nil {
			rooms = []protocol.RoomInfo{}
		}
		b, _ := json.Marshal(rooms)
		l.OnServerRoomsUpdated(serverID, string(b))
	}
}

func (h *MobileHub) emitPresenceUpdated() {
	if l := h.getListener(); l != nil {
		l.OnPresenceUpdated(h.GetPresenceSnapshotJSON())
	}
}

// ValidateName returns a user-facing error or an empty string for valid input.
func ValidateName(kind, value string) string {
	if err := moderation.Validate(moderation.Kind(kind), value); err != nil {
		return err.Error()
	}
	return ""
}
