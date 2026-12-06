package main

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/apppath"
	"vrmlanserver/src/shared/protocol"
)

const maxLogEntries = 300

// DashboardSnapshot is an immutable point-in-time view consumed by the MyGo Native UI thread.
type DashboardSnapshot struct {
	Running        bool
	ConfigPath     string
	Config         core.Config
	BoundAddr      string
	LANAddresses   []string
	Status         core.ServerStatus
	Rooms          []core.RoomSnapshot
	SocialPlayers  []core.PlayerSnapshot
	AvatarCount    int
	AvatarBytes    int64
	RxPktsPerSec   float64
	TxPktsPerSec   float64
	RxKBPerSec     float64
	TxKBPerSec     float64
	Logs           []core.DebugEvent
	LastError      string
}

// ServerController wraps core.Server + transport.Server lifecycle, live metrics, and log buffering.
type ServerController struct {
	mu         sync.Mutex
	configPath string
	cfg        core.Config

	coreSrv      *core.Server
	gw           *transport.Server
	runCancel    context.CancelFunc
	subID        uint64
	running           bool
	boundAddr         string
	lanAddresses      []string
	cachedAvatarCount int
	cachedAvatarBytes int64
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

func NewServerController(configPath string) (*ServerController, error) {
	configPath = apppath.ConfigPath(configPath, "config.json")
	cfg, err := core.LoadOrCreateConfig(configPath)
	if err != nil {
		return nil, err
	}
	cfg.AvatarCacheDir = apppath.ResolveServerCacheDir(cfg.AvatarCacheDir)
	ctrl := &ServerController{
		configPath:   configPath,
		cfg:          cfg,
		lanAddresses: detectLANAddresses("", cfg.ListenAddr),
		logs:         make([]core.DebugEvent, 0, maxLogEntries),
		tickerStop:   make(chan struct{}),
	}
	ctrl.refreshOfflineCacheStats()
	go ctrl.metricsLoop()
	return ctrl, nil
}

func (c *ServerController) refreshOfflineCacheStats() {
	c.mu.Lock()
	dir := c.cfg.AvatarCacheDir
	maxFile := c.cfg.MaxAvatarBytes
	maxCache := c.cfg.MaxCacheBytes
	c.mu.Unlock()

	if store, err := core.NewAvatarStore(dir, maxFile, maxCache, nil, nil); err == nil {
		cnt, bytes := store.Stats()
		c.mu.Lock()
		c.cachedAvatarCount = cnt
		c.cachedAvatarBytes = bytes
		c.mu.Unlock()
	}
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

	coreSrv := core.NewServer(cfg)
	subID, evCh := coreSrv.SubscribeEvents()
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
		Message:   fmt.Sprintf("HTTP + WebSocket listening on %s", gw.Addr()),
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
	cfg.Normalize()
	if err := core.SaveConfig(c.configPath, cfg); err != nil {
		c.mu.Lock()
		c.lastError = err.Error()
		c.mu.Unlock()
		c.notify()
		return err
	}
	cfg.AvatarCacheDir = apppath.ResolveServerCacheDir(cfg.AvatarCacheDir)
	lanAddrs := detectLANAddresses("", cfg.ListenAddr)
	c.mu.Lock()
	c.cfg = cfg
	if !c.running {
		c.lanAddresses = lanAddrs
	}
	c.lastError = ""
	c.mu.Unlock()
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
	running := c.running
	coreSrv := c.coreSrv
	cfg := c.cfg
	boundAddr := c.boundAddr
	lanAddrs := c.lanAddresses
	lastError := c.lastError
	rxP, txP, rxKB, txKB := c.rxPktsSec, c.txPktsSec, c.rxKBSec, c.txKBSec
	logsCopy := make([]core.DebugEvent, len(c.logs))
	copy(logsCopy, c.logs)
	c.mu.Unlock()

	snap := DashboardSnapshot{
		Running:      running,
		ConfigPath:   c.configPath,
		Config:       cfg,
		BoundAddr:    boundAddr,
		LANAddresses: lanAddrs,
		RxPktsPerSec: rxP,
		TxPktsPerSec: txP,
		RxKBPerSec:   rxKB,
		TxKBPerSec:   txKB,
		Logs:         logsCopy,
		LastError:    lastError,
	}

	if coreSrv != nil {
		snap.Status = coreSrv.GetStatus()
		snap.Rooms = coreSrv.ListRooms()
		snap.SocialPlayers = coreSrv.ListSocialPlayers()
		if store := coreSrv.AvatarStore(); store != nil {
			snap.AvatarCount, snap.AvatarBytes = store.Stats()
		}
	} else {
		c.mu.Lock()
		snap.AvatarCount = c.cachedAvatarCount
		snap.AvatarBytes = c.cachedAvatarBytes
		c.mu.Unlock()
	}
	return snap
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
