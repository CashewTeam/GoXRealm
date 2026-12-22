package core

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	vrmcrypto "vrmlanserver/src/shared/crypto"
	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/protocol"
)

func (s *Server) loadWorldsAndRoomsOnInit() {
	worldsPath := strings.TrimSpace(s.cfg.WorldsConfigPath)
	roomsPath := strings.TrimSpace(s.cfg.RoomsConfigPath)

	var worldCfgs []WorldConfig
	var worldsFileExisted bool
	if worldsPath != "" {
		loaded, existed, err := LoadWorldsConfig(worldsPath)
		if err != nil {
			s.events.Publish(LevelError, "world", fmt.Sprintf("load worlds config failed: %v", err))
		} else {
			worldCfgs = loaded
			worldsFileExisted = existed
		}
	}

	var roomCfgs []PersistentRoomConfig
	if roomsPath != "" {
		loaded, err := LoadPersistentRooms(roomsPath)
		if err != nil {
			s.events.Publish(LevelError, "room", fmt.Sprintf("load persistent rooms failed: %v", err))
		} else {
			roomCfgs = loaded
		}
	}

	migrated := false
	if !worldsFileExisted && len(roomCfgs) > 0 {
		seenIDs := map[string]*WorldEntry{
			protocol.BuiltInXRWorldID: s.worlds[protocol.BuiltInXRWorldID],
		}
		order := 1
		for i := range roomCfgs {
			rc := &roomCfgs[i]
			if protocol.NormalizeRoomWorldType(rc.WorldType) != protocol.WorldTypeUSD {
				if strings.TrimSpace(rc.WorldID) == "" {
					rc.WorldID = protocol.BuiltInXRWorldID
				}
				continue
			}
			pref := strings.TrimSpace(rc.WorldID)
			if pref == "" {
				if rc.IsBuiltInDemo {
					pref = protocol.BuiltInDemoWorldID
				} else {
					pref = fmt.Sprintf("world_%d", rc.RoomID)
				}
			}
			wid := generateUniqueWorldID(pref, rc.Name, seenIDs)
			seenIDs[wid] = &WorldEntry{WorldID: wid}
			rc.WorldID = wid
			worldCfgs = append(worldCfgs, WorldConfig{
				WorldID:                  wid,
				Name:                     strings.TrimSpace(rc.Name),
				WorldType:                protocol.WorldTypeUSD,
				IsBuiltInDemo:            rc.IsBuiltInDemo,
				AutoCreatePersistentRoom: true,
				DefaultMaxPlayers:        rc.MaxPlayers,
				DefaultLayoutType:        rc.LayoutType,
				DefaultRoundRadius:       rc.RoundRadius,
				USDZPath:                 rc.USDZPath,
				GLBPath:                  rc.GLBPath,
				CoverPath:                rc.CoverPath,
				CoverHash:                rc.CoverHash,
				WorldAssetHash:           rc.WorldAssetHash,
				WorldGlbHash:             rc.WorldGlbHash,
				WorldRotationDeg:         rc.WorldRotationDeg,
				Order:                    order,
			})
			order++
			migrated = true
		}
	}

	for _, wc := range worldCfgs {
		if err := s.applyWorldConfigOnInit(wc); err != nil {
			s.events.Publish(LevelWarn, "world", fmt.Sprintf("restore world %q (%q) warning: %v", wc.WorldID, wc.Name, err))
		}
	}

	var maxID uint32
	for _, rc := range roomCfgs {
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

	// Ensure every custom world with AutoCreatePersistentRoom=true has at least 1 persistent public room.
	autoCreated := false
	s.mu.RLock()
	orderedWorlds := s.sortedWorldEntriesLocked()
	s.mu.RUnlock()
	for _, w := range orderedWorlds {
		if w == nil || w.BuiltIn || !w.AutoCreatePersistentRoom {
			continue
		}
		if !s.hasPersistentPublicRoomForWorld(w.WorldID) {
			if _, err := s.createAutoPersistentRoomForWorld(w); err != nil {
				s.events.Publish(LevelWarn, "world", fmt.Sprintf("auto-create persistent room for world %q failed: %v", w.WorldID, err))
			} else {
				autoCreated = true
			}
		}
	}

	if migrated {
		if worldsPath != "" {
			if err := s.persistWorldsToDisk(); err != nil {
				s.events.Publish(LevelWarn, "world", fmt.Sprintf("save migrated worlds.json failed: %v", err))
			}
		}
		if roomsPath != "" {
			if err := s.persistRoomsToDisk(); err != nil {
				s.events.Publish(LevelWarn, "room", fmt.Sprintf("save migrated rooms.json failed: %v", err))
			}
		}
		s.events.Publish(LevelInfo, "world", fmt.Sprintf("migrated %d legacy USD room(s) into worlds.json", len(worldCfgs)))
	} else if autoCreated && roomsPath != "" {
		if err := s.persistRoomsToDisk(); err != nil {
			s.events.Publish(LevelWarn, "room", fmt.Sprintf("save auto-created persistent rooms failed: %v", err))
		}
	}

	s.pruneUnreferencedAssets()
	for _, rc := range roomCfgs {
		if rc.RoomID != protocol.LobbyRoomID {
			s.armEmptyRoomTimerIfEmpty(rc.RoomID, true)
		}
	}
}

func (s *Server) applyWorldConfigOnInit(wc WorldConfig) error {
	wid := NormalizeWorldID(wc.WorldID)
	if wid == "" || wid == protocol.BuiltInXRWorldID {
		return nil
	}
	wt := protocol.NormalizeRoomWorldType(wc.WorldType)
	if wt != protocol.WorldTypeUSD {
		// Custom worlds in worlds.json are USD/GLB 3D worlds; xr_default handles 0/1.
		wt = protocol.WorldTypeUSD
	}
	if !s.cfg.EnableUSDWorlds || s.worldStore == nil {
		return ErrUSDWorldDisabled
	}

	worldMeta, resolvedUSDZPath, glbMeta, resolvedGLBPath, err := s.resolveUSDWorldAssetsForRoomOpts(
		wc.USDZPath,
		wc.WorldAssetHash,
		wc.GLBPath,
		wc.WorldGlbHash,
		wc.DisableCompanionAutoGLB,
	)
	if err != nil {
		return err
	}
	coverHash, _ := s.resolveCoverForRoom(wc.CoverPath, wc.CoverHash)

	name := strings.TrimSpace(wc.Name)
	if name == "" {
		name = wid
	}
	if s.checkName(moderation.World, name) != nil {
		name = "Custom World"
	}
	maxPlayers := wc.DefaultMaxPlayers
	if maxPlayers <= 0 || maxPlayers > s.cfg.MaxPlayers {
		maxPlayers = s.cfg.MaxPlayers
	}
	layout := protocol.NormalizeRoomLayout(wc.DefaultLayoutType)
	radius := wc.DefaultRoundRadius
	if radius <= 0 {
		radius = s.cfg.DefaultRoundRadius
	}
	radius = protocol.NormalizeRoundRadius(radius)

	s.mu.Lock()
	order := wc.Order
	if order <= 0 {
		s.nextWorldOrder++
		order = s.nextWorldOrder
	} else if order > s.nextWorldOrder {
		s.nextWorldOrder = order
	}
	s.worlds[wid] = &WorldEntry{
		WorldID:                  wid,
		Name:                     name,
		Description:              strings.TrimSpace(wc.Description),
		WorldType:                protocol.WorldTypeUSD,
		BuiltIn:                  false,
		IsBuiltInDemo:            wc.IsBuiltInDemo,
		AutoCreatePersistentRoom: wc.AutoCreatePersistentRoom,
		DefaultMaxPlayers:        maxPlayers,
		DefaultLayoutType:        layout,
		DefaultRoundRadius:       radius,
		USDZPath:                 resolvedUSDZPath,
		GLBPath:                  resolvedGLBPath,
		CoverPath:                strings.TrimSpace(wc.CoverPath),
		CoverHash:                coverHash,
		WorldRotationDeg:         NormalizeWorldRotationDeg(wc.WorldRotationDeg),
		WorldMeta:                worldMeta,
		GlbMeta:                  glbMeta,
		Order:                    order,
	}
	s.mu.Unlock()
	return nil
}

func (s *Server) hasPersistentPublicRoomForWorld(worldID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.rooms {
		if r == nil {
			continue
		}
		if r.WorldID() == worldID && r.IsPersistent() && !r.IsPrivate() {
			return true
		}
	}
	return false
}

func (s *Server) createAutoPersistentRoomForWorld(w *WorldEntry) (*Room, error) {
	if w == nil {
		return nil, ErrWorldNotFound
	}
	id := s.nextRoomID.Add(1)
	name := strings.TrimSpace(w.Name)
	if name == "" {
		name = fmt.Sprintf("Room #%d", id)
	}
	if err := s.checkName(moderation.Room, name); err != nil {
		return nil, err
	}
	maxPlayers := w.DefaultMaxPlayers
	if maxPlayers <= 0 || maxPlayers > s.cfg.MaxPlayers {
		maxPlayers = s.cfg.MaxPlayers
	}
	layout := protocol.NormalizeRoomLayout(w.DefaultLayoutType)
	radius := w.DefaultRoundRadius
	if radius <= 0 {
		radius = s.cfg.DefaultRoundRadius
	}
	radius = protocol.NormalizeRoundRadius(radius)

	room := newRoomWithRadius(id, name, maxPlayers, layout, w.WorldType, radius, s.browserPolicy)
	room.SetWorldRef(w.WorldID, w.Name)
	room.SetPersistent(true)
	room.SetVisibility(protocol.RoomVisibilityPublic, "")
	if w.IsBuiltInDemo {
		room.SetBuiltInDemo(true)
	}
	if w.CoverHash != "" {
		room.SetCover(w.CoverHash, w.CoverPath)
	}
	if w.WorldType == protocol.WorldTypeUSD && w.WorldMeta != nil {
		room.SetWorldRotationDeg(w.WorldRotationDeg)
		if _, err := room.SetUSDWorldAsset(*w.WorldMeta, w.USDZPath, s.cfg.RoomPassword); err != nil {
			return nil, err
		}
		if w.GlbMeta != nil {
			if _, err := room.SetUSDWorldGLB(*w.GlbMeta, w.GLBPath, s.cfg.RoomPassword); err != nil {
				return nil, err
			}
		}
	}

	s.mu.Lock()
	s.rooms[id] = room
	s.mu.Unlock()
	s.events.Publish(LevelInfo, "world", fmt.Sprintf("auto-created persistent public room #%d %q for world %q", id, name, w.WorldID))
	return room, nil
}

func (s *Server) persistWorldsToDisk() error {
	s.mu.RLock()
	path := strings.TrimSpace(s.cfg.WorldsConfigPath)
	if path == "" {
		s.mu.RUnlock()
		return nil
	}
	list := make([]WorldConfig, 0, len(s.worlds))
	for _, w := range s.worlds {
		if w == nil || w.WorldID == protocol.BuiltInXRWorldID {
			continue
		}
		list = append(list, w.Config())
	}
	s.mu.RUnlock()
	return SaveWorldsConfig(path, list)
}

func (s *Server) sortedWorldEntriesLocked() []*WorldEntry {
	entries := make([]*WorldEntry, 0, len(s.worlds))
	for _, w := range s.worlds {
		if w != nil {
			entries = append(entries, w)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].WorldID == protocol.BuiltInXRWorldID {
			return true
		}
		if entries[j].WorldID == protocol.BuiltInXRWorldID {
			return false
		}
		if entries[i].IsBuiltInDemo != entries[j].IsBuiltInDemo {
			return entries[i].IsBuiltInDemo
		}
		if entries[i].Order != entries[j].Order {
			return entries[i].Order < entries[j].Order
		}
		return entries[i].WorldID < entries[j].WorldID
	})
	return entries
}

// ListWorlds returns full world snapshots (including private room counts) for standalone server UI / local embedded server.
func (s *Server) ListWorlds() []WorldSnapshot {
	s.mu.RLock()
	entries := s.sortedWorldEntriesLocked()
	type counts struct {
		total, pub, priv, players int
	}
	byWorld := make(map[string]*counts, len(entries))
	for _, r := range s.rooms {
		if r == nil {
			continue
		}
		wid := r.WorldID()
		c := byWorld[wid]
		if c == nil {
			c = &counts{}
			byWorld[wid] = c
		}
		c.total++
		if r.IsPrivate() {
			c.priv++
		} else {
			c.pub++
		}
		c.players += r.Count()
	}
	out := make([]WorldSnapshot, 0, len(entries))
	for _, w := range entries {
		c := byWorld[w.WorldID]
		if c == nil {
			out = append(out, w.Snapshot(0, 0, 0, 0))
		} else {
			out = append(out, w.Snapshot(c.total, c.pub, c.priv, c.players))
		}
	}
	s.mu.RUnlock()
	return out
}

func (s *Server) GetWorldSnapshot(worldID string) (WorldSnapshot, bool) {
	wid := strings.TrimSpace(worldID)
	if wid == "" {
		return WorldSnapshot{}, false
	}
	for _, ws := range s.ListWorlds() {
		if ws.WorldID == wid {
			return ws, true
		}
	}
	return WorldSnapshot{}, false
}

// GetWorldsResponse returns public world summaries (unauthenticated HTTP view — hides private rooms).
func (s *Server) GetWorldsResponse() protocol.WorldsResponse {
	return s.GetWorldsResponseForPlayer(nil)
}

// GetWorldsResponseForPlayer returns world summaries with room/player counts filtered for viewer.
func (s *Server) GetWorldsResponseForPlayer(viewer *Player) protocol.WorldsResponse {
	s.mu.RLock()
	entries := s.sortedWorldEntriesLocked()
	type counts struct {
		visible, pub, friendPriv, players int
	}
	byWorld := make(map[string]*counts, len(entries))
	knownWorlds := make(map[string]bool, len(entries))
	for _, w := range entries {
		knownWorlds[w.WorldID] = true
	}

	var legacyRooms []*Room
	for _, r := range s.rooms {
		if r == nil {
			continue
		}
		vis, _, _ := s.roomVisibilityForViewerLocked(viewer, r)
		if !vis {
			continue
		}
		wid := r.WorldID()
		if !knownWorlds[wid] {
			legacyRooms = append(legacyRooms, r)
			continue
		}
		c := byWorld[wid]
		if c == nil {
			c = &counts{}
			byWorld[wid] = c
		}
		c.visible++
		if r.IsPrivate() {
			c.friendPriv++
		} else {
			c.pub++
		}
		c.players += r.Count()
	}

	out := make([]protocol.WorldInfo, 0, len(entries)+len(legacyRooms))
	for _, w := range entries {
		c := byWorld[w.WorldID]
		if c == nil {
			out = append(out, w.Info(0, 0, 0, 0))
		} else {
			out = append(out, w.Info(c.visible, c.pub, c.friendPriv, c.players))
		}
	}
	// Expose any standalone legacy in-memory USD rooms that weren't registered in s.worlds yet.
	sort.Slice(legacyRooms, func(i, j int) bool { return legacyRooms[i].ID < legacyRooms[j].ID })
	for _, r := range legacyRooms {
		ri := r.Info()
		wi := protocol.WorldInfo{
			WorldID:             ri.WorldID,
			Name:                ri.Name,
			WorldType:           ri.WorldType,
			IsBuiltInDemo:       ri.IsBuiltInDemo,
			DefaultMaxPlayers:   ri.MaxPlayers,
			DefaultLayoutType:   ri.LayoutType,
			DefaultRoundRadius:  ri.RoundRadius,
			WorldAssetHash:      ri.WorldAssetHash,
			WorldAssetSize:      ri.WorldAssetSize,
			WorldAssetPlainSize: ri.WorldAssetPlainSize,
			WorldAssetName:      ri.WorldAssetName,
			WorldAssetKind:      ri.WorldAssetKind,
			WorldAssetScene:     ri.WorldAssetScene,
			WorldAssetURL:       ri.WorldAssetURL,
			WorldGlbHash:        ri.WorldGlbHash,
			WorldGlbSize:        ri.WorldGlbSize,
			WorldRotationDeg:    ri.WorldRotationDeg,
			CoverHash:           ri.CoverHash,
			CoverURL:            ri.CoverURL,
			VisibleRoomCount:    1,
			OnlinePlayerCount:   ri.PlayerCount,
		}
		if r.IsPrivate() {
			wi.FriendPrivateRoomCount = 1
		} else {
			wi.PublicRoomCount = 1
		}
		out = append(out, wi)
	}
	s.mu.RUnlock()
	return protocol.WorldsResponse{Worlds: out}
}

// BuiltInDemoWorldSpec describes a bundled built-in 3D world registered idempotently on a server.
type BuiltInDemoWorldSpec struct {
	WorldID           string
	Name              string
	Description       string
	USDZPath          string
	GLBPath           string
	CoverPath         string
	DefaultMaxPlayers int
	DefaultLayoutType protocol.RoomLayoutType
}

// EnsureBuiltInDemoWorld idempotently ensures a bundled built-in 3D world and its persistent public room exist.
// Existing matching rooms or worlds are upgraded in-place to IsBuiltInDemo=true without duplicating rooms.
func (s *Server) EnsureBuiltInDemoWorld(spec BuiltInDemoWorldSpec) error {
	roomName := strings.TrimSpace(spec.Name)
	if roomName == "" {
		roomName = "春季教室 (演示)"
	}
	explicitWID := NormalizeWorldID(spec.WorldID)

	ensureExistingWorld := func(wid string) (bool, error) {
		if wid == "" {
			return false, nil
		}
		s.mu.Lock()
		existingWorld := s.worlds[wid]
		if existingWorld != nil {
			existingWorld.IsBuiltInDemo = true
			existingWorld.AutoCreatePersistentRoom = true
			for _, r := range s.rooms {
				if r != nil && r.WorldID() == wid && r.IsPersistent() && !r.IsPrivate() && !r.IsBuiltInDemo() {
					r.SetBuiltInDemo(true)
				}
			}
		}
		s.mu.Unlock()
		if existingWorld == nil {
			return false, nil
		}
		if !s.hasPersistentPublicRoomForWorld(wid) {
			if _, err := s.createAutoPersistentRoomForWorld(existingWorld); err != nil {
				return true, err
			}
			_ = s.persistRoomsToDisk()
		}
		_ = s.persistWorldsToDisk()
		s.broadcastWorldsUpdated("")
		s.broadcastRoomsUpdated(0)
		return true, nil
	}

	// 1. If an explicit canonical worldID is specified and already registered, ensure it stays protected + persistent.
	if explicitWID != "" {
		if found, err := ensureExistingWorld(explicitWID); found {
			return err
		}
	}

	// 2. Legacy compatibility: upgrade an already-existing USD room with the exact same name.
	for _, r := range s.ListRooms() {
		if r.WorldType == protocol.WorldTypeUSD && strings.EqualFold(strings.TrimSpace(r.Name), roomName) {
			if !r.IsBuiltInDemo {
				s.MarkRoomBuiltInDemo(r.RoomID, true)
			}
			if r.WorldID != "" {
				s.mu.Lock()
				if w := s.worlds[r.WorldID]; w != nil && !w.IsBuiltInDemo {
					w.IsBuiltInDemo = true
				}
				s.mu.Unlock()
				_ = s.persistWorldsToDisk()
			}
			return nil
		}
	}

	// 3. Resolve canonical worldID when not explicitly provided.
	preferredWID := explicitWID
	if preferredWID == "" {
		if strings.EqualFold(roomName, "私人影院") {
			preferredWID = protocol.BuiltInCinemaWorldID
		} else {
			preferredWID = protocol.BuiltInDemoWorldID
		}
		if existing, exists := s.GetWorldSnapshot(preferredWID); exists {
			if strings.EqualFold(strings.TrimSpace(existing.Name), roomName) {
				_, err := ensureExistingWorld(preferredWID)
				return err
			}
			preferredWID = ""
		}
	}

	desc := strings.TrimSpace(spec.Description)
	if desc == "" {
		desc = "内置世界（支持 PICO 与 Godot 端体验）"
	}
	_, err := s.CreateWorld(WorldConfig{
		WorldID:                  preferredWID,
		Name:                     roomName,
		Description:              desc,
		WorldType:                protocol.WorldTypeUSD,
		IsBuiltInDemo:            true,
		AutoCreatePersistentRoom: true,
		DefaultMaxPlayers:        spec.DefaultMaxPlayers,
		DefaultLayoutType:        protocol.NormalizeRoomLayout(spec.DefaultLayoutType),
		USDZPath:                 strings.TrimSpace(spec.USDZPath),
		GLBPath:                  strings.TrimSpace(spec.GLBPath),
		CoverPath:                strings.TrimSpace(spec.CoverPath),
	})
	return err
}

// CreateWorld registers a new custom 3D world template, persists worlds.json,
// optionally creates 1 persistent public room if AutoCreatePersistentRoom is true, and broadcasts updates.
func (s *Server) CreateWorld(wc WorldConfig) (WorldSnapshot, error) {
	if NormalizeWorldID(wc.WorldID) == protocol.BuiltInXRWorldID {
		return WorldSnapshot{}, ErrWorldProtected
	}
	if !s.USDWorldsEnabled() {
		return WorldSnapshot{}, ErrUSDWorldDisabled
	}

	worldMeta, resolvedUSDZPath, glbMeta, resolvedGLBPath, err := s.resolveUSDWorldAssetsForRoomOpts(
		wc.USDZPath,
		wc.WorldAssetHash,
		wc.GLBPath,
		wc.WorldGlbHash,
		wc.DisableCompanionAutoGLB,
	)
	if err != nil {
		return WorldSnapshot{}, err
	}
	coverHash, err := s.resolveCoverForRoom(wc.CoverPath, wc.CoverHash)
	if err != nil {
		return WorldSnapshot{}, err
	}

	name := strings.TrimSpace(wc.Name)
	if name == "" && worldMeta != nil {
		name = strings.TrimSuffix(worldMeta.FileName, "."+strings.TrimPrefix(strings.ToLower(worldMeta.AssetKind), "."))
		if name == "" {
			name = worldMeta.FileName
		}
	}
	if name == "" {
		name = "Custom World"
	}

	if err := s.checkName(moderation.World, name); err != nil {
		return WorldSnapshot{}, err
	}
	s.mu.Lock()
	wid := generateUniqueWorldID(wc.WorldID, name, s.worlds)
	maxPlayers := wc.DefaultMaxPlayers
	if maxPlayers <= 0 || maxPlayers > s.cfg.MaxPlayers {
		maxPlayers = s.cfg.MaxPlayers
	}
	layout := s.cfg.DefaultRoomLayout
	if wc.DefaultLayoutType != 0 {
		layout = protocol.NormalizeRoomLayout(wc.DefaultLayoutType)
	}
	radius := wc.DefaultRoundRadius
	if radius <= 0 {
		radius = s.cfg.DefaultRoundRadius
	}
	radius = protocol.NormalizeRoundRadius(radius)

	s.nextWorldOrder++
	entry := &WorldEntry{
		WorldID:                  wid,
		Name:                     name,
		Description:              strings.TrimSpace(wc.Description),
		WorldType:                protocol.WorldTypeUSD,
		BuiltIn:                  false,
		IsBuiltInDemo:            wc.IsBuiltInDemo,
		AutoCreatePersistentRoom: wc.AutoCreatePersistentRoom,
		DefaultMaxPlayers:        maxPlayers,
		DefaultLayoutType:        layout,
		DefaultRoundRadius:       radius,
		USDZPath:                 resolvedUSDZPath,
		GLBPath:                  resolvedGLBPath,
		CoverPath:                strings.TrimSpace(wc.CoverPath),
		CoverHash:                coverHash,
		WorldRotationDeg:         NormalizeWorldRotationDeg(wc.WorldRotationDeg),
		WorldMeta:                worldMeta,
		GlbMeta:                  glbMeta,
		Order:                    s.nextWorldOrder,
	}
	s.worlds[wid] = entry
	s.mu.Unlock()

	if err := s.persistWorldsToDisk(); err != nil {
		s.events.Publish(LevelWarn, "world", fmt.Sprintf("save worlds.json failed: %v", err))
	}

	if entry.AutoCreatePersistentRoom {
		if _, err := s.createAutoPersistentRoomForWorld(entry); err != nil {
			s.events.Publish(LevelWarn, "world", fmt.Sprintf("auto-create persistent room for %q failed: %v", wid, err))
		} else if err := s.persistRoomsToDisk(); err != nil {
			s.events.Publish(LevelWarn, "room", fmt.Sprintf("save persistent rooms failed: %v", err))
		}
	}

	s.events.Publish(LevelInfo, "world", fmt.Sprintf("created world %q (%s, autoRoom=%v)", wid, name, entry.AutoCreatePersistentRoom))
	s.broadcastWorldsUpdated("")
	s.broadcastRoomsUpdated(0)
	snap, _ := s.GetWorldSnapshot(wid)
	return snap, nil
}

// UpdateWorld modifies a registered custom world, live-propagates asset/cover/rotation updates
// to all active rooms belonging to that world, persists worlds.json/rooms.json, and prunes stale cache files.
func (s *Server) UpdateWorld(wc WorldConfig) (WorldSnapshot, error) {
	wid := strings.TrimSpace(wc.WorldID)
	if wid == "" {
		return WorldSnapshot{}, ErrWorldNotFound
	}
	if wid == protocol.BuiltInXRWorldID {
		return WorldSnapshot{}, ErrWorldProtected
	}
	if !s.USDWorldsEnabled() {
		return WorldSnapshot{}, ErrUSDWorldDisabled
	}

	s.mu.RLock()
	existing, ok := s.worlds[wid]
	pwd := s.cfg.RoomPassword
	maxCap := s.cfg.MaxPlayers
	defRadius := s.cfg.DefaultRoundRadius
	s.mu.RUnlock()
	if !ok || existing == nil {
		return WorldSnapshot{}, ErrWorldNotFound
	}

	existingAssetHash := ""
	if existing.WorldMeta != nil {
		existingAssetHash = existing.WorldMeta.BlobHash
	}
	existingGlbHash := ""
	if existing.GlbMeta != nil {
		existingGlbHash = existing.GlbMeta.BlobHash
	}

	assetHashArg := strings.TrimSpace(wc.WorldAssetHash)
	usdzPathArg := strings.TrimSpace(wc.USDZPath)
	if usdzPathArg == "" && assetHashArg == "" {
		assetHashArg = existingAssetHash
		usdzPathArg = existing.USDZPath
	}

	glbHashArg := strings.TrimSpace(wc.WorldGlbHash)
	glbPathArg := strings.TrimSpace(wc.GLBPath)
	disableAutoGLB := wc.DisableCompanionAutoGLB
	if wc.ClearWorldGlb {
		glbHashArg = ""
		glbPathArg = ""
		disableAutoGLB = true
	} else if glbPathArg == "" && glbHashArg == "" && !disableAutoGLB {
		glbHashArg = existingGlbHash
		glbPathArg = existing.GLBPath
	}

	worldMeta, resolvedUSDZPath, glbMeta, resolvedGLBPath, err := s.resolveUSDWorldAssetsForRoomOpts(
		usdzPathArg,
		assetHashArg,
		glbPathArg,
		glbHashArg,
		disableAutoGLB,
	)
	if err != nil {
		return WorldSnapshot{}, err
	}

	var coverHash string
	coverPath := strings.TrimSpace(wc.CoverPath)
	if wc.ClearCover {
		coverHash = ""
		coverPath = ""
	} else if coverPath != "" || strings.TrimSpace(wc.CoverHash) != "" {
		coverHash, err = s.resolveCoverForRoom(coverPath, wc.CoverHash)
		if err != nil {
			return WorldSnapshot{}, err
		}
	} else {
		coverHash = existing.CoverHash
		coverPath = existing.CoverPath
	}

	name := strings.TrimSpace(wc.Name)
	if name == "" {
		name = existing.Name
	}
	if err := s.checkName(moderation.World, name); err != nil {
		return WorldSnapshot{}, err
	}
	maxPlayers := wc.DefaultMaxPlayers
	if maxPlayers <= 0 {
		maxPlayers = existing.DefaultMaxPlayers
	}
	if maxPlayers <= 0 || maxPlayers > maxCap {
		maxPlayers = maxCap
	}
	layout := protocol.NormalizeRoomLayout(wc.DefaultLayoutType)
	radius := wc.DefaultRoundRadius
	if radius <= 0 {
		radius = existing.DefaultRoundRadius
	}
	if radius <= 0 {
		radius = defRadius
	}
	radius = protocol.NormalizeRoundRadius(radius)
	rot := NormalizeWorldRotationDeg(wc.WorldRotationDeg)

	var roomsOfWorld []*Room
	s.mu.Lock()
	existing.Name = name
	existing.Description = strings.TrimSpace(wc.Description)
	existing.AutoCreatePersistentRoom = wc.AutoCreatePersistentRoom
	existing.DefaultMaxPlayers = maxPlayers
	existing.DefaultLayoutType = layout
	existing.DefaultRoundRadius = radius
	existing.USDZPath = resolvedUSDZPath
	existing.GLBPath = resolvedGLBPath
	existing.CoverPath = coverPath
	existing.CoverHash = coverHash
	existing.WorldRotationDeg = rot
	existing.WorldMeta = worldMeta
	existing.GlbMeta = glbMeta
	if wc.IsBuiltInDemo {
		existing.IsBuiltInDemo = true
	}
	for _, r := range s.rooms {
		if r != nil && r.WorldID() == wid {
			roomsOfWorld = append(roomsOfWorld, r)
		}
	}
	s.mu.Unlock()

	// Propagate world metadata/asset changes to all live rooms instantiated from this world.
	for _, r := range roomsOfWorld {
		r.SetWorldRef(wid, name)
		r.SetCover(coverHash, coverPath)
		r.SetWorldRotationDeg(rot)
		var worldEv protocol.RoomWorldUpdatedData
		if worldMeta != nil {
			ev, err := r.SetUSDWorldAsset(*worldMeta, resolvedUSDZPath, pwd)
			if err != nil {
				s.events.Publish(LevelWarn, "world", fmt.Sprintf("propagate world %q asset to room #%d failed: %v", wid, r.ID, err))
				continue
			}
			worldEv = ev
			if glbMeta != nil {
				if ev2, err := r.SetUSDWorldGLB(*glbMeta, resolvedGLBPath, pwd); err == nil {
					worldEv = ev2
				}
			} else {
				worldEv = r.ClearUSDWorldGLB()
			}
			if r.Count() > 0 {
				s.broadcastRoomWorldUpdated(r, worldEv)
			}
		}
	}

	if existing.AutoCreatePersistentRoom && !s.hasPersistentPublicRoomForWorld(wid) {
		_, _ = s.createAutoPersistentRoomForWorld(existing)
	}

	if err := s.persistWorldsToDisk(); err != nil {
		s.events.Publish(LevelWarn, "world", fmt.Sprintf("save worlds.json failed: %v", err))
	}
	if err := s.persistRoomsToDisk(); err != nil {
		s.events.Publish(LevelWarn, "room", fmt.Sprintf("save rooms.json failed: %v", err))
	}
	s.pruneUnreferencedAssets()
	s.events.Publish(LevelInfo, "world", fmt.Sprintf("updated world %q (%s, rooms=%d)", wid, name, len(roomsOfWorld)))
	s.broadcastWorldsUpdated("")
	s.broadcastRoomsUpdated(0)
	snap, _ := s.GetWorldSnapshot(wid)
	return snap, nil
}

// DeleteWorld removes a custom world template, closes all rooms belonging to it (evicting players to social mode),
// updates worlds.json/rooms.json, prunes unreferenced cached blobs, and broadcasts updates.
func (s *Server) DeleteWorld(worldID string) error {
	wid := strings.TrimSpace(worldID)
	if wid == "" {
		return ErrWorldNotFound
	}
	if wid == protocol.BuiltInXRWorldID {
		return ErrWorldProtected
	}

	s.mu.RLock()
	w, ok := s.worlds[wid]
	if !ok || w == nil {
		s.mu.RUnlock()
		return ErrWorldNotFound
	}
	if w.BuiltIn || w.IsBuiltInDemo {
		s.mu.RUnlock()
		return ErrWorldProtected
	}
	var toClose []*Room
	for _, r := range s.rooms {
		if r != nil && r.ID != protocol.LobbyRoomID && r.WorldID() == wid {
			toClose = append(toClose, r)
		}
	}
	worldName := w.Name
	s.mu.RUnlock()

	for _, r := range toClose {
		s.disarmEmptyRoomTimer(r.ID)
		for _, p := range r.Targets(0) {
			if left, err := s.leaveRoomInternal(p.ID, "world_deleted", false); err == nil {
				if out, mErr := protocol.MarshalEnvelope(protocol.TypeRoomLeft, 0, left); mErr == nil {
					s.sendText(p, out)
				}
			}
		}
	}

	s.mu.Lock()
	for _, r := range toClose {
		delete(s.rooms, r.ID)
	}
	delete(s.worlds, wid)
	s.mu.Unlock()

	if err := s.persistWorldsToDisk(); err != nil {
		s.events.Publish(LevelWarn, "world", fmt.Sprintf("save worlds.json failed: %v", err))
	}
	if err := s.persistRoomsToDisk(); err != nil {
		s.events.Publish(LevelWarn, "room", fmt.Sprintf("save rooms.json failed: %v", err))
	}
	s.pruneUnreferencedAssets()
	s.events.Publish(LevelInfo, "world", fmt.Sprintf("deleted world %q (%s, closedRooms=%d)", wid, worldName, len(toClose)))
	s.broadcastWorldsUpdated(wid)
	s.broadcastRoomsUpdated(0)
	return nil
}

// ValidateSessionToken returns the live online player matching token, if any.
func (s *Server) ValidateSessionToken(token string) (*Player, bool) {
	tok := strings.TrimSpace(token)
	if tok == "" {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.players {
		if p != nil && p.SessionToken() == tok {
			return p, true
		}
	}
	return nil, false
}

// AdminPassword returns the configured world management admin password (empty if disabled).
func (s *Server) AdminPassword() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.AdminPassword
}

// AdminPasswordEnabled reports whether the server requires an admin password for remote world management.
func (s *Server) AdminPasswordEnabled() bool {
	return s.AdminPassword() != ""
}

// SetAdminPassword updates the admin password at runtime and resets existing remote world-admin unlocks
// if the password changed.
func (s *Server) SetAdminPassword(password string) {
	s.mu.Lock()
	changed := s.cfg.AdminPassword != password
	s.cfg.AdminPassword = password
	if changed {
		for _, p := range s.players {
			if p != nil {
				p.SetWorldAdmin(false)
			}
		}
	}
	s.mu.Unlock()
}

// CanManageWorlds reports whether player is authorized to create/update/delete remote worlds and upload world assets.
// When an admin password is configured on the server, the player must have verified that password on this connection;
// otherwise it falls back to UUID-based admin privileges.
func (s *Server) CanManageWorlds(player *Player) bool {
	if player == nil {
		return false
	}
	if s.AdminPasswordEnabled() {
		return player.IsWorldAdmin()
	}
	return player.IsAdmin()
}

// ValidateAdminSessionToken returns the live online admin player matching token, if any.
func (s *Server) ValidateAdminSessionToken(token string) (*Player, bool) {
	p, ok := s.ValidateSessionToken(token)
	if !ok || !p.IsAdmin() {
		return nil, false
	}
	return p, true
}

// ValidateWorldAdminSessionToken returns the live online player authorized to manage worlds/upload world assets.
func (s *Server) ValidateWorldAdminSessionToken(token string) (*Player, bool) {
	p, ok := s.ValidateSessionToken(token)
	if !ok || !s.CanManageWorlds(p) {
		return nil, false
	}
	return p, true
}

func (s *Server) AdminCreateWorld(playerID uint32, req protocol.WorldCreateRequest) (protocol.WorldInfo, error) {
	s.mu.RLock()
	player, ok := s.players[playerID]
	s.mu.RUnlock()
	if !ok || player == nil {
		return protocol.WorldInfo{}, errors.New("player not found")
	}
	if !s.CanManageWorlds(player) {
		return protocol.WorldInfo{}, ErrAdminRequired
	}
	autoCreate := true
	if req.AutoCreatePersistentRoom != nil {
		autoCreate = *req.AutoCreatePersistentRoom
	}
	wc := WorldConfig{
		WorldID:                  req.WorldID,
		Name:                     req.Name,
		Description:              req.Description,
		WorldType:                protocol.WorldTypeUSD,
		AutoCreatePersistentRoom: autoCreate,
		DefaultMaxPlayers:        req.DefaultMaxPlayers,
		CoverHash:                req.CoverHash,
		WorldAssetHash:           req.WorldAssetHash,
		WorldGlbHash:             req.WorldGlbHash,
	}
	if req.DefaultLayoutType != nil {
		wc.DefaultLayoutType = *req.DefaultLayoutType
	}
	if req.DefaultRoundRadius != nil {
		wc.DefaultRoundRadius = *req.DefaultRoundRadius
	}
	if req.WorldRotationDeg != nil {
		wc.WorldRotationDeg = *req.WorldRotationDeg
	}
	snap, err := s.CreateWorld(wc)
	if err != nil {
		return protocol.WorldInfo{}, err
	}
	resp := s.GetWorldsResponseForPlayer(player)
	for _, w := range resp.Worlds {
		if w.WorldID == snap.WorldID {
			return w, nil
		}
	}
	return protocol.WorldInfo{WorldID: snap.WorldID, Name: snap.Name, WorldType: snap.WorldType}, nil
}

func (s *Server) AdminUpdateWorld(playerID uint32, req protocol.WorldUpdateRequest) (protocol.WorldInfo, error) {
	s.mu.RLock()
	player, ok := s.players[playerID]
	existing := s.worlds[strings.TrimSpace(req.WorldID)]
	s.mu.RUnlock()
	if !ok || player == nil {
		return protocol.WorldInfo{}, errors.New("player not found")
	}
	if !s.CanManageWorlds(player) {
		return protocol.WorldInfo{}, ErrAdminRequired
	}
	if existing == nil {
		return protocol.WorldInfo{}, ErrWorldNotFound
	}
	wc := existing.Config()
	if strings.TrimSpace(req.Name) != "" {
		wc.Name = strings.TrimSpace(req.Name)
	}
	if req.Description != nil {
		wc.Description = strings.TrimSpace(*req.Description)
	}
	if req.AutoCreatePersistentRoom != nil {
		wc.AutoCreatePersistentRoom = *req.AutoCreatePersistentRoom
	}
	if req.DefaultMaxPlayers > 0 {
		wc.DefaultMaxPlayers = req.DefaultMaxPlayers
	}
	if req.DefaultLayoutType != nil {
		wc.DefaultLayoutType = *req.DefaultLayoutType
	}
	if req.DefaultRoundRadius != nil {
		wc.DefaultRoundRadius = *req.DefaultRoundRadius
	}
	if strings.TrimSpace(req.WorldAssetHash) != "" {
		wc.WorldAssetHash = strings.TrimSpace(req.WorldAssetHash)
		wc.USDZPath = ""
	}
	if req.ClearWorldGlb {
		wc.ClearWorldGlb = true
		wc.WorldGlbHash = ""
		wc.GLBPath = ""
	} else if strings.TrimSpace(req.WorldGlbHash) != "" {
		wc.WorldGlbHash = strings.TrimSpace(req.WorldGlbHash)
		wc.GLBPath = ""
	}
	if req.WorldRotationDeg != nil {
		wc.WorldRotationDeg = *req.WorldRotationDeg
	}
	if req.ClearCover {
		wc.ClearCover = true
		wc.CoverHash = ""
		wc.CoverPath = ""
	} else if strings.TrimSpace(req.CoverHash) != "" {
		wc.CoverHash = strings.TrimSpace(req.CoverHash)
		wc.CoverPath = ""
	}

	snap, err := s.UpdateWorld(wc)
	if err != nil {
		return protocol.WorldInfo{}, err
	}
	resp := s.GetWorldsResponseForPlayer(player)
	for _, w := range resp.Worlds {
		if w.WorldID == snap.WorldID {
			return w, nil
		}
	}
	return protocol.WorldInfo{WorldID: snap.WorldID, Name: snap.Name, WorldType: snap.WorldType}, nil
}

func (s *Server) AdminDeleteWorld(playerID uint32, worldID string) error {
	s.mu.RLock()
	player, ok := s.players[playerID]
	s.mu.RUnlock()
	if !ok || player == nil {
		return errors.New("player not found")
	}
	if !s.CanManageWorlds(player) {
		return ErrAdminRequired
	}
	return s.DeleteWorld(worldID)
}

// SyncPlayerFriends updates a connected player's friend UUID list in memory, refreshes snapshots
// on any private rooms they created, and pushes refreshed filtered room/world lists & presence.
func (s *Server) SyncPlayerFriends(playerID uint32, friendUUIDs []string) {
	s.mu.RLock()
	player, ok := s.players[playerID]
	if !ok || player == nil {
		s.mu.RUnlock()
		return
	}
	player.SetFriendUUIDs(friendUUIDs)
	snap := player.FriendUUIDSnapshot()
	for _, r := range s.rooms {
		if r != nil && r.CreatorUUID() == player.UUID {
			r.UpdateCreatorFriendSnapshot(snap)
		}
	}
	s.mu.RUnlock()

	s.broadcastRoomsUpdated(0)
	s.broadcastWorldsUpdated("")
	s.notifyPresenceChanged(player.UUID)
}

func (s *Server) allocateInviteCodeLocked(preferred string) (string, error) {
	used := make(map[string]struct{}, len(s.rooms))
	for _, r := range s.rooms {
		if r != nil && r.IsPrivate() {
			if c := r.InviteCode(); c != "" {
				used[c] = struct{}{}
			}
		}
	}
	if norm := NormalizeInviteCode(preferred); len(norm) >= InviteCodeLength {
		if _, dup := used[norm]; !dup {
			return norm, nil
		}
	}
	return GenerateUniqueInviteCode(used)
}

func (s *Server) findPrivateRoomByInviteCodeLocked(code string) *Room {
	norm := NormalizeInviteCode(code)
	if norm == "" {
		return nil
	}
	for _, r := range s.rooms {
		if r != nil && r.IsPrivate() && r.InviteCode() == norm {
			return r
		}
	}
	return nil
}

// roomVisibilityForViewerLocked reports (visible, includeInviteCode, friendHintNames) for viewer on room.
// Must be called with s.mu.RLock (or s.mu.Lock) held.
func (s *Server) roomVisibilityForViewerLocked(viewer *Player, room *Room) (bool, bool, []string) {
	if room == nil {
		return false, false, nil
	}
	if !room.IsPrivate() {
		return true, false, nil
	}
	if viewer == nil {
		return false, false, nil
	}

	isMember := room.HasPlayer(viewer.ID) || room.HasPlayerUUID(viewer.UUID)
	creatorUUID := room.CreatorUUID()
	isCreator := creatorUUID != "" && viewer.UUID == creatorUUID

	var friendHints []string
	seenHints := make(map[string]struct{})
	addHint := func(name string) {
		n := strings.TrimSpace(name)
		if n == "" {
			return
		}
		if _, dup := seenHints[n]; dup {
			return
		}
		seenHints[n] = struct{}{}
		friendHints = append(friendHints, n)
	}

	creatorFriend := false
	if creatorUUID != "" && !isCreator && viewer.HasFriend(creatorUUID) {
		if creatorOnline := s.playersByUUID[creatorUUID]; creatorOnline != nil {
			if creatorOnline.HasFriend(viewer.UUID) {
				creatorFriend = true
				addHint(creatorOnline.Name)
			}
		} else if room.CreatorHadFriend(viewer.UUID) {
			creatorFriend = true
			addHint(room.CreatorName())
		}
	}

	memberFriend := false
	for _, m := range room.Members() {
		if m == nil || m.UUID == viewer.UUID {
			continue
		}
		if viewer.HasFriend(m.UUID) && m.HasFriend(viewer.UUID) {
			memberFriend = true
			addHint(m.Name)
		}
	}

	if isMember || isCreator {
		return true, true, friendHints
	}
	if creatorFriend || memberFriend {
		return true, false, friendHints
	}
	return false, false, nil
}

// CanPlayerSeePrivateRoom reports whether viewer is allowed to see and directly join room without an invite code.
func (s *Server) CanPlayerSeePrivateRoom(viewer *Player, room *Room) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	vis, _, _ := s.roomVisibilityForViewerLocked(viewer, room)
	return vis
}

// GetRoomsResponseForPlayer returns all rooms visible to viewer (public rooms + authorized private rooms).
// When viewer is nil (unauthenticated HTTP), only public rooms are returned and inviteCode is never included.
func (s *Server) GetRoomsResponseForPlayer(viewer *Player) protocol.RoomsResponse {
	s.mu.RLock()
	rooms := make([]protocol.RoomInfo, 0, len(s.rooms))
	for _, r := range s.rooms {
		if r == nil {
			continue
		}
		vis, includeCode, hints := s.roomVisibilityForViewerLocked(viewer, r)
		if !vis {
			continue
		}
		rooms = append(rooms, r.InfoForViewer(includeCode, hints))
	}
	s.mu.RUnlock()
	sort.Slice(rooms, func(i, j int) bool { return rooms[i].RoomID < rooms[j].RoomID })
	return protocol.RoomsResponse{Rooms: rooms}
}

// CreateRoomFromRequest creates a public or private room instance under any registered world (xr_default or custom USD world).
func (s *Server) CreateRoomFromRequest(creator *Player, req protocol.RoomCreateRequest) (protocol.RoomInfo, error) {
	wid := strings.TrimSpace(req.WorldID)
	vis := protocol.NormalizeRoomVisibility(req.Visibility)

	// Legacy fallback: when no worldId is given, use xr_default unless caller explicitly passed raw WorldTypeUSD (which stays locked).
	if wid == "" {
		if req.WorldType != nil && protocol.NormalizeRoomWorldType(*req.WorldType) == protocol.WorldTypeUSD {
			if !s.USDWorldsEnabled() {
				return protocol.RoomInfo{}, ErrUSDWorldDisabled
			}
			return protocol.RoomInfo{}, ErrUSDWorldLocked
		}
		wid = protocol.BuiltInXRWorldID
	}

	s.mu.RLock()
	w, ok := s.worlds[wid]
	pwd := s.cfg.RoomPassword
	maxCap := s.cfg.MaxPlayers
	defLayout := s.cfg.DefaultRoomLayout
	defRadius := s.cfg.DefaultRoundRadius
	s.mu.RUnlock()
	if !ok || w == nil {
		return protocol.RoomInfo{}, ErrWorldNotFound
	}

	wt := w.WorldType
	if wid == protocol.BuiltInXRWorldID && req.WorldType != nil {
		reqWT := protocol.NormalizeRoomWorldType(*req.WorldType)
		if reqWT == protocol.WorldTypeUSD {
			return protocol.RoomInfo{}, ErrUSDWorldLocked
		}
		wt = reqWT
	}

	maxPlayers := req.MaxPlayers
	if maxPlayers <= 0 {
		maxPlayers = w.DefaultMaxPlayers
	}
	if maxPlayers <= 0 || maxPlayers > maxCap {
		maxPlayers = maxCap
	}

	layout := w.DefaultLayoutType
	if layout == 0 {
		layout = defLayout
	}
	if req.LayoutType != nil {
		layout = protocol.NormalizeRoomLayout(*req.LayoutType)
	}

	radius := w.DefaultRoundRadius
	if radius <= 0 {
		radius = defRadius
	}
	if req.RoundRadius != nil && *req.RoundRadius > 0 {
		radius = protocol.NormalizeRoundRadius(*req.RoundRadius)
	}

	id := s.nextRoomID.Add(1)
	name := strings.TrimSpace(req.Name)
	if name == "" {
		if wid != protocol.BuiltInXRWorldID && w.Name != "" {
			name = fmt.Sprintf("%s #%d", w.Name, id)
		} else {
			name = fmt.Sprintf("Room #%d", id)
		}
	}

	if err := s.checkName(moderation.Room, name); err != nil {
		return protocol.RoomInfo{}, err
	}
	persistent := false
	if req.Persistent != nil && *req.Persistent {
		if creator == nil || creator.IsAdmin() {
			persistent = true
		}
	}

	room := newRoomWithRadius(id, name, maxPlayers, layout, wt, radius, s.browserPolicy)
	room.SetWorldRef(w.WorldID, w.Name)
	room.SetPersistent(persistent)
	if w.CoverHash != "" {
		room.SetCover(w.CoverHash, w.CoverPath)
	}
	if wt == protocol.WorldTypeUSD && w.WorldMeta != nil {
		room.SetWorldRotationDeg(w.WorldRotationDeg)
		if _, err := room.SetUSDWorldAsset(*w.WorldMeta, w.USDZPath, pwd); err != nil {
			return protocol.RoomInfo{}, err
		}
		if w.GlbMeta != nil {
			if _, err := room.SetUSDWorldGLB(*w.GlbMeta, w.GLBPath, pwd); err != nil {
				return protocol.RoomInfo{}, err
			}
		}
	}

	if creator != nil {
		room.SetCreator(creator.UUID, creator.Name, creator.FriendUUIDSnapshot())
	}

	s.mu.Lock()
	var inviteCode string
	if vis.IsPrivate() {
		var err error
		inviteCode, err = s.allocateInviteCodeLocked("")
		if err != nil {
			s.mu.Unlock()
			return protocol.RoomInfo{}, err
		}
	}
	room.SetVisibility(vis, inviteCode)
	s.rooms[id] = room
	s.mu.Unlock()

	if persistent {
		if err := s.persistRoomsToDisk(); err != nil {
			s.events.Publish(LevelWarn, "room", fmt.Sprintf("save persistent rooms failed: %v", err))
		}
	}
	if isAutoDestroyRoom(room) {
		s.armEmptyRoomTimerIfEmpty(id, true)
	}

	s.events.Publish(LevelInfo, "room", fmt.Sprintf("created %s room #%d %q in world %q (max=%d, layout=%s, persistent=%v)",
		vis.String(), id, name, w.WorldID, maxPlayers, layout.String(), persistent))
	s.broadcastRoomsUpdated(0)
	s.broadcastWorldsUpdated("")
	return room.InfoForViewer(vis.IsPrivate(), nil), nil
}

// JoinRoomWithCode joins a room by roomId or private inviteCode, enforcing mutual-friend / invite-code checks for private rooms.
func (s *Server) JoinRoomWithCode(playerID uint32, targetRoomID uint32, inviteCode string) (protocol.RoomSwitchedData, error) {
	normCode := NormalizeInviteCode(inviteCode)

	s.mu.Lock()
	player, ok := s.players[playerID]
	if !ok || player == nil {
		s.mu.Unlock()
		return protocol.RoomSwitchedData{}, fmt.Errorf("player not found")
	}
	if player.InRoom() {
		s.mu.Unlock()
		return s.SwitchRoomWithCode(playerID, targetRoomID, inviteCode)
	}

	var targetRoom *Room
	if normCode != "" {
		now := time.Now()
		if !player.AllowInviteCodeAttempt(now) {
			s.mu.Unlock()
			return protocol.RoomSwitchedData{}, ErrInviteCodeRateLimited
		}
		matched := s.findPrivateRoomByInviteCodeLocked(normCode)
		if matched == nil || (targetRoomID != 0 && matched.ID != targetRoomID) {
			player.RecordInviteCodeFailure(now)
			s.mu.Unlock()
			return protocol.RoomSwitchedData{}, ErrInvalidInviteCode
		}
		targetRoom = matched
		targetRoomID = matched.ID
	} else {
		var exists bool
		targetRoom, exists = s.rooms[targetRoomID]
		if !exists || targetRoom == nil {
			s.mu.Unlock()
			return protocol.RoomSwitchedData{}, ErrRoomNotFound
		}
		if targetRoom.IsPrivate() {
			vis, _, _ := s.roomVisibilityForViewerLocked(player, targetRoom)
			if !vis {
				s.mu.Unlock()
				return protocol.RoomSwitchedData{}, ErrPrivateRoomForbidden
			}
		}
	}

	s.disarmEmptyRoomTimerLocked(targetRoomID)
	s.mu.Unlock()

	existing, seatIdx, spawnTf, err := targetRoom.Add(player)
	if err != nil {
		s.armEmptyRoomTimerIfEmpty(targetRoomID, false)
		return protocol.RoomSwitchedData{}, err
	}
	player.SetRoomID(targetRoomID)
	player.SetInRoom(true)
	player.SetWorldSubscribed(player.ClientType != protocol.ClientTypeXR)

	if joinBytes, err := protocol.MarshalEnvelope(protocol.TypePlayerJoin, 0, player.State()); err == nil {
		s.broadcastText(targetRoom, joinBytes, playerID)
	}

	var keyEnc string
	if sk := player.SessionKey(); len(sk) > 0 {
		keyEnc, _ = vrmcrypto.SealBox(sk, targetRoom.Key)
	}

	s.notifyPresenceChanged(player.UUID)
	if targetRoom.IsPrivate() {
		s.notifyMutualFriendsRoomVisibilityChanged(player, 0)
	}
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("player %d (%s) joined room #%d (seat=#%d, private=%v)",
		player.ID, player.Name, targetRoomID, seatIdx, targetRoom.IsPrivate()))

	isAdmin := player.IsAdmin()
	return protocol.RoomSwitchedData{
		Room:           targetRoom.InfoForMember(),
		IsAdmin:        &isAdmin,
		SeatIndex:      seatIdx,
		SpawnTransform: spawnTf,
		Players:        existing,
		RoomKeyEnc:     keyEnc,
		Browser:        targetRoom.BrowserStateSnapshot(),
	}, nil
}

// SwitchRoomWithCode moves an in-room player to targetRoomID (or a private room resolved via inviteCode),
// enforcing private room mutual-friend or invite-code access.
func (s *Server) SwitchRoomWithCode(playerID uint32, targetRoomID uint32, inviteCode string) (protocol.RoomSwitchedData, error) {
	normCode := NormalizeInviteCode(inviteCode)

	s.mu.Lock()
	player, ok := s.players[playerID]
	if !ok || player == nil {
		s.mu.Unlock()
		return protocol.RoomSwitchedData{}, fmt.Errorf("player not found")
	}
	if !player.InRoom() {
		s.mu.Unlock()
		return s.JoinRoomWithCode(playerID, targetRoomID, inviteCode)
	}

	oldRoomID := player.RoomID()
	oldRoom := s.rooms[oldRoomID]

	var targetRoom *Room
	if normCode != "" {
		now := time.Now()
		if !player.AllowInviteCodeAttempt(now) {
			s.mu.Unlock()
			return protocol.RoomSwitchedData{}, ErrInviteCodeRateLimited
		}
		matched := s.findPrivateRoomByInviteCodeLocked(normCode)
		if matched == nil || (targetRoomID != 0 && matched.ID != targetRoomID) {
			player.RecordInviteCodeFailure(now)
			s.mu.Unlock()
			return protocol.RoomSwitchedData{}, ErrInvalidInviteCode
		}
		targetRoom = matched
		targetRoomID = matched.ID
	} else {
		var exists bool
		targetRoom, exists = s.rooms[targetRoomID]
		if !exists || targetRoom == nil {
			s.mu.Unlock()
			return protocol.RoomSwitchedData{}, ErrRoomNotFound
		}
		if targetRoom.IsPrivate() && oldRoomID != targetRoomID {
			vis, _, _ := s.roomVisibilityForViewerLocked(player, targetRoom)
			if !vis {
				s.mu.Unlock()
				return protocol.RoomSwitchedData{}, ErrPrivateRoomForbidden
			}
		}
	}

	if oldRoomID != targetRoomID {
		s.disarmEmptyRoomTimerLocked(targetRoomID)
	}
	s.mu.Unlock()

	isAdmin := player.IsAdmin()
	if oldRoomID == targetRoomID {
		var keyEnc string
		if sk := player.SessionKey(); len(sk) > 0 {
			keyEnc, _ = vrmcrypto.SealBox(sk, targetRoom.Key)
		}
		others := make([]protocol.PlayerState, 0)
		for _, p := range targetRoom.Targets(playerID) {
			others = append(others, p.State())
		}
		curSeat := player.SeatIndex()
		return protocol.RoomSwitchedData{
			Room:           targetRoom.InfoForMember(),
			IsAdmin:        &isAdmin,
			SeatIndex:      curSeat,
			SpawnTransform: protocol.ComputeSeatTransformWithRadius(targetRoom.LayoutType(), curSeat, targetRoom.RoundRadius()),
			Players:        others,
			RoomKeyEnc:     keyEnc,
			Browser:        targetRoom.BrowserStateSnapshot(),
		}, nil
	}

	existing, seatIdx, spawnTf, err := targetRoom.Add(player)
	if err != nil {
		s.armEmptyRoomTimerIfEmpty(targetRoomID, false)
		return protocol.RoomSwitchedData{}, err
	}
	player.SetRoomID(targetRoomID)
	player.SetWorldSubscribed(false)

	if oldRoom != nil {
		_, _, worldEv, browserEv := oldRoom.RemovePlayerWithEvents(playerID)
		if leaveBytes, err := protocol.MarshalEnvelope(protocol.TypePlayerLeave, 0, protocol.PlayerLeaveData{
			PlayerID: playerID,
			UUID:     player.UUID,
			Reason:   "room_switch",
		}); err == nil {
			s.broadcastText(oldRoom, leaveBytes, playerID)
		}
		if worldEv != nil && oldRoom.Count() > 0 {
			s.broadcastRoomWorldUpdated(oldRoom, *worldEv)
		}
		if browserEv != nil && oldRoom.Count() > 0 {
			s.broadcastBrowserState(oldRoom, *browserEv)
		}
		s.armEmptyRoomTimerIfEmpty(oldRoomID, true)
	}

	if joinBytes, err := protocol.MarshalEnvelope(protocol.TypePlayerJoin, 0, player.State()); err == nil {
		s.broadcastText(targetRoom, joinBytes, playerID)
	}

	var keyEnc string
	if sk := player.SessionKey(); len(sk) > 0 {
		keyEnc, _ = vrmcrypto.SealBox(sk, targetRoom.Key)
	}

	s.notifyPresenceChanged(player.UUID)
	if targetRoom.IsPrivate() || (oldRoom != nil && oldRoom.IsPrivate()) {
		s.notifyMutualFriendsRoomVisibilityChanged(player, 0)
	}
	s.events.Publish(LevelInfo, "room", fmt.Sprintf("player %d (%s) switched room %d -> %d (seat=#%d)",
		player.ID, player.Name, oldRoomID, targetRoomID, seatIdx))

	return protocol.RoomSwitchedData{
		Room:           targetRoom.InfoForMember(),
		IsAdmin:        &isAdmin,
		SeatIndex:      seatIdx,
		SpawnTransform: spawnTf,
		Players:        existing,
		RoomKeyEnc:     keyEnc,
		Browser:        targetRoom.BrowserStateSnapshot(),
	}, nil
}

func (s *Server) broadcastWorldsUpdated(deletedWorldID string) {
	s.mu.RLock()
	targets := make([]*Player, 0, len(s.players))
	for _, p := range s.players {
		if p != nil {
			targets = append(targets, p)
		}
	}
	s.mu.RUnlock()

	for _, p := range targets {
		worlds := s.GetWorldsResponseForPlayer(p).Worlds
		if worlds == nil {
			worlds = []protocol.WorldInfo{}
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeWorldsUpdated, 0, protocol.WorldsUpdatedData{
			Worlds:         worlds,
			DeletedWorldID: deletedWorldID,
		}); err == nil {
			s.sendText(p, out)
		}
	}
}

// notifyMutualFriendsRoomVisibilityChanged pushes personalized rooms_updated and worlds_updated
// to online mutual friends of subject (excluding excludePlayerID) when subject enters or leaves a private room.
func (s *Server) notifyMutualFriendsRoomVisibilityChanged(subject *Player, excludePlayerID uint32) {
	if subject == nil {
		return
	}
	s.mu.RLock()
	targets := make([]*Player, 0)
	for _, p := range s.players {
		if p == nil || p.ID == excludePlayerID || p.ID == subject.ID {
			continue
		}
		if subject.HasFriend(p.UUID) && p.HasFriend(subject.UUID) {
			targets = append(targets, p)
		}
	}
	s.mu.RUnlock()
	for _, p := range targets {
		rooms := s.GetRoomsResponseForPlayer(p).Rooms
		if rooms == nil {
			rooms = []protocol.RoomInfo{}
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeRoomsUpdated, 0, protocol.RoomsUpdatedData{
			Rooms: rooms,
		}); err == nil {
			s.sendText(p, out)
		}
		worlds := s.GetWorldsResponseForPlayer(p).Worlds
		if worlds == nil {
			worlds = []protocol.WorldInfo{}
		}
		if out, err := protocol.MarshalEnvelope(protocol.TypeWorldsUpdated, 0, protocol.WorldsUpdatedData{
			Worlds: worlds,
		}); err == nil {
			s.sendText(p, out)
		}
	}
}

func (s *Server) buildUserPresenceForViewerLocked(viewer *Player, normUUID string) protocol.UserPresence {
	if normUUID == "" {
		return protocol.UserPresence{}
	}
	p, online := s.playersByUUID[normUUID]
	if !online || p == nil {
		return protocol.UserPresence{
			UUID:   normUUID,
			Online: false,
		}
	}
	up := protocol.UserPresence{
		UUID:       normUUID,
		Online:     true,
		Name:       p.Name,
		ClientType: p.ClientType,
		InRoom:     p.InRoom(),
	}
	if up.InRoom {
		rid := p.RoomID()
		if r := s.rooms[rid]; r != nil {
			if r.IsPrivate() {
				up.IsPrivateRoom = true
				vis, _, _ := s.roomVisibilityForViewerLocked(viewer, r)
				if vis {
					up.RoomID = rid
					up.RoomName = r.Name
					up.WorldID = r.WorldID()
					up.WorldName = r.WorldName()
					up.CanDirectJoin = true
				} else {
					up.RoomID = 0
					up.RoomName = "私密房间"
					up.WorldID = ""
					up.WorldName = ""
					up.CanDirectJoin = false
				}
			} else {
				up.RoomID = rid
				up.RoomName = r.Name
				up.WorldID = r.WorldID()
				up.WorldName = r.WorldName()
				up.CanDirectJoin = true
			}
		}
	}
	return up
}

func (s *Server) queryUsersPresenceForViewer(viewer *Player, uuids []string) []protocol.UserPresence {
	seen := make(map[string]struct{}, len(uuids))
	norms := make([]string, 0, len(uuids))
	for _, raw := range uuids {
		n := protocol.NormalizeUUID(raw)
		if n == "" {
			continue
		}
		if _, dup := seen[n]; dup {
			continue
		}
		seen[n] = struct{}{}
		norms = append(norms, n)
		if len(norms) >= protocol.MaxPresenceQueryUUIDs {
			break
		}
	}
	out := make([]protocol.UserPresence, 0, len(norms))
	s.mu.RLock()
	for _, n := range norms {
		out = append(out, s.buildUserPresenceForViewerLocked(viewer, n))
	}
	s.mu.RUnlock()
	return out
}
