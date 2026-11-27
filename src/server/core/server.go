package core

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"vrmlanserver/src/shared/protocol"
)

// Server is the pure-Go core engine managing rooms, player sessions, and realtime relay.
type Server struct {
	cfg Config

	mu        sync.RWMutex
	running   bool
	startedAt time.Time
	cancel    context.CancelFunc
	rooms     map[uint32]*Room
	players   map[uint32]*Player

	nextPlayerID  atomic.Uint32
	rxPackets     atomic.Uint64
	txPackets     atomic.Uint64
	rxBytes       atomic.Uint64
	txBytes       atomic.Uint64
	droppedFrames atomic.Uint64

	events      *eventBus
	avatarStore *AvatarStore
}

func NewServer(cfg Config) *Server {
	cfg.Normalize()
	s := &Server{
		cfg:     cfg,
		rooms:   make(map[uint32]*Room),
		players: make(map[uint32]*Player),
		events:  newEventBus(),
	}
	// Always initialize built-in Public Lobby (Room 0).
	s.rooms[protocol.LobbyRoomID] = newRoom(protocol.LobbyRoomID, protocol.LobbyRoomName, cfg.MaxPlayers)

	store, err := NewAvatarStore(
		cfg.AvatarCacheDir,
		cfg.MaxAvatarBytes,
		cfg.MaxCacheBytes,
		s.inUseAvatarHashes,
		func(level EventLevel, msg string) {
			s.events.Publish(level, "avatar", msg)
		},
	)
	if err == nil {
		s.avatarStore = store
	} else {
		s.events.Publish(LevelError, "avatar", fmt.Sprintf("init avatar store failed: %v", err))
	}
	return s
}

func (s *Server) AvatarStore() *AvatarStore {
	return s.avatarStore
}

func (s *Server) inUseAvatarHashes() map[string]struct{} {
	s.mu.RLock()
	defer s.mu.RUnlock()
	used := make(map[string]struct{}, len(s.players))
	for _, p := range s.players {
		if h := p.State().AvatarHash; h != "" {
			used[h] = struct{}{}
		}
	}
	return used
}

func (s *Server) Config() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// Start activates background housekeeping (heartbeat timeout reaper).
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.running = true
	s.startedAt = time.Now()
	s.mu.Unlock()

	s.events.Publish(LevelInfo, "server", fmt.Sprintf("core engine started (%s, lobby max=%d)", s.cfg.ServerName, s.cfg.MaxPlayers))
	go s.heartbeatLoop(runCtx)
	return nil
}

// Stop disconnects all players and halts core background routines.
func (s *Server) Stop() error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	s.running = false
	if s.cancel != nil {
		s.cancel()
	}
	players := make([]*Player, 0, len(s.players))
	for _, p := range s.players {
		players = append(players, p)
	}
	s.players = make(map[uint32]*Player)
	for _, r := range s.rooms {
		r.mu.Lock()
		r.players = make(map[uint32]*Player)
		r.mu.Unlock()
	}
	s.mu.Unlock()

	for _, p := range players {
		if p.sender != nil {
			_ = p.sender.Close("server_shutdown")
		}
	}
	s.events.Publish(LevelInfo, "server", "core engine stopped")
	return nil
}

func (s *Server) SubscribeEvents() (uint64, <-chan DebugEvent) {
	return s.events.Subscribe()
}

func (s *Server) UnsubscribeEvents(id uint64) {
	s.events.Unsubscribe(id)
}

func (s *Server) GetStatus() ServerStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return ServerStatus{
		Running:       s.running,
		ServerName:    s.cfg.ServerName,
		ListenAddr:    s.cfg.ListenAddr,
		StartedAt:     s.startedAt,
		OnlinePlayers: len(s.players),
		RoomCount:     len(s.rooms),
		RxPackets:     s.rxPackets.Load(),
		TxPackets:     s.txPackets.Load(),
		RxBytes:       s.rxBytes.Load(),
		TxBytes:       s.txBytes.Load(),
		DroppedFrames: s.droppedFrames.Load(),
	}
}

func (s *Server) GetHealth() protocol.HealthResponse {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return protocol.HealthResponse{
		Status:          "ok",
		ServerName:      s.cfg.ServerName,
		Version:         ServerVersion,
		PasswordEnabled: s.cfg.RoomPassword != "",
		OnlinePlayers:   len(s.players),
	}
}

func (s *Server) GetRoomsResponse() protocol.RoomsResponse {
	s.mu.RLock()
	rooms := make([]protocol.RoomInfo, 0, len(s.rooms))
	for _, r := range s.rooms {
		rooms = append(rooms, r.Info())
	}
	s.mu.RUnlock()
	sort.Slice(rooms, func(i, j int) bool { return rooms[i].RoomID < rooms[j].RoomID })
	return protocol.RoomsResponse{Rooms: rooms}
}

func (s *Server) ListRooms() []RoomSnapshot {
	s.mu.RLock()
	list := make([]RoomSnapshot, 0, len(s.rooms))
	for _, r := range s.rooms {
		list = append(list, r.Snapshot())
	}
	s.mu.RUnlock()
	sort.Slice(list, func(i, j int) bool { return list[i].RoomID < list[j].RoomID })
	return list
}

// RegisterPlayer validates a hello message, joins the player into Lobby 0, and
// broadcasts player_join to existing room members.
func (s *Server) RegisterPlayer(hello protocol.HelloData, sender Sender) (*Player, protocol.WelcomeData, error) {
	if hello.ProtocolVersion != 0 && hello.ProtocolVersion != protocol.ProtocolVersion {
		return nil, protocol.WelcomeData{}, fmt.Errorf("unsupported protocol version: %d", hello.ProtocolVersion)
	}
	// MVP: force default Public Lobby 0.
	roomID := protocol.LobbyRoomID

	s.mu.RLock()
	room, ok := s.rooms[roomID]
	s.mu.RUnlock()
	if !ok {
		return nil, protocol.WelcomeData{}, ErrRoomNotFound
	}

	pid := s.nextPlayerID.Add(1)
	player := newPlayer(pid, hello, roomID, sender)

	existing, err := room.Add(player)
	if err != nil {
		return nil, protocol.WelcomeData{}, err
	}

	s.mu.Lock()
	s.players[pid] = player
	s.mu.Unlock()

	welcome := protocol.WelcomeData{
		PlayerID: pid,
		Room:     room.Info(),
		Players:  existing,
	}

	// Notify other players in the room.
	if joinBytes, err := protocol.MarshalEnvelope(protocol.TypePlayerJoin, 0, player.State()); err == nil {
		s.broadcastText(room, joinBytes, pid)
	}

	s.events.Publish(LevelInfo, "room", fmt.Sprintf("player joined: id=%d name=%q type=%s room=%d", pid, player.Name, player.ClientType, roomID))
	return player, welcome, nil
}

// UnregisterPlayer removes a player from their room and notifies remaining members.
func (s *Server) UnregisterPlayer(playerID uint32, reason string) {
	s.mu.Lock()
	player, ok := s.players[playerID]
	if ok {
		delete(s.players, playerID)
	}
	var room *Room
	if ok {
		room = s.rooms[player.RoomID]
	}
	s.mu.Unlock()

	if !ok {
		return
	}
	if room != nil {
		room.Remove(playerID)
		if leaveBytes, err := protocol.MarshalEnvelope(protocol.TypePlayerLeave, 0, protocol.PlayerLeaveData{
			PlayerID: playerID,
			Reason:   reason,
		}); err == nil {
			s.broadcastText(room, leaveBytes, playerID)
		}
	}
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("player left: id=%d name=%q reason=%s", player.ID, player.Name, reason))
}

// HandleTextMessage processes reliable JSON signaling messages from a registered player.
func (s *Server) HandleTextMessage(playerID uint32, raw []byte) {
	s.rxPackets.Add(1)
	s.rxBytes.Add(uint64(len(raw)))

	s.mu.RLock()
	player, ok := s.players[playerID]
	var room *Room
	if ok {
		room = s.rooms[player.RoomID]
	}
	s.mu.RUnlock()
	if !ok {
		return
	}
	player.Touch()

	var env protocol.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		s.sendError(player, "INVALID_JSON", "malformed signaling envelope")
		return
	}

	switch env.Type {
	case protocol.TypePing:
		var ping protocol.PingData
		_ = json.Unmarshal(env.Data, &ping)
		if out, err := protocol.MarshalEnvelope(protocol.TypePong, env.Seq, protocol.PongData{T: ping.T}); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeChat:
		var req protocol.ChatRequestData
		if err := json.Unmarshal(env.Data, &req); err != nil || req.Text == "" {
			return
		}
		bcast := protocol.ChatBroadcastData{
			PlayerID:  player.ID,
			Name:      player.Name,
			Text:      req.Text,
			Encrypted: req.Encrypted,
			IV:        req.IV,
			Timestamp: time.Now().UnixMilli(),
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeChat, 0, bcast); err == nil && room != nil {
			// Broadcast to everyone in the room including sender so timestamps & order match.
			s.broadcastText(room, out, 0)
		}

	case protocol.TypeAvatarUpdate:
		var req protocol.AvatarUpdateData
		if err := json.Unmarshal(env.Data, &req); err != nil {
			return
		}
		player.SetAvatarHash(req.AvatarHash)
		if out, err := protocol.MarshalEnvelope(protocol.TypeAvatarUpdated, 0, protocol.AvatarUpdatedData{
			PlayerID:   player.ID,
			AvatarHash: req.AvatarHash,
			Encrypted:  req.Encrypted,
			IV:         req.IV,
		}); err == nil && room != nil {
			s.broadcastText(room, out, 0)
		}
		s.events.Publish(LevelInfo, "avatar", fmt.Sprintf("player %d updated avatar hash=%s", player.ID, req.AvatarHash))

	default:
		s.events.Publish(LevelWarn, "signal", fmt.Sprintf("unknown message type %q from player %d", env.Type, player.ID))
	}
}

// HandleBinaryFrame validates the 12-byte header, overwrites PlayerID to prevent spoofing,
// updates cached transform when applicable, and relays the frame to other room members.
func (s *Server) HandleBinaryFrame(playerID uint32, raw []byte) {
	s.rxPackets.Add(1)
	s.rxBytes.Add(uint64(len(raw)))

	hdr, payload, err := protocol.DecodeBinaryFrame(raw)
	if err != nil {
		return
	}

	s.mu.RLock()
	player, ok := s.players[playerID]
	var room *Room
	if ok {
		room = s.rooms[player.RoomID]
	}
	s.mu.RUnlock()
	if !ok || room == nil {
		return
	}

	if hdr.MsgType == protocol.MsgTransform {
		if t, err := protocol.DecodeTransformPayload(payload); err == nil {
			player.SetTransform(t)
		} else {
			return
		}
	} else {
		player.Touch()
	}

	// Copy frame before mutating PlayerID and handing off to fan-out queues.
	relay := make([]byte, len(raw))
	copy(relay, raw)
	protocol.OverwritePlayerID(relay, playerID)

	var maxVoiceDistSq float32
	var senderPos [3]float32
	if hdr.MsgType == protocol.MsgVoice && s.cfg.VoiceMaxDistance > 0 {
		maxVoiceDistSq = s.cfg.VoiceMaxDistance * s.cfg.VoiceMaxDistance
		senderPos = player.State().Transform.Pos
	}

	targets := room.Targets(playerID)
	for _, target := range targets {
		if target.sender == nil {
			continue
		}
		if maxVoiceDistSq > 0 {
			tp := target.State().Transform.Pos
			dx := tp[0] - senderPos[0]
			dy := tp[1] - senderPos[1]
			dz := tp[2] - senderPos[2]
			if dx*dx+dy*dy+dz*dz > maxVoiceDistSq {
				continue
			}
		}
		if target.sender.SendBinary(relay) {
			s.txPackets.Add(1)
			s.txBytes.Add(uint64(len(relay)))
		} else {
			s.droppedFrames.Add(1)
		}
	}
}

func (s *Server) sendText(p *Player, data []byte) {
	if p.sender == nil {
		return
	}
	if err := p.sender.SendText(data); err == nil {
		s.txPackets.Add(1)
		s.txBytes.Add(uint64(len(data)))
	}
}

func (s *Server) sendError(p *Player, code, msg string) {
	if out, err := protocol.MarshalEnvelope(protocol.TypeError, 0, protocol.ErrorData{
		Code:    code,
		Message: msg,
	}); err == nil {
		s.sendText(p, out)
	}
}

func (s *Server) broadcastText(room *Room, data []byte, excludeID uint32) {
	for _, target := range room.Targets(excludeID) {
		s.sendText(target, data)
	}
}

func (s *Server) heartbeatLoop(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	timeout := time.Duration(s.cfg.HeartbeatTimeoutSec) * time.Second

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			var stale []*Player
			s.mu.RLock()
			for _, p := range s.players {
				if now.Sub(p.LastActive()) > timeout {
					stale = append(stale, p)
				}
			}
			s.mu.RUnlock()

			for _, p := range stale {
				s.events.Publish(LevelWarn, "heartbeat", fmt.Sprintf("player %d (%s) timed out", p.ID, p.Name))
				if p.sender != nil {
					_ = p.sender.Close("heartbeat_timeout")
				}
				s.UnregisterPlayer(p.ID, "heartbeat_timeout")
			}
		}
	}
}
