package core

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/protocol"
)

var ErrAdminRequired = errors.New("admin privileges required")

type emptyRoomTimerEntry struct {
	gen   uint64
	timer *time.Timer
}

// Server is the pure-Go core engine managing rooms, player sessions, crypto key distribution, and realtime relay.
type Server struct {
	browserPolicy *browserPolicy
	policy        namePolicy
	cfg           Config

	serverPrivKey *ecdh.PrivateKey
	serverPubKey  string

	mu             sync.RWMutex
	running        bool
	startedAt      time.Time
	cancel         context.CancelFunc
	worlds         map[string]*WorldEntry
	nextWorldOrder int
	rooms          map[uint32]*Room
	players        map[uint32]*Player
	playersByUUID  map[string]*Player
	adminUUIDs     map[string]struct{}
	emptyTimers    map[uint32]emptyRoomTimerEntry
	emptyTimerSeq  uint64

	nextPlayerID  atomic.Uint32
	nextRoomID    atomic.Uint32
	nextDMSeq     atomic.Uint64
	rxPackets     atomic.Uint64
	txPackets     atomic.Uint64
	rxBytes       atomic.Uint64
	txBytes       atomic.Uint64
	droppedFrames atomic.Uint64

	events      *eventBus
	avatarStore *AvatarStore
	worldStore  *WorldStore
	coverStore  *CoverStore
}

// NewServer hosts an embedded session without standalone domain restrictions.
func NewServer(cfg Config) *Server { return newServer(cfg, nil) }

func NewStandaloneServer(cfg Config) *Server {
	cfg.BrowserAccess.normalize()
	return newServer(cfg, cfg.BrowserAccess.policy())
}

func newServer(cfg Config, policy *browserPolicy) *Server {
	cfg.Normalize()
	if !cfg.EnableUSDWorlds && cfg.DefaultRoomWorldType == protocol.WorldTypeUSD {
		cfg.DefaultRoomWorldType = protocol.WorldTypeDefault
	}
	if strings.TrimSpace(cfg.WorldsConfigPath) == "" && strings.TrimSpace(cfg.RoomsConfigPath) != "" {
		cfg.WorldsConfigPath = DefaultWorldsConfigPath(cfg.RoomsConfigPath)
	}
	priv, pub, _ := vrmcrypto.GenerateKeyPair()

	s := &Server{
		browserPolicy: policy,
		cfg:           cfg,
		serverPrivKey: priv,
		serverPubKey:  pub,
		worlds:        make(map[string]*WorldEntry),
		rooms:         make(map[uint32]*Room),
		players:       make(map[uint32]*Player),
		playersByUUID: make(map[string]*Player),
		adminUUIDs:    make(map[string]struct{}, len(cfg.AdminUUIDs)),
		emptyTimers:   make(map[uint32]emptyRoomTimerEntry),
		events:        newEventBus(),
	}
	s.policy.path = cfg.NamePolicyPath
	// Load before restoring persisted names. Start checks configuration again before accepting traffic.
	if _, err := s.policy.reload(); err != nil {
		s.events.Publish(LevelWarn, "moderation", err.Error())
	}
	for _, u := range cfg.AdminUUIDs {
		if norm := protocol.NormalizeUUID(u); norm != "" {
			s.adminUUIDs[norm] = struct{}{}
		}
	}
	// Always register built-in XR World (Default 0 <-> XR 1) and built-in Public Lobby (Room 0).
	s.worlds[protocol.BuiltInXRWorldID] = BuiltInXRWorldEntry(cfg.MaxPlayers, cfg.DefaultRoomLayout, cfg.DefaultRoundRadius)
	lobby := newRoomWithRadius(protocol.LobbyRoomID, protocol.LobbyRoomName, cfg.MaxPlayers, cfg.DefaultRoomLayout, cfg.DefaultRoomWorldType, cfg.DefaultRoundRadius, s.browserPolicy)
	lobby.SetWorldRef(protocol.BuiltInXRWorldID, protocol.BuiltInXRWorldName)
	s.rooms[protocol.LobbyRoomID] = lobby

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
		if cfg.AvatarCacheTTLDays > 0 {
			store.SetTTL(time.Duration(cfg.AvatarCacheTTLDays) * 24 * time.Hour)
			store.PruneExpired()
		}
		s.avatarStore = store
	} else {
		s.events.Publish(LevelError, "avatar", fmt.Sprintf("init avatar store failed: %v", err))
	}

	if cfg.EnableUSDWorlds {
		ws, err := NewWorldStore(cfg.WorldCacheDir, cfg.MaxWorldBytes, func(level EventLevel, msg string) {
			s.events.Publish(level, "world", msg)
		})
		if err == nil {
			s.worldStore = ws
		} else {
			s.events.Publish(LevelError, "world", fmt.Sprintf("init world store failed: %v", err))
		}
	}

	if cfg.EnableUSDWorlds || strings.TrimSpace(cfg.RoomsConfigPath) != "" || strings.TrimSpace(cfg.WorldsConfigPath) != "" {
		cs, err := NewCoverStore(cfg.CoverCacheDir, func(level EventLevel, msg string) {
			s.events.Publish(level, "cover", msg)
		})
		if err == nil {
			s.coverStore = cs
		} else {
			s.events.Publish(LevelError, "cover", fmt.Sprintf("init cover store failed: %v", err))
		}
	}

	if strings.TrimSpace(cfg.RoomsConfigPath) != "" || strings.TrimSpace(cfg.WorldsConfigPath) != "" {
		s.loadWorldsAndRoomsOnInit()
	}
	return s
}

func (s *Server) AvatarStore() *AvatarStore {
	return s.avatarStore
}

func (s *Server) WorldStore() *WorldStore {
	return s.worldStore
}

func (s *Server) CoverStore() *CoverStore {
	return s.coverStore
}

func (s *Server) USDWorldsEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.EnableUSDWorlds && s.worldStore != nil
}

func (s *Server) GetRoomInfo(roomID uint32) (protocol.RoomInfo, bool) {
	s.mu.RLock()
	r, ok := s.rooms[roomID]
	s.mu.RUnlock()
	if !ok || r == nil {
		return protocol.RoomInfo{}, false
	}
	return r.Info(), true
}

// GetPublicRoomInfo returns room info only if the room exists and is public (for unauthenticated HTTP).
func (s *Server) GetPublicRoomInfo(roomID uint32) (protocol.RoomInfo, bool) {
	s.mu.RLock()
	r, ok := s.rooms[roomID]
	s.mu.RUnlock()
	if !ok || r == nil || r.IsPrivate() {
		return protocol.RoomInfo{}, false
	}
	return r.Info(), true
}

func (s *Server) GetWorldAssetInfo(blobHash string) (protocol.WorldAssetInfoResponse, error) {
	if !s.USDWorldsEnabled() {
		return protocol.WorldAssetInfoResponse{}, ErrUSDWorldDisabled
	}
	h := strings.ToLower(strings.TrimSpace(blobHash))
	if !IsValidSHA256(h) {
		return protocol.WorldAssetInfoResponse{}, ErrInvalidWorldHash
	}
	meta, ok := s.worldStore.GetMeta(h)
	if !ok {
		return protocol.WorldAssetInfoResponse{}, ErrWorldAssetNotFound
	}
	resp := protocol.WorldAssetInfoResponse{
		Hash:      meta.BlobHash,
		Size:      meta.CipherSize,
		PlainSize: meta.PlainSize,
		Name:      meta.FileName,
		AssetKind: meta.AssetKind,
		SceneName: meta.BundleScene,
		Encrypted: true,
		Format:    meta.Format,
		ChunkSize: meta.ChunkSize,
	}
	s.mu.RLock()
	pwd := s.cfg.RoomPassword
	s.mu.RUnlock()
	if pwd == "" {
		resp.PlainHash = meta.PlainHash
	} else {
		plainSum, err := meta.PlainHashBytes()
		if err != nil {
			return protocol.WorldAssetInfoResponse{}, err
		}
		pskIV, err := vrmcrypto.SealConvergentPskPlainHash(pwd, plainSum)
		if err != nil {
			return protocol.WorldAssetInfoResponse{}, err
		}
		resp.PskIV = pskIV
	}
	return resp, nil
}

func (s *Server) loadPersistentRoomsOnInit() {
	configs, err := LoadPersistentRooms(s.cfg.RoomsConfigPath)
	if err != nil {
		s.events.Publish(LevelError, "room", fmt.Sprintf("load persistent rooms failed: %v", err))
		return
	}
	var maxID uint32
	for _, rc := range configs {
		if rc.RoomID > maxID {
			maxID = rc.RoomID
		}
		if err := s.applyPersistentRoomOnInit(rc); err != nil {
			s.events.Publish(LevelWarn, "room", fmt.Sprintf("restore persistent room #%d (%q) warning: %v", rc.RoomID, rc.Name, err))
		}
	}
	for {
		cur := s.nextRoomID.Load()
		if cur >= maxID || s.nextRoomID.CompareAndSwap(cur, maxID) {
			break
		}
	}
	s.pruneUnreferencedAssets()
	for _, rc := range configs {
		if rc.RoomID != protocol.LobbyRoomID {
			s.armEmptyRoomTimerIfEmpty(rc.RoomID, true)
		}
	}
}

func (s *Server) applyPersistentRoomOnInit(rc PersistentRoomConfig) error {
	name := strings.TrimSpace(rc.Name)
	if s.checkName(moderation.Room, name) != nil {
		name = ""
	}
	if s.checkName(moderation.Nickname, rc.CreatorName) != nil {
		rc.CreatorName = ""
	}
	maxPlayers := rc.MaxPlayers
	if maxPlayers <= 0 || maxPlayers > s.cfg.MaxPlayers {
		maxPlayers = s.cfg.MaxPlayers
	}
	layout := protocol.NormalizeRoomLayout(rc.LayoutType)
	radius := protocol.NormalizeRoundRadius(rc.RoundRadius)
	wt := protocol.NormalizeRoomWorldType(rc.WorldType)

	var room *Room
	if rc.RoomID == protocol.LobbyRoomID {
		room = s.rooms[protocol.LobbyRoomID]
		if name == "" {
			name = protocol.LobbyRoomName
		}
		room.UpdateSettings(name, maxPlayers, layout, radius)
	} else {
		if name == "" {
			name = fmt.Sprintf("Room #%d", rc.RoomID)
		}
		room = newRoomWithRadius(rc.RoomID, name, maxPlayers, layout, protocol.WorldTypeDefault, radius, s.browserPolicy)
		room.SetPersistent(true)
		if rc.IsBuiltInDemo {
			room.SetBuiltInDemo(true)
		}
		s.rooms[rc.RoomID] = room
	}

	// Link to registered world catalog entry when available.
	var linkedWorld *WorldEntry
	reqWorldID := strings.TrimSpace(rc.WorldID)
	s.mu.RLock()
	if reqWorldID != "" {
		linkedWorld = s.worlds[reqWorldID]
	}
	s.mu.RUnlock()
	if linkedWorld != nil {
		room.SetWorldRef(linkedWorld.WorldID, linkedWorld.Name)
		if wt == protocol.WorldTypeDefault && linkedWorld.WorldType == protocol.WorldTypeUSD {
			wt = protocol.WorldTypeUSD
		}
	} else if wt != protocol.WorldTypeUSD {
		room.SetWorldRef(protocol.BuiltInXRWorldID, protocol.BuiltInXRWorldName)
	} else if reqWorldID != "" {
		room.SetWorldRef(reqWorldID, name)
	}

	vis := protocol.NormalizeRoomVisibility(rc.Visibility)
	if vis.IsPrivate() {
		s.mu.Lock()
		code, _ := s.allocateInviteCodeLocked(rc.InviteCode)
		s.mu.Unlock()
		room.SetVisibility(vis, code)
	} else {
		room.SetVisibility(protocol.RoomVisibilityPublic, "")
	}
	if rc.CreatorUUID != "" || rc.CreatorName != "" {
		room.SetCreator(rc.CreatorUUID, rc.CreatorName, nil)
	}

	// Restore cover image (prefer existing cached hash; re-import CoverPath if needed; fallback to world cover).
	coverHash := strings.ToLower(strings.TrimSpace(rc.CoverHash))
	coverPath := rc.CoverPath
	if coverHash == "" && strings.TrimSpace(coverPath) == "" && linkedWorld != nil && linkedWorld.CoverHash != "" {
		coverHash = linkedWorld.CoverHash
		coverPath = linkedWorld.CoverPath
	}
	if s.coverStore != nil {
		if coverHash != "" {
			if _, _, ok := s.coverStore.Has(coverHash); !ok && strings.TrimSpace(coverPath) != "" {
				if imported, _, _, err := s.coverStore.ImportFile(coverPath); err == nil {
					coverHash = imported
				} else {
					coverHash = ""
				}
			}
		} else if strings.TrimSpace(coverPath) != "" {
			if imported, _, _, err := s.coverStore.ImportFile(coverPath); err == nil {
				coverHash = imported
			}
		}
	}
	if coverHash != "" {
		room.SetCover(coverHash, coverPath)
	}

	if wt == protocol.WorldTypeUSD {
		if !s.cfg.EnableUSDWorlds || s.worldStore == nil {
			return ErrUSDWorldDisabled
		}
		usdzPath := rc.USDZPath
		assetHash := rc.WorldAssetHash
		glbPath := rc.GLBPath
		glbHash := rc.WorldGlbHash
		rot := rc.WorldRotationDeg
		if linkedWorld != nil && linkedWorld.WorldMeta != nil && strings.TrimSpace(usdzPath) == "" && strings.TrimSpace(assetHash) == "" {
			usdzPath = linkedWorld.USDZPath
			assetHash = linkedWorld.WorldMeta.BlobHash
			if strings.TrimSpace(glbPath) == "" && strings.TrimSpace(glbHash) == "" && linkedWorld.GlbMeta != nil {
				glbPath = linkedWorld.GLBPath
				glbHash = linkedWorld.GlbMeta.BlobHash
			}
			if rot == ([3]float32{}) {
				rot = linkedWorld.WorldRotationDeg
			}
		}
		worldMeta, resolvedUSDZPath, glbMeta, resolvedGLBPath, err := s.resolveUSDWorldAssetsForRoom(
			usdzPath,
			assetHash,
			glbPath,
			glbHash,
		)
		if err != nil {
			return err
		}
		room.SetWorldRotationDeg(rot)
		if worldMeta != nil {
			if _, err := room.SetUSDWorldAsset(*worldMeta, resolvedUSDZPath, s.cfg.RoomPassword); err != nil {
				return err
			}
			if glbMeta != nil {
				if _, err := room.SetUSDWorldGLB(*glbMeta, resolvedGLBPath, s.cfg.RoomPassword); err != nil {
					s.events.Publish(LevelWarn, "room", fmt.Sprintf("room #%d attach companion glb failed: %v", rc.RoomID, err))
				}
			}
		}
	} else if wt == protocol.WorldTypeXR {
		room.SetWorldType(protocol.WorldTypeXR, "")
	}
	return nil
}

// CreatePersistentRoom creates a standalone persistent room (surviving empty-room reaping & restarts),
// optionally backed by a registered WorldID or legacy USDZ world model and/or room cover image.
func (s *Server) CreatePersistentRoom(req PersistentRoomConfig) (protocol.RoomInfo, error) {
	if err := s.checkName(moderation.Nickname, req.CreatorName); err != nil {
		return protocol.RoomInfo{}, err
	}
	var linkedWorld *WorldEntry
	if wid := strings.TrimSpace(req.WorldID); wid != "" {
		s.mu.RLock()
		linkedWorld = s.worlds[wid]
		s.mu.RUnlock()
		if linkedWorld == nil {
			return protocol.RoomInfo{}, ErrWorldNotFound
		}
	}

	wt := protocol.NormalizeRoomWorldType(req.WorldType)
	if linkedWorld != nil {
		if linkedWorld.WorldType == protocol.WorldTypeUSD {
			wt = protocol.WorldTypeUSD
		} else if wt == protocol.WorldTypeUSD {
			wt = protocol.WorldTypeDefault
		}
	}
	if wt == protocol.WorldTypeUSD && !s.USDWorldsEnabled() {
		return protocol.RoomInfo{}, ErrUSDWorldDisabled
	}

	var worldMeta *WorldAssetMeta
	var resolvedUSDZPath string
	var glbMeta *WorldAssetMeta
	var resolvedGLBPath string
	rot := req.WorldRotationDeg
	if wt == protocol.WorldTypeUSD {
		if linkedWorld != nil && linkedWorld.WorldMeta != nil &&
			strings.TrimSpace(req.USDZPath) == "" && strings.TrimSpace(req.WorldAssetHash) == "" {
			wmCopy := *linkedWorld.WorldMeta
			worldMeta = &wmCopy
			resolvedUSDZPath = linkedWorld.USDZPath
			if linkedWorld.GlbMeta != nil && !req.DisableCompanionAutoGLB {
				gmCopy := *linkedWorld.GlbMeta
				glbMeta = &gmCopy
				resolvedGLBPath = linkedWorld.GLBPath
			}
			if rot == ([3]float32{}) {
				rot = linkedWorld.WorldRotationDeg
			}
		} else {
			wm, up, gm, gp, err := s.resolveUSDWorldAssetsForRoomOpts(
				req.USDZPath,
				req.WorldAssetHash,
				req.GLBPath,
				req.WorldGlbHash,
				req.DisableCompanionAutoGLB,
			)
			if err != nil {
				return protocol.RoomInfo{}, err
			}
			worldMeta = wm
			resolvedUSDZPath = up
			glbMeta = gm
			resolvedGLBPath = gp
		}
	}

	coverPath := req.CoverPath
	coverHashArg := req.CoverHash
	if strings.TrimSpace(coverPath) == "" && strings.TrimSpace(coverHashArg) == "" && linkedWorld != nil && linkedWorld.CoverHash != "" {
		coverPath = linkedWorld.CoverPath
		coverHashArg = linkedWorld.CoverHash
	}
	coverHash, err := s.resolveCoverForRoom(coverPath, coverHashArg)
	if err != nil {
		return protocol.RoomInfo{}, err
	}

	id := s.nextRoomID.Add(1)
	name := strings.TrimSpace(req.Name)
	if name == "" {
		if linkedWorld != nil && linkedWorld.WorldID != protocol.BuiltInXRWorldID {
			name = fmt.Sprintf("%s #%d", linkedWorld.Name, id)
		} else {
			name = fmt.Sprintf("Room #%d", id)
		}
	}
	if err := s.checkName(moderation.Room, name); err != nil {
		return protocol.RoomInfo{}, err
	}
	maxPlayers := req.MaxPlayers
	if maxPlayers <= 0 && linkedWorld != nil && linkedWorld.DefaultMaxPlayers > 0 {
		maxPlayers = linkedWorld.DefaultMaxPlayers
	}
	if maxPlayers <= 0 || maxPlayers > s.cfg.MaxPlayers {
		maxPlayers = s.cfg.MaxPlayers
	}
	layout := protocol.NormalizeRoomLayout(req.LayoutType)
	if req.LayoutType == 0 && linkedWorld != nil && linkedWorld.DefaultLayoutType != 0 {
		layout = protocol.NormalizeRoomLayout(linkedWorld.DefaultLayoutType)
	}
	radius := req.RoundRadius
	if radius <= 0 && linkedWorld != nil && linkedWorld.DefaultRoundRadius > 0 {
		radius = linkedWorld.DefaultRoundRadius
	}
	if radius <= 0 {
		radius = s.cfg.DefaultRoundRadius
	}
	radius = protocol.NormalizeRoundRadius(radius)

	room := newRoomWithRadius(id, name, maxPlayers, layout, wt, radius, s.browserPolicy)
	if linkedWorld != nil {
		room.SetWorldRef(linkedWorld.WorldID, linkedWorld.Name)
	} else if wt != protocol.WorldTypeUSD {
		room.SetWorldRef(protocol.BuiltInXRWorldID, protocol.BuiltInXRWorldName)
	} else {
		room.SetWorldRef(fmt.Sprintf("legacy_room_%d", id), name)
	}
	room.SetPersistent(!req.NonPersistent)
	if req.IsBuiltInDemo {
		room.SetBuiltInDemo(true)
	}
	if coverHash != "" {
		room.SetCover(coverHash, coverPath)
	}
	if req.CreatorUUID != "" || req.CreatorName != "" {
		room.SetCreator(req.CreatorUUID, req.CreatorName, nil)
	}
	if worldMeta != nil {
		room.SetWorldRotationDeg(rot)
		if _, err := room.SetUSDWorldAsset(*worldMeta, resolvedUSDZPath, s.cfg.RoomPassword); err != nil {
			return protocol.RoomInfo{}, err
		}
		if glbMeta != nil {
			if _, err := room.SetUSDWorldGLB(*glbMeta, resolvedGLBPath, s.cfg.RoomPassword); err != nil {
				return protocol.RoomInfo{}, err
			}
		}
	}

	vis := protocol.NormalizeRoomVisibility(req.Visibility)
	s.mu.Lock()
	var inviteCode string
	if vis.IsPrivate() {
		var codeErr error
		inviteCode, codeErr = s.allocateInviteCodeLocked(req.InviteCode)
		if codeErr != nil {
			s.mu.Unlock()
			return protocol.RoomInfo{}, codeErr
		}
	}
	room.SetVisibility(vis, inviteCode)
	s.rooms[id] = room
	s.mu.Unlock()

	if room.IsPersistent() {
		if err := s.persistRoomsToDisk(); err != nil {
			s.events.Publish(LevelWarn, "room", fmt.Sprintf("save persistent rooms failed: %v", err))
		}
	}
	if isAutoDestroyRoom(room) {
		s.armEmptyRoomTimerIfEmpty(id, true)
	}
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("created persistent room #%d %q (world=%s/%s, vis=%s, cover=%v)",
		id, name, room.WorldID(), wt.String(), vis.String(), coverHash != ""))
	s.broadcastRoomsUpdated(0)
	s.broadcastWorldsUpdated("")
	return room.InfoForViewer(vis.IsPrivate(), nil), nil
}

// UpdatePersistentRoom updates an existing room's metadata, cover image, and/or USDZ world live and persists to disk.
func (s *Server) UpdatePersistentRoom(req PersistentRoomConfig) (protocol.RoomInfo, error) {
	wt := protocol.NormalizeRoomWorldType(req.WorldType)
	if wt == protocol.WorldTypeUSD && !s.USDWorldsEnabled() {
		return protocol.RoomInfo{}, ErrUSDWorldDisabled
	}

	s.mu.RLock()
	room, exists := s.rooms[req.RoomID]
	pwd := s.cfg.RoomPassword
	maxCap := s.cfg.MaxPlayers
	defRadius := s.cfg.DefaultRoundRadius
	var linkedWorld *WorldEntry
	if wid := strings.TrimSpace(req.WorldID); wid != "" {
		linkedWorld = s.worlds[wid]
	}
	s.mu.RUnlock()
	if !exists || room == nil {
		return protocol.RoomInfo{}, ErrRoomNotFound
	}
	if strings.TrimSpace(req.WorldID) != "" && linkedWorld == nil {
		return protocol.RoomInfo{}, ErrWorldNotFound
	}
	if linkedWorld != nil {
		if linkedWorld.WorldType == protocol.WorldTypeUSD {
			wt = protocol.WorldTypeUSD
		} else if wt == protocol.WorldTypeUSD {
			wt = protocol.WorldTypeDefault
		}
	}
	if wt == protocol.WorldTypeUSD && !s.USDWorldsEnabled() {
		return protocol.RoomInfo{}, ErrUSDWorldDisabled
	}

	var worldMeta *WorldAssetMeta
	var resolvedUSDZPath string
	var glbMeta *WorldAssetMeta
	var resolvedGLBPath string
	rot := req.WorldRotationDeg
	if wt == protocol.WorldTypeUSD {
		if linkedWorld != nil && linkedWorld.WorldMeta != nil &&
			strings.TrimSpace(req.USDZPath) == "" && strings.TrimSpace(req.WorldAssetHash) == "" {
			wmCopy := *linkedWorld.WorldMeta
			worldMeta = &wmCopy
			resolvedUSDZPath = linkedWorld.USDZPath
			if linkedWorld.GlbMeta != nil && !req.DisableCompanionAutoGLB {
				gmCopy := *linkedWorld.GlbMeta
				glbMeta = &gmCopy
				resolvedGLBPath = linkedWorld.GLBPath
			}
			if rot == ([3]float32{}) {
				rot = linkedWorld.WorldRotationDeg
			}
		} else {
			wm, up, gm, gp, err := s.resolveUSDWorldAssetsForRoomOpts(
				req.USDZPath,
				req.WorldAssetHash,
				req.GLBPath,
				req.WorldGlbHash,
				req.DisableCompanionAutoGLB,
			)
			if err != nil {
				return protocol.RoomInfo{}, err
			}
			worldMeta = wm
			resolvedUSDZPath = up
			glbMeta = gm
			resolvedGLBPath = gp
		}
	}

	coverPath := req.CoverPath
	coverHashArg := req.CoverHash
	if strings.TrimSpace(coverPath) == "" && strings.TrimSpace(coverHashArg) == "" && linkedWorld != nil && linkedWorld.CoverHash != "" {
		coverPath = linkedWorld.CoverPath
		coverHashArg = linkedWorld.CoverHash
	}
	coverHash, err := s.resolveCoverForRoom(coverPath, coverHashArg)
	if err != nil {
		return protocol.RoomInfo{}, err
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		if req.RoomID == protocol.LobbyRoomID {
			name = protocol.LobbyRoomName
		} else {
			name = room.Info().Name
		}
	}
	if err := s.checkName(moderation.Room, name); err != nil {
		return protocol.RoomInfo{}, err
	}
	maxPlayers := req.MaxPlayers
	if maxPlayers <= 0 || maxPlayers > maxCap {
		maxPlayers = maxCap
	}
	layout := protocol.NormalizeRoomLayout(req.LayoutType)
	radius := req.RoundRadius
	if radius <= 0 {
		radius = defRadius
	}
	radius = protocol.NormalizeRoundRadius(radius)

	prevLayout := room.LayoutType()
	prevRadius := room.RoundRadius()
	seats := room.UpdateSettings(name, maxPlayers, layout, radius)
	if linkedWorld != nil {
		room.SetWorldRef(linkedWorld.WorldID, linkedWorld.Name)
	} else if wt != protocol.WorldTypeUSD {
		room.SetWorldRef(protocol.BuiltInXRWorldID, protocol.BuiltInXRWorldName)
	}
	if req.RoomID != protocol.LobbyRoomID {
		room.SetPersistent(!req.NonPersistent)
		if req.IsBuiltInDemo {
			room.SetBuiltInDemo(true)
		}
		if req.Visibility != "" {
			vis := protocol.NormalizeRoomVisibility(req.Visibility)
			if vis.IsPrivate() {
				code := room.InviteCode()
				if code == "" {
					s.mu.Lock()
					code, _ = s.allocateInviteCodeLocked(req.InviteCode)
					s.mu.Unlock()
				}
				room.SetVisibility(vis, code)
			} else {
				if closed := room.SetVisibility(protocol.RoomVisibilityPublic, ""); closed != nil {
					s.broadcastBrowserState(room, *closed)
				}
			}
		}
	}
	room.SetCover(coverHash, coverPath)

	var worldEv *protocol.RoomWorldUpdatedData
	if worldMeta != nil {
		room.SetWorldRotationDeg(rot)
		ev, err := room.SetUSDWorldAsset(*worldMeta, resolvedUSDZPath, pwd)
		if err != nil {
			return protocol.RoomInfo{}, err
		}
		if glbMeta != nil {
			ev, err = room.SetUSDWorldGLB(*glbMeta, resolvedGLBPath, pwd)
			if err != nil {
				return protocol.RoomInfo{}, err
			}
		} else {
			ev = room.ClearUSDWorldGLB()
		}
		worldEv = &ev
	} else {
		prevWT := room.WorldType()
		if prevWT != wt {
			ev := room.SetWorldType(wt, "")
			worldEv = &ev
		}
	}

	if (prevLayout != layout || prevRadius != radius) && room.Count() > 0 {
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomLayoutUpdated, 0, protocol.RoomLayoutUpdatedData{
			RoomID:      room.ID,
			LayoutType:  layout,
			RoundRadius: radius,
			Seats:       seats,
		}); err == nil {
			s.broadcastText(room, out, 0)
		}
	}
	if worldEv != nil && room.Count() > 0 {
		s.broadcastRoomWorldUpdated(room, *worldEv)
	}

	if err := s.persistRoomsToDisk(); err != nil {
		s.events.Publish(LevelWarn, "room", fmt.Sprintf("save persistent rooms failed: %v", err))
	}
	s.pruneUnreferencedAssets()
	s.armEmptyRoomTimerIfEmpty(room.ID, false)
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("updated room #%d %q (world=%s/%s, cover=%v)",
		room.ID, name, room.WorldID(), wt.String(), coverHash != ""))
	s.broadcastRoomsUpdated(0)
	s.broadcastWorldsUpdated("")
	return room.InfoForViewer(room.IsPrivate(), nil), nil
}

// UpdateClientRoom edits non-USD room settings (name, maxPlayers, layoutType, roundRadius, worldType 0/1)
// from a client admin or embedded client endpoint. Strictly rejects WorldTypeUSD targets or switching to WorldTypeUSD.
func (s *Server) UpdateClientRoom(req protocol.RoomUpdateRequest) (protocol.RoomInfo, error) {
	return s.UpdateLocalClientRoom(req, false, "", "")
}

// UpdateLocalClientRoom edits a non-USD room with optional local room cover image update/clear + CoverStore GC.
// Strictly rejects WorldTypeUSD targets or switching to WorldTypeUSD, and preserves 60s EmptyRoomTTL on custom rooms.
func (s *Server) UpdateLocalClientRoom(
	req protocol.RoomUpdateRequest,
	updateCover bool,
	coverPath string,
	coverHash string,
) (protocol.RoomInfo, error) {
	s.mu.RLock()
	room, exists := s.rooms[req.RoomID]
	maxCap := s.cfg.MaxPlayers
	defRadius := s.cfg.DefaultRoundRadius
	s.mu.RUnlock()
	if !exists || room == nil {
		return protocol.RoomInfo{}, ErrRoomNotFound
	}

	curWT := room.WorldType()
	if curWT == protocol.WorldTypeUSD {
		return protocol.RoomInfo{}, ErrUSDWorldLocked
	}
	wt := curWT
	if req.WorldType != nil {
		wt = protocol.NormalizeRoomWorldType(*req.WorldType)
	}
	if wt == protocol.WorldTypeUSD {
		return protocol.RoomInfo{}, ErrUSDWorldLocked
	}

	var resolvedCoverHash string
	if updateCover {
		var err error
		resolvedCoverHash, err = s.resolveCoverForRoom(coverPath, coverHash)
		if err != nil {
			return protocol.RoomInfo{}, err
		}
	}

	curInfo := room.Info()
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = curInfo.Name
		if name == "" && req.RoomID == protocol.LobbyRoomID {
			name = protocol.LobbyRoomName
		}
	}
	if err := s.checkName(moderation.Room, name); err != nil {
		return protocol.RoomInfo{}, err
	}
	maxPlayers := req.MaxPlayers
	if maxPlayers <= 0 {
		maxPlayers = curInfo.MaxPlayers
	}
	if maxPlayers <= 0 || maxPlayers > maxCap {
		maxPlayers = maxCap
	}
	layout := room.LayoutType()
	if req.LayoutType != nil {
		layout = protocol.NormalizeRoomLayout(*req.LayoutType)
	}
	radius := room.RoundRadius()
	if req.RoundRadius != nil && *req.RoundRadius > 0 {
		radius = protocol.NormalizeRoundRadius(*req.RoundRadius)
	} else if radius <= 0 {
		radius = protocol.NormalizeRoundRadius(defRadius)
	}

	prevLayout := room.LayoutType()
	prevRadius := room.RoundRadius()
	seats := room.UpdateSettings(name, maxPlayers, layout, radius)
	if req.Visibility != nil && req.RoomID != protocol.LobbyRoomID {
		vis := protocol.NormalizeRoomVisibility(*req.Visibility)
		if vis.IsPrivate() {
			code := room.InviteCode()
			if code == "" {
				s.mu.Lock()
				code, _ = s.allocateInviteCodeLocked("")
				s.mu.Unlock()
			}
			room.SetVisibility(vis, code)
		} else {
			if closed := room.SetVisibility(protocol.RoomVisibilityPublic, ""); closed != nil {
				s.broadcastBrowserState(room, *closed)
			}
		}
	}
	if updateCover {
		room.SetCover(resolvedCoverHash, coverPath)
	}

	var worldEv *protocol.RoomWorldUpdatedData
	if curWT != wt {
		ev := room.SetWorldType(wt, "")
		worldEv = &ev
	}

	if (prevLayout != layout || prevRadius != radius) && room.Count() > 0 {
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomLayoutUpdated, 0, protocol.RoomLayoutUpdatedData{
			RoomID:      room.ID,
			LayoutType:  layout,
			RoundRadius: radius,
			Seats:       seats,
		}); err == nil {
			s.broadcastText(room, out, 0)
		}
	}
	if worldEv != nil && room.Count() > 0 {
		s.broadcastRoomWorldUpdated(room, *worldEv)
	}

	if err := s.persistRoomsToDisk(); err != nil {
		s.events.Publish(LevelWarn, "room", fmt.Sprintf("save persistent rooms failed: %v", err))
	}
	if updateCover {
		s.pruneUnreferencedAssets()
	}
	if room.ID != protocol.LobbyRoomID {
		s.armEmptyRoomTimerIfEmpty(room.ID, false)
	}
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("client admin updated room #%d %q (max=%d, layout=%s, radius=%.2fm, world=%s)",
		room.ID, name, maxPlayers, layout.String(), radius, wt.String()))
	s.broadcastRoomsUpdated(0)
	s.broadcastWorldsUpdated("")
	return room.InfoForViewer(room.IsPrivate(), nil), nil
}

// AdminUpdateRoom validates that playerID is an authenticated server admin (in-room or social mode)
// and edits a non-USD room via UpdateClientRoom.
func (s *Server) AdminUpdateRoom(playerID uint32, req protocol.RoomUpdateRequest) (protocol.RoomInfo, error) {
	s.mu.RLock()
	player, ok := s.players[playerID]
	s.mu.RUnlock()
	if !ok || player == nil {
		return protocol.RoomInfo{}, errors.New("player not found")
	}
	if !player.IsAdmin() {
		return protocol.RoomInfo{}, ErrAdminRequired
	}
	return s.UpdateClientRoom(req)
}

// AdminDeleteRoom validates that playerID is an authenticated server admin and deletes a custom non-USD room (#1+).
func (s *Server) AdminDeleteRoom(playerID uint32, roomID uint32) error {
	s.mu.RLock()
	player, ok := s.players[playerID]
	room, roomExists := s.rooms[roomID]
	s.mu.RUnlock()
	if !ok || player == nil {
		return errors.New("player not found")
	}
	if !player.IsAdmin() {
		return ErrAdminRequired
	}
	if roomID == protocol.LobbyRoomID {
		return errors.New("cannot delete Public Lobby #0")
	}
	if !roomExists || room == nil {
		return ErrRoomNotFound
	}
	if room.IsBuiltInDemo() {
		return ErrBuiltInDemoRoomProtected
	}
	if room.WorldType() == protocol.WorldTypeUSD && room.IsPersistent() {
		return ErrUSDWorldLocked
	}
	return s.DeletePersistentRoom(roomID)
}

// MarkRoomBuiltInDemo marks an existing custom room (#1+) as a protected built-in demo room
// (e.g. upgrading a demo room loaded from an older rooms.json) and persists/broadcasts when changed.
func (s *Server) MarkRoomBuiltInDemo(roomID uint32, v bool) bool {
	if roomID == protocol.LobbyRoomID {
		return false
	}
	s.mu.RLock()
	room, ok := s.rooms[roomID]
	s.mu.RUnlock()
	if !ok || room == nil {
		return false
	}
	if room.IsBuiltInDemo() == v {
		return true
	}
	room.SetBuiltInDemo(v)
	if err := s.persistRoomsToDisk(); err != nil {
		s.events.Publish(LevelWarn, "room", fmt.Sprintf("save persistent rooms failed: %v", err))
	}
	s.broadcastRoomsUpdated(0)
	return true
}

// DeleteClientRoom deletes a custom room (#1+) from a local embedded client endpoint,
// rejecting Public Lobby #0 and protected built-in demo rooms.
func (s *Server) DeleteClientRoom(roomID uint32) error {
	if roomID == protocol.LobbyRoomID {
		return errors.New("默认公共大厅不可删除")
	}
	s.mu.RLock()
	room, exists := s.rooms[roomID]
	s.mu.RUnlock()
	if !exists || room == nil {
		return ErrRoomNotFound
	}
	if room.IsBuiltInDemo() {
		return ErrBuiltInDemoRoomProtected
	}
	return s.DeletePersistentRoom(roomID)
}

// DeletePersistentRoom removes a custom room (#1+), moving any online members back to social mode, and updates rooms.json.
func (s *Server) DeletePersistentRoom(roomID uint32) error {
	if roomID == protocol.LobbyRoomID {
		return fmt.Errorf("cannot delete Public Lobby room #0")
	}
	s.mu.RLock()
	room, exists := s.rooms[roomID]
	s.mu.RUnlock()
	if !exists || room == nil {
		return ErrRoomNotFound
	}
	if room.IsBuiltInDemo() {
		return ErrBuiltInDemoRoomProtected
	}

	s.disarmEmptyRoomTimer(roomID)

	// Evict any players currently inside back to social mode before removing the room.
	members := room.Targets(0)
	for _, p := range members {
		if left, err := s.leaveRoomInternal(p.ID, "room_deleted", false); err == nil {
			if out, mErr := protocol.MarshalEnvelope(protocol.TypeRoomLeft, 0, left); mErr == nil {
				s.sendText(p, out)
			}
		}
	}

	s.mu.Lock()
	delete(s.rooms, roomID)
	worldAutoDisabled := false
	if room.IsPersistent() && !room.IsPrivate() {
		wid := room.WorldID()
		if w := s.worlds[wid]; w != nil && w.AutoCreatePersistentRoom {
			hasAnother := false
			for _, other := range s.rooms {
				if other != nil && other.WorldID() == wid && other.IsPersistent() && !other.IsPrivate() {
					hasAnother = true
					break
				}
			}
			if !hasAnother {
				w.AutoCreatePersistentRoom = false
				worldAutoDisabled = true
			}
		}
	}
	s.mu.Unlock()

	if worldAutoDisabled {
		if err := s.persistWorldsToDisk(); err != nil {
			s.events.Publish(LevelWarn, "world", fmt.Sprintf("save worlds.json failed: %v", err))
		}
	}
	if err := s.persistRoomsToDisk(); err != nil {
		s.events.Publish(LevelWarn, "room", fmt.Sprintf("save persistent rooms failed: %v", err))
	}
	s.pruneUnreferencedAssets()
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("deleted room #%d (%s)", roomID, room.Name))
	s.broadcastRoomsUpdated(roomID)
	s.broadcastWorldsUpdated("")
	return nil
}

func (s *Server) GetRoomSnapshot(roomID uint32) (RoomSnapshot, bool) {
	s.mu.RLock()
	room, ok := s.rooms[roomID]
	s.mu.RUnlock()
	if !ok || room == nil {
		return RoomSnapshot{}, false
	}
	return room.Snapshot(), true
}

func (s *Server) resolveUSDWorldAssetsForRoom(
	usdzPath string,
	existingBlobHash string,
	glbPath string,
	existingGlbHash string,
) (*WorldAssetMeta, string, *WorldAssetMeta, string, error) {
	return s.resolveUSDWorldAssetsForRoomOpts(usdzPath, existingBlobHash, glbPath, existingGlbHash, false)
}

func (s *Server) resolveUSDWorldAssetsForRoomOpts(
	usdzPath string,
	existingBlobHash string,
	glbPath string,
	existingGlbHash string,
	disableAutoGLB bool,
) (*WorldAssetMeta, string, *WorldAssetMeta, string, error) {
	if s.worldStore == nil {
		return nil, "", nil, "", ErrUSDWorldDisabled
	}
	uPath := strings.TrimSpace(usdzPath)
	gPath := strings.TrimSpace(glbPath)
	effBlobHash := strings.TrimSpace(existingBlobHash)
	if uPath == "" && effBlobHash == "" {
		if gPath != "" {
			if sib := FindExistingCompanionUSDZ(gPath); sib != "" {
				uPath = sib
			} else {
				uPath = gPath
				effBlobHash = strings.TrimSpace(existingGlbHash)
			}
		} else if strings.TrimSpace(existingGlbHash) != "" {
			effBlobHash = strings.TrimSpace(existingGlbHash)
		}
	}
	meta, err := s.resolveUSDZForRoom(uPath, effBlobHash)
	if err != nil {
		return nil, "", nil, "", err
	}
	autoSource := uPath
	if disableAutoGLB && gPath == "" && strings.TrimSpace(existingGlbHash) == "" {
		autoSource = ""
	}
	gm, gp, gErr := s.resolveGLBForRoom(gPath, autoSource, existingGlbHash)
	if gErr != nil {
		return nil, "", nil, "", gErr
	}
	if uPath == "" && meta.SourcePath != "" {
		uPath = meta.SourcePath
	}
	return &meta, uPath, gm, gp, nil
}

func (s *Server) resolveUSDZForRoom(usdzPath, existingBlobHash string) (WorldAssetMeta, error) {
	if s.worldStore == nil {
		return WorldAssetMeta{}, ErrUSDWorldDisabled
	}
	h := strings.ToLower(strings.TrimSpace(existingBlobHash))
	if trimmed := strings.TrimSpace(usdzPath); trimmed != "" {
		meta, err := s.worldStore.IndexLocalUSDZ(trimmed)
		if err == nil {
			return meta, nil
		}
		if IsValidSHA256(h) {
			if cached, ok := s.worldStore.GetMeta(h); ok {
				return cached, nil
			}
		}
		return WorldAssetMeta{}, err
	}
	if IsValidSHA256(h) {
		if meta, ok := s.worldStore.GetMeta(h); ok {
			return meta, nil
		}
		return WorldAssetMeta{}, ErrWorldAssetNotFound
	}
	return WorldAssetMeta{}, ErrInvalidUSDZFile
}

// resolveGLBForRoom locates and indexes a companion .glb file for a USD world room:
// explicit glbPath (falling back to cached existingGlbHash if source file was removed),
// else auto-discovered sibling <stem>.glb next to usdzPath, else cached worldGlbHash.
func (s *Server) resolveGLBForRoom(glbPath, usdzPath, existingGlbHash string) (*WorldAssetMeta, string, error) {
	if s.worldStore == nil {
		return nil, "", nil
	}
	h := strings.ToLower(strings.TrimSpace(existingGlbHash))
	if trimmed := strings.TrimSpace(glbPath); trimmed != "" {
		meta, err := s.worldStore.IndexLocalUSDZ(trimmed)
		if err == nil {
			return &meta, trimmed, nil
		}
		if IsValidSHA256(h) {
			if cached, ok := s.worldStore.GetMeta(h); ok {
				return &cached, trimmed, nil
			}
		}
		return nil, "", err
	}
	if sibling := FindExistingCompanionGLB(usdzPath); sibling != "" {
		if meta, err := s.worldStore.IndexLocalUSDZ(sibling); err == nil {
			return &meta, sibling, nil
		}
	}
	if IsValidSHA256(h) {
		if meta, ok := s.worldStore.GetMeta(h); ok {
			return &meta, meta.SourcePath, nil
		}
	}
	return nil, "", nil
}

func (s *Server) resolveCoverForRoom(coverPath, existingCoverHash string) (string, error) {
	trimmedPath := strings.TrimSpace(coverPath)
	trimmedHash := strings.ToLower(strings.TrimSpace(existingCoverHash))
	if trimmedPath == "" && trimmedHash == "" {
		return "", nil
	}
	if s.coverStore == nil {
		return "", nil
	}
	if trimmedPath != "" {
		hash, _, _, err := s.coverStore.ImportFile(trimmedPath)
		if err == nil {
			return hash, nil
		}
		if IsValidSHA256(trimmedHash) {
			if _, _, ok := s.coverStore.Has(trimmedHash); ok {
				return trimmedHash, nil
			}
		}
		return "", err
	}
	if IsValidSHA256(trimmedHash) {
		if _, _, ok := s.coverStore.Has(trimmedHash); ok {
			return trimmedHash, nil
		}
	}
	return "", nil
}

func (s *Server) persistRoomsToDisk() error {
	s.mu.RLock()
	path := strings.TrimSpace(s.cfg.RoomsConfigPath)
	if path == "" {
		s.mu.RUnlock()
		return nil
	}
	list := make([]PersistentRoomConfig, 0, len(s.rooms))
	for id, r := range s.rooms {
		if r == nil {
			continue
		}
		pc := r.PersistentConfig()
		if id == protocol.LobbyRoomID {
			// Persist Lobby #0 if customized (USD world, cover, custom name, or custom layout).
			if pc.WorldType == protocol.WorldTypeUSD || pc.CoverHash != "" || pc.Name != protocol.LobbyRoomName {
				list = append(list, pc)
			}
			continue
		}
		if r.IsPersistent() {
			list = append(list, pc)
		}
	}
	s.mu.RUnlock()
	return SavePersistentRooms(path, list)
}

func (s *Server) pruneUnreferencedAssets() {
	s.mu.RLock()
	ws := s.worldStore
	cs := s.coverStore
	if ws == nil && cs == nil {
		s.mu.RUnlock()
		return
	}
	keepWorlds := make(map[string]bool)
	keepCovers := make(map[string]bool)
	for _, w := range s.worlds {
		if w == nil {
			continue
		}
		if w.WorldMeta != nil {
			if h := strings.ToLower(strings.TrimSpace(w.WorldMeta.BlobHash)); h != "" {
				keepWorlds[h] = true
			}
		}
		if w.GlbMeta != nil {
			if h := strings.ToLower(strings.TrimSpace(w.GlbMeta.BlobHash)); h != "" {
				keepWorlds[h] = true
			}
		}
		if h := strings.ToLower(strings.TrimSpace(w.CoverHash)); h != "" {
			keepCovers[h] = true
		}
	}
	for _, r := range s.rooms {
		if r == nil {
			continue
		}
		pc := r.PersistentConfig()
		if h := strings.ToLower(strings.TrimSpace(pc.WorldAssetHash)); h != "" {
			keepWorlds[h] = true
		}
		if h := strings.ToLower(strings.TrimSpace(pc.WorldGlbHash)); h != "" {
			keepWorlds[h] = true
		}
		if h := strings.ToLower(strings.TrimSpace(pc.CoverHash)); h != "" {
			keepCovers[h] = true
		}
	}
	s.mu.RUnlock()

	if ws != nil {
		ws.PruneUnreferenced(keepWorlds)
	}
	if cs != nil {
		cs.PruneUnreferenced(keepCovers)
	}
}

func (s *Server) SetAvatarPlainProvider(p LocalPlainAvatarProvider) {
	if s.avatarStore != nil {
		s.avatarStore.SetPlainProvider(p)
	}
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

// IsAdminUUID reports whether uuid currently holds server administrator permissions.
func (s *Server) IsAdminUUID(uuid string) bool {
	norm := protocol.NormalizeUUID(uuid)
	if norm == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.adminUUIDs[norm]
	return ok
}

// AdminUUIDs returns a sorted snapshot of configured administrator UUIDs.
func (s *Server) AdminUUIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.adminUUIDs))
	for u := range s.adminUUIDs {
		out = append(out, u)
	}
	sort.Strings(out)
	return out
}

// SetAdmin grants or revokes administrator permissions for uuid and notifies any online session immediately.
func (s *Server) SetAdmin(uuid string, isAdmin bool) bool {
	norm := protocol.NormalizeUUID(uuid)
	if norm == "" {
		return false
	}

	s.mu.Lock()
	if isAdmin {
		s.adminUUIDs[norm] = struct{}{}
	} else {
		delete(s.adminUUIDs, norm)
	}
	list := make([]string, 0, len(s.adminUUIDs))
	for u := range s.adminUUIDs {
		list = append(list, u)
	}
	sort.Strings(list)
	s.cfg.AdminUUIDs = list
	player := s.playersByUUID[norm]
	var room *Room
	if player != nil {
		player.SetAdmin(isAdmin)
		if player.InRoom() {
			room = s.rooms[player.RoomID()]
		}
	}
	s.mu.Unlock()

	if player != nil {
		if out, err := protocol.MarshalEnvelope(protocol.TypePlayerRoleUpdated, 0, protocol.PlayerRoleUpdatedData{
			PlayerID: player.ID,
			UUID:     player.UUID,
			IsAdmin:  isAdmin,
		}); err == nil {
			if room != nil {
				s.broadcastText(room, out, 0)
			} else {
				s.sendText(player, out)
			}
		}
		if room != nil && !isAdmin {
			if worldEv, released := room.ReleaseXRWorld(player.ID, false); released {
				s.broadcastRoomWorldUpdated(room, worldEv)
			}
		}
	}
	action := "revoked"
	if isAdmin {
		action = "granted"
	}
	s.events.Publish(LevelInfo, "auth", fmt.Sprintf("admin permission %s for uuid=%s", action, shortUUID(norm)))
	return true
}

// Start activates background housekeeping (heartbeat timeout reaper).
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}
	if _, err := s.policy.reload(); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("moderation.json: %w", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.running = true
	s.startedAt = time.Now()
	s.mu.Unlock()

	s.events.Publish(LevelInfo, "server", fmt.Sprintf("core engine started (%s, lobby max=%d, password=%v)",
		s.cfg.ServerName, s.cfg.MaxPlayers, s.cfg.RoomPassword != ""))
	if s.policy.path != "" {
		go s.watchNamePolicy(runCtx)
	}
	go s.heartbeatLoop(runCtx)
	return nil
}

// Stop disconnects all players and halts core background routines.
func (s *Server) Stop() error {
	s.mu.Lock()
	s.clearAllEmptyRoomTimersLocked()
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
	s.playersByUUID = make(map[string]*Player)
	for id, r := range s.rooms {
		r.mu.Lock()
		r.players = make(map[uint32]*Player)
		r.seats = make(map[int]uint32)
		r.browserState = protocol.BrowserStateData{RoomID: r.ID}
		r.mu.Unlock()
		if id == protocol.LobbyRoomID || r.IsPersistent() {
			if r.WorldType() == protocol.WorldTypeXR {
				r.ResetWorldState()
			}
		} else {
			delete(s.rooms, id)
		}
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

// Close stops background timers and active sessions (alias for Stop).
func (s *Server) Close() error {
	return s.Stop()
}

func (s *Server) SubscribeEvents() (uint64, <-chan DebugEvent) {
	return s.events.Subscribe()
}

func (s *Server) UnsubscribeEvents(id uint64) {
	s.events.Unsubscribe(id)
}

func (s *Server) GetStatus() ServerStatus {
	s.mu.RLock()
	inRoomCount := 0
	socialCount := 0
	for _, p := range s.players {
		if p != nil && p.InRoom() {
			inRoomCount++
		} else if p != nil {
			socialCount++
		}
	}
	st := ServerStatus{
		Running:       s.running,
		ServerName:    s.cfg.ServerName,
		ListenAddr:    s.cfg.ListenAddr,
		StartedAt:     s.startedAt,
		OnlinePlayers: len(s.players),
		InRoomPlayers: inRoomCount,
		SocialPlayers: socialCount,
		RoomCount:     len(s.rooms),
		WorldCount:    len(s.worlds),
		RxPackets:     s.rxPackets.Load(),
		TxPackets:     s.txPackets.Load(),
		RxBytes:       s.rxBytes.Load(),
		TxBytes:       s.txBytes.Load(),
		DroppedFrames: s.droppedFrames.Load(),
	}
	s.mu.RUnlock()
	return st
}

// ListSocialPlayers returns snapshots of all connected players currently in social-only mode (not in any room).
func (s *Server) ListSocialPlayers() []PlayerSnapshot {
	s.mu.RLock()
	list := make([]PlayerSnapshot, 0, len(s.players))
	for _, p := range s.players {
		if p != nil && !p.InRoom() {
			list = append(list, p.Snapshot())
		}
	}
	s.mu.RUnlock()
	sort.Slice(list, func(i, j int) bool { return list[i].PlayerID < list[j].PlayerID })
	return list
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
	return s.GetRoomsResponseForPlayer(nil)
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

// CreateRoom creates a new custom room (roomId >= 1) with its own random AES-256 room key.
func (s *Server) CreateRoom(name string, maxPlayers int, layoutType ...protocol.RoomLayoutType) (protocol.RoomInfo, error) {
	var lt *protocol.RoomLayoutType
	if len(layoutType) > 0 {
		v := layoutType[0]
		lt = &v
	}
	return s.CreateRoomWithOptions(name, maxPlayers, lt, nil)
}

// CreateRoomWithOptions creates a new custom room with optional layoutType, worldType, and roundRadius overrides.
func (s *Server) CreateRoomWithOptions(
	name string,
	maxPlayers int,
	layoutType *protocol.RoomLayoutType,
	worldType *protocol.RoomWorldType,
	roundRadius ...*float32,
) (protocol.RoomInfo, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = fmt.Sprintf("Room #%d", s.nextRoomID.Load()+1)
	}
	if err := s.checkName(moderation.Room, trimmed); err != nil {
		return protocol.RoomInfo{}, err
	}
	if maxPlayers <= 0 || maxPlayers > s.cfg.MaxPlayers {
		maxPlayers = s.cfg.MaxPlayers
	}
	layout := s.cfg.DefaultRoomLayout
	if layoutType != nil {
		layout = protocol.NormalizeRoomLayout(*layoutType)
	}
	wt := protocol.WorldTypeDefault
	if worldType != nil {
		wt = protocol.NormalizeRoomWorldType(*worldType)
	}
	if wt == protocol.WorldTypeUSD {
		if !s.USDWorldsEnabled() {
			return protocol.RoomInfo{}, ErrUSDWorldDisabled
		}
		return protocol.RoomInfo{}, ErrUSDWorldLocked
	}
	radius := s.cfg.DefaultRoundRadius
	if len(roundRadius) > 0 && roundRadius[0] != nil && *roundRadius[0] > 0 {
		radius = protocol.NormalizeRoundRadius(*roundRadius[0])
	}
	id := s.nextRoomID.Add(1)
	room := newRoomWithRadius(id, trimmed, maxPlayers, layout, wt, radius, s.browserPolicy)
	room.SetWorldRef(protocol.BuiltInXRWorldID, protocol.BuiltInXRWorldName)

	s.mu.Lock()
	s.rooms[id] = room
	s.mu.Unlock()

	s.armEmptyRoomTimerIfEmpty(id, true)
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("created room #%d %q (max=%d, layout=%s, radius=%.2fm, world=%s)",
		id, trimmed, maxPlayers, layout.String(), radius, wt.String()))
	s.broadcastRoomsUpdated(0)
	s.broadcastWorldsUpdated("")
	return room.Info(), nil
}

// RegisterPlayer validates protocol version, password auth, performs X25519 key derivation
// if clientPubKey is supplied, joins the requested room (or social-only online mode), and notifies peers.
func (s *Server) RegisterPlayer(hello protocol.HelloData, sender Sender) (*Player, protocol.WelcomeData, error) {
	if hello.ProtocolVersion != protocol.ProtocolVersion {
		return nil, protocol.WelcomeData{}, fmt.Errorf("unsupported protocol version: %d", hello.ProtocolVersion)
	}

	if s.cfg.RoomPassword != "" {
		if !vrmcrypto.VerifyRoomAuth(s.cfg.RoomPassword, hello.ClientPubKey, hello.RoomAuth) {
			s.events.Publish(LevelWarn, "auth", fmt.Sprintf("rejected player %q: invalid room password", hello.Name))
			return nil, protocol.WelcomeData{}, ErrInvalidPassword
		}
	}

	hello.Name = strings.TrimSpace(hello.Name)
	if hello.Name == "" {
		hello.Name = "Player"
	}
	if err := s.checkName(moderation.Nickname, hello.Name); err != nil {
		return nil, protocol.WelcomeData{}, err
	}
	socialMode := strings.EqualFold(strings.TrimSpace(hello.Mode), protocol.SessionModeSocial)

	playerUUID := protocol.NormalizeUUID(hello.UUID)
	if playerUUID == "" {
		playerUUID = protocol.NewUUIDv4()
	}

	// Build a lightweight candidate player so private-room mutual-friend checks use hello.FriendUUIDs.
	candidatePlayer := newPlayer(0, playerUUID, hello, 0, nil, nil)

	var room *Room
	if !socialMode {
		normCode := NormalizeInviteCode(hello.InviteCode)
		s.mu.Lock()
		if normCode != "" {
			matched := s.findPrivateRoomByInviteCodeLocked(normCode)
			if matched == nil || (hello.RoomID != 0 && matched.ID != hello.RoomID) {
				s.mu.Unlock()
				return nil, protocol.WelcomeData{}, ErrInvalidInviteCode
			}
			room = matched
		} else {
			var ok bool
			room, ok = s.rooms[hello.RoomID]
			if !ok {
				room = s.rooms[protocol.LobbyRoomID]
			}
			if room != nil && room.IsPrivate() {
				vis, _, _ := s.roomVisibilityForViewerLocked(candidatePlayer, room)
				if !vis {
					s.mu.Unlock()
					return nil, protocol.WelcomeData{}, ErrPrivateRoomForbidden
				}
			}
		}
		if isAutoDestroyRoom(room) {
			s.disarmEmptyRoomTimerLocked(room.ID)
		}
		s.mu.Unlock()
		if room == nil {
			return nil, protocol.WelcomeData{}, ErrRoomNotFound
		}
	}

	rearmOnRegisterFail := func() {
		if !socialMode && room != nil {
			s.armEmptyRoomTimerIfEmpty(room.ID, false)
		}
	}

	var sessionKey []byte
	var roomKeyEnc string
	var serverPub string
	if hello.ClientPubKey != "" && s.serverPrivKey != nil {
		derived, err := vrmcrypto.DeriveSessionKey(s.serverPrivKey, hello.ClientPubKey, s.cfg.RoomPassword)
		if err != nil {
			rearmOnRegisterFail()
			return nil, protocol.WelcomeData{}, fmt.Errorf("key exchange failed: %w", err)
		}
		sessionKey = derived
		serverPub = s.serverPubKey
		if !socialMode && room != nil {
			wrapped, err := vrmcrypto.SealBox(derived, room.Key)
			if err != nil {
				rearmOnRegisterFail()
				return nil, protocol.WelcomeData{}, fmt.Errorf("seal room key: %w", err)
			}
			roomKeyEnc = wrapped
		}
	}

	// If a player with the same UUID is already connected, kick the stale session first.
	s.mu.RLock()
	existingSameUUID := s.playersByUUID[playerUUID]
	s.mu.RUnlock()
	if existingSameUUID != nil {
		s.events.Publish(LevelWarn, "room", fmt.Sprintf("duplicate login for uuid=%s (%s): kicking previous session #%d",
			shortUUID(playerUUID), existingSameUUID.Name, existingSameUUID.ID))
		if existingSameUUID.sender != nil {
			_ = existingSameUUID.sender.Close("duplicate_login")
		}
		s.UnregisterPlayer(existingSameUUID.ID, "duplicate_login")
	}

	pid := s.nextPlayerID.Add(1)
	roomID := uint32(0)
	if !socialMode && room != nil {
		roomID = room.ID
	}
	player := newPlayer(pid, playerUUID, hello, roomID, sessionKey, sender)
	isAdmin := s.IsAdminUUID(playerUUID)
	player.SetAdmin(isAdmin)

	if socialMode {
		player.SetInRoom(false)
		player.SetWorldSubscribed(false)

		s.mu.Lock()
		s.players[pid] = player
		s.playersByUUID[playerUUID] = player
		s.mu.Unlock()

		welcome := protocol.WelcomeData{
			PlayerID:             pid,
			UUID:                 playerUUID,
			IsAdmin:              isAdmin,
			AdminPasswordEnabled: s.AdminPasswordEnabled(),
			Announcement:         s.currentAnnouncement(),
			InRoom:               false,
			SessionToken:         player.SessionToken(),
			ServerPubKey:         serverPub,
		}
		s.notifyPresenceChanged(playerUUID)
		s.events.Publish(LevelInfo, "social", fmt.Sprintf("player online (social mode): uuid=%s id=%d name=%q type=%s encrypted=%v",
			shortUUID(playerUUID), pid, player.Name, player.ClientType, sessionKey != nil))
		return player, welcome, nil
	}

	player.SetInRoom(true)
	// Disarm after authentication, including timers started by a duplicate login.
	s.disarmEmptyRoomTimer(room.ID)
	existing, seatIdx, spawnTf, err := room.Add(player)
	if err != nil {
		rearmOnRegisterFail()
		return nil, protocol.WelcomeData{}, err
	}

	s.mu.Lock()
	s.players[pid] = player
	s.playersByUUID[playerUUID] = player
	s.mu.Unlock()

	welcome := protocol.WelcomeData{
		PlayerID:             pid,
		UUID:                 playerUUID,
		IsAdmin:              isAdmin,
		AdminPasswordEnabled: s.AdminPasswordEnabled(),
		Announcement:         s.currentAnnouncement(),
		InRoom:               true,
		SessionToken:         player.SessionToken(),
		ServerPubKey:         serverPub,
		RoomKeyEnc:           roomKeyEnc,
		Room:                 room.InfoForMember(),
		SeatIndex:            seatIdx,
		SpawnTransform:       spawnTf,
		Players:              existing,
		Browser:              room.BrowserStateSnapshot(),
	}

	if joinBytes, err := protocol.MarshalEnvelope(protocol.TypePlayerJoin, 0, player.State()); err == nil {
		s.broadcastText(room, joinBytes, pid)
	}
	s.notifyPresenceChanged(playerUUID)
	if room.IsPrivate() {
		s.notifyMutualFriendsRoomVisibilityChanged(player, pid)
	}

	s.events.Publish(LevelInfo, "room", fmt.Sprintf("player joined: uuid=%s id=%d name=%q type=%s room=%d seat=#%d encrypted=%v",
		shortUUID(playerUUID), pid, player.Name, player.ClientType, room.ID, seatIdx, sessionKey != nil))
	return player, welcome, nil
}

// JoinRoom upgrades a social-mode player into targetRoomID (or switches rooms if already in a room).
func (s *Server) JoinRoom(playerID uint32, targetRoomID uint32) (protocol.RoomSwitchedData, error) {
	return s.JoinRoomWithCode(playerID, targetRoomID, "")
}

// LeaveRoom demotes an in-room player back to social online mode without disconnecting their session.
func (s *Server) LeaveRoom(playerID uint32, reason string) (protocol.RoomLeftData, error) {
	return s.leaveRoomInternal(playerID, reason, true)
}

func (s *Server) leaveRoomInternal(playerID uint32, reason string, armEmptyTimer bool) (protocol.RoomLeftData, error) {
	s.mu.RLock()
	player, ok := s.players[playerID]
	if !ok {
		s.mu.RUnlock()
		return protocol.RoomLeftData{}, fmt.Errorf("player not found")
	}
	if !player.InRoom() {
		s.mu.RUnlock()
		return protocol.RoomLeftData{Reason: reason}, nil
	}
	oldRoomID := player.RoomID()
	oldRoom := s.rooms[oldRoomID]
	s.mu.RUnlock()

	if strings.TrimSpace(reason) == "" {
		reason = "room_leave"
	}

	if oldRoom != nil {
		_, _, worldEv, browserEv := oldRoom.RemovePlayerWithEvents(playerID)
		if leaveBytes, err := protocol.MarshalEnvelope(protocol.TypePlayerLeave, 0, protocol.PlayerLeaveData{
			PlayerID: playerID,
			UUID:     player.UUID,
			Reason:   reason,
		}); err == nil {
			s.broadcastText(oldRoom, leaveBytes, playerID)
		}
		if worldEv != nil && oldRoom.Count() > 0 {
			s.broadcastRoomWorldUpdated(oldRoom, *worldEv)
		}
		if browserEv != nil && oldRoom.Count() > 0 {
			s.broadcastBrowserState(oldRoom, *browserEv)
		}
		if armEmptyTimer {
			s.armEmptyRoomTimerIfEmpty(oldRoomID, true)
		}
	}

	player.SetInRoom(false)
	player.SetRoomID(0)
	player.SetSeat(0, protocol.DefaultTransform())
	player.SetWorldSubscribed(false)

	s.notifyPresenceChanged(player.UUID)
	if oldRoom != nil && oldRoom.IsPrivate() {
		s.notifyMutualFriendsRoomVisibilityChanged(player, 0)
	}
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("player %d (%s) left room #%d to social mode (%s)",
		player.ID, player.Name, oldRoomID, reason))
	return protocol.RoomLeftData{
		RoomID: oldRoomID,
		Reason: reason,
	}, nil
}

// SwitchRoom moves a player from their current room to targetRoomID, arming the empty auto-destroy timer on vacated non-persistent custom rooms.
func (s *Server) SwitchRoom(playerID uint32, targetRoomID uint32) (protocol.RoomSwitchedData, error) {
	return s.SwitchRoomWithCode(playerID, targetRoomID, "")
}

func isAutoDestroyRoom(r *Room) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.autoDestroyLocked()
}

func (s *Server) effectiveEmptyRoomTTL() time.Duration {
	if s.cfg.EmptyRoomTTL > 0 {
		return s.cfg.EmptyRoomTTL
	}
	return DefaultEmptyRoomTTL
}

func (s *Server) disarmEmptyRoomTimer(roomID uint32) {
	s.mu.Lock()
	s.disarmEmptyRoomTimerLocked(roomID)
	s.mu.Unlock()
}

func (s *Server) disarmEmptyRoomTimerLocked(roomID uint32) {
	if s.emptyTimers == nil {
		return
	}
	if ent, ok := s.emptyTimers[roomID]; ok {
		delete(s.emptyTimers, roomID)
		if ent.timer != nil {
			ent.timer.Stop()
		}
	}
	s.emptyTimerSeq++
}

func (s *Server) clearAllEmptyRoomTimersLocked() {
	for id, ent := range s.emptyTimers {
		if ent.timer != nil {
			ent.timer.Stop()
		}
		delete(s.emptyTimers, id)
	}
	s.emptyTimerSeq++
}

// Empty temporary rooms expire as a whole. In permanent rooms only the shared browser expires.
func (s *Server) armEmptyRoomTimerIfEmpty(roomID uint32, resetIfArmed bool) {
	s.mu.Lock()
	r, ok := s.rooms[roomID]
	if !ok || r.Count() > 0 || (!isAutoDestroyRoom(r) && r.BrowserStateSnapshot() == nil) {
		s.disarmEmptyRoomTimerLocked(roomID)
		s.mu.Unlock()
		return
	}
	if !resetIfArmed {
		if _, already := s.emptyTimers[roomID]; already {
			s.mu.Unlock()
			return
		}
	}
	s.disarmEmptyRoomTimerLocked(roomID)
	if s.emptyTimers == nil {
		s.emptyTimers = make(map[uint32]emptyRoomTimerEntry)
	}
	s.emptyTimerSeq++
	gen := s.emptyTimerSeq
	ttl := DefaultEmptyRoomTTL
	if isAutoDestroyRoom(r) {
		ttl = s.effectiveEmptyRoomTTL()
	}
	timer := time.AfterFunc(ttl, func() {
		s.onEmptyRoomTimerExpired(roomID, gen)
	})
	s.emptyTimers[roomID] = emptyRoomTimerEntry{
		gen:   gen,
		timer: timer,
	}
	s.mu.Unlock()
}

func (s *Server) onEmptyRoomTimerExpired(roomID uint32, gen uint64) {
	s.mu.Lock()
	ent, ok := s.emptyTimers[roomID]
	if !ok || ent.gen != gen {
		s.mu.Unlock()
		return
	}
	delete(s.emptyTimers, roomID)
	r, exists := s.rooms[roomID]
	if !exists || r.Count() > 0 {
		s.mu.Unlock()
		return
	}
	if !isAutoDestroyRoom(r) {
		r.ResetBrowserState()
		s.mu.Unlock()
		return
	}
	wasPersistent := r.IsPersistent()
	roomName := r.Name
	hasCover := r.PersistentConfig().CoverHash != ""
	delete(s.rooms, roomID)
	s.mu.Unlock()

	if wasPersistent {
		if err := s.persistRoomsToDisk(); err != nil {
			s.events.Publish(LevelWarn, "room", fmt.Sprintf("save persistent rooms failed: %v", err))
		}
	}
	if hasCover {
		s.pruneUnreferencedAssets()
	}
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("reaped empty room #%d (%s)", roomID, roomName))
	s.broadcastRoomsUpdated(roomID)
	s.broadcastWorldsUpdated("")
}

// UnregisterPlayer removes a player from their room and notifies remaining members.
func (s *Server) UnregisterPlayer(playerID uint32, reason string) {
	s.mu.Lock()
	player, ok := s.players[playerID]
	if ok {
		delete(s.players, playerID)
		if cur, exists := s.playersByUUID[player.UUID]; exists && cur.ID == playerID {
			delete(s.playersByUUID, player.UUID)
		}
	}
	var room *Room
	var roomID uint32
	wasInRoom := false
	if ok {
		wasInRoom = player.InRoom()
		if wasInRoom {
			roomID = player.RoomID()
			room = s.rooms[roomID]
		}
	}
	s.mu.Unlock()

	if !ok {
		return
	}
	if wasInRoom && room != nil {
		_, _, worldEv, browserEv := room.RemovePlayerWithEvents(playerID)
		if leaveBytes, err := protocol.MarshalEnvelope(protocol.TypePlayerLeave, 0, protocol.PlayerLeaveData{
			PlayerID: playerID,
			UUID:     player.UUID,
			Reason:   reason,
		}); err == nil {
			s.broadcastText(room, leaveBytes, playerID)
		}
		if worldEv != nil && room.Count() > 0 {
			s.broadcastRoomWorldUpdated(room, *worldEv)
		}
		if browserEv != nil && room.Count() > 0 {
			s.broadcastBrowserState(room, *browserEv)
		}
		s.armEmptyRoomTimerIfEmpty(roomID, true)
		if room.IsPrivate() {
			s.notifyMutualFriendsRoomVisibilityChanged(player, playerID)
		}
	}
	s.notifyPresenceChanged(player.UUID)
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("player left: uuid=%s id=%d name=%q reason=%s",
		shortUUID(player.UUID), player.ID, player.Name, reason))
}

// HandleTextMessage processes reliable JSON signaling messages from a registered player.
func (s *Server) HandleTextMessage(playerID uint32, raw []byte) {
	s.rxPackets.Add(1)
	s.rxBytes.Add(uint64(len(raw)))

	s.mu.RLock()
	player, ok := s.players[playerID]
	var room *Room
	if ok && player.InRoom() {
		room = s.rooms[player.RoomID()]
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
			UUID:      player.UUID,
			Name:      player.Name,
			Text:      req.Text,
			Encrypted: req.Encrypted,
			IV:        req.IV,
			Timestamp: time.Now().UnixMilli(),
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeChat, 0, bcast); err == nil && room != nil {
			s.broadcastText(room, out, 0)
		}

	case protocol.TypePlayerPhoto:
		if room == nil {
			return
		}
		var req protocol.PlayerPhotoRequestData
		if err := json.Unmarshal(env.Data, &req); err != nil {
			return
		}
		imgB64 := strings.TrimSpace(req.ImageB64)
		if imgB64 == "" {
			return
		}
		maxB64Len := (protocol.MaxPlayerPhotoBytes*4)/3 + 1024
		if len(imgB64) > maxB64Len {
			s.sendError(player, "PHOTO_TOO_LARGE", "照片体积超过 1MB 上限")
			return
		}
		mimeType := strings.TrimSpace(req.MimeType)
		if mimeType == "" {
			mimeType = "image/jpeg"
		}
		nowMs := time.Now().UnixMilli()
		photoID := strings.TrimSpace(req.PhotoID)
		if photoID == "" {
			photoID = fmt.Sprintf("photo-%d-%d", player.ID, nowMs)
		}
		bcast := protocol.PlayerPhotoBroadcastData{
			PhotoID:   photoID,
			PlayerID:  player.ID,
			UUID:      player.UUID,
			Name:      player.Name,
			MimeType:  mimeType,
			Width:     req.Width,
			Height:    req.Height,
			ImageB64:  imgB64,
			Encrypted: req.Encrypted,
			IV:        req.IV,
			Timestamp: nowMs,
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypePlayerPhoto, 0, bcast); err == nil {
			// Broadcast strictly to other room peers without caching on the server.
			s.broadcastText(room, out, player.ID)
			s.events.Publish(LevelInfo, "photo", fmt.Sprintf("player uuid=%s (%s) shared photo %s (%dx%d, encrypted=%v)",
				shortUUID(player.UUID), player.Name, photoID, req.Width, req.Height, req.Encrypted))
		}

	case protocol.TypePlayerStatus:
		if room == nil {
			return
		}
		var req protocol.PlayerStatusRequestData
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_PLAYER_STATUS", "invalid player_status payload")
			return
		}
		status := strings.ToLower(strings.TrimSpace(req.Status))
		switch status {
		case "", protocol.PlayerStatusThinking:
		default:
			s.sendError(player, "INVALID_PLAYER_STATUS", fmt.Sprintf("unsupported player status %q", req.Status))
			return
		}
		text := strings.TrimSpace(req.Text)
		if status == protocol.PlayerStatusThinking {
			if text == "" {
				text = "思考中"
			} else if runes := []rune(text); len(runes) > protocol.MaxPlayerStatusTextRunes {
				text = string(runes[:protocol.MaxPlayerStatusTextRunes])
			}
		} else {
			text = ""
		}
		var ttlMs int64
		if status == protocol.PlayerStatusThinking {
			ttlMs = req.TTLMs
			if ttlMs <= 0 {
				ttlMs = protocol.DefaultPlayerStatusTTLMs
			} else if ttlMs < protocol.MinPlayerStatusTTLMs {
				ttlMs = protocol.MinPlayerStatusTTLMs
			} else if ttlMs > protocol.MaxPlayerStatusTTLMs {
				ttlMs = protocol.MaxPlayerStatusTTLMs
			}
		}
		bcast := protocol.PlayerStatusBroadcastData{
			PlayerID:  player.ID,
			UUID:      player.UUID,
			Name:      player.Name,
			Status:    status,
			Text:      text,
			TTLMs:     ttlMs,
			Timestamp: time.Now().UnixMilli(),
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypePlayerStatus, 0, bcast); err == nil {
			s.broadcastText(room, out, 0)
		}

	case protocol.TypeAvatarUpdate:
		var req protocol.AvatarUpdateData
		if err := json.Unmarshal(env.Data, &req); err != nil {
			return
		}
		player.SetAvatar(req.AvatarHash, req.Encrypted, req.IV)
		if out, err := protocol.MarshalEnvelope(protocol.TypeAvatarUpdated, 0, protocol.AvatarUpdatedData{
			PlayerID:   player.ID,
			UUID:       player.UUID,
			AvatarHash: req.AvatarHash,
			Encrypted:  req.Encrypted,
			IV:         req.IV,
		}); err == nil && room != nil {
			s.broadcastText(room, out, 0)
		}
		s.events.Publish(LevelInfo, "avatar", fmt.Sprintf("player uuid=%s (%s) updated avatar hash=%s encrypted=%v",
			shortUUID(player.UUID), player.Name, shortHash(req.AvatarHash), req.Encrypted))

	case protocol.TypeRoomJoin:
		var req protocol.RoomJoinRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_ROOM", "invalid room_join payload")
			return
		}
		switched, err := s.JoinRoomWithCode(player.ID, req.RoomID, req.InviteCode)
		if err != nil {
			code := "ROOM_JOIN_FAILED"
			switch {
			case errors.Is(err, ErrPrivateRoomForbidden):
				code = "PRIVATE_ROOM_FORBIDDEN"
			case errors.Is(err, ErrInvalidInviteCode):
				code = "INVALID_INVITE_CODE"
			case errors.Is(err, ErrInviteCodeRateLimited):
				code = "INVITE_CODE_RATE_LIMITED"
			case errors.Is(err, ErrRoomNotFound):
				code = "ROOM_NOT_FOUND"
			case errors.Is(err, ErrRoomFull):
				code = "ROOM_FULL"
			}
			s.sendErrorSeq(player, env.Seq, code, err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomSwitched, env.Seq, switched); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeRoomLeave:
		left, err := s.LeaveRoom(player.ID, "room_leave")
		if err != nil {
			s.sendError(player, "ROOM_LEAVE_FAILED", err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomLeft, env.Seq, left); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeDMSend:
		var req protocol.DMSendRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_DM", "invalid dm_send payload")
			return
		}
		s.handleDirectMessageSend(player, req)

	case protocol.TypePresenceQuery:
		var req protocol.PresenceQueryRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_PRESENCE_QUERY", "invalid presence_query payload")
			return
		}
		users := s.queryUsersPresenceForViewer(player, req.UUIDs)
		if out, err := protocol.MarshalEnvelope(protocol.TypePresenceResult, env.Seq, protocol.PresenceResultData{
			Users: users,
		}); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypePresenceSubscribe:
		var req protocol.PresenceSubscribeRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_PRESENCE_SUB", "invalid presence_subscribe payload")
			return
		}
		cleaned := player.SetWatchedUUIDs(req.UUIDs)
		users := s.queryUsersPresenceForViewer(player, cleaned)
		if out, err := protocol.MarshalEnvelope(protocol.TypePresenceResult, env.Seq, protocol.PresenceResultData{
			Users: users,
		}); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeFriendListSync:
		var req protocol.FriendListSyncRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_FRIEND_SYNC", "invalid friend_list_sync payload")
			return
		}
		s.SyncPlayerFriends(player.ID, req.FriendUUIDs)

	case protocol.TypeWorldList:
		if out, err := protocol.MarshalEnvelope(protocol.TypeWorldList, env.Seq, s.GetWorldsResponseForPlayer(player)); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeWorldCreate:
		var req protocol.WorldCreateRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_WORLD", "invalid world_create payload")
			return
		}
		created, err := s.AdminCreateWorld(player.ID, req)
		if err != nil {
			code := "WORLD_CREATE_FAILED"
			switch {
			case errors.Is(err, ErrAdminRequired), errors.Is(err, ErrWorldProtected):
				code = "FORBIDDEN"
			case errors.Is(err, ErrUSDWorldDisabled):
				code = "USD_WORLD_DISABLED"
			case errors.Is(err, ErrWorldAssetNotFound):
				code = "WORLD_ASSET_NOT_FOUND"
			}
			s.sendErrorSeq(player, env.Seq, code, err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeWorldCreated, env.Seq, protocol.WorldCreatedData{
			World: created,
		}); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeWorldUpdate:
		var req protocol.WorldUpdateRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_WORLD", "invalid world_update payload")
			return
		}
		updated, err := s.AdminUpdateWorld(player.ID, req)
		if err != nil {
			code := "WORLD_UPDATE_FAILED"
			switch {
			case errors.Is(err, ErrAdminRequired), errors.Is(err, ErrWorldProtected):
				code = "FORBIDDEN"
			case errors.Is(err, ErrWorldNotFound):
				code = "WORLD_NOT_FOUND"
			case errors.Is(err, ErrUSDWorldDisabled):
				code = "USD_WORLD_DISABLED"
			}
			s.sendErrorSeq(player, env.Seq, code, err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeWorldUpdated, env.Seq, protocol.WorldUpdatedData{
			World: updated,
		}); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeWorldDelete:
		var req protocol.WorldDeleteRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_WORLD", "invalid world_delete payload")
			return
		}
		if err := s.AdminDeleteWorld(player.ID, req.WorldID); err != nil {
			code := "WORLD_DELETE_FAILED"
			switch {
			case errors.Is(err, ErrAdminRequired), errors.Is(err, ErrWorldProtected):
				code = "FORBIDDEN"
			case errors.Is(err, ErrWorldNotFound):
				code = "WORLD_NOT_FOUND"
			}
			s.sendErrorSeq(player, env.Seq, code, err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeWorldDeleted, env.Seq, protocol.WorldDeletedData{
			WorldID: req.WorldID,
		}); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeAdminAuth:
		var req protocol.AdminAuthRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_ADMIN_AUTH", "invalid admin_auth payload")
			return
		}
		adminPwd := s.AdminPassword()
		if adminPwd == "" {
			s.sendErrorSeq(player, env.Seq, "ADMIN_PASSWORD_NOT_SET", "服务端未设置管理密码")
			return
		}
		now := time.Now()
		if !player.AllowAdminAuthAttempt(now) {
			s.sendErrorSeq(player, env.Seq, "RATE_LIMITED", "管理密码尝试次数过多，请稍后再试")
			return
		}
		if !vrmcrypto.VerifyAdminAuth(adminPwd, player.SessionToken(), strings.TrimSpace(req.AdminAuth)) {
			player.RecordAdminAuthFailure(now)
			s.events.Publish(LevelWarn, "auth", fmt.Sprintf("rejected admin_auth from player %d (%s): invalid admin password", player.ID, player.Name))
			s.sendErrorSeq(player, env.Seq, "INVALID_ADMIN_PASSWORD", "管理密码错误")
			return
		}
		player.SetWorldAdmin(true)
		s.events.Publish(LevelInfo, "auth", fmt.Sprintf("player %d (%s) unlocked remote world management via admin password", player.ID, player.Name))
		if out, err := protocol.MarshalEnvelope(protocol.TypeAdminAuthResult, env.Seq, protocol.AdminAuthResultData{
			OK:         true,
			WorldAdmin: true,
		}); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeRoomList:
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomList, env.Seq, s.GetRoomsResponseForPlayer(player)); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeRoomCreate:
		var req protocol.RoomCreateRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_ROOM", "invalid room_create payload")
			return
		}
		info, err := s.CreateRoomFromRequest(player, req)
		if err != nil {
			code := "ROOM_CREATE_FAILED"
			switch {
			case errors.Is(err, ErrWorldNotFound):
				code = "WORLD_NOT_FOUND"
			case errors.Is(err, ErrUSDWorldDisabled):
				code = "USD_WORLD_DISABLED"
			case errors.Is(err, ErrUSDWorldLocked):
				code = "WORLD_TYPE_LOCKED"
			}
			s.sendErrorSeq(player, env.Seq, code, err.Error())
			return
		}
		var switched protocol.RoomSwitchedData
		if player.InRoom() {
			switched, err = s.SwitchRoomWithCode(player.ID, info.RoomID, "")
		} else {
			switched, err = s.JoinRoomWithCode(player.ID, info.RoomID, "")
		}
		if err != nil {
			s.sendErrorSeq(player, env.Seq, "ROOM_SWITCH_FAILED", err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomSwitched, env.Seq, switched); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeRoomUpdate:
		var req protocol.RoomUpdateRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_ROOM", "invalid room_update payload")
			return
		}
		updated, err := s.AdminUpdateRoom(player.ID, req)
		if err != nil {
			code := "ROOM_UPDATE_FAILED"
			switch {
			case errors.Is(err, ErrAdminRequired), errors.Is(err, ErrBuiltInDemoRoomProtected):
				code = "FORBIDDEN"
			case errors.Is(err, ErrUSDWorldLocked):
				code = "WORLD_TYPE_LOCKED"
			case errors.Is(err, ErrRoomNotFound):
				code = "ROOM_NOT_FOUND"
			}
			s.sendErrorSeq(player, env.Seq, code, err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomUpdated, env.Seq, protocol.RoomUpdatedData{
			Room: updated,
		}); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeRoomDelete:
		var req protocol.RoomDeleteRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_ROOM", "invalid room_delete payload")
			return
		}
		if err := s.AdminDeleteRoom(player.ID, req.RoomID); err != nil {
			code := "ROOM_DELETE_FAILED"
			switch {
			case errors.Is(err, ErrAdminRequired), errors.Is(err, ErrBuiltInDemoRoomProtected):
				code = "FORBIDDEN"
			case errors.Is(err, ErrUSDWorldLocked):
				code = "WORLD_TYPE_LOCKED"
			case errors.Is(err, ErrRoomNotFound):
				code = "ROOM_NOT_FOUND"
			}
			s.sendErrorSeq(player, env.Seq, code, err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomDeleted, env.Seq, protocol.RoomDeletedData{
			RoomID: req.RoomID,
		}); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeRoomSwitch:
		var req protocol.RoomSwitchRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_ROOM", "invalid room_switch payload")
			return
		}
		switched, err := s.SwitchRoomWithCode(player.ID, req.RoomID, req.InviteCode)
		if err != nil {
			code := "ROOM_SWITCH_FAILED"
			switch {
			case errors.Is(err, ErrPrivateRoomForbidden):
				code = "PRIVATE_ROOM_FORBIDDEN"
			case errors.Is(err, ErrInvalidInviteCode):
				code = "INVALID_INVITE_CODE"
			case errors.Is(err, ErrInviteCodeRateLimited):
				code = "INVITE_CODE_RATE_LIMITED"
			case errors.Is(err, ErrRoomNotFound):
				code = "ROOM_NOT_FOUND"
			case errors.Is(err, ErrRoomFull):
				code = "ROOM_FULL"
			}
			s.sendErrorSeq(player, env.Seq, code, err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomSwitched, env.Seq, switched); err == nil {
			s.sendText(player, out)
		}

	case protocol.TypeSeatSelect:
		var req protocol.SeatSelectRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_SEAT", "invalid seat_select payload")
			return
		}
		if room == nil {
			s.sendError(player, "ROOM_NOT_FOUND", "room not found")
			return
		}
		tf, err := room.SelectSeat(player.ID, req.SeatIndex)
		if err != nil {
			s.sendError(player, "SEAT_SELECT_FAILED", err.Error())
			return
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeSeatUpdated, env.Seq, protocol.SeatUpdatedData{
			PlayerID:  player.ID,
			SeatIndex: req.SeatIndex,
			Transform: tf,
		}); err == nil {
			s.broadcastText(room, out, 0)
		}
		s.events.Publish(LevelInfo, "room", fmt.Sprintf("player %d (%s) moved to seat #%d in room %d",
			player.ID, player.Name, req.SeatIndex, room.ID))

	case protocol.TypeRoomLayoutUpdate:
		if !player.IsAdmin() {
			s.events.Publish(LevelWarn, "auth", fmt.Sprintf("rejected room_layout_update from non-admin player %d (%s)", player.ID, player.Name))
			s.sendError(player, "FORBIDDEN", "仅管理员可修改房间座位排布")
			return
		}
		var req protocol.RoomLayoutUpdateRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_LAYOUT", "invalid room_layout_update payload")
			return
		}
		if room == nil {
			s.sendError(player, "ROOM_NOT_FOUND", "room not found")
			return
		}
		var radiusOpt []float32
		if req.RoundRadius != nil && *req.RoundRadius > 0 {
			radiusOpt = []float32{*req.RoundRadius}
		}
		seats := room.SetLayout(req.LayoutType, radiusOpt...)
		layout := room.LayoutType()
		roundRadius := room.RoundRadius()
		s.broadcastRoomsUpdated(0)
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomLayoutUpdated, env.Seq, protocol.RoomLayoutUpdatedData{
			RoomID:      room.ID,
			LayoutType:  layout,
			RoundRadius: roundRadius,
			Seats:       seats,
		}); err == nil {
			s.broadcastText(room, out, 0)
		}
		s.events.Publish(LevelInfo, "room", fmt.Sprintf("room #%d layout updated to %s (radius=%.2fm) by player %d (%s)",
			room.ID, layout.String(), roundRadius, player.ID, player.Name))

	case protocol.TypeRoomWorldUpdate:
		if room == nil {
			s.sendError(player, "ROOM_NOT_FOUND", "room not found")
			return
		}
		var req protocol.RoomWorldUpdateRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_WORLD", "invalid room_world_update payload")
			return
		}
		action := strings.ToLower(strings.TrimSpace(req.Action))
		if action == "" {
			action = protocol.RoomWorldActionSetType
		}
		if room.WorldType() == protocol.WorldTypeUSD {
			s.events.Publish(LevelWarn, "room", fmt.Sprintf("rejected room_world_update (%s) on locked USD room #%d by player %d (%s)",
				action, room.ID, player.ID, player.Name))
			s.sendError(player, "WORLD_TYPE_LOCKED", "USD 世界房间已锁定，不允许玩家修改世界类型")
			return
		}
		switch action {
		case protocol.RoomWorldActionSetType:
			if !player.IsAdmin() {
				s.events.Publish(LevelWarn, "auth", fmt.Sprintf("rejected room_world_update (set_type) from non-admin player %d (%s)", player.ID, player.Name))
				s.sendError(player, "FORBIDDEN", "仅管理员可修改房间世界类型")
				return
			}
			if protocol.NormalizeRoomWorldType(req.WorldType) == protocol.WorldTypeUSD {
				if !s.USDWorldsEnabled() {
					s.sendError(player, "USD_WORLD_DISABLED", ErrUSDWorldDisabled.Error())
					return
				}
				s.events.Publish(LevelWarn, "room", fmt.Sprintf("rejected switching room #%d to USD world by player %d (%s)",
					room.ID, player.ID, player.Name))
				s.sendError(player, "WORLD_TYPE_LOCKED", "不允许玩家将房间切换为 USD 世界，请在独立服务端管理面板配置")
				return
			}
			ev := room.SetWorldType(req.WorldType, req.WorldAssetHash)
			s.broadcastRoomsUpdated(0)
			s.broadcastRoomWorldUpdated(room, ev)
			s.events.Publish(LevelInfo, "room", fmt.Sprintf("room #%d worldType updated to %s by player %d (%s)",
				room.ID, ev.WorldType.String(), player.ID, player.Name))
		case protocol.RoomWorldActionTakeover:
			if player.ClientType != protocol.ClientTypeXR {
				s.sendError(player, "FORBIDDEN", "仅 XR 客户端可接管房间世界")
				return
			}
			ev := room.TakeoverXRWorld(player)
			s.broadcastRoomsUpdated(0)
			s.broadcastRoomWorldUpdated(room, ev)
			s.events.Publish(LevelInfo, "room", fmt.Sprintf("room #%d XR world taken over by player %d (%s)",
				room.ID, player.ID, player.Name))
		case protocol.RoomWorldActionRelease:
			if !player.IsAdmin() && room.WorldOwnerID() != player.ID {
				s.sendError(player, "FORBIDDEN", "仅当前 XR 世界接管者或管理员可停止接管")
				return
			}
			ev, ok := room.ReleaseXRWorld(player.ID, player.IsAdmin())
			if !ok {
				return
			}
			s.broadcastRoomsUpdated(0)
			s.broadcastRoomWorldUpdated(room, ev)
			s.events.Publish(LevelInfo, "room", fmt.Sprintf("room #%d XR world released by player %d (%s)",
				room.ID, player.ID, player.Name))
		case protocol.RoomWorldActionResetOrigin:
			if room.WorldOwnerID() != player.ID {
				s.sendError(player, "FORBIDDEN", "仅当前 XR 世界接管者可重置世界原点")
				return
			}
			seats := room.ResetSeats()
			ev := room.WorldStateEvent(seats)
			s.broadcastRoomWorldUpdated(room, ev)
			s.events.Publish(LevelInfo, "room", fmt.Sprintf("room #%d world origin reset by XR owner %d (%s)",
				room.ID, player.ID, player.Name))
		default:
			s.sendError(player, "INVALID_WORLD", fmt.Sprintf("unknown room_world_update action: %s", action))
		}

	case protocol.TypeXRWorldSync:
		if room == nil || room.WorldOwnerID() != player.ID {
			s.sendError(player, "FORBIDDEN", "仅当前 XR 世界接管者可上传空间网格")
			return
		}
		var req protocol.XRWorldSyncData
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_WORLD_SYNC", "invalid xr_world_sync payload")
			return
		}
		room.worldSyncMu.Lock()
		defer room.worldSyncMu.Unlock()
		normalized, accepted, stats := room.ApplyXRWorldSyncWithStats(player.ID, req)
		if !accepted {
			return
		}
		if stats.DroppedInvalid > 0 || stats.DroppedCapacity > 0 {
			s.events.Publish(LevelWarn, "world", fmt.Sprintf("room #%d xr_world_sync dropped chunks (invalid=%d, capacity=%d, cached=%d/%d)",
				room.ID, stats.DroppedInvalid, stats.DroppedCapacity, stats.CachedCount, protocol.MaxXRMeshChunksPerRoom))
		}
		if stats.BroadcastFullSnapshot {
			_, rev, epoch, meshes := room.SnapshotXRWorldWithEpoch()
			batches := protocol.BuildXRMeshSyncBatches(room.ID, rev, meshes, protocol.MaxXRWorldSyncBatchBytes)
			targets := room.SubscribedTargets(player.ID)
			for i := range batches {
				batches[i].WorldEpoch = epoch
				if out, err := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, 0, batches[i]); err == nil {
					for _, target := range targets {
						s.sendText(target, out)
					}
				}
			}
			return
		}
		if len(normalized.MeshUpserts) == 0 && len(normalized.MeshRemoved) == 0 && !normalized.Reset {
			return
		}
		out, err := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, 0, normalized)
		if err != nil {
			return
		}
		for _, target := range room.SubscribedTargets(player.ID) {
			s.sendText(target, out)
		}

	case protocol.TypeWorldSubscribe:
		var req protocol.WorldSubscribeRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_WORLD_SUBSCRIBE", "invalid world_subscribe payload")
			return
		}
		if !req.Subscribed || room == nil {
			player.SetWorldSubscribed(req.Subscribed)
			return
		}
		room.worldSyncMu.Lock()
		defer room.worldSyncMu.Unlock()
		player.SetWorldSubscribed(true)
		wt, rev, epoch, meshes := room.SnapshotXRWorldWithEpoch()
		if wt == protocol.WorldTypeXR && len(meshes) > 0 {
			batches := protocol.BuildXRMeshSyncBatches(room.ID, rev, meshes, protocol.MaxXRWorldSyncBatchBytes)
			for i := range batches {
				batches[i].WorldEpoch = epoch
				if out, err := protocol.MarshalEnvelope(protocol.TypeXRWorldSync, 0, batches[i]); err == nil {
					s.sendText(player, out)
				}
			}
		}

	case protocol.TypeBrowserControl:
		if room == nil {
			s.sendErrorSeq(player, env.Seq, "ROOM_NOT_FOUND", "room not found")
			return
		}
		var req protocol.BrowserControlRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendErrorSeq(player, env.Seq, "INVALID_BROWSER_CONTROL", "invalid browser_control payload")
			return
		}
		nextState, broadcast, err := room.ApplyBrowserControl(player, req)
		if err != nil {
			code := "INVALID_BROWSER_CONTROL"
			if errors.Is(err, ErrInvalidBrowserURL) || errors.Is(err, errBrowserSiteDenied) {
				code = "INVALID_BROWSER_URL"
			}
			s.sendErrorSeq(player, env.Seq, code, err.Error())
			return
		}
		if broadcast {
			s.broadcastBrowserState(room, nextState)
		}

	case protocol.TypePlayerRoleUpdate:
		if !player.IsAdmin() {
			s.events.Publish(LevelWarn, "auth", fmt.Sprintf("rejected player_role_update from non-admin player %d (%s)", player.ID, player.Name))
			s.sendError(player, "FORBIDDEN", "仅管理员可修改成员管理员权限")
			return
		}
		var req protocol.PlayerRoleUpdateRequest
		if err := json.Unmarshal(env.Data, &req); err != nil {
			s.sendError(player, "INVALID_ROLE", "invalid player_role_update payload")
			return
		}
		targetUUID := protocol.NormalizeUUID(req.UUID)
		if targetUUID == "" && req.PlayerID != 0 {
			s.mu.RLock()
			if targetPlayer, exists := s.players[req.PlayerID]; exists {
				targetUUID = targetPlayer.UUID
			}
			s.mu.RUnlock()
		}
		if targetUUID == "" {
			s.sendError(player, "PLAYER_NOT_FOUND", "target player uuid not found")
			return
		}
		if targetUUID == player.UUID && !req.IsAdmin {
			s.sendError(player, "FORBIDDEN", "不能取消自己的管理员权限")
			return
		}
		s.SetAdmin(targetUUID, req.IsAdmin)

	default:
		s.events.Publish(LevelWarn, "signal", fmt.Sprintf("unknown message type %q from player %d", env.Type, player.ID))
	}
}

// RecordDroppedFrame includes frames evicted after the transport accepted them.
func (s *Server) RecordDroppedFrame() {
	s.droppedFrames.Add(1)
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
	if ok && player.InRoom() {
		room = s.rooms[player.RoomID()]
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
	s.sendErrorSeq(p, 0, code, msg)
}

func (s *Server) sendErrorSeq(p *Player, seq uint32, code, msg string) {
	if out, err := protocol.MarshalEnvelope(protocol.TypeError, seq, protocol.ErrorData{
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

func (s *Server) currentAnnouncement() *protocol.Announcement {
	s.mu.RLock()
	defer s.mu.RUnlock()
	notice := s.cfg.Announcement
	if !notice.Enabled || strings.TrimSpace(notice.Title) == "" {
		return nil
	}
	return &notice
}

// SetAnnouncement applies this part of the configuration without restarting rooms.
func (s *Server) SetAnnouncement(notice protocol.Announcement) {
	s.mu.Lock()
	if s.cfg.Announcement == notice {
		s.mu.Unlock()
		return
	}
	s.cfg.Announcement = notice
	targets := make([]*Player, 0, len(s.players))
	for _, player := range s.players {
		if player != nil {
			targets = append(targets, player)
		}
	}
	s.mu.Unlock()
	// Never transmit disabled drafts. An empty event clears the previous notice.
	if !notice.Enabled || strings.TrimSpace(notice.Title) == "" {
		notice = protocol.Announcement{}
	}
	data, err := protocol.MarshalEnvelope(protocol.TypeAnnouncement, 0, notice)
	if err == nil {
		for _, player := range targets {
			s.sendText(player, data)
		}
	}
}

func (s *Server) broadcastRoomsUpdated(deletedRoomID uint32) {
	s.mu.RLock()
	targets := make([]*Player, 0, len(s.players))
	for _, p := range s.players {
		if p != nil {
			targets = append(targets, p)
		}
	}
	s.mu.RUnlock()
	for _, p := range targets {
		rooms := s.GetRoomsResponseForPlayer(p).Rooms
		if rooms == nil {
			rooms = []protocol.RoomInfo{}
		}
		out, err := protocol.MarshalEnvelope(protocol.TypeRoomsUpdated, 0, protocol.RoomsUpdatedData{
			Rooms:         rooms,
			DeletedRoomID: deletedRoomID,
		})
		if err != nil {
			continue
		}
		s.sendText(p, out)
	}
}

func (s *Server) broadcastRoomWorldUpdated(room *Room, ev protocol.RoomWorldUpdatedData) {
	if out, err := protocol.MarshalEnvelope(protocol.TypeRoomWorldUpdated, 0, ev); err == nil {
		s.broadcastText(room, out, 0)
	}
}

func (s *Server) broadcastBrowserState(room *Room, st protocol.BrowserStateData) {
	if out, err := protocol.MarshalEnvelope(protocol.TypeBrowserState, 0, st); err == nil {
		for _, target := range room.browserTargets(st.Revision) {
			s.sendText(target, out)
		}
	}
}

func (s *Server) buildUserPresenceLocked(normUUID string) protocol.UserPresence {
	return s.buildUserPresenceForViewerLocked(nil, normUUID)
}

// QueryUsersPresence returns the current online & room status for each requested UUID (unauthenticated HTTP safe).
func (s *Server) QueryUsersPresence(uuids []string) []protocol.UserPresence {
	return s.queryUsersPresenceForViewer(nil, uuids)
}

func (s *Server) queryUsersPresence(uuids []string) []protocol.UserPresence {
	return s.queryUsersPresenceForViewer(nil, uuids)
}

func (s *Server) notifyPresenceChanged(uuid string) {
	norm := protocol.NormalizeUUID(uuid)
	if norm == "" {
		return
	}
	type delivery struct {
		watcher *Player
		up      protocol.UserPresence
	}
	s.mu.RLock()
	deliveries := make([]delivery, 0)
	for _, p := range s.players {
		if p != nil && p.WatchesUUID(norm) {
			deliveries = append(deliveries, delivery{
				watcher: p,
				up:      s.buildUserPresenceForViewerLocked(p, norm),
			})
		}
	}
	s.mu.RUnlock()
	for _, d := range deliveries {
		if payload, err := protocol.MarshalEnvelope(protocol.TypePresenceUpdate, 0, protocol.PresenceUpdateData{
			User: d.up,
		}); err == nil {
			s.sendText(d.watcher, payload)
		}
	}
}

func (s *Server) handleDirectMessageSend(sender *Player, req protocol.DMSendRequest) {
	nowMs := time.Now().UnixMilli()
	targetUUID := protocol.NormalizeUUID(req.TargetUUID)
	if targetUUID == "" {
		if out, err := protocol.MarshalEnvelope(protocol.TypeDMAck, 0, protocol.DMAckData{
			ClientMsgID: req.ClientMsgID,
			TargetUUID:  req.TargetUUID,
			Delivered:   false,
			Reason:      "invalid_target",
			Timestamp:   nowMs,
		}); err == nil {
			s.sendText(sender, out)
		}
		return
	}

	plainText := req.Text
	if req.Encrypted {
		sk := sender.SessionKey()
		if len(sk) != vrmcrypto.KeySize {
			s.sendError(sender, "DM_CRYPTO_ERROR", "session key unavailable for encrypted dm")
			return
		}
		ct, err1 := base64.StdEncoding.DecodeString(req.Text)
		iv, err2 := base64.StdEncoding.DecodeString(req.IV)
		if err1 != nil || err2 != nil {
			s.sendError(sender, "INVALID_DM", "invalid encrypted dm encoding")
			return
		}
		pt, err := vrmcrypto.DecryptWithNonce(sk, iv, ct)
		if err != nil {
			s.sendError(sender, "DM_CRYPTO_ERROR", "failed to decrypt dm payload")
			return
		}
		plainText = string(pt)
	}

	plainText = strings.TrimSpace(plainText)
	if plainText == "" {
		return
	}
	if runes := []rune(plainText); len(runes) > protocol.MaxDirectMessageRunes {
		plainText = string(runes[:protocol.MaxDirectMessageRunes])
	}

	s.mu.RLock()
	target := s.playersByUUID[targetUUID]
	s.mu.RUnlock()

	if target == nil {
		if out, err := protocol.MarshalEnvelope(protocol.TypeDMAck, 0, protocol.DMAckData{
			ClientMsgID: req.ClientMsgID,
			TargetUUID:  targetUUID,
			Delivered:   false,
			Reason:      "offline",
			Timestamp:   nowMs,
		}); err == nil {
			s.sendText(sender, out)
		}
		return
	}

	msgID := fmt.Sprintf("dm-%d-%d", nowMs, s.nextDMSeq.Add(1))
	dmMsg := protocol.DMMessageData{
		MessageID:   msgID,
		ClientMsgID: req.ClientMsgID,
		FromUUID:    sender.UUID,
		FromName:    sender.Name,
		TargetUUID:  targetUUID,
		Text:        plainText,
		Timestamp:   nowMs,
	}

	if targetKey := target.SessionKey(); len(targetKey) == vrmcrypto.KeySize {
		if nonce, err := vrmcrypto.GenerateNonce(); err == nil {
			if ct, err := vrmcrypto.EncryptWithNonce(targetKey, nonce, []byte(plainText)); err == nil {
				dmMsg.Text = base64.StdEncoding.EncodeToString(ct)
				dmMsg.Encrypted = true
				dmMsg.IV = base64.StdEncoding.EncodeToString(nonce)
			}
		}
	}

	if out, err := protocol.MarshalEnvelope(protocol.TypeDMMessage, 0, dmMsg); err == nil {
		s.sendText(target, out)
	}

	if ackOut, err := protocol.MarshalEnvelope(protocol.TypeDMAck, 0, protocol.DMAckData{
		MessageID:   msgID,
		ClientMsgID: req.ClientMsgID,
		TargetUUID:  targetUUID,
		Delivered:   true,
		Timestamp:   nowMs,
	}); err == nil {
		s.sendText(sender, ackOut)
	}
}

func (s *Server) heartbeatLoop(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	pruneTicker := time.NewTicker(10 * time.Minute)
	defer pruneTicker.Stop()
	timeout := time.Duration(s.cfg.HeartbeatTimeoutSec) * time.Second

	for {
		select {
		case <-ctx.Done():
			return
		case <-pruneTicker.C:
			if s.avatarStore != nil {
				s.avatarStore.PruneExpired()
			}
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

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func shortUUID(u string) string {
	if len(u) > 8 {
		return u[:8]
	}
	return u
}
