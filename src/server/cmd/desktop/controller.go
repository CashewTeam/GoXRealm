package main

import (
	"vrmlanserver/src/shared/moderation"

	"context"
	"fmt"
	"net"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"vrmlanserver/src/server/builtinworlds"
	"vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/apppath"
	"vrmlanserver/src/shared/protocol"
)

const maxLogEntries = 300

// DashboardSnapshot is an immutable point-in-time view consumed by the MyGo Native UI thread.
type DashboardSnapshot struct {
	Running          bool
	ConfigPath       string
	RoomsConfigPath  string
	WorldsConfigPath string
	Config           core.Config
	BoundAddr        string
	LANAddresses     []string
	Status           core.ServerStatus
	Worlds           []core.WorldSnapshot
	Rooms            []core.RoomSnapshot
	PersistentRooms  []core.PersistentRoomConfig
	SocialPlayers    []core.PlayerSnapshot
	AvatarCount      int
	AvatarBytes      int64
	WorldCount       int
	WorldBytes       int64
	RxPktsPerSec     float64
	TxPktsPerSec     float64
	RxKBPerSec       float64
	DownloadMbps     float64
	TxKBPerSec       float64
	Logs             []core.DebugEvent
	LastError        string
}

// ServerController wraps core.Server + transport.Server lifecycle, live metrics, persistent rooms, and log buffering.
type ServerController struct {
	mu         sync.Mutex
	configPath string
	cfg        core.Config

	coreSrv           *core.Server
	gw                *transport.Server
	runCancel         context.CancelFunc
	subID             uint64
	running           bool
	boundAddr         string
	lanAddresses      []string
	cachedAvatarCount int
	cachedAvatarBytes int64
	cachedWorldCount  int
	cachedWorldBytes  int64
	offlineRooms      []core.PersistentRoomConfig
	offlineWorlds     []core.WorldConfig
	lastError         string

	logs []core.DebugEvent

	// Live 1-second rate calculation state
	prevSampleAt time.Time
	prevRxPkts   uint64
	prevTxPkts   uint64
	prevRxBytes  uint64
	prevTxBytes  uint64
	rxPktsSec    float64
	txPktsSec    float64
	rxKBSec      float64
	txKBSec      float64

	onChange   func()
	tickerStop chan struct{}
}

func resolveStandalonePaths(configPath string, cfg *core.Config) {
	cfg.EnableUSDWorlds = true
	if apppath.IsMacOSAppBundle() {
		// Inside a macOS .app bundle (cwd == "/"), keep caches under ~/Library/Caches
		// while resolving relative rooms.json / TLS paths against config.json's directory.
		cfg.AvatarCacheDir = apppath.ResolveServerCacheDir(cfg.AvatarCacheDir)
		if strings.TrimSpace(cfg.WorldCacheDir) == "" {
			cfg.WorldCacheDir = filepath.Join(filepath.Dir(filepath.Clean(cfg.AvatarCacheDir)), "worlds")
		} else {
			cfg.WorldCacheDir = apppath.ResolveServerCacheDir(cfg.WorldCacheDir)
		}
		if strings.TrimSpace(cfg.CoverCacheDir) == "" {
			cfg.CoverCacheDir = filepath.Join(filepath.Dir(filepath.Clean(cfg.AvatarCacheDir)), "covers")
		} else {
			cfg.CoverCacheDir = apppath.ResolveServerCacheDir(cfg.CoverCacheDir)
		}
	}
	cfg.ResolveRelativePaths(configPath)
}

func NewServerController(configPath string) (*ServerController, error) {
	configPath = apppath.ConfigPath(configPath, "config.json")
	cfg, err := core.LoadOrCreateConfig(configPath)
	if err != nil {
		return nil, err
	}
	resolveStandalonePaths(configPath, &cfg)

	ctrl := &ServerController{
		configPath:   configPath,
		cfg:          cfg,
		lanAddresses: detectLANAddresses("", cfg.ListenAddr),
		logs:         make([]core.DebugEvent, 0, maxLogEntries),
		tickerStop:   make(chan struct{}),
	}
	ctrl.refreshOfflineCacheStats()
	ctrl.refreshOfflineWorlds()
	ctrl.refreshOfflineRooms()
	go ctrl.metricsLoop()
	return ctrl, nil
}

func (c *ServerController) refreshOfflineCacheStats() {
	c.mu.Lock()
	avatarDir := c.cfg.AvatarCacheDir
	worldDir := c.cfg.WorldCacheDir
	maxFile := c.cfg.MaxAvatarBytes
	maxCache := c.cfg.MaxCacheBytes
	maxWorld := c.cfg.MaxWorldBytes
	c.mu.Unlock()

	if store, err := core.NewAvatarStore(avatarDir, maxFile, maxCache, nil, nil); err == nil {
		cnt, bytes := store.Stats()
		c.mu.Lock()
		c.cachedAvatarCount = cnt
		c.cachedAvatarBytes = bytes
		c.mu.Unlock()
	}
	if ws, err := core.NewWorldStore(worldDir, maxWorld, nil); err == nil {
		cnt, bytes := ws.Stats()
		c.mu.Lock()
		c.cachedWorldCount = cnt
		c.cachedWorldBytes = bytes
		c.mu.Unlock()
	}
}

func (c *ServerController) refreshOfflineRooms() {
	c.mu.Lock()
	roomsPath := c.cfg.RoomsConfigPath
	c.mu.Unlock()
	if rooms, err := core.LoadPersistentRooms(roomsPath); err == nil {
		c.mu.Lock()
		c.offlineRooms = rooms
		c.mu.Unlock()
	}
}

func (c *ServerController) refreshOfflineWorlds() {
	c.mu.Lock()
	worldsPath := c.cfg.WorldsConfigPath
	c.mu.Unlock()
	if worlds, _, err := core.LoadWorldsConfig(worldsPath); err == nil {
		c.mu.Lock()
		c.offlineWorlds = worlds
		c.mu.Unlock()
	}
}

// CreateWorld registers a new custom 3D world template (both online and offline) and persists worlds.json.
func (c *ServerController) CreateWorld(wc core.WorldConfig) (core.WorldSnapshot, error) {
	c.mu.Lock()
	coreSrv := c.coreSrv
	cfg := c.cfg
	c.mu.Unlock()

	if coreSrv != nil {
		snap, err := coreSrv.CreateWorld(wc)
		if err != nil {
			return core.WorldSnapshot{}, err
		}
		c.refreshOfflineWorlds()
		c.refreshOfflineRooms()
		c.notify()
		return snap, nil
	}

	wc, err := c.prepareOfflineWorldConfig(cfg, wc)
	if err != nil {
		return core.WorldSnapshot{}, err
	}
	existing, _, err := core.LoadWorldsConfig(cfg.WorldsConfigPath)
	if err != nil {
		return core.WorldSnapshot{}, err
	}
	used := map[string]bool{protocol.BuiltInXRWorldID: true}
	maxOrder := 0
	for _, w := range existing {
		used[w.WorldID] = true
		if w.Order > maxOrder {
			maxOrder = w.Order
		}
	}
	wid := core.NormalizeWorldID(wc.WorldID)
	if wid == "" || used[wid] {
		base := core.NormalizeWorldID(wc.Name)
		if base == "" || base == protocol.BuiltInXRWorldID {
			base = "world"
		}
		wid = base
		for i := 1; used[wid]; i++ {
			wid = fmt.Sprintf("%s_%d", base, i)
		}
	}
	wc.WorldID = wid
	wc.WorldType = protocol.WorldTypeUSD
	wc.Order = maxOrder + 1
	if strings.TrimSpace(wc.Name) == "" {
		wc.Name = wid
	}
	if err := core.ValidateOfflineName(cfg.NamePolicyPath, moderation.World, wc.Name); err != nil {
		return core.WorldSnapshot{}, err
	}
	if wc.DefaultMaxPlayers <= 0 || wc.DefaultMaxPlayers > cfg.MaxPlayers {
		wc.DefaultMaxPlayers = cfg.MaxPlayers
	}
	wc.DefaultLayoutType = protocol.NormalizeRoomLayout(wc.DefaultLayoutType)
	if wc.DefaultRoundRadius <= 0 {
		wc.DefaultRoundRadius = cfg.DefaultRoundRadius
	}
	wc.DefaultRoundRadius = protocol.NormalizeRoundRadius(wc.DefaultRoundRadius)

	existing = append(existing, wc)
	if err := core.SaveWorldsConfig(cfg.WorldsConfigPath, existing); err != nil {
		return core.WorldSnapshot{}, err
	}
	c.refreshOfflineCacheStats()
	c.refreshOfflineWorlds()
	c.notify()
	for _, ws := range c.Snapshot().Worlds {
		if ws.WorldID == wid {
			return ws, nil
		}
	}
	return core.WorldSnapshot{WorldID: wid, Name: wc.Name, WorldType: protocol.WorldTypeUSD}, nil
}

// UpdateWorld edits a custom 3D world template (both online and offline) and persists worlds.json.
func (c *ServerController) UpdateWorld(wc core.WorldConfig) (core.WorldSnapshot, error) {
	if strings.TrimSpace(wc.WorldID) == protocol.BuiltInXRWorldID {
		return core.WorldSnapshot{}, core.ErrWorldProtected
	}
	c.mu.Lock()
	coreSrv := c.coreSrv
	cfg := c.cfg
	c.mu.Unlock()

	if coreSrv != nil {
		snap, err := coreSrv.UpdateWorld(wc)
		if err != nil {
			return core.WorldSnapshot{}, err
		}
		c.refreshOfflineWorlds()
		c.refreshOfflineRooms()
		c.notify()
		return snap, nil
	}

	wc, err := c.prepareOfflineWorldConfig(cfg, wc)
	if err != nil {
		return core.WorldSnapshot{}, err
	}
	if err := core.ValidateOfflineName(cfg.NamePolicyPath, moderation.World, wc.Name); err != nil {
		return core.WorldSnapshot{}, err
	}
	existing, _, err := core.LoadWorldsConfig(cfg.WorldsConfigPath)
	if err != nil {
		return core.WorldSnapshot{}, err
	}
	replaced := false
	for i := range existing {
		if existing[i].WorldID == wc.WorldID {
			wc.Order = existing[i].Order
			existing[i] = wc
			replaced = true
			break
		}
	}
	if !replaced {
		return core.WorldSnapshot{}, core.ErrWorldNotFound
	}
	if err := core.SaveWorldsConfig(cfg.WorldsConfigPath, existing); err != nil {
		return core.WorldSnapshot{}, err
	}
	c.refreshOfflineCacheStats()
	c.refreshOfflineWorlds()
	c.notify()
	for _, ws := range c.Snapshot().Worlds {
		if ws.WorldID == wc.WorldID {
			return ws, nil
		}
	}
	return core.WorldSnapshot{WorldID: wc.WorldID, Name: wc.Name, WorldType: protocol.WorldTypeUSD}, nil
}

// DeleteWorld removes a custom 3D world template (both online and offline).
func (c *ServerController) DeleteWorld(worldID string) error {
	wid := strings.TrimSpace(worldID)
	if wid == "" {
		return core.ErrWorldNotFound
	}
	if wid == protocol.BuiltInXRWorldID {
		return core.ErrWorldProtected
	}
	c.mu.Lock()
	coreSrv := c.coreSrv
	cfg := c.cfg
	c.mu.Unlock()

	if coreSrv != nil {
		if err := coreSrv.DeleteWorld(wid); err != nil {
			return err
		}
		c.refreshOfflineWorlds()
		c.refreshOfflineRooms()
		c.notify()
		return nil
	}

	existing, _, err := core.LoadWorldsConfig(cfg.WorldsConfigPath)
	if err != nil {
		return err
	}
	filtered := make([]core.WorldConfig, 0, len(existing))
	found := false
	for _, w := range existing {
		if w.WorldID == wid {
			if w.BuiltIn || w.IsBuiltInDemo {
				return core.ErrWorldProtected
			}
			found = true
			continue
		}
		filtered = append(filtered, w)
	}
	if !found {
		return core.ErrWorldNotFound
	}
	if err := core.SaveWorldsConfig(cfg.WorldsConfigPath, filtered); err != nil {
		return err
	}
	if rooms, rErr := core.LoadPersistentRooms(cfg.RoomsConfigPath); rErr == nil {
		keptRooms := make([]core.PersistentRoomConfig, 0, len(rooms))
		for _, r := range rooms {
			if r.RoomID == protocol.LobbyRoomID || r.WorldID != wid {
				keptRooms = append(keptRooms, r)
			}
		}
		_ = core.SavePersistentRooms(cfg.RoomsConfigPath, keptRooms)
	}
	c.refreshOfflineWorlds()
	c.refreshOfflineRooms()
	c.notify()
	return nil
}

func (c *ServerController) prepareOfflineWorldConfig(cfg core.Config, wc core.WorldConfig) (core.WorldConfig, error) {
	wc.WorldType = protocol.WorldTypeUSD
	wc.WorldRotationDeg = core.NormalizeWorldRotationDeg(wc.WorldRotationDeg)
	ws, err := core.NewWorldStore(cfg.WorldCacheDir, cfg.MaxWorldBytes, nil)
	if err != nil {
		return wc, err
	}
	if strings.TrimSpace(wc.USDZPath) != "" {
		meta, err := ws.IndexLocalUSDZ(wc.USDZPath)
		if err != nil {
			return wc, err
		}
		wc.WorldAssetHash = meta.BlobHash
	} else if !core.IsValidSHA256(strings.ToLower(strings.TrimSpace(wc.WorldAssetHash))) {
		return wc, core.ErrInvalidUSDZFile
	}
	if wc.ClearWorldGlb {
		wc.GLBPath = ""
		wc.WorldGlbHash = ""
	} else {
		glbCandidate := strings.TrimSpace(wc.GLBPath)
		if glbCandidate == "" && !wc.DisableCompanionAutoGLB && strings.TrimSpace(wc.WorldGlbHash) == "" {
			glbCandidate = core.FindExistingCompanionGLB(wc.USDZPath)
		}
		if glbCandidate != "" {
			gMeta, err := ws.IndexLocalUSDZ(glbCandidate)
			if err != nil {
				return wc, err
			}
			wc.GLBPath = glbCandidate
			wc.WorldGlbHash = gMeta.BlobHash
		}
	}
	if wc.ClearCover {
		wc.CoverPath = ""
		wc.CoverHash = ""
	} else if strings.TrimSpace(wc.CoverPath) != "" {
		cs, err := core.NewCoverStore(cfg.CoverCacheDir, nil)
		if err != nil {
			return wc, err
		}
		hash, _, _, err := cs.ImportFile(wc.CoverPath)
		if err != nil {
			return wc, err
		}
		wc.CoverHash = hash
	}
	return wc, nil
}

// CoverFilePath returns the on-disk path of a cached cover image for local desktop preview.
func (c *ServerController) CoverFilePath(coverHash string) (string, bool) {
	h := strings.ToLower(strings.TrimSpace(coverHash))
	if !core.IsValidSHA256(h) {
		return "", false
	}
	c.mu.Lock()
	coreSrv := c.coreSrv
	coverDir := c.cfg.CoverCacheDir
	c.mu.Unlock()

	if coreSrv != nil && coreSrv.CoverStore() != nil {
		return coreSrv.CoverStore().FilePath(h)
	}
	if cs, err := core.NewCoverStore(coverDir, nil); err == nil {
		return cs.FilePath(h)
	}
	return "", false
}

// CreateRoom creates a new persistent room (optionally USDZ-backed with cover image) and persists rooms.json.
func (c *ServerController) CreateRoom(req core.PersistentRoomConfig) (protocol.RoomInfo, error) {
	c.mu.Lock()
	coreSrv := c.coreSrv
	cfg := c.cfg
	c.mu.Unlock()

	if coreSrv != nil {
		info, err := coreSrv.CreatePersistentRoom(req)
		if err != nil {
			return protocol.RoomInfo{}, err
		}
		c.refreshOfflineRooms()
		c.notify()
		return info, nil
	}

	// Offline mode (server stopped): validate/index assets and persist rooms.json directly.
	req, err := c.prepareOfflineRoomConfig(cfg, req)
	if err != nil {
		return protocol.RoomInfo{}, err
	}
	existing, err := core.LoadPersistentRooms(cfg.RoomsConfigPath)
	if err != nil {
		return protocol.RoomInfo{}, err
	}
	var maxID uint32
	usedCodes := make(map[string]struct{})
	for _, r := range existing {
		if r.RoomID > maxID {
			maxID = r.RoomID
		}
		if r.InviteCode != "" {
			usedCodes[core.NormalizeInviteCode(r.InviteCode)] = struct{}{}
		}
	}
	req.RoomID = maxID + 1
	req.Visibility = protocol.NormalizeRoomVisibility(req.Visibility)
	if req.Visibility.IsPrivate() && core.NormalizeInviteCode(req.InviteCode) == "" {
		if code, cErr := core.GenerateUniqueInviteCode(usedCodes); cErr == nil {
			req.InviteCode = code
		}
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = fmt.Sprintf("Room #%d", req.RoomID)
	}
	if err := core.ValidateOfflineName(cfg.NamePolicyPath, moderation.Room, req.Name); err != nil {
		return protocol.RoomInfo{}, err
	}
	if req.MaxPlayers <= 0 || req.MaxPlayers > cfg.MaxPlayers {
		req.MaxPlayers = cfg.MaxPlayers
	}
	req.LayoutType = protocol.NormalizeRoomLayout(req.LayoutType)
	if req.RoundRadius <= 0 {
		req.RoundRadius = cfg.DefaultRoundRadius
	}
	req.RoundRadius = protocol.NormalizeRoundRadius(req.RoundRadius)

	existing = append(existing, req)
	if err := core.SavePersistentRooms(cfg.RoomsConfigPath, existing); err != nil {
		return protocol.RoomInfo{}, err
	}
	c.refreshOfflineCacheStats()
	c.refreshOfflineRooms()
	c.notify()
	var rotPtr *[3]float32
	var assetName, assetKind, assetScene string
	if req.WorldType == protocol.WorldTypeUSD {
		rot := core.NormalizeWorldRotationDeg(req.WorldRotationDeg)
		rotPtr = &rot
		if strings.TrimSpace(req.USDZPath) != "" {
			assetName = filepath.Base(req.USDZPath)
			if core.IsGLBFile(req.USDZPath) {
				assetKind = core.WorldAssetKindGLB
			} else if core.IsSpatialBundleFile(req.USDZPath) {
				assetKind = core.WorldAssetKindBundle
				if scenes, sErr := core.InspectBundleScenes(req.USDZPath); sErr == nil && len(scenes) > 0 {
					assetScene = scenes[0]
				}
			} else {
				assetKind = core.WorldAssetKindUSDZ
			}
		}
	}
	return protocol.RoomInfo{
		RoomID:           req.RoomID,
		WorldID:          req.WorldID,
		Name:             req.Name,
		Visibility:       req.Visibility,
		InviteCode:       req.InviteCode,
		LayoutType:       req.LayoutType,
		RoundRadius:      req.RoundRadius,
		WorldType:        req.WorldType,
		WorldAssetHash:   req.WorldAssetHash,
		WorldAssetName:   assetName,
		WorldAssetKind:   assetKind,
		WorldAssetScene:  assetScene,
		WorldGlbHash:     req.WorldGlbHash,
		WorldRotationDeg: rotPtr,
		CoverHash:        req.CoverHash,
		Persistent:       !req.NonPersistent,
		MaxPlayers:       req.MaxPlayers,
	}, nil
}

// UpdateRoom updates an existing room (including Lobby #0 or custom rooms #1+) and persists rooms.json.
func (c *ServerController) UpdateRoom(req core.PersistentRoomConfig) (protocol.RoomInfo, error) {
	c.mu.Lock()
	coreSrv := c.coreSrv
	cfg := c.cfg
	c.mu.Unlock()

	if coreSrv != nil {
		info, err := coreSrv.UpdatePersistentRoom(req)
		if err != nil {
			return protocol.RoomInfo{}, err
		}
		c.refreshOfflineRooms()
		c.notify()
		return info, nil
	}

	req, err := c.prepareOfflineRoomConfig(cfg, req)
	if err != nil {
		return protocol.RoomInfo{}, err
	}
	existing, err := core.LoadPersistentRooms(cfg.RoomsConfigPath)
	if err != nil {
		return protocol.RoomInfo{}, err
	}
	if err := core.ValidateOfflineName(cfg.NamePolicyPath, moderation.Room, req.Name); err != nil {
		return protocol.RoomInfo{}, err
	}
	if req.MaxPlayers <= 0 || req.MaxPlayers > cfg.MaxPlayers {
		req.MaxPlayers = cfg.MaxPlayers
	}
	req.LayoutType = protocol.NormalizeRoomLayout(req.LayoutType)
	if req.RoundRadius <= 0 {
		req.RoundRadius = cfg.DefaultRoundRadius
	}
	req.RoundRadius = protocol.NormalizeRoundRadius(req.RoundRadius)

	replaced := false
	for i := range existing {
		if existing[i].RoomID == req.RoomID {
			existing[i] = req
			replaced = true
			break
		}
	}
	if !replaced {
		if req.RoomID == protocol.LobbyRoomID {
			existing = append(existing, req)
		} else {
			return protocol.RoomInfo{}, core.ErrRoomNotFound
		}
	}
	if err := core.SavePersistentRooms(cfg.RoomsConfigPath, existing); err != nil {
		return protocol.RoomInfo{}, err
	}
	c.refreshOfflineCacheStats()
	c.refreshOfflineRooms()
	c.notify()
	var rotPtr *[3]float32
	var assetName, assetKind, assetScene string
	if req.WorldType == protocol.WorldTypeUSD {
		rot := core.NormalizeWorldRotationDeg(req.WorldRotationDeg)
		rotPtr = &rot
		if strings.TrimSpace(req.USDZPath) != "" {
			assetName = filepath.Base(req.USDZPath)
			if core.IsGLBFile(req.USDZPath) {
				assetKind = core.WorldAssetKindGLB
			} else if core.IsSpatialBundleFile(req.USDZPath) {
				assetKind = core.WorldAssetKindBundle
				if scenes, sErr := core.InspectBundleScenes(req.USDZPath); sErr == nil && len(scenes) > 0 {
					assetScene = scenes[0]
				}
			} else {
				assetKind = core.WorldAssetKindUSDZ
			}
		}
	}
	return protocol.RoomInfo{
		RoomID:           req.RoomID,
		Name:             req.Name,
		LayoutType:       req.LayoutType,
		RoundRadius:      req.RoundRadius,
		WorldType:        req.WorldType,
		WorldAssetHash:   req.WorldAssetHash,
		WorldAssetName:   assetName,
		WorldAssetKind:   assetKind,
		WorldAssetScene:  assetScene,
		WorldGlbHash:     req.WorldGlbHash,
		WorldRotationDeg: rotPtr,
		CoverHash:        req.CoverHash,
		Persistent:       req.RoomID != protocol.LobbyRoomID,
		MaxPlayers:       req.MaxPlayers,
	}, nil
}

// DeleteRoom removes a custom room (#1+) and updates rooms.json.
func (c *ServerController) DeleteRoom(roomID uint32) error {
	if roomID == protocol.LobbyRoomID {
		return fmt.Errorf("不能删除公共大厅房间 #0")
	}
	c.mu.Lock()
	coreSrv := c.coreSrv
	cfg := c.cfg
	c.mu.Unlock()

	if coreSrv != nil {
		if err := coreSrv.DeletePersistentRoom(roomID); err != nil {
			return err
		}
		c.refreshOfflineRooms()
		c.notify()
		return nil
	}

	existing, err := core.LoadPersistentRooms(cfg.RoomsConfigPath)
	if err != nil {
		return err
	}
	filtered := make([]core.PersistentRoomConfig, 0, len(existing))
	found := false
	for _, r := range existing {
		if r.RoomID == roomID {
			found = true
			continue
		}
		filtered = append(filtered, r)
	}
	if !found {
		return core.ErrRoomNotFound
	}
	if err := core.SavePersistentRooms(cfg.RoomsConfigPath, filtered); err != nil {
		return err
	}
	c.refreshOfflineRooms()
	c.notify()
	return nil
}

func (c *ServerController) prepareOfflineRoomConfig(cfg core.Config, req core.PersistentRoomConfig) (core.PersistentRoomConfig, error) {
	if wid := strings.TrimSpace(req.WorldID); wid != "" && wid != protocol.BuiltInXRWorldID {
		if worlds, _, err := core.LoadWorldsConfig(cfg.WorldsConfigPath); err == nil {
			for _, w := range worlds {
				if w.WorldID == wid {
					req.WorldType = protocol.WorldTypeUSD
					if strings.TrimSpace(req.USDZPath) == "" && strings.TrimSpace(req.WorldAssetHash) == "" {
						req.USDZPath = w.USDZPath
						req.WorldAssetHash = w.WorldAssetHash
					}
					if strings.TrimSpace(req.GLBPath) == "" && strings.TrimSpace(req.WorldGlbHash) == "" {
						req.GLBPath = w.GLBPath
						req.WorldGlbHash = w.WorldGlbHash
					}
					if strings.TrimSpace(req.CoverPath) == "" && strings.TrimSpace(req.CoverHash) == "" {
						req.CoverPath = w.CoverPath
						req.CoverHash = w.CoverHash
					}
					if req.WorldRotationDeg == ([3]float32{}) {
						req.WorldRotationDeg = w.WorldRotationDeg
					}
					break
				}
			}
		}
	}
	req.WorldType = protocol.NormalizeRoomWorldType(req.WorldType)
	if req.WorldType == protocol.WorldTypeUSD {
		req.WorldRotationDeg = core.NormalizeWorldRotationDeg(req.WorldRotationDeg)
		ws, err := core.NewWorldStore(cfg.WorldCacheDir, cfg.MaxWorldBytes, nil)
		if err != nil {
			return req, err
		}
		if strings.TrimSpace(req.USDZPath) != "" {
			meta, err := ws.IndexLocalUSDZ(req.USDZPath)
			if err != nil {
				return req, err
			}
			req.WorldAssetHash = meta.BlobHash
		} else if !core.IsValidSHA256(strings.ToLower(strings.TrimSpace(req.WorldAssetHash))) {
			return req, core.ErrInvalidUSDZFile
		}
		// Index companion .glb (explicit GLBPath, else sibling <stem>.glb next to USDZPath)
		glbCandidate := strings.TrimSpace(req.GLBPath)
		if glbCandidate == "" {
			glbCandidate = core.FindExistingCompanionGLB(req.USDZPath)
		}
		if glbCandidate != "" {
			gMeta, err := ws.IndexLocalUSDZ(glbCandidate)
			if err != nil {
				return req, err
			}
			req.GLBPath = glbCandidate
			req.WorldGlbHash = gMeta.BlobHash
		}
	} else {
		req.USDZPath = ""
		req.GLBPath = ""
		req.WorldAssetHash = ""
		req.WorldGlbHash = ""
		req.WorldRotationDeg = [3]float32{}
	}

	if strings.TrimSpace(req.CoverPath) != "" {
		cs, err := core.NewCoverStore(cfg.CoverCacheDir, nil)
		if err != nil {
			return req, err
		}
		hash, _, _, err := cs.ImportFile(req.CoverPath)
		if err != nil {
			return req, err
		}
		req.CoverHash = hash
	}
	return req, nil
}

// PurgeUnusedAvatarCache deletes cached VRM blobs not currently used by any online player.
func (c *ServerController) PurgeUnusedAvatarCache() (int, int64, error) {
	c.mu.Lock()
	coreSrv := c.coreSrv
	cfg := c.cfg
	c.mu.Unlock()

	var removed int
	var freed int64
	if coreSrv != nil && coreSrv.AvatarStore() != nil {
		removed, freed = coreSrv.AvatarStore().PurgeUnused()
		cnt, bytes := coreSrv.AvatarStore().Stats()
		c.mu.Lock()
		c.cachedAvatarCount = cnt
		c.cachedAvatarBytes = bytes
		c.mu.Unlock()
	} else {
		store, err := core.NewAvatarStore(cfg.AvatarCacheDir, cfg.MaxAvatarBytes, cfg.MaxCacheBytes, nil, nil)
		if err != nil {
			return 0, 0, err
		}
		removed, freed = store.PurgeUnused()
		cnt, bytes := store.Stats()
		c.mu.Lock()
		c.cachedAvatarCount = cnt
		c.cachedAvatarBytes = bytes
		c.mu.Unlock()
	}

	c.appendLog(core.DebugEvent{
		Timestamp: time.Now(),
		Level:     core.LevelInfo,
		Category:  "avatar",
		Message:   fmt.Sprintf("manual cache purge removed %d unused models (freed %.2f MB)", removed, float64(freed)/(1024*1024)),
	})
	c.notify()
	return removed, freed, nil
}

func (c *ServerController) SetOnChange(fn func()) {
	c.mu.Lock()
	c.onChange = fn
	c.mu.Unlock()
}

func (c *ServerController) notify() {
	c.mu.Lock()
	fn := c.onChange
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (c *ServerController) appendLog(ev core.DebugEvent) {
	c.mu.Lock()
	if len(c.logs) >= maxLogEntries {
		copy(c.logs, c.logs[1:])
		c.logs[len(c.logs)-1] = ev
	} else {
		c.logs = append(c.logs, ev)
	}
	c.mu.Unlock()
}

func (c *ServerController) Start() error {
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return nil
	}
	cfg := c.cfg
	c.mu.Unlock()

	coreSrv := core.NewStandaloneServer(cfg)
	subID, evCh := coreSrv.SubscribeEvents()
	builtinDir := builtinworlds.DefaultExtractRoot(cfg.WorldCacheDir)
	if prepared, bErr := builtinworlds.RegisterAll(coreSrv, builtinDir, cfg.MaxPlayers); bErr != nil {
		c.appendLog(core.DebugEvent{
			Timestamp: time.Now(),
			Level:     core.LevelWarn,
			Category:  "world",
			Message:   fmt.Sprintf("register built-in worlds warning: %v", bErr),
		})
	} else if len(prepared) > 0 {
		names := make([]string, 0, len(prepared))
		for _, w := range prepared {
			names = append(names, w.DisplayName)
		}
		c.appendLog(core.DebugEvent{
			Timestamp: time.Now(),
			Level:     core.LevelInfo,
			Category:  "world",
			Message:   fmt.Sprintf("built-in worlds ready (%d): %s", len(prepared), strings.Join(names, ", ")),
		})
		c.refreshOfflineWorlds()
		c.refreshOfflineRooms()
	}
	gw := transport.NewServer(coreSrv)

	runCtx, runCancel := context.WithCancel(context.Background())
	if err := gw.Start(runCtx); err != nil {
		runCancel()
		coreSrv.UnsubscribeEvents(subID)
		c.mu.Lock()
		c.lastError = err.Error()
		c.mu.Unlock()
		c.appendLog(core.DebugEvent{
			Timestamp: time.Now(),
			Level:     core.LevelError,
			Category:  "host",
			Message:   fmt.Sprintf("failed to start server: %v", err),
		})
		c.notify()
		return err
	}

	lanAddrs := detectLANAddresses(gw.Addr(), cfg.ListenAddr)

	c.mu.Lock()
	c.coreSrv = coreSrv
	c.gw = gw
	c.runCancel = runCancel
	c.subID = subID
	c.running = true
	c.boundAddr = gw.Addr()
	c.lanAddresses = lanAddrs
	c.lastError = ""
	c.prevSampleAt = time.Now()
	c.prevRxPkts, c.prevTxPkts, c.prevRxBytes, c.prevTxBytes = 0, 0, 0, 0
	c.rxPktsSec, c.txPktsSec, c.rxKBSec, c.txKBSec = 0, 0, 0, 0
	c.mu.Unlock()

	go func() {
		for ev := range evCh {
			c.appendLog(ev)
			c.notify()
		}
	}()

	c.appendLog(core.DebugEvent{
		Timestamp: time.Now(),
		Level:     core.LevelInfo,
		Category:  "host",
		Message:   fmt.Sprintf("HTTP + WebSocket listening on %s (USD worlds enabled)", gw.Addr()),
	})
	c.notify()
	return nil
}

func (c *ServerController) Stop() error {
	c.mu.Lock()
	if !c.running {
		c.mu.Unlock()
		return nil
	}
	gw := c.gw
	coreSrv := c.coreSrv
	subID := c.subID
	cancel := c.runCancel
	c.running = false
	c.gw = nil
	c.coreSrv = nil
	c.runCancel = nil
	c.boundAddr = ""
	c.rxPktsSec, c.txPktsSec, c.rxKBSec, c.txKBSec = 0, 0, 0, 0
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var err error
	if gw != nil {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 4*time.Second)
		err = gw.Stop(stopCtx)
		stopCancel()
	}
	if coreSrv != nil {
		coreSrv.UnsubscribeEvents(subID)
	}
	c.refreshOfflineCacheStats()
	c.refreshOfflineWorlds()
	c.refreshOfflineRooms()

	c.appendLog(core.DebugEvent{
		Timestamp: time.Now(),
		Level:     core.LevelInfo,
		Category:  "host",
		Message:   "server stopped",
	})
	c.notify()
	return err
}

func (c *ServerController) SaveConfig(cfg core.Config) error {
	c.mu.Lock()
	prevRoomsPath := c.cfg.RoomsConfigPath
	prevWorldsPath := c.cfg.WorldsConfigPath
	c.mu.Unlock()

	if strings.TrimSpace(cfg.RoomsConfigPath) == "" {
		cfg.RoomsConfigPath = prevRoomsPath
	}
	if strings.TrimSpace(cfg.WorldsConfigPath) == "" {
		cfg.WorldsConfigPath = prevWorldsPath
	}
	resolveStandalonePaths(c.configPath, &cfg)

	if err := core.SaveConfig(c.configPath, cfg); err != nil {
		c.mu.Lock()
		c.lastError = err.Error()
		c.mu.Unlock()
		c.notify()
		return err
	}
	lanAddrs := detectLANAddresses("", cfg.ListenAddr)
	c.mu.Lock()
	c.cfg = cfg
	server := c.coreSrv
	gateway := c.gw
	if !c.running {
		c.lanAddresses = lanAddrs
	}
	c.lastError = ""
	c.mu.Unlock()
	if gateway != nil {
		gateway.SetUplinkMbps(cfg.UplinkMbps)
	}
	if server != nil {
		server.SetAnnouncement(cfg.Announcement)
	}
	c.appendLog(core.DebugEvent{
		Timestamp: time.Now(),
		Level:     core.LevelInfo,
		Category:  "config",
		Message:   fmt.Sprintf("saved config to %s", c.configPath),
	})
	c.notify()
	return nil
}

// SetPlayerAdmin grants or revokes administrator permissions for uuid, persists config.json,
// and applies the permission change live to the running server without reconnecting.
func (c *ServerController) SetPlayerAdmin(uuid string, isAdmin bool) error {
	norm := protocol.NormalizeUUID(uuid)
	if norm == "" {
		return fmt.Errorf("invalid player uuid")
	}

	c.mu.Lock()
	cfg := c.cfg
	filtered := make([]string, 0, len(cfg.AdminUUIDs)+1)
	for _, u := range cfg.AdminUUIDs {
		nu := protocol.NormalizeUUID(u)
		if nu == "" || nu == norm {
			continue
		}
		filtered = append(filtered, nu)
	}
	if isAdmin {
		filtered = append(filtered, norm)
	}
	cfg.AdminUUIDs = filtered
	cfg.Normalize()
	coreSrv := c.coreSrv
	c.cfg = cfg
	c.mu.Unlock()

	if err := core.SaveConfig(c.configPath, cfg); err != nil {
		return err
	}
	if coreSrv != nil {
		coreSrv.SetAdmin(norm, isAdmin)
	}
	action := "取消管理员"
	if isAdmin {
		action = "设为管理员"
	}
	c.appendLog(core.DebugEvent{
		Timestamp: time.Now(),
		Level:     core.LevelInfo,
		Category:  "auth",
		Message:   fmt.Sprintf("%s: uuid=%s", action, norm),
	})
	c.notify()
	return nil
}

func (c *ServerController) Restart(newCfg *core.Config) error {
	if newCfg != nil {
		if err := c.SaveConfig(*newCfg); err != nil {
			return err
		}
	}
	_ = c.Stop()
	return c.Start()
}

func (c *ServerController) ClearLogs() {
	c.mu.Lock()
	c.logs = c.logs[:0]
	c.mu.Unlock()
	c.notify()
}

func (c *ServerController) Close() {
	select {
	case <-c.tickerStop:
	default:
		close(c.tickerStop)
	}
	_ = c.Stop()
}

func (c *ServerController) Snapshot() DashboardSnapshot {
	c.mu.Lock()
	gateway := c.gw
	running := c.running
	coreSrv := c.coreSrv
	cfg := c.cfg
	boundAddr := c.boundAddr
	lanAddrs := c.lanAddresses
	lastError := c.lastError
	rxP, txP, rxKB, txKB := c.rxPktsSec, c.txPktsSec, c.rxKBSec, c.txKBSec
	logsCopy := make([]core.DebugEvent, len(c.logs))
	copy(logsCopy, c.logs)
	offlineRoomsCopy := append([]core.PersistentRoomConfig(nil), c.offlineRooms...)
	offlineWorldsCopy := append([]core.WorldConfig(nil), c.offlineWorlds...)
	c.mu.Unlock()

	snap := DashboardSnapshot{
		Running:          running,
		ConfigPath:       c.configPath,
		RoomsConfigPath:  cfg.RoomsConfigPath,
		WorldsConfigPath: cfg.WorldsConfigPath,
		Config:           cfg,
		BoundAddr:        boundAddr,
		LANAddresses:     lanAddrs,
		PersistentRooms:  offlineRoomsCopy,
		RxPktsPerSec:     rxP,
		TxPktsPerSec:     txP,
		RxKBPerSec:       rxKB,
		TxKBPerSec:       txKB,
		Logs:             logsCopy,
		LastError:        lastError,
	}

	if gateway != nil {
		snap.DownloadMbps = gateway.DownloadBudgetMbps()
	}
	if coreSrv != nil {
		snap.Status = coreSrv.GetStatus()
		snap.Worlds = coreSrv.ListWorlds()
		snap.Rooms = coreSrv.ListRooms()
		snap.SocialPlayers = coreSrv.ListSocialPlayers()
		if store := coreSrv.AvatarStore(); store != nil {
			snap.AvatarCount, snap.AvatarBytes = store.Stats()
		}
		if ws := coreSrv.WorldStore(); ws != nil {
			snap.WorldCount, snap.WorldBytes = ws.Stats()
		}
	} else {
		c.mu.Lock()
		snap.AvatarCount = c.cachedAvatarCount
		snap.AvatarBytes = c.cachedAvatarBytes
		snap.WorldCount = c.cachedWorldCount
		snap.WorldBytes = c.cachedWorldBytes
		c.mu.Unlock()
		snap.Rooms = buildOfflineRoomSnapshots(cfg, offlineRoomsCopy, offlineWorldsCopy)
		snap.Worlds = buildOfflineWorldSnapshots(cfg, offlineWorldsCopy, snap.Rooms)
	}
	return snap
}

func buildOfflineWorldSnapshots(cfg core.Config, persisted []core.WorldConfig, rooms []core.RoomSnapshot) []core.WorldSnapshot {
	type counts struct {
		total, pub, priv, players int
	}
	byWorld := make(map[string]*counts)
	for _, rm := range rooms {
		wid := rm.WorldID
		if wid == "" {
			wid = protocol.BuiltInXRWorldID
		}
		c := byWorld[wid]
		if c == nil {
			c = &counts{}
			byWorld[wid] = c
		}
		c.total++
		if rm.Visibility.IsPrivate() {
			c.priv++
		} else {
			c.pub++
		}
		c.players += len(rm.Players)
	}

	xrEntry := core.BuiltInXRWorldEntry(cfg.MaxPlayers, cfg.DefaultRoomLayout, cfg.DefaultRoundRadius)
	xrCounts := byWorld[protocol.BuiltInXRWorldID]
	var xrSnap core.WorldSnapshot
	if xrCounts != nil {
		xrSnap = xrEntry.Snapshot(xrCounts.total, xrCounts.pub, xrCounts.priv, xrCounts.players)
	} else {
		xrSnap = xrEntry.Snapshot(1, 1, 0, 0)
	}
	out := make([]core.WorldSnapshot, 0, len(persisted)+1)
	out = append(out, xrSnap)

	for _, wc := range persisted {
		if wc.WorldID == "" || wc.WorldID == protocol.BuiltInXRWorldID {
			continue
		}
		var coverURL string
		if wc.CoverHash != "" {
			coverURL = "/api/v1/covers/" + wc.CoverHash
		}
		assetName := ""
		assetKind := ""
		if strings.TrimSpace(wc.USDZPath) != "" {
			assetName = filepath.Base(wc.USDZPath)
			if core.IsGLBFile(wc.USDZPath) {
				assetKind = core.WorldAssetKindGLB
			} else if core.IsSpatialBundleFile(wc.USDZPath) {
				assetKind = core.WorldAssetKindBundle
			} else {
				assetKind = core.WorldAssetKindUSDZ
			}
		}
		c := byWorld[wc.WorldID]
		ws := core.WorldSnapshot{
			WorldID:                  wc.WorldID,
			Name:                     wc.Name,
			Description:              wc.Description,
			WorldType:                protocol.WorldTypeUSD,
			IsBuiltInDemo:            wc.IsBuiltInDemo,
			AutoCreatePersistentRoom: wc.AutoCreatePersistentRoom,
			DefaultMaxPlayers:        wc.DefaultMaxPlayers,
			DefaultLayoutType:        protocol.NormalizeRoomLayout(wc.DefaultLayoutType),
			DefaultRoundRadius:       protocol.NormalizeRoundRadius(wc.DefaultRoundRadius),
			WorldAssetHash:           wc.WorldAssetHash,
			WorldAssetName:           assetName,
			WorldAssetKind:           assetKind,
			WorldGlbHash:             wc.WorldGlbHash,
			WorldRotationDeg:         core.NormalizeWorldRotationDeg(wc.WorldRotationDeg),
			USDZPath:                 wc.USDZPath,
			GLBPath:                  wc.GLBPath,
			CoverHash:                wc.CoverHash,
			CoverPath:                wc.CoverPath,
			CoverURL:                 coverURL,
			Order:                    wc.Order,
		}
		if c != nil {
			ws.TotalRoomCount = c.total
			ws.PublicRoomCount = c.pub
			ws.PrivateRoomCount = c.priv
			ws.OnlinePlayerCount = c.players
		}
		out = append(out, ws)
	}
	return out
}

func buildOfflineRoomSnapshots(cfg core.Config, persisted []core.PersistentRoomConfig, worlds []core.WorldConfig) []core.RoomSnapshot {
	worldNames := map[string]string{
		protocol.BuiltInXRWorldID: protocol.BuiltInXRWorldName,
	}
	for _, w := range worlds {
		if w.WorldID != "" {
			worldNames[w.WorldID] = w.Name
		}
	}
	byID := make(map[uint32]core.RoomSnapshot, len(persisted)+1)
	byID[protocol.LobbyRoomID] = core.RoomSnapshot{
		RoomID:      protocol.LobbyRoomID,
		WorldID:     protocol.BuiltInXRWorldID,
		WorldName:   protocol.BuiltInXRWorldName,
		Name:        protocol.LobbyRoomName,
		Visibility:  protocol.RoomVisibilityPublic,
		LayoutType:  cfg.DefaultRoomLayout,
		RoundRadius: cfg.DefaultRoundRadius,
		WorldType:   protocol.WorldTypeDefault,
		MaxPlayers:  cfg.MaxPlayers,
	}
	for _, rc := range persisted {
		maxP := rc.MaxPlayers
		if maxP <= 0 {
			maxP = cfg.MaxPlayers
		}
		var coverURL string
		if rc.CoverHash != "" {
			coverURL = "/api/v1/covers/" + rc.CoverHash
		}
		assetKind := ""
		if strings.HasSuffix(strings.ToLower(strings.TrimSpace(rc.USDZPath)), ".bundle") {
			assetKind = core.WorldAssetKindBundle
		} else if core.IsGLBFile(rc.USDZPath) {
			assetKind = core.WorldAssetKindGLB
		} else if strings.TrimSpace(rc.USDZPath) != "" {
			assetKind = core.WorldAssetKindUSDZ
		}
		wid := strings.TrimSpace(rc.WorldID)
		if wid == "" {
			wid = protocol.BuiltInXRWorldID
		}
		wname := worldNames[wid]
		if wname == "" && wid == protocol.BuiltInXRWorldID {
			wname = protocol.BuiltInXRWorldName
		}
		byID[rc.RoomID] = core.RoomSnapshot{
			RoomID:           rc.RoomID,
			WorldID:          wid,
			WorldName:        wname,
			Name:             rc.Name,
			Visibility:       protocol.NormalizeRoomVisibility(rc.Visibility),
			InviteCode:       rc.InviteCode,
			CreatorUUID:      rc.CreatorUUID,
			CreatorName:      rc.CreatorName,
			LayoutType:       protocol.NormalizeRoomLayout(rc.LayoutType),
			RoundRadius:      protocol.NormalizeRoundRadius(rc.RoundRadius),
			WorldType:        protocol.NormalizeRoomWorldType(rc.WorldType),
			WorldAssetHash:   rc.WorldAssetHash,
			WorldAssetName:   filepath.Base(rc.USDZPath),
			WorldAssetKind:   assetKind,
			WorldGlbHash:     rc.WorldGlbHash,
			WorldRotationDeg: core.NormalizeWorldRotationDeg(rc.WorldRotationDeg),
			USDZPath:         rc.USDZPath,
			GLBPath:          rc.GLBPath,
			CoverHash:        rc.CoverHash,
			CoverPath:        rc.CoverPath,
			CoverURL:         coverURL,
			Persistent:       rc.RoomID != protocol.LobbyRoomID,
			IsBuiltInDemo:    rc.IsBuiltInDemo,
			MaxPlayers:       maxP,
		}
	}
	out := make([]core.RoomSnapshot, 0, len(byID))
	for _, r := range byID {
		if r.USDZPath == "" {
			r.WorldAssetName = ""
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RoomID < out[j].RoomID })
	return out
}

func (c *ServerController) metricsLoop() {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.tickerStop:
			return
		case now := <-ticker.C:
			c.mu.Lock()
			if !c.running || c.coreSrv == nil {
				c.mu.Unlock()
				continue
			}
			st := c.coreSrv.GetStatus()
			elapsed := now.Sub(c.prevSampleAt).Seconds()
			if elapsed > 0.1 {
				c.rxPktsSec = float64(st.RxPackets-c.prevRxPkts) / elapsed
				c.txPktsSec = float64(st.TxPackets-c.prevTxPkts) / elapsed
				c.rxKBSec = float64(st.RxBytes-c.prevRxBytes) / 1024.0 / elapsed
				c.txKBSec = float64(st.TxBytes-c.prevTxBytes) / 1024.0 / elapsed
				c.prevSampleAt = now
				c.prevRxPkts = st.RxPackets
				c.prevTxPkts = st.TxPackets
				c.prevRxBytes = st.RxBytes
				c.prevTxBytes = st.TxBytes
			}
			c.mu.Unlock()
			c.notify()
		}
	}
}

func detectLANAddresses(boundAddr, fallbackListen string) []string {
	addr := boundAddr
	if addr == "" {
		addr = fallbackListen
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		port = "25545"
	}

	var out []string
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				if ipNet, ok := a.(*net.IPNet); ok {
					if ip4 := ipNet.IP.To4(); ip4 != nil {
						out = append(out, fmt.Sprintf("%s:%s", ip4.String(), port))
					}
				}
			}
		}
	}
	out = append(out, fmt.Sprintf("127.0.0.1:%s", port))
	return out
}
