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
	e.mu.Unlock()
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
			return nil
		}
	}
	maxP := spec.MaxPlayers
	if maxP <= 0 {
		maxP = fallbackMaxPlayers
	}
	_, err := coreSrv.CreatePersistentRoom(servercore.PersistentRoomConfig{
		Name:       roomName,
		MaxPlayers: maxP,
		LayoutType: protocol.NormalizeRoomLayout(protocol.RoomLayoutType(spec.LayoutType)),
		WorldType:  protocol.WorldTypeUSD,
		USDZPath:   spec.USDZPath,
		GLBPath:    spec.GLBPath,
		CoverPath:  spec.CoverPath,
	})
	return err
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
