package desktop

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	clientcore "vrmlanserver/src/client/core"
	servercore "vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

// EmbeddedServerStatus describes the live state of the client's built-in VRM server.
type EmbeddedServerStatus struct {
	Running          bool                            `json:"running"`
	BoundAddr        string                          `json:"boundAddr,omitempty"`
	Port             int                             `json:"port"`
	LANAddresses     []string                        `json:"lanAddresses"`
	OnlinePlayers    int                             `json:"onlinePlayers"`
	RoomCount        int                             `json:"roomCount"`
	DiskCacheCount   int                             `json:"diskCacheCount"`
	DiskCacheBytes   int64                           `json:"diskCacheBytes"`
	SharedPlainCount int                             `json:"sharedPlainCount"`
	Config           clientcore.EmbeddedServerConfig `json:"config"`
	LastError        string                          `json:"lastError,omitempty"`
}

// EmbeddedDemoWorldSpec describes an optional built-in USD demo world room registered on the embedded server.
type EmbeddedDemoWorldSpec struct {
	Name       string `json:"name"`
	USDZPath   string `json:"usdzPath"`
	GLBPath    string `json:"glbPath"`
	CoverPath  string `json:"coverPath"`
	MaxPlayers int    `json:"maxPlayers,omitempty"`
	LayoutType int    `json:"layoutType,omitempty"`
}

// LocalRoomCreateRequest extends protocol.RoomCreateRequest with local-only embedded server fields
// (world binding, visibility, USDZ/Bundle/GLB world assets, room cover image, world Euler rotation, and persistence flag).
type LocalRoomCreateRequest struct {
	WorldID          string                   `json:"worldId,omitempty"`
	Name             string                   `json:"name"`
	Visibility       protocol.RoomVisibility  `json:"visibility,omitempty"`
	CreatorUUID      string                   `json:"creatorUuid,omitempty"`
	CreatorName      string                   `json:"creatorName,omitempty"`
	MaxPlayers       int                      `json:"maxPlayers,omitempty"`
	LayoutType       *protocol.RoomLayoutType `json:"layoutType,omitempty"`
	RoundRadius      *float32                 `json:"roundRadius,omitempty"`
	WorldType        *protocol.RoomWorldType  `json:"worldType,omitempty"`
	Persistent       bool                     `json:"persistent,omitempty"`
	USDZPath         string                   `json:"usdzPath,omitempty"`
	WorldAssetHash   string                   `json:"worldAssetHash,omitempty"`
	GLBPath          string                   `json:"glbPath,omitempty"`
	WorldGlbHash     string                   `json:"worldGlbHash,omitempty"`
	ClearGLB         bool                     `json:"clearGlb,omitempty"`
	CoverPath        string                   `json:"coverPath,omitempty"`
	CoverHash        string                   `json:"coverHash,omitempty"`
	WorldRotationDeg [3]float32               `json:"worldRotationDeg,omitempty"`
}

// LocalWorldUpsertRequest describes a create/update world request accepted by /bridge/servers/{id}/worlds.
// On __embedded__, local file paths are indexed directly; on remote servers (admin), local paths are
// streamed via HTTP /api/v1/admin/world-assets & /covers before calling WS world_create/world_update.
type LocalWorldUpsertRequest struct {
	WorldID                  string                   `json:"worldId,omitempty"`
	Name                     string                   `json:"name"`
	Description              string                   `json:"description,omitempty"`
	AutoCreatePersistentRoom *bool                    `json:"autoCreatePersistentRoom,omitempty"`
	DefaultMaxPlayers        int                      `json:"defaultMaxPlayers,omitempty"`
	DefaultLayoutType        *protocol.RoomLayoutType `json:"defaultLayoutType,omitempty"`
	DefaultRoundRadius       *float32                 `json:"defaultRoundRadius,omitempty"`
	USDZPath                 string                   `json:"usdzPath,omitempty"`
	GLBPath                  string                   `json:"glbPath,omitempty"`
	CoverPath                string                   `json:"coverPath,omitempty"`
	WorldAssetHash           string                   `json:"worldAssetHash,omitempty"`
	WorldGlbHash             string                   `json:"worldGlbHash,omitempty"`
	CoverHash                string                   `json:"coverHash,omitempty"`
	ClearGLB                 bool                     `json:"clearGlb,omitempty"`
	ClearCover               bool                     `json:"clearCover,omitempty"`
	WorldRotationDeg         *[3]float32              `json:"worldRotationDeg,omitempty"`
}

// LocalRoomUpdateRequest describes a client room edit payload for PUT /bridge/servers/{id}/rooms/{roomId},
// distinguishing omitted cover fields (preserve existing cover) from explicit empty strings (clear cover on __embedded__).
type LocalRoomUpdateRequest struct {
	Name           string                   `json:"name"`
	Visibility     *protocol.RoomVisibility `json:"visibility,omitempty"`
	MaxPlayers     int                      `json:"maxPlayers,omitempty"`
	LayoutType     *protocol.RoomLayoutType `json:"layoutType,omitempty"`
	RoundRadius    *float32                 `json:"roundRadius,omitempty"`
	WorldType      *protocol.RoomWorldType  `json:"worldType,omitempty"`
	USDZPath       string                   `json:"usdzPath,omitempty"`
	WorldAssetHash string                   `json:"worldAssetHash,omitempty"`
	GLBPath        string                   `json:"glbPath,omitempty"`
	WorldGlbHash   string                   `json:"worldGlbHash,omitempty"`
	CoverPath      *string                  `json:"coverPath,omitempty"`
	CoverHash      *string                  `json:"coverHash,omitempty"`
}

// embeddedServerHost embeds server/core + transport inside the desktop client process
// and shares the local client's AvatarCache so local models never create duplicate disk copies.
type embeddedServerHost struct {
	mu           sync.Mutex
	avatarCache  *clientcore.AvatarCache
	cacheDir     string
	cfg          clientcore.EmbeddedServerConfig
	extraPathsFn func() []string
	demoWorld    *EmbeddedDemoWorldSpec

	coreSrv      *servercore.Server
	gw           *transport.Server
	cancel       context.CancelFunc
	running      bool
	boundAddr    string
	lanAddresses []string
	lastError    string
}

func newEmbeddedServerHost(avatarCache *clientcore.AvatarCache, cacheDir string, cfg clientcore.EmbeddedServerConfig, extraPathsFn func() []string) *embeddedServerHost {
	cfg.Normalize()
	if cacheDir == "" {
		cacheDir = filepath.Join(".", "cache", "embedded_server_avatars")
	}
	return &embeddedServerHost{
		avatarCache:  avatarCache,
		cacheDir:     cacheDir,
		cfg:          cfg,
		extraPathsFn: extraPathsFn,
	}
}

func (e *embeddedServerHost) SetConfig(cfg clientcore.EmbeddedServerConfig) {
	cfg.Normalize()
	e.mu.Lock()
	e.cfg = cfg
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if coreSrv != nil {
		coreSrv.SetAdminPassword(cfg.AdminPassword)
	}
}

func (e *embeddedServerHost) Start(cfg clientcore.EmbeddedServerConfig, hostUUID string) (EmbeddedServerStatus, error) {
	cfg.Normalize()
	_ = e.Stop()

	if e.avatarCache != nil {
		_ = e.avatarCache.EnableConvergentIndex()
		if e.extraPathsFn != nil {
			for _, p := range e.extraPathsFn() {
				if p != "" {
					_, _, _ = e.avatarCache.IndexLocalFile(p)
				}
			}
		}
	}

	srvCfg := servercore.DefaultConfig()
	srvCfg.EnableUSDWorlds = true
	srvCfg.ServerName = cfg.ServerName
	srvCfg.ListenAddr = fmt.Sprintf(":%d", cfg.Port)
	srvCfg.MaxPlayers = cfg.MaxPlayers
	srvCfg.DefaultRoomLayout = cfg.DefaultRoomLayout
	srvCfg.RoomPassword = cfg.RoomPassword
	srvCfg.AdminPassword = cfg.AdminPassword
	srvCfg.VoiceMaxDistance = cfg.VoiceMaxDistance
	srvCfg.EnableLANDiscovery = cfg.EnableLANDiscovery
	srvCfg.AvatarCacheTTLDays = cfg.AvatarCacheTTLDays
	if normHost := protocol.NormalizeUUID(hostUUID); normHost != "" {
		srvCfg.AdminUUIDs = []string{normHost}
	}
	srvCfg.AvatarCacheDir = e.cacheDir
	cacheParent := filepath.Dir(filepath.Clean(e.cacheDir))
	srvCfg.WorldCacheDir = filepath.Join(cacheParent, "embedded_server_worlds")
	srvCfg.CoverCacheDir = filepath.Join(cacheParent, "embedded_server_covers")
	srvCfg.WorldsConfigPath = filepath.Join(cacheParent, "embedded_worlds.json")
	srvCfg.Normalize()

	coreSrv := servercore.NewServer(srvCfg)
	if e.avatarCache != nil {
		coreSrv.SetAvatarPlainProvider(e.avatarCache)
		if store := coreSrv.AvatarStore(); store != nil {
			store.PurgeCoveredByPlainProvider()
			e.avatarCache.SetOnBlobIndexed(func(blobHash string) {
				store.RemoveCachedBlob(blobHash)
			})
		}
	}

	e.mu.Lock()
	var demoSpec *EmbeddedDemoWorldSpec
	if e.demoWorld != nil {
		cp := *e.demoWorld
		demoSpec = &cp
	}
	e.mu.Unlock()
	if demoSpec != nil && demoSpec.USDZPath != "" {
		if st, statErr := os.Stat(demoSpec.USDZPath); statErr == nil && !st.IsDir() {
			if err := e.registerDemoWorld(coreSrv, *demoSpec, cfg.MaxPlayers); err != nil {
				fmt.Fprintf(os.Stderr, "register embedded demo world failed: %v\n", err)
			}
		}
	}

	gw := transport.NewServer(coreSrv)
	ctx, cancel := context.WithCancel(context.Background())
	if err := gw.Start(ctx); err != nil {
		cancel()
		if e.avatarCache != nil {
			e.avatarCache.SetOnBlobIndexed(nil)
		}
		e.mu.Lock()
		e.cfg = cfg
		e.lastError = err.Error()
		e.mu.Unlock()
		return e.Status(), err
	}

	lanAddrs := detectEmbeddedLANAddresses(gw.Addr(), cfg.Port)

	e.mu.Lock()
	e.cfg = cfg
	e.coreSrv = coreSrv
	e.gw = gw
	e.cancel = cancel
	e.running = true
	e.boundAddr = gw.Addr()
	e.lanAddresses = lanAddrs
	e.lastError = ""
	e.mu.Unlock()

	return e.Status(), nil
}

func (e *embeddedServerHost) Stop() error {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return nil
	}
	gw := e.gw
	cancel := e.cancel
	avatarCache := e.avatarCache
	e.running = false
	e.gw = nil
	e.coreSrv = nil
	e.cancel = nil
	e.boundAddr = ""
	e.lanAddresses = nil
	e.lastError = ""
	e.mu.Unlock()

	if avatarCache != nil {
		avatarCache.SetOnBlobIndexed(nil)
	}
	if cancel != nil {
		cancel()
	}
	if gw != nil {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer stopCancel()
		return gw.Stop(stopCtx)
	}
	return nil
}

// EnsureHostAdmin grants admin directly to playerUUID on the running embedded server.
func (e *embeddedServerHost) EnsureHostAdmin(playerUUID string) {
	normUUID := protocol.NormalizeUUID(playerUUID)
	if normUUID == "" {
		return
	}
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return
	}
	coreSrv.SetAdmin(normUUID, true)
}

// EnsureHostAdminForTarget grants admin to the local host client's active player UUID
// when joining this embedded server via loopback.
func (e *embeddedServerHost) EnsureHostAdminForTarget(serverAddr, playerUUID string) {
	normUUID := protocol.NormalizeUUID(playerUUID)
	if normUUID == "" {
		return
	}
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	port := e.cfg.Port
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return
	}

	clean := strings.TrimSpace(serverAddr)
	clean = strings.TrimPrefix(clean, "http://")
	clean = strings.TrimPrefix(clean, "https://")
	clean = strings.TrimPrefix(clean, "ws://")
	clean = strings.TrimPrefix(clean, "wss://")
	host, portStr, err := net.SplitHostPort(clean)
	if err != nil {
		return
	}
	pNum, err := strconv.Atoi(portStr)
	if err != nil || pNum != port {
		return
	}
	hLower := strings.ToLower(strings.Trim(host, "[]"))
	if hLower == "127.0.0.1" || hLower == "localhost" || hLower == "::1" {
		coreSrv.SetAdmin(normUUID, true)
	}
}

func (e *embeddedServerHost) Status() EmbeddedServerStatus {
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	cfg := e.cfg
	boundAddr := e.boundAddr
	lanAddrs := append([]string(nil), e.lanAddresses...)
	lastError := e.lastError
	e.mu.Unlock()

	st := EmbeddedServerStatus{
		Running:      running,
		BoundAddr:    boundAddr,
		Port:         cfg.Port,
		LANAddresses: lanAddrs,
		Config:       cfg,
		LastError:    lastError,
	}
	if e.avatarCache != nil {
		st.SharedPlainCount = e.avatarCache.SharedPlainCount()
	}
	if coreSrv != nil {
		srvStatus := coreSrv.GetStatus()
		st.OnlinePlayers = srvStatus.OnlinePlayers
		st.RoomCount = srvStatus.RoomCount
		if store := coreSrv.AvatarStore(); store != nil {
			st.DiskCacheCount, st.DiskCacheBytes = store.Stats()
		}
	}
	return st
}

// SetDemoWorld saves the built-in demo world spec and registers it immediately if the embedded server is running.
func (e *embeddedServerHost) SetDemoWorld(spec EmbeddedDemoWorldSpec) (EmbeddedServerStatus, error) {
	spec.Name = strings.TrimSpace(spec.Name)
	if spec.Name == "" {
		spec.Name = "春季教室 (演示)"
	}
	spec.USDZPath = strings.TrimSpace(spec.USDZPath)
	spec.GLBPath = strings.TrimSpace(spec.GLBPath)
	spec.CoverPath = strings.TrimSpace(spec.CoverPath)

	e.mu.Lock()
	cp := spec
	e.demoWorld = &cp
	running := e.running
	coreSrv := e.coreSrv
	maxPlayers := e.cfg.MaxPlayers
	e.mu.Unlock()

	if running && coreSrv != nil && spec.USDZPath != "" {
		if err := e.registerDemoWorld(coreSrv, spec, maxPlayers); err != nil {
			return e.Status(), err
		}
	}
	return e.Status(), nil
}

func (e *embeddedServerHost) registerDemoWorld(coreSrv *servercore.Server, spec EmbeddedDemoWorldSpec, fallbackMaxPlayers int) error {
	roomName := strings.TrimSpace(spec.Name)
	if roomName == "" {
		roomName = "春季教室 (演示)"
	}
	for _, r := range coreSrv.ListRooms() {
		if r.WorldType == protocol.WorldTypeUSD && strings.EqualFold(strings.TrimSpace(r.Name), roomName) {
			if !r.IsBuiltInDemo {
				coreSrv.MarkRoomBuiltInDemo(r.RoomID, true)
			}
			return nil
		}
	}
	preferredWID := protocol.BuiltInDemoWorldID
	if existing, exists := coreSrv.GetWorldSnapshot(preferredWID); exists {
		if strings.EqualFold(strings.TrimSpace(existing.Name), roomName) {
			return nil
		}
		preferredWID = ""
	}
	maxP := spec.MaxPlayers
	if maxP <= 0 {
		maxP = fallbackMaxPlayers
	}
	_, err := coreSrv.CreateWorld(servercore.WorldConfig{
		WorldID:                  preferredWID,
		Name:                     roomName,
		Description:              "内置演示世界（支持 PICO 与 Godot 端体验）",
		WorldType:                protocol.WorldTypeUSD,
		IsBuiltInDemo:            true,
		AutoCreatePersistentRoom: true,
		DefaultMaxPlayers:        maxP,
		DefaultLayoutType:        protocol.NormalizeRoomLayout(protocol.RoomLayoutType(spec.LayoutType)),
		USDZPath:                 spec.USDZPath,
		GLBPath:                  spec.GLBPath,
		CoverPath:                spec.CoverPath,
	})
	return err
}

func (e *embeddedServerHost) ListLocalWorlds() ([]servercore.WorldSnapshot, error) {
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return nil, fmt.Errorf("本地内置服务器未启动")
	}
	return coreSrv.ListWorlds(), nil
}

func (e *embeddedServerHost) CreateLocalWorld(req LocalWorldUpsertRequest) (servercore.WorldSnapshot, error) {
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	defLayout := e.cfg.DefaultRoomLayout
	defMax := e.cfg.MaxPlayers
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return servercore.WorldSnapshot{}, fmt.Errorf("本地内置服务器未启动")
	}
	autoRoom := true
	if req.AutoCreatePersistentRoom != nil {
		autoRoom = *req.AutoCreatePersistentRoom
	}
	lay := defLayout
	if req.DefaultLayoutType != nil {
		lay = protocol.NormalizeRoomLayout(*req.DefaultLayoutType)
	}
	var radius float32
	if req.DefaultRoundRadius != nil && *req.DefaultRoundRadius > 0 {
		radius = *req.DefaultRoundRadius
	}
	maxP := req.DefaultMaxPlayers
	if maxP <= 0 {
		maxP = defMax
	}
	var rot [3]float32
	if req.WorldRotationDeg != nil {
		rot = *req.WorldRotationDeg
	}
	return coreSrv.CreateWorld(servercore.WorldConfig{
		WorldID:                  strings.TrimSpace(req.WorldID),
		Name:                     strings.TrimSpace(req.Name),
		Description:              strings.TrimSpace(req.Description),
		WorldType:                protocol.WorldTypeUSD,
		AutoCreatePersistentRoom: autoRoom,
		DefaultMaxPlayers:        maxP,
		DefaultLayoutType:        lay,
		DefaultRoundRadius:       radius,
		USDZPath:                 strings.TrimSpace(req.USDZPath),
		GLBPath:                  strings.TrimSpace(req.GLBPath),
		CoverPath:                strings.TrimSpace(req.CoverPath),
		WorldAssetHash:           strings.TrimSpace(req.WorldAssetHash),
		WorldGlbHash:             strings.TrimSpace(req.WorldGlbHash),
		CoverHash:                strings.TrimSpace(req.CoverHash),
		WorldRotationDeg:         rot,
		DisableCompanionAutoGLB:  req.ClearGLB,
	})
}

func (e *embeddedServerHost) UpdateLocalWorld(worldID string, req LocalWorldUpsertRequest) (servercore.WorldSnapshot, error) {
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return servercore.WorldSnapshot{}, fmt.Errorf("本地内置服务器未启动")
	}
	wid := strings.TrimSpace(worldID)
	cur, ok := coreSrv.GetWorldSnapshot(wid)
	if !ok {
		return servercore.WorldSnapshot{}, servercore.ErrWorldNotFound
	}
	wc := servercore.WorldConfig{
		WorldID:                  wid,
		Name:                     cur.Name,
		Description:              cur.Description,
		WorldType:                cur.WorldType,
		IsBuiltInDemo:            cur.IsBuiltInDemo,
		AutoCreatePersistentRoom: cur.AutoCreatePersistentRoom,
		DefaultMaxPlayers:        cur.DefaultMaxPlayers,
		DefaultLayoutType:        cur.DefaultLayoutType,
		DefaultRoundRadius:       cur.DefaultRoundRadius,
		USDZPath:                 cur.USDZPath,
		GLBPath:                  cur.GLBPath,
		CoverPath:                cur.CoverPath,
		CoverHash:                cur.CoverHash,
		WorldAssetHash:           cur.WorldAssetHash,
		WorldGlbHash:             cur.WorldGlbHash,
		WorldRotationDeg:         cur.WorldRotationDeg,
		Order:                    cur.Order,
	}
	if strings.TrimSpace(req.Name) != "" {
		wc.Name = strings.TrimSpace(req.Name)
	}
	if req.Description != "" {
		wc.Description = strings.TrimSpace(req.Description)
	}
	if req.AutoCreatePersistentRoom != nil {
		wc.AutoCreatePersistentRoom = *req.AutoCreatePersistentRoom
	}
	if req.DefaultMaxPlayers > 0 {
		wc.DefaultMaxPlayers = req.DefaultMaxPlayers
	}
	if req.DefaultLayoutType != nil {
		wc.DefaultLayoutType = protocol.NormalizeRoomLayout(*req.DefaultLayoutType)
	}
	if req.DefaultRoundRadius != nil && *req.DefaultRoundRadius > 0 {
		wc.DefaultRoundRadius = *req.DefaultRoundRadius
	}
	if strings.TrimSpace(req.USDZPath) != "" {
		wc.USDZPath = strings.TrimSpace(req.USDZPath)
		wc.WorldAssetHash = ""
	} else if strings.TrimSpace(req.WorldAssetHash) != "" {
		wc.WorldAssetHash = strings.TrimSpace(req.WorldAssetHash)
		wc.USDZPath = ""
	}
	if req.ClearGLB {
		wc.ClearWorldGlb = true
		wc.GLBPath = ""
		wc.WorldGlbHash = ""
	} else if strings.TrimSpace(req.GLBPath) != "" {
		wc.GLBPath = strings.TrimSpace(req.GLBPath)
		wc.WorldGlbHash = ""
	} else if strings.TrimSpace(req.WorldGlbHash) != "" {
		wc.WorldGlbHash = strings.TrimSpace(req.WorldGlbHash)
		wc.GLBPath = ""
	}
	if req.ClearCover {
		wc.ClearCover = true
		wc.CoverPath = ""
		wc.CoverHash = ""
	} else if strings.TrimSpace(req.CoverPath) != "" {
		wc.CoverPath = strings.TrimSpace(req.CoverPath)
		wc.CoverHash = ""
	} else if strings.TrimSpace(req.CoverHash) != "" {
		wc.CoverHash = strings.TrimSpace(req.CoverHash)
		wc.CoverPath = ""
	}
	if req.WorldRotationDeg != nil {
		wc.WorldRotationDeg = *req.WorldRotationDeg
	}
	return coreSrv.UpdateWorld(wc)
}

func (e *embeddedServerHost) DeleteLocalWorld(worldID string) error {
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return fmt.Errorf("本地内置服务器未启动")
	}
	return coreSrv.DeleteWorld(strings.TrimSpace(worldID))
}

// CreateLocalRoom creates a room directly on the running local embedded server, supporting USD worlds,
// room cover images, world rotation, and persistent rooms without exposing filesystem paths over HTTP.
func (e *embeddedServerHost) CreateLocalRoom(req LocalRoomCreateRequest) (protocol.RoomInfo, error) {
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	defLayout := e.cfg.DefaultRoomLayout
	defMax := e.cfg.MaxPlayers
	e.mu.Unlock()

	if !running || coreSrv == nil {
		return protocol.RoomInfo{}, fmt.Errorf("本地内置服务器未启动")
	}

	lay := defLayout
	if req.LayoutType != nil {
		lay = protocol.NormalizeRoomLayout(*req.LayoutType)
	}
	wt := protocol.WorldTypeDefault
	if req.WorldType != nil {
		wt = protocol.NormalizeRoomWorldType(*req.WorldType)
	}
	var radius float32
	if req.RoundRadius != nil && *req.RoundRadius > 0 {
		radius = *req.RoundRadius
	}
	maxP := req.MaxPlayers
	if maxP <= 0 {
		maxP = defMax
	}

	if strings.TrimSpace(req.WorldID) != "" && strings.TrimSpace(req.USDZPath) == "" && strings.TrimSpace(req.CoverPath) == "" {
		pers := req.Persistent
		return coreSrv.CreateRoomFromRequest(nil, protocol.RoomCreateRequest{
			WorldID:     strings.TrimSpace(req.WorldID),
			Name:        strings.TrimSpace(req.Name),
			Visibility:  req.Visibility,
			Persistent:  &pers,
			MaxPlayers:  maxP,
			LayoutType:  &lay,
			RoundRadius: req.RoundRadius,
			WorldType:   req.WorldType,
		})
	}
	if wt == protocol.WorldTypeUSD || req.Persistent || req.Visibility.IsPrivate() || strings.TrimSpace(req.CoverPath) != "" {
		return coreSrv.CreatePersistentRoom(servercore.PersistentRoomConfig{
			WorldID:          strings.TrimSpace(req.WorldID),
			Name:             strings.TrimSpace(req.Name),
			Visibility:       req.Visibility,
			CreatorUUID:      strings.TrimSpace(req.CreatorUUID),
			CreatorName:      strings.TrimSpace(req.CreatorName),
			MaxPlayers:       maxP,
			LayoutType:       lay,
			RoundRadius:      radius,
			WorldType:        wt,
			USDZPath:         strings.TrimSpace(req.USDZPath),
			WorldAssetHash:   strings.TrimSpace(req.WorldAssetHash),
			GLBPath:          strings.TrimSpace(req.GLBPath),
			WorldGlbHash:     strings.TrimSpace(req.WorldGlbHash),
			CoverPath:        strings.TrimSpace(req.CoverPath),
			CoverHash:        strings.TrimSpace(req.CoverHash),
			WorldRotationDeg: req.WorldRotationDeg,
			NonPersistent:    !req.Persistent && wt != protocol.WorldTypeUSD,
		})
	}
	return coreSrv.CreateRoomWithOptions(
		strings.TrimSpace(req.Name),
		maxP,
		&lay,
		&wt,
		req.RoundRadius,
	)
}

func (e *embeddedServerHost) GetLocalRoom(roomID uint32) (servercore.RoomSnapshot, error) {
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return servercore.RoomSnapshot{}, fmt.Errorf("本地内置服务器未启动")
	}
	snap, ok := coreSrv.GetRoomSnapshot(roomID)
	if !ok {
		return servercore.RoomSnapshot{}, servercore.ErrRoomNotFound
	}
	return snap, nil
}

func (e *embeddedServerHost) UpdateLocalRoom(roomID uint32, req LocalRoomUpdateRequest) (protocol.RoomInfo, error) {
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return protocol.RoomInfo{}, fmt.Errorf("本地内置服务器未启动")
	}

	if (req.WorldType != nil && protocol.NormalizeRoomWorldType(*req.WorldType) == protocol.WorldTypeUSD) ||
		strings.TrimSpace(req.USDZPath) != "" ||
		strings.TrimSpace(req.GLBPath) != "" ||
		strings.TrimSpace(req.WorldAssetHash) != "" ||
		strings.TrimSpace(req.WorldGlbHash) != "" {
		return protocol.RoomInfo{}, servercore.ErrUSDWorldLocked
	}
	updateCover := req.CoverPath != nil || req.CoverHash != nil
	var coverPath, coverHash string
	if req.CoverPath != nil {
		coverPath = strings.TrimSpace(*req.CoverPath)
	}
	if req.CoverHash != nil {
		coverHash = strings.TrimSpace(*req.CoverHash)
	}
	return coreSrv.UpdateLocalClientRoom(
		protocol.RoomUpdateRequest{
			RoomID:      roomID,
			Name:        strings.TrimSpace(req.Name),
			Visibility:  req.Visibility,
			MaxPlayers:  req.MaxPlayers,
			LayoutType:  req.LayoutType,
			RoundRadius: req.RoundRadius,
			WorldType:   req.WorldType,
		},
		updateCover,
		coverPath,
		coverHash,
	)
}

func (e *embeddedServerHost) DeleteLocalRoom(roomID uint32) error {
	e.mu.Lock()
	running := e.running
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return fmt.Errorf("本地内置服务器未启动")
	}
	if roomID == protocol.LobbyRoomID {
		return fmt.Errorf("默认公共大厅不可删除")
	}
	return coreSrv.DeleteClientRoom(roomID)
}

func detectEmbeddedLANAddresses(boundAddr string, fallbackPort int) []string {
	port := fmt.Sprintf("%d", fallbackPort)
	if boundAddr != "" {
		if _, p, err := net.SplitHostPort(boundAddr); err == nil && p != "" {
			port = p
		}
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
