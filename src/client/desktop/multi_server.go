package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sort"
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

type serverConnView struct {
	ID                   string                 `json:"id"`
	Name                 string                 `json:"name"`
	Host                 string                 `json:"host"`
	Port                 int                    `json:"port"`
	Addr                 string                 `json:"addr"`
	AutoConnect          bool                   `json:"autoConnect"`
	HasPassword          bool                   `json:"hasPassword"`
	IsEmbedded           bool                   `json:"isEmbedded"`
	IsAdmin              bool                   `json:"isAdmin"`
	Announcement         *protocol.Announcement `json:"announcement,omitempty"`
	AdminPasswordEnabled bool                   `json:"adminPasswordEnabled"`
	WorldAdminUnlocked   bool                   `json:"worldAdminUnlocked"`
	CanManageWorlds      bool                   `json:"canManageWorlds"`
	State                string                 `json:"state"` // "disconnected" | "connecting" | "connected" | "reconnecting" | "error"
	InRoom               bool                   `json:"inRoom"`
	RoomID               uint32                 `json:"roomId,omitempty"`
	RoomName             string                 `json:"roomName,omitempty"`
	RTTMs                int64                  `json:"rttMs"`
	LastError            string                 `json:"lastError,omitempty"`
	Rooms                []protocol.RoomInfo    `json:"rooms"`
	Worlds               []protocol.WorldInfo   `json:"worlds"`
}

type aggregatedFriendPresence struct {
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

type managedServerConn struct {
	id          string
	name        string
	host        string
	port        int
	addr        string
	httpBase    string
	password    string
	autoConnect bool
	isEmbedded  bool
	transient   bool

	state        string
	lastError    string
	rttMs        int64
	manualClosed bool
	client       *clientcore.Client
	rooms        []protocol.RoomInfo
	worlds       []protocol.WorldInfo
	presence     map[string]protocol.UserPresence

	connCancel context.CancelFunc
	loopGen    uint64
}

type multiServerManager struct {
	bridge *localBridge

	mu              sync.RWMutex
	started         bool
	stopped         bool
	rootCtx         context.Context
	rootCancel      context.CancelFunc
	conns           map[string]*managedServerConn
	order           []string
	activeRoomSrvID string
	loopSeq         atomic.Uint64
	dmClientSeq     atomic.Uint64
}

func newMultiServerManager(b *localBridge) *multiServerManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &multiServerManager{
		bridge:     b,
		rootCtx:    ctx,
		rootCancel: cancel,
		conns:      make(map[string]*managedServerConn),
	}
}

func formatHostPort(host string, port int) string {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		trimmed = "127.0.0.1"
	}
	if port < 1 || port > 65535 {
		port = 25545
	}
	if strings.Contains(trimmed, "://") {
		return trimmed
	}
	if _, _, err := net.SplitHostPort(trimmed); err == nil {
		return trimmed
	}
	return net.JoinHostPort(strings.Trim(trimmed, "[]"), strconv.Itoa(port))
}

func normalizeHTTPKey(addr string) string {
	hb, _, err := clientcore.NormalizeServerURLs(addr)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(addr))
	}
	hb = strings.ToLower(hb)
	hb = strings.Replace(hb, "://localhost:", "://127.0.0.1:", 1)
	return hb
}

func (m *multiServerManager) Start() {
	m.mu.Lock()
	if m.started || m.stopped {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()
	m.SyncFromStore()
}

func (m *multiServerManager) Stop() {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.stopped = true
	cancel := m.rootCancel
	clients := make([]*clientcore.Client, 0, len(m.conns))
	cancels := make([]context.CancelFunc, 0, len(m.conns))
	for _, mc := range m.conns {
		if mc.connCancel != nil {
			cancels = append(cancels, mc.connCancel)
			mc.connCancel = nil
		}
		if mc.client != nil {
			clients = append(clients, mc.client)
		}
	}
	m.activeRoomSrvID = ""
	m.mu.Unlock()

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

func (m *multiServerManager) ActiveRoomServerID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.activeRoomSrvID
}

func (m *multiServerManager) SyncFromStore() {
	if m.bridge == nil {
		return
	}
	m.bridge.cfgMu.Lock()
	store := m.bridge.loadStoreLocked()
	m.bridge.cfgMu.Unlock()

	var embRunning bool
	var embCfg clientcore.EmbeddedServerConfig
	if m.bridge.embedded != nil {
		st := m.bridge.embedded.Status()
		embRunning = st.Running
		embCfg = st.Config
	}

	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}

	keepIDs := make(map[string]struct{})
	newOrder := make([]string, 0, len(store.Servers)+1)

	embeddedHTTP := ""
	if embRunning {
		embAddr := formatHostPort("127.0.0.1", embCfg.Port)
		embeddedHTTP = normalizeHTTPKey(embAddr)
		keepIDs[embeddedServerConnID] = struct{}{}
		newOrder = append(newOrder, embeddedServerConnID)

		mc := m.conns[embeddedServerConnID]
		if mc == nil {
			mc = &managedServerConn{
				id:          embeddedServerConnID,
				isEmbedded:  true,
				state:       "disconnected",
				presence:    make(map[string]protocol.UserPresence),
				autoConnect: true,
			}
			mc.client = m.newManagedClient(embeddedServerConnID)
			m.conns[embeddedServerConnID] = mc
		}
		mc.name = embCfg.ServerName + " (本地内置服)"
		mc.host = "127.0.0.1"
		mc.port = embCfg.Port
		mc.addr = embAddr
		mc.httpBase = embeddedHTTP
		mc.password = embCfg.RoomPassword
		mc.autoConnect = true
		mc.manualClosed = false
	}

	if len(m.bridge.publicServers) > 0 {
		occupied := map[string]bool{embeddedHTTP: true}
		for _, srv := range store.Servers {
			occupied[normalizeHTTPKey(formatHostPort(srv.Host, srv.Port))] = true
			occupied[srv.ID] = true
		}
		for _, srv := range m.bridge.publicServers {
			if !occupied[normalizeHTTPKey(formatHostPort(srv.Host, srv.Port))] && !occupied[srv.ID] {
				srv.AutoConnect = !slices.Contains(store.DisabledPublicServers, srv.ID)
				store.Servers = append(store.Servers, srv)
			}
		}
	}
	for _, srv := range store.Servers {
		keepIDs[srv.ID] = struct{}{}
		newOrder = append(newOrder, srv.ID)
		addr := formatHostPort(srv.Host, srv.Port)
		hb := normalizeHTTPKey(addr)

		mc := m.conns[srv.ID]
		if mc == nil {
			mc = &managedServerConn{
				id:       srv.ID,
				state:    "disconnected",
				presence: make(map[string]protocol.UserPresence),
			}
			mc.client = m.newManagedClient(srv.ID)
			m.conns[srv.ID] = mc
		}
		addrChanged := mc.httpBase != "" && mc.httpBase != hb
		mc.name = srv.Name
		mc.host = srv.Host
		mc.port = srv.Port
		mc.addr = addr
		mc.httpBase = hb
		mc.password = srv.Password
		if srv.AutoConnect && !mc.autoConnect && strings.HasPrefix(srv.ID, "public-") {
			mc.manualClosed = false
		}
		mc.autoConnect = srv.AutoConnect
		mc.isEmbedded = false
		mc.transient = false

		if addrChanged && mc.client != nil && mc.client.IsConnected() {
			go mc.client.Disconnect()
		}
	}

	// Preserve active transient connections (e.g., direct connect or LAN join)
	for id, mc := range m.conns {
		if mc.transient && (mc.state == "connected" || mc.state == "connecting" || m.activeRoomSrvID == id) {
			keepIDs[id] = struct{}{}
			newOrder = append(newOrder, id)
		}
	}

	var toDrop []*managedServerConn
	for id, mc := range m.conns {
		if _, ok := keepIDs[id]; !ok {
			toDrop = append(toDrop, mc)
			delete(m.conns, id)
			if m.activeRoomSrvID == id {
				m.activeRoomSrvID = ""
				m.bridge.setActiveRoomClient(nil, "")
			}
		}
	}
	m.order = newOrder

	// Determine which connections should start auto-connect loops (deduping identical HTTP bases).
	claimedBases := make(map[string]bool)
	if embeddedHTTP != "" {
		claimedBases[embeddedHTTP] = true
	}
	var toStart []string
	var toStop []*managedServerConn
	for _, id := range m.order {
		mc := m.conns[id]
		if mc == nil {
			continue
		}
		if mc.isEmbedded {
			if mc.connCancel == nil && mc.state == "disconnected" {
				toStart = append(toStart, id)
			}
			continue
		}
		if embeddedHTTP != "" && mc.httpBase == embeddedHTTP && m.activeRoomSrvID != id {
			// Localhost saved server points to the running embedded server; avoid duplicate_login loop.
			if mc.connCancel != nil || (mc.client != nil && mc.client.IsConnected()) {
				toStop = append(toStop, mc)
			}
			continue
		}
		if mc.autoConnect && !mc.manualClosed && !claimedBases[mc.httpBase] {
			claimedBases[mc.httpBase] = true
			if mc.connCancel == nil && mc.state != "connected" && mc.state != "connecting" {
				toStart = append(toStart, id)
			}
		} else if !mc.autoConnect && mc.connCancel != nil {
			// Stop background reconnect retries when autoConnect was turned off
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
		}
	}
	m.mu.Unlock()

	for _, mc := range toDrop {
		if mc.connCancel != nil {
			mc.connCancel()
		}
		if mc.client != nil {
			mc.client.Disconnect()
		}
	}
	for _, mc := range toStop {
		m.mu.Lock()
		if mc.connCancel != nil {
			mc.connCancel()
			mc.connCancel = nil
		}
		mc.state = "disconnected"
		mc.rooms = nil
		mc.worlds = nil
		mc.presence = make(map[string]protocol.UserPresence)
		m.mu.Unlock()
		if mc.client != nil {
			mc.client.Disconnect()
		}
	}
	for _, id := range toStart {
		m.startAutoLoop(id)
	}
	m.emitConnectionsUpdated()
}

func (m *multiServerManager) OnProfileChanged() {
	m.mu.RLock()
	var connectedIDs []string
	for _, id := range m.order {
		mc := m.conns[id]
		if mc != nil && mc.client != nil && mc.client.IsConnected() {
			connectedIDs = append(connectedIDs, id)
		}
	}
	m.mu.RUnlock()

	for _, id := range connectedIDs {
		m.mu.RLock()
		mc := m.conns[id]
		var cl *clientcore.Client
		if mc != nil {
			cl = mc.client
		}
		m.mu.RUnlock()
		if cl != nil {
			cl.Disconnect()
		}
		_ = m.ConnectServer(context.Background(), id, "")
	}
}

func (m *multiServerManager) OnFriendsChanged() {
	friendUUIDs := m.getFriendUUIDs()
	m.mu.RLock()
	clients := make([]*clientcore.Client, 0, len(m.conns))
	for _, mc := range m.conns {
		if mc != nil && mc.client != nil && mc.client.IsConnected() {
			clients = append(clients, mc.client)
		}
	}
	m.mu.RUnlock()

	for _, cl := range clients {
		_ = cl.SyncFriends(friendUUIDs)
		_ = cl.SubscribePresence(friendUUIDs)
	}
	if len(friendUUIDs) == 0 {
		m.mu.Lock()
		for _, mc := range m.conns {
			mc.presence = make(map[string]protocol.UserPresence)
		}
		m.mu.Unlock()
		m.bridge.emitEvent("presence_updated", map[string]any{"presence": m.AggregatedPresence()})
	}
}

func (m *multiServerManager) RefreshAllPresence(ctx context.Context) map[string]aggregatedFriendPresence {
	friendUUIDs := m.getFriendUUIDs()
	if len(friendUUIDs) == 0 {
		return map[string]aggregatedFriendPresence{}
	}
	type pair struct {
		id string
		cl *clientcore.Client
	}
	m.mu.RLock()
	var list []pair
	for _, id := range m.order {
		mc := m.conns[id]
		if mc != nil && mc.client != nil && mc.client.IsConnected() {
			list = append(list, pair{id: id, cl: mc.client})
		}
	}
	m.mu.RUnlock()

	var wg sync.WaitGroup
	for _, p := range list {
		wg.Add(1)
		go func(id string, cl *clientcore.Client) {
			defer wg.Done()
			qCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			users, err := cl.QueryPresence(qCtx, friendUUIDs)
			if err != nil {
				return
			}
			m.mu.Lock()
			if mc := m.conns[id]; mc != nil {
				next := make(map[string]protocol.UserPresence, len(users))
				for _, u := range users {
					if u.UUID != "" {
						next[protocol.NormalizeUUID(u.UUID)] = u
					}
				}
				mc.presence = next
			}
			m.mu.Unlock()
		}(p.id, p.cl)
	}
	wg.Wait()

	agg := m.AggregatedPresence()
	m.bridge.emitEvent("presence_updated", map[string]any{"presence": agg})
	return agg
}

func (m *multiServerManager) getFriendUUIDs() []string {
	m.bridge.cfgMu.Lock()
	store := m.bridge.loadStoreLocked()
	m.bridge.cfgMu.Unlock()
	return store.FriendUUIDs()
}

func (m *multiServerManager) activeProfileSnapshot() clientcore.ClientProfile {
	m.bridge.cfgMu.Lock()
	defer m.bridge.cfgMu.Unlock()
	store := m.bridge.loadStoreLocked()
	if idx := store.FindIndex(m.bridge.activeUUID); idx >= 0 {
		return store.Profiles[idx]
	}
	return store.ActiveProfile()
}

func (m *multiServerManager) newManagedClient(serverID string) *clientcore.Client {
	var mcClient *clientcore.Client
	cb := m.bridge.makeClientCallbacks(serverID, func() *clientcore.Client {
		return mcClient
	})
	// Social + presence + DM + disconnect + live admin/rooms overrides layered cleanly
	origOnConn := cb.OnConnected
	cb.OnConnected = func(welcome protocol.WelcomeData) {
		if origOnConn != nil {
			origOnConn(welcome)
		}
		m.emitConnectionsUpdated()
	}
	origOnSwitched := cb.OnRoomSwitched
	cb.OnRoomSwitched = func(ev protocol.RoomSwitchedData) {
		if origOnSwitched != nil {
			origOnSwitched(ev)
		}
		m.emitConnectionsUpdated()
	}
	origOnRole := cb.OnPlayerRoleUpdated
	cb.OnPlayerRoleUpdated = func(ev protocol.PlayerRoleUpdatedData) {
		if origOnRole != nil {
			origOnRole(ev)
		}
		m.emitConnectionsUpdated()
	}
	origOnDisc := cb.OnDisconnected
	cb.OnDisconnected = func(err error) {
		if origOnDisc != nil {
			origOnDisc(err)
		}
		m.handleServerDisconnected(serverID, mcClient, err)
	}
	cb.OnRoomLeft = func(ev protocol.RoomLeftData) {
		m.handleServerRoomLeft(serverID, mcClient, ev)
	}
	cb.OnRoomList = func(ev protocol.RoomsResponse) {
		rooms := append([]protocol.RoomInfo(nil), ev.Rooms...)
		if rooms == nil {
			rooms = []protocol.RoomInfo{}
		}
		m.mu.Lock()
		if mc := m.conns[serverID]; mc != nil {
			mc.rooms = rooms
		}
		m.mu.Unlock()
		m.bridge.emitEvent("server_rooms_updated", map[string]any{
			"serverId": serverID,
			"rooms":    rooms,
		})
		m.emitConnectionsUpdated()
	}
	cb.OnWorldList = func(ev protocol.WorldsResponse) {
		worlds := append([]protocol.WorldInfo(nil), ev.Worlds...)
		if worlds == nil {
			worlds = []protocol.WorldInfo{}
		}
		m.mu.Lock()
		if mc := m.conns[serverID]; mc != nil {
			mc.worlds = worlds
		}
		m.mu.Unlock()
		m.bridge.emitEvent("server_worlds_updated", map[string]any{
			"serverId": serverID,
			"worlds":   worlds,
		})
		m.emitConnectionsUpdated()
	}
	cb.OnWorldsUpdated = func(ev protocol.WorldsUpdatedData) {
		worlds := append([]protocol.WorldInfo(nil), ev.Worlds...)
		if worlds == nil {
			worlds = []protocol.WorldInfo{}
		}
		m.mu.Lock()
		if mc := m.conns[serverID]; mc != nil {
			mc.worlds = worlds
		}
		m.mu.Unlock()
		m.bridge.emitEvent("server_worlds_updated", map[string]any{
			"serverId":       serverID,
			"worlds":         worlds,
			"deletedWorldId": ev.DeletedWorldID,
		})
		m.emitConnectionsUpdated()
	}
	cb.OnAnnouncementChanged = m.emitConnectionsUpdated
	cb.OnRoomsUpdated = func(ev protocol.RoomsUpdatedData) {
		rooms := append([]protocol.RoomInfo(nil), ev.Rooms...)
		if rooms == nil {
			rooms = []protocol.RoomInfo{}
		}
		m.mu.Lock()
		if mc := m.conns[serverID]; mc != nil {
			mc.rooms = rooms
		}
		isActiveSrv := m.activeRoomSrvID == serverID
		m.mu.Unlock()
		m.bridge.emitEvent("server_rooms_updated", map[string]any{
			"serverId":      serverID,
			"rooms":         rooms,
			"deletedRoomId": ev.DeletedRoomID,
		})
		if isActiveSrv {
			m.bridge.emitEvent("rooms_updated", map[string]any{
				"rooms":         rooms,
				"deletedRoomId": ev.DeletedRoomID,
			})
		}
		m.emitConnectionsUpdated()
	}
	cb.OnPresenceResult = func(ev protocol.PresenceResultData) {
		m.mu.Lock()
		if mc := m.conns[serverID]; mc != nil {
			if mc.presence == nil {
				mc.presence = make(map[string]protocol.UserPresence)
			}
			for _, u := range ev.Users {
				if norm := protocol.NormalizeUUID(u.UUID); norm != "" {
					mc.presence[norm] = u
				}
			}
		}
		m.mu.Unlock()
		m.bridge.emitEvent("presence_updated", map[string]any{
			"presence": m.AggregatedPresence(),
		})
	}
	cb.OnPresenceUpdate = func(ev protocol.PresenceUpdateData) {
		norm := protocol.NormalizeUUID(ev.User.UUID)
		if norm == "" {
			return
		}
		m.mu.Lock()
		if mc := m.conns[serverID]; mc != nil {
			if mc.presence == nil {
				mc.presence = make(map[string]protocol.UserPresence)
			}
			mc.presence[norm] = ev.User
		}
		m.mu.Unlock()
		m.bridge.emitEvent("presence_updated", map[string]any{
			"presence": m.AggregatedPresence(),
		})
	}
	cb.OnDirectMessage = func(msg protocol.DMMessageData) {
		m.handleIncomingDM(serverID, msg)
	}
	cb.OnDirectMessageAck = func(ack protocol.DMAckData) {
		m.handleDMAck(serverID, ack)
	}

	mcClient = clientcore.NewClientWithCache(cb, m.bridge.client.AvatarCache())
	return mcClient
}

func (m *multiServerManager) ConnectServer(ctx context.Context, serverID string, passwordOverride string) error {
	m.mu.Lock()
	if ctx.Err() != nil {
		m.mu.Unlock()
		return ctx.Err()
	}
	if m.stopped {
		m.mu.Unlock()
		return errors.New("bridge stopped")
	}
	mc := m.conns[serverID]
	if mc == nil {
		m.mu.Unlock()
		return errors.New("server not found")
	}
	if mc.client != nil && mc.client.IsConnected() {
		m.mu.Unlock()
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
	m.mu.Unlock()

	m.emitConnectionsUpdated()

	profile := m.activeProfileSnapshot()
	if m.bridge.embedded != nil {
		if isEmbedded {
			m.bridge.embedded.EnsureHostAdmin(profile.UUID)
		} else {
			m.bridge.embedded.EnsureHostAdminForTarget(addr, profile.UUID)
		}
	}
	ct := m.bridge.effectiveClientType()
	friendUUIDs := m.getFriendUUIDs()
	_, err := cl.Connect(ctx, clientcore.ConnectOptions{
		ServerAddr:  addr,
		UUID:        profile.UUID,
		Name:        profile.Name,
		ClientType:  ct,
		Password:    pwd,
		SocialOnly:  true,
		FriendUUIDs: friendUUIDs,
	})
	if err != nil {
		m.mu.Lock()
		if mc2 := m.conns[serverID]; mc2 == mc && !mc.manualClosed {
			mc2.state = "error"
			mc2.lastError = err.Error()
		}
		m.mu.Unlock()
		m.emitConnectionsUpdated()
		return err
	}

	m.mu.Lock()
	if m.conns[serverID] != mc || mc.manualClosed {
		m.mu.Unlock()
		cl.Disconnect()
		return context.Canceled
	}
	mc.state = "connected"
	mc.lastError = ""
	mc.rttMs = cl.RTTMs()
	m.mu.Unlock()

	// Fetch initial room list + world list + subscribe friend presence
	go func() {
		fCtx, cancel := context.WithTimeout(m.rootCtx, 5*time.Second)
		defer cancel()
		if worlds, wErr := cl.FetchWorlds(fCtx); wErr == nil {
			m.mu.Lock()
			if mc2 := m.conns[serverID]; mc2 != nil {
				mc2.worlds = worlds
			}
			m.mu.Unlock()
			m.bridge.emitEvent("server_worlds_updated", map[string]any{
				"serverId": serverID,
				"worlds":   worlds,
			})
		}
		if rooms, rErr := cl.FetchRooms(fCtx); rErr == nil {
			m.mu.Lock()
			if mc2 := m.conns[serverID]; mc2 != nil {
				mc2.rooms = rooms
			}
			m.mu.Unlock()
			m.bridge.emitEvent("server_rooms_updated", map[string]any{
				"serverId": serverID,
				"rooms":    rooms,
			})
		}
		if fUUIDs := m.getFriendUUIDs(); len(fUUIDs) > 0 {
			_ = cl.SubscribePresence(fUUIDs)
		}
		m.emitConnectionsUpdated()
	}()

	m.emitConnectionsUpdated()
	return nil
}

func (m *multiServerManager) DisconnectServer(serverID string) error {
	m.mu.Lock()
	mc := m.conns[serverID]
	if mc == nil {
		m.mu.Unlock()
		return errors.New("server not found")
	}
	mc.manualClosed = true
	if mc.connCancel != nil {
		mc.connCancel()
		mc.connCancel = nil
	}
	wasActiveRoom := m.activeRoomSrvID == serverID
	if wasActiveRoom {
		m.activeRoomSrvID = ""
		m.bridge.setActiveRoomClient(nil, "")
	}
	mc.state = "disconnected"
	mc.lastError = ""
	mc.rooms = nil
	mc.worlds = nil
	mc.presence = make(map[string]protocol.UserPresence)
	cl := mc.client
	m.mu.Unlock()

	if cl != nil {
		cl.Disconnect()
	}
	if wasActiveRoom {
		m.bridge.emitEvent("room_left", protocol.RoomLeftData{Reason: "server_disconnect"})
	}
	m.emitConnectionsUpdated()
	m.bridge.emitEvent("presence_updated", map[string]any{"presence": m.AggregatedPresence()})
	return nil
}

func (m *multiServerManager) startAutoLoop(serverID string) {
	m.mu.Lock()
	mc := m.conns[serverID]
	if mc == nil || m.stopped || mc.connCancel != nil {
		m.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(m.rootCtx)
	gen := m.loopSeq.Add(1)
	mc.connCancel = cancel
	mc.loopGen = gen
	m.mu.Unlock()

	go func() {
		backoffs := []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second}
		attempt := 0
		for {
			if loopCtx.Err() != nil {
				return
			}
			m.mu.RLock()
			cur := m.conns[serverID]
			shouldConnect := cur != nil && !cur.manualClosed && (cur.autoConnect || cur.isEmbedded) && cur.loopGen == gen
			alreadyConn := cur != nil && cur.client != nil && cur.client.IsConnected()
			m.mu.RUnlock()
			if !shouldConnect {
				m.mu.Lock()
				if mc2 := m.conns[serverID]; mc2 != nil && mc2.loopGen == gen {
					mc2.connCancel = nil
				}
				m.mu.Unlock()
				return
			}
			if !alreadyConn {
				cCtx, cCancel := context.WithTimeout(loopCtx, 6*time.Second)
				err := m.ConnectServer(cCtx, serverID, "")
				cCancel()
				if err == nil {
					attempt = 0
					m.mu.Lock()
					if mc2 := m.conns[serverID]; mc2 != nil && mc2.loopGen == gen {
						mc2.connCancel = nil
					}
					m.mu.Unlock()
					return
				}
				if errors.Is(err, moderation.ErrNickname) || strings.Contains(strings.ToLower(err.Error()), "invalid room password") {
					// Wait for user password instead of tight retry loop
					m.mu.Lock()
					if mc2 := m.conns[serverID]; mc2 != nil && mc2.loopGen == gen {
						mc2.connCancel = nil
					}
					m.mu.Unlock()
					return
				}
			} else {
				m.mu.Lock()
				if mc2 := m.conns[serverID]; mc2 != nil && mc2.loopGen == gen {
					mc2.connCancel = nil
				}
				m.mu.Unlock()
				return
			}

			waitDur := backoffs[attempt]
			if attempt < len(backoffs)-1 {
				attempt++
			}
			m.mu.Lock()
			if mc2 := m.conns[serverID]; mc2 != nil && mc2.loopGen == gen && !mc2.manualClosed && mc2.state != "connected" {
				mc2.state = "reconnecting"
			}
			m.mu.Unlock()
			m.emitConnectionsUpdated()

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

func (m *multiServerManager) handleServerDisconnected(serverID string, cl *clientcore.Client, err error) {
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	isDup := strings.Contains(strings.ToLower(errMsg), "duplicate_login")

	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	mc := m.conns[serverID]
	if mc == nil || mc.client != cl {
		m.mu.Unlock()
		return
	}
	wasActive := m.activeRoomSrvID == serverID
	if wasActive {
		m.activeRoomSrvID = ""
		m.bridge.setActiveRoomClient(nil, "")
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
	m.mu.Unlock()

	if wasActive {
		m.bridge.emitEvent("disconnected", map[string]string{"reason": errMsg})
		m.bridge.botGateway.PublishEvent("lifecycle", "disconnected", map[string]string{"reason": errMsg})
	}
	m.emitConnectionsUpdated()
	m.bridge.emitEvent("presence_updated", map[string]any{"presence": m.AggregatedPresence()})

	if shouldRetry {
		time.AfterFunc(2*time.Second, func() {
			m.startAutoLoop(serverID)
		})
	}
}

func (m *multiServerManager) handleServerRoomLeft(serverID string, cl *clientcore.Client, ev protocol.RoomLeftData) {
	m.mu.Lock()
	wasActive := m.activeRoomSrvID == serverID && m.bridge.activeClient() == cl
	if wasActive {
		m.activeRoomSrvID = ""
		m.bridge.setActiveRoomClient(nil, "")
	}
	m.mu.Unlock()

	if wasActive {
		m.bridge.clearLocalTransform()
		m.bridge.botGateway.ClearWorldSemantics()
		m.bridge.botGateway.thinkingActive.Store(false)
		m.bridge.emitEvent("room_left", ev)
		m.bridge.botGateway.PublishEvent("lifecycle", "room_left", ev)
	}
	m.emitConnectionsUpdated()
}

func (m *multiServerManager) ensureAdhocServerLocked(addr, password string) string {
	hb := normalizeHTTPKey(addr)
	for _, id := range m.order {
		mc := m.conns[id]
		if mc != nil && mc.httpBase == hb {
			if strings.TrimSpace(password) != "" {
				mc.password = password
			}
			return id
		}
	}
	id := "adhoc-" + hb
	host := addr
	port := 25545
	if h, pStr, err := net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(addr, "http://"), "https://")); err == nil {
		host = h
		if p, pErr := strconv.Atoi(pStr); pErr == nil && p > 0 {
			port = p
		}
	}
	mc := &managedServerConn{
		id:        id,
		name:      addr,
		host:      host,
		port:      port,
		addr:      addr,
		httpBase:  hb,
		password:  password,
		transient: true,
		state:     "disconnected",
		presence:  make(map[string]protocol.UserPresence),
	}
	mc.client = m.newManagedClient(id)
	m.conns[id] = mc
	m.order = append(m.order, id)
	return id
}

func (m *multiServerManager) JoinRoom(
	ctx context.Context,
	serverID string,
	roomID uint32,
	addrOverride string,
	password string,
) (map[string]any, error) {
	m.mu.Lock()
	if serverID == "" {
		if strings.TrimSpace(addrOverride) == "" {
			if m.activeRoomSrvID != "" {
				serverID = m.activeRoomSrvID
			} else if len(m.order) > 0 {
				serverID = m.order[0]
			}
		} else {
			serverID = m.ensureAdhocServerLocked(strings.TrimSpace(addrOverride), password)
		}
	}
	mc := m.conns[serverID]
	if mc == nil && strings.TrimSpace(addrOverride) != "" {
		serverID = m.ensureAdhocServerLocked(strings.TrimSpace(addrOverride), password)
		mc = m.conns[serverID]
	}
	if mc == nil {
		m.mu.Unlock()
		return nil, errors.New("target server not found")
	}
	oldSrvID := m.activeRoomSrvID
	var oldCl *clientcore.Client
	if oldSrvID != "" && oldSrvID != serverID {
		if oldMc := m.conns[oldSrvID]; oldMc != nil {
			oldCl = oldMc.client
		}
	}
	cl := mc.client
	isConnected := cl != nil && cl.IsConnected()
	srvAddr := mc.addr
	m.mu.Unlock()

	if oldCl != nil && oldCl.InRoom() {
		lCtx, lCancel := context.WithTimeout(ctx, 5*time.Second)
		_ = oldCl.LeaveRoom(lCtx)
		lCancel()
	}

	// Disconnect legacy standalone client if it was somehow connected
	if legacy := m.bridge.client; legacy != nil && legacy.IsConnected() && legacy != cl {
		legacy.Disconnect()
	}

	if !isConnected || (strings.TrimSpace(password) != "" && mc.password != password && !cl.IsConnected()) {
		if err := m.ConnectServer(ctx, serverID, password); err != nil {
			return nil, err
		}
	} else if !cl.IsConnected() {
		if err := m.ConnectServer(ctx, serverID, password); err != nil {
			return nil, err
		}
	}

	switched, err := cl.JoinRoom(ctx, roomID)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.activeRoomSrvID = serverID
	m.bridge.setActiveRoomClient(cl, serverID)
	m.mu.Unlock()

	m.bridge.setLocalTransform(switched.SpawnTransform)
	m.bridge.botGateway.SetRoomWorld(switched.Room.RoomID, switched.Room.WorldType, switched.Room.WorldOwnerPlayerID, switched.Room.WorldOwnerName)
	if m.bridge.isBotActive() {
		go func() {
			_ = cl.SetWorldSubscribed(true)
		}()
	}

	m.bridge.cfgMu.Lock()
	store := m.bridge.loadStoreLocked()
	if idx := store.FindIndex(m.bridge.activeUUID); idx >= 0 {
		p := store.Profiles[idx]
		p.LastServerAddr = srvAddr
		store.UpsertProfile(p)
		_ = clientcore.SaveProfileStore(m.bridge.configPath, store)
	}
	m.bridge.cfgMu.Unlock()

	m.emitConnectionsUpdated()

	res := map[string]any{
		"serverId":       serverID,
		"serverAddr":     srvAddr,
		"playerId":       cl.PlayerID(),
		"uuid":           cl.PlayerUUID(),
		"clientType":     int(m.bridge.effectiveClientType()),
		"isAdmin":        cl.IsAdmin(),
		"inRoom":         true,
		"room":           switched.Room,
		"seatIndex":      switched.SeatIndex,
		"spawnTransform": switched.SpawnTransform,
		"players":        switched.Players,
		"encrypted":      cl.IsEncrypted(),
	}
	if switched.Browser != nil {
		res["browser"] = switched.Browser
		m.bridge.emitBrowserState(serverID, *switched.Browser)
	}
	return res, nil
}

func (m *multiServerManager) LeaveRoom(ctx context.Context) error {
	m.mu.Lock()
	srvID := m.activeRoomSrvID
	var cl *clientcore.Client
	if srvID != "" {
		if mc := m.conns[srvID]; mc != nil {
			cl = mc.client
		}
	}
	m.activeRoomSrvID = ""
	m.bridge.setActiveRoomClient(nil, "")
	m.mu.Unlock()

	if cl != nil && cl.InRoom() {
		lCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := cl.LeaveRoom(lCtx)
		cancel()
		if err != nil {
			return err
		}
	} else if m.bridge.client != nil && m.bridge.client.IsConnected() {
		if m.bridge.client.InRoom() {
			lCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_ = m.bridge.client.LeaveRoom(lCtx)
			cancel()
		} else {
			m.bridge.client.Disconnect()
		}
	}

	m.bridge.clearLocalTransform()
	m.bridge.botGateway.ClearWorldSemantics()
	m.bridge.botGateway.thinkingActive.Store(false)
	m.bridge.emitEvent("room_left", protocol.RoomLeftData{Reason: "room_leave"})
	m.emitConnectionsUpdated()
	return nil
}

func (m *multiServerManager) DisconnectMatchingAddr(addr string) {
	hb := normalizeHTTPKey(addr)
	if hb == "" {
		return
	}
	m.mu.Lock()
	var toDisc []*managedServerConn
	for _, mc := range m.conns {
		if mc != nil && mc.httpBase == hb {
			mc.manualClosed = true
			if mc.connCancel != nil {
				mc.connCancel()
				mc.connCancel = nil
			}
			mc.state = "disconnected"
			toDisc = append(toDisc, mc)
			if m.activeRoomSrvID == mc.id {
				m.activeRoomSrvID = ""
				m.bridge.setActiveRoomClient(nil, "")
			}
		}
	}
	m.mu.Unlock()
	for _, mc := range toDisc {
		if mc.client != nil {
			mc.client.Disconnect()
		}
	}
}

func (m *multiServerManager) RefreshServerRooms(ctx context.Context, serverID string) ([]protocol.RoomInfo, error) {
	m.mu.RLock()
	mc := m.conns[serverID]
	if mc == nil {
		m.mu.RUnlock()
		return nil, errors.New("server not found")
	}
	cl := mc.client
	connected := cl != nil && cl.IsConnected()
	m.mu.RUnlock()

	if !connected {
		return nil, errors.New("server not connected")
	}
	rooms, err := cl.FetchRooms(ctx)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if mc2 := m.conns[serverID]; mc2 != nil {
		mc2.rooms = rooms
		if mc2.client != nil {
			mc2.rttMs = mc2.client.RTTMs()
		}
	}
	m.mu.Unlock()

	m.bridge.emitEvent("server_rooms_updated", map[string]any{
		"serverId": serverID,
		"rooms":    rooms,
	})
	m.emitConnectionsUpdated()
	return rooms, nil
}

func (m *multiServerManager) CreateServerRoom(ctx context.Context, serverID string, req protocol.RoomCreateRequest) (protocol.RoomInfo, error) {
	m.mu.RLock()
	mc := m.conns[serverID]
	if mc == nil {
		m.mu.RUnlock()
		return protocol.RoomInfo{}, errors.New("server not found")
	}
	addr := mc.addr
	cl := mc.client
	m.mu.RUnlock()

	httpBase, _, err := clientcore.NormalizeServerURLs(addr)
	if err != nil {
		return protocol.RoomInfo{}, err
	}
	if cl != nil && cl.IsConnected() && cl.ServerHTTPBase() != "" {
		httpBase = cl.ServerHTTPBase()
	}

	body, err := json.Marshal(req)
	if err != nil {
		return protocol.RoomInfo{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, httpBase+"/api/v1/rooms", bytes.NewReader(body))
	if err != nil {
		return protocol.RoomInfo{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if cl != nil && cl.SessionToken() != "" {
		httpReq.Header.Set("X-Session-Token", cl.SessionToken())
	}
	hc := clientcore.NewServerHTTPClient(8 * time.Second)
	resp, err := hc.Do(httpReq)
	if err != nil {
		return protocol.RoomInfo{}, err
	}
	defer resp.Body.Close()

	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errObj map[string]any
		if json.Unmarshal(rawResp, &errObj) == nil {
			if msg, ok := errObj["error"].(string); ok && msg != "" {
				return protocol.RoomInfo{}, errors.New(msg)
			}
		}
		return protocol.RoomInfo{}, fmt.Errorf("POST /api/v1/rooms returned %d", resp.StatusCode)
	}
	var created protocol.RoomInfo
	if err := json.Unmarshal(rawResp, &created); err != nil {
		return protocol.RoomInfo{}, err
	}
	_, _ = m.RefreshServerRooms(ctx, serverID)
	_, _ = m.RefreshServerWorlds(ctx, serverID)
	return created, nil
}

func (m *multiServerManager) GetServerRoomInfo(ctx context.Context, serverID string, roomID uint32) (protocol.RoomInfo, error) {
	m.mu.RLock()
	mc := m.conns[serverID]
	var cached []protocol.RoomInfo
	var connected bool
	if mc != nil {
		cached = append([]protocol.RoomInfo(nil), mc.rooms...)
		connected = mc.client != nil && mc.client.IsConnected()
	}
	m.mu.RUnlock()

	if mc == nil {
		return protocol.RoomInfo{}, errors.New("server not found")
	}
	for _, r := range cached {
		if r.RoomID == roomID {
			return r, nil
		}
	}
	if connected {
		if refreshed, err := m.RefreshServerRooms(ctx, serverID); err == nil {
			for _, r := range refreshed {
				if r.RoomID == roomID {
					return r, nil
				}
			}
		}
	}
	return protocol.RoomInfo{}, servercore.ErrRoomNotFound
}

func (m *multiServerManager) UpdateServerRoom(ctx context.Context, serverID string, req protocol.RoomUpdateRequest) (protocol.RoomInfo, []protocol.RoomInfo, error) {
	if req.WorldType != nil && protocol.NormalizeRoomWorldType(*req.WorldType) == protocol.WorldTypeUSD {
		return protocol.RoomInfo{}, nil, servercore.ErrUSDWorldLocked
	}
	m.mu.RLock()
	mc := m.conns[serverID]
	var cl *clientcore.Client
	isEmbedded := serverID == embeddedServerConnID
	if mc != nil {
		cl = mc.client
		isEmbedded = isEmbedded || mc.isEmbedded
	}
	m.mu.RUnlock()

	if mc == nil {
		return protocol.RoomInfo{}, nil, errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return protocol.RoomInfo{}, nil, errors.New("server not connected")
	}
	if !isEmbedded && !cl.IsAdmin() {
		return protocol.RoomInfo{}, nil, servercore.ErrAdminRequired
	}

	updated, err := cl.UpdateRoom(ctx, req)
	if err != nil {
		if strings.Contains(err.Error(), "WORLD_TYPE_LOCKED") {
			return protocol.RoomInfo{}, nil, servercore.ErrUSDWorldLocked
		}
		if strings.Contains(err.Error(), "FORBIDDEN") {
			return protocol.RoomInfo{}, nil, servercore.ErrAdminRequired
		}
		if strings.Contains(err.Error(), "ROOM_NOT_FOUND") {
			return protocol.RoomInfo{}, nil, servercore.ErrRoomNotFound
		}
		return protocol.RoomInfo{}, nil, err
	}

	var roomsCopy []protocol.RoomInfo
	m.mu.Lock()
	if mc2 := m.conns[serverID]; mc2 != nil {
		found := false
		next := make([]protocol.RoomInfo, 0, len(mc2.rooms)+1)
		for _, r := range mc2.rooms {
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
		mc2.rooms = next
		roomsCopy = append([]protocol.RoomInfo(nil), next...)
	}
	m.mu.Unlock()
	if roomsCopy == nil {
		roomsCopy = []protocol.RoomInfo{}
	}
	m.bridge.emitEvent("server_rooms_updated", map[string]any{
		"serverId": serverID,
		"rooms":    roomsCopy,
	})
	m.emitConnectionsUpdated()
	return updated, roomsCopy, nil
}

func (m *multiServerManager) DeleteServerRoom(ctx context.Context, serverID string, roomID uint32) ([]protocol.RoomInfo, error) {
	if roomID == protocol.LobbyRoomID {
		return nil, errors.New("cannot delete Public Lobby #0")
	}
	m.mu.RLock()
	mc := m.conns[serverID]
	var cl *clientcore.Client
	isEmbedded := serverID == embeddedServerConnID
	if mc != nil {
		cl = mc.client
		isEmbedded = isEmbedded || mc.isEmbedded
	}
	m.mu.RUnlock()

	if mc == nil {
		return nil, errors.New("server not found")
	}
	if cl == nil || !cl.IsConnected() {
		return nil, errors.New("server not connected")
	}
	if !isEmbedded && !cl.IsAdmin() {
		return nil, servercore.ErrAdminRequired
	}

	if err := cl.DeleteRoom(ctx, roomID); err != nil {
		if strings.Contains(err.Error(), servercore.ErrBuiltInDemoRoomProtected.Error()) {
			return nil, servercore.ErrBuiltInDemoRoomProtected
		}
		if strings.Contains(err.Error(), "WORLD_TYPE_LOCKED") {
			return nil, servercore.ErrUSDWorldLocked
		}
		if strings.Contains(err.Error(), "FORBIDDEN") {
			return nil, servercore.ErrAdminRequired
		}
		if strings.Contains(err.Error(), "ROOM_NOT_FOUND") {
			return nil, servercore.ErrRoomNotFound
		}
		return nil, err
	}

	var roomsCopy []protocol.RoomInfo
	m.mu.Lock()
	if mc2 := m.conns[serverID]; mc2 != nil {
		next := make([]protocol.RoomInfo, 0, len(mc2.rooms))
		for _, r := range mc2.rooms {
			if r.RoomID != roomID {
				next = append(next, r)
			}
		}
		mc2.rooms = next
		roomsCopy = append([]protocol.RoomInfo(nil), next...)
	}
	m.mu.Unlock()
	if roomsCopy == nil {
		roomsCopy = []protocol.RoomInfo{}
	}
	m.bridge.emitEvent("server_rooms_updated", map[string]any{
		"serverId":      serverID,
		"rooms":         roomsCopy,
		"deletedRoomId": roomID,
	})
	m.emitConnectionsUpdated()
	return roomsCopy, nil
}

func (m *multiServerManager) SnapshotConnections() []serverConnView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]serverConnView, 0, len(m.order))
	for _, id := range m.order {
		mc := m.conns[id]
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
		out = append(out, serverConnView{
			ID:                   mc.id,
			Name:                 mc.name,
			Host:                 mc.host,
			Port:                 mc.port,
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
	return out
}

func (m *multiServerManager) emitConnectionsUpdated() {
	payload := map[string]any{
		"activeRoomServerId": m.ActiveRoomServerID(),
		"connections":        m.SnapshotConnections(),
	}
	m.bridge.emitEvent("server_connections_updated", payload)
	m.bridge.emitEvent("connections_updated", payload)
}

func (m *multiServerManager) AggregatedPresence() map[string]aggregatedFriendPresence {
	m.bridge.cfgMu.Lock()
	store := m.bridge.loadStoreLocked()
	m.bridge.cfgMu.Unlock()

	result := make(map[string]aggregatedFriendPresence, len(store.Friends))
	for _, fr := range store.Friends {
		result[fr.UUID] = aggregatedFriendPresence{
			UUID:   fr.UUID,
			Online: false,
			Name:   fr.Nickname,
		}
	}

	m.mu.RLock()
	for _, id := range m.order {
		mc := m.conns[id]
		if mc == nil || mc.client == nil || !mc.client.IsConnected() {
			continue
		}
		for uuid, up := range mc.presence {
			cur, exists := result[uuid]
			if !up.Online {
				continue
			}
			// Prefer in-room status over social-only online status
			if !exists || !cur.Online || (up.InRoom && !cur.InRoom) {
				name := strings.TrimSpace(up.Name)
				if name == "" {
					name = cur.Name
				}
				result[uuid] = aggregatedFriendPresence{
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
	m.mu.RUnlock()
	return result
}

func (m *multiServerManager) pickServerForDM(targetUUID, preferredServerID string) (id string, addr string, name string, cl *clientcore.Client) {
	norm := protocol.NormalizeUUID(targetUUID)
	m.mu.RLock()
	defer m.mu.RUnlock()

	if preferredServerID != "" {
		if mc := m.conns[preferredServerID]; mc != nil && mc.client != nil && mc.client.IsConnected() {
			return mc.id, mc.addr, mc.name, mc.client
		}
	}
	// 1. Check active room server first if target is in same room or online there
	if m.activeRoomSrvID != "" {
		if mc := m.conns[m.activeRoomSrvID]; mc != nil && mc.client != nil && mc.client.IsConnected() {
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
	// 2. Check any connected server where target is marked online in presence
	for _, cid := range m.order {
		mc := m.conns[cid]
		if mc != nil && mc.client != nil && mc.client.IsConnected() {
			if up, ok := mc.presence[norm]; ok && up.Online {
				return mc.id, mc.addr, mc.name, mc.client
			}
		}
	}
	// 3. Fallback: active room server or first connected server (will produce offline ack cleanly)
	if m.activeRoomSrvID != "" {
		if mc := m.conns[m.activeRoomSrvID]; mc != nil && mc.client != nil && mc.client.IsConnected() {
			return mc.id, mc.addr, mc.name, mc.client
		}
	}
	for _, cid := range m.order {
		mc := m.conns[cid]
		if mc != nil && mc.client != nil && mc.client.IsConnected() {
			return mc.id, mc.addr, mc.name, mc.client
		}
	}
	if legacy := m.bridge.client; legacy != nil && legacy.IsConnected() {
		return "legacy", legacy.ServerHTTPBase(), legacy.ServerHTTPBase(), legacy
	}
	return "", "", "", nil
}

func (m *multiServerManager) SendDirectMessage(ctx context.Context, targetUUID, text, preferredServerID, peerName string) (clientcore.DMRecord, error) {
	norm := protocol.NormalizeUUID(targetUUID)
	if norm == "" {
		return clientcore.DMRecord{}, errors.New("invalid targetUuid")
	}
	cleanText := strings.TrimSpace(text)
	if cleanText == "" {
		return clientcore.DMRecord{}, errors.New("message text is empty")
	}

	srvID, srvAddr, _, cl := m.pickServerForDM(norm, preferredServerID)
	if cl == nil {
		return clientcore.DMRecord{}, errors.New("no connected server available")
	}

	profile := m.activeProfileSnapshot()
	nowMs := time.Now().UnixMilli()
	clientMsgID := fmt.Sprintf("cmsg-%d-%d", nowMs, m.dmClientSeq.Add(1))
	rec := clientcore.DMRecord{
		ClientMsgID: clientMsgID,
		PeerUUID:    norm,
		FromUUID:    profile.UUID,
		FromName:    profile.Name,
		Text:        cleanText,
		Timestamp:   nowMs,
		ServerID:    srvID,
		ServerAddr:  srvAddr,
		Outgoing:    true,
		Delivered:   false,
	}
	if strings.TrimSpace(peerName) == "" {
		agg := m.AggregatedPresence()
		if ap, ok := agg[norm]; ok && ap.Name != "" {
			peerName = ap.Name
		}
	}

	if err := cl.SendDirectMessage(norm, cleanText, clientMsgID); err != nil {
		return clientcore.DMRecord{}, err
	}
	if m.bridge.dmStore != nil {
		saved, _ := m.bridge.dmStore.Append(profile.UUID, rec, peerName, false)
		rec = saved
	}
	return rec, nil
}

func (m *multiServerManager) handleIncomingDM(serverID string, msg protocol.DMMessageData) {
	fromUUID := protocol.NormalizeUUID(msg.FromUUID)
	if fromUUID == "" {
		return
	}
	m.mu.RLock()
	mc := m.conns[serverID]
	srvAddr := ""
	srvName := serverID
	if mc != nil {
		srvAddr = mc.addr
		srvName = mc.name
	}
	m.mu.RUnlock()

	profile := m.activeProfileSnapshot()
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
	if m.bridge.dmStore != nil {
		saved, _ := m.bridge.dmStore.Append(profile.UUID, rec, msg.FromName, true)
		rec = saved
	}

	// Update cached friend nickname if already in friends list
	m.bridge.cfgMu.Lock()
	store := m.bridge.loadStoreLocked()
	if idx := store.FindFriendIndex(fromUUID); idx >= 0 && strings.TrimSpace(msg.FromName) != "" && store.Friends[idx].Nickname != msg.FromName {
		store.Friends[idx].Nickname = strings.TrimSpace(msg.FromName)
		if srvAddr != "" {
			store.Friends[idx].LastServerAddr = srvAddr
		}
		_ = clientcore.SaveProfileStore(m.bridge.configPath, store)
		m.bridge.cfgMu.Unlock()
		m.bridge.emitEvent("friends_updated", m.BuildFriendsPayload())
	} else {
		m.bridge.cfgMu.Unlock()
	}

	m.bridge.emitEvent("dm_message", map[string]any{
		"serverId":   serverID,
		"serverName": srvName,
		"record":     rec,
	})
}

func (m *multiServerManager) handleDMAck(serverID string, ack protocol.DMAckData) {
	profile := m.activeProfileSnapshot()
	var updated clientcore.DMRecord
	var ok bool
	if m.bridge.dmStore != nil {
		updated, ok = m.bridge.dmStore.UpdateAck(profile.UUID, ack.TargetUUID, ack.ClientMsgID, ack.MessageID, ack.Delivered, ack.Reason)
	}
	m.bridge.emitEvent("dm_ack", map[string]any{
		"serverId": serverID,
		"ack":      ack,
		"record":   updated,
		"matched":  ok,
	})
}

func (m *multiServerManager) BuildFriendsPayload() map[string]any {
	m.bridge.cfgMu.Lock()
	store := m.bridge.loadStoreLocked()
	m.bridge.cfgMu.Unlock()

	agg := m.AggregatedPresence()
	type friendView struct {
		clientcore.FriendEntry
		Online        bool                `json:"online"`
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
		ClientType    protocol.ClientType `json:"clientType,omitempty"`
	}

	list := make([]friendView, 0, len(store.Friends))
	for _, fr := range store.Friends {
		fv := friendView{FriendEntry: fr}
		if ap, ok := agg[fr.UUID]; ok {
			fv.Online = ap.Online
			fv.InRoom = ap.InRoom
			fv.ServerID = ap.ServerID
			fv.ServerName = ap.ServerName
			fv.ServerAddr = ap.ServerAddr
			fv.RoomID = ap.RoomID
			fv.RoomName = ap.RoomName
			fv.WorldID = ap.WorldID
			fv.WorldName = ap.WorldName
			fv.IsPrivateRoom = ap.IsPrivateRoom
			fv.CanDirectJoin = ap.CanDirectJoin
			fv.ClientType = ap.ClientType
			if ap.Name != "" {
				fv.Nickname = ap.Name
			}
		}
		list = append(list, fv)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].InRoom != list[j].InRoom {
			return list[i].InRoom
		}
		if list[i].Online != list[j].Online {
			return list[i].Online
		}
		return strings.ToLower(list[i].Nickname) < strings.ToLower(list[j].Nickname)
	})
	return map[string]any{
		"friends":  list,
		"presence": agg,
	}
}
