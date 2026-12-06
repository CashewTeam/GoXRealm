package desktop

import (
	"context"
	"fmt"
	"net"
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

// embeddedServerHost embeds server/core + transport inside the desktop client process
// and shares the local client's AvatarCache so local models never create duplicate disk copies.
type embeddedServerHost struct {
	mu           sync.Mutex
	avatarCache  *clientcore.AvatarCache
	cacheDir     string
	cfg          clientcore.EmbeddedServerConfig
	extraPathsFn func() []string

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
