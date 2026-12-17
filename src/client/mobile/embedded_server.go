package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/server/transport"
	"vrmlanserver/src/shared/protocol"
)

// EmbeddedServerListener receives live server log events on Android/PICO.
type EmbeddedServerListener interface {
	OnLog(level string, category string, message string)
}

var (
	activeEmbMu sync.RWMutex
	activeEmb   *EmbeddedServer
)

func setActiveEmbeddedServer(e *EmbeddedServer) {
	activeEmbMu.Lock()
	activeEmb = e
	activeEmbMu.Unlock()
}

func clearActiveEmbeddedServer(e *EmbeddedServer) {
	activeEmbMu.Lock()
	if activeEmb == e {
		activeEmb = nil
	}
	activeEmbMu.Unlock()
}

func currentActiveEmbeddedServer() *EmbeddedServer {
	activeEmbMu.RLock()
	e := activeEmb
	activeEmbMu.RUnlock()
	return e
}

// EmbeddedServer wraps core.Server and transport.Server inside the unified vrmclient.aar
// so PICO headsets can host a LAN server in-process without a second gomobile binary.
type EmbeddedServer struct {
	mu       sync.Mutex
	coreSrv  *core.Server
	gw       *transport.Server
	cancel   context.CancelFunc
	subID    uint64
	running  bool
	listener EmbeddedServerListener
}

func NewEmbeddedServer() *EmbeddedServer {
	return &EmbeddedServer{}
}

func (e *EmbeddedServer) SetEventListener(l EmbeddedServerListener) {
	e.mu.Lock()
	e.listener = l
	e.mu.Unlock()
}

// StartWithHost launches the single-port HTTP + WebSocket + LAN discovery server in-process.
// hostUUID is automatically registered in AdminUUIDs so the local PICO owner gains admin privileges.
func (e *EmbeddedServer) StartWithHost(
	serverName string,
	listenAddr string,
	cacheDir string,
	roomPassword string,
	hostUUID string,
	maxPlayers int,
	defaultLayout int,
	defaultWorld int,
) error {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()

	cfg := core.DefaultConfig()
	cfg.EnableUSDWorlds = true
	if strings.TrimSpace(serverName) != "" {
		cfg.ServerName = strings.TrimSpace(serverName)
	}
	if strings.TrimSpace(listenAddr) != "" {
		cfg.ListenAddr = strings.TrimSpace(listenAddr)
	}
	if trimmedCache := strings.TrimSpace(cacheDir); trimmedCache != "" {
		cfg.AvatarCacheDir = trimmedCache
		cfg.WorldCacheDir = filepath.Join(trimmedCache, "worlds")
		cfg.CoverCacheDir = filepath.Join(trimmedCache, "covers")
	}
	if maxPlayers > 0 {
		cfg.MaxPlayers = maxPlayers
	}
	cfg.RoomPassword = roomPassword
	cfg.DefaultRoomLayout = protocol.NormalizeRoomLayout(protocol.RoomLayoutType(defaultLayout))
	cfg.DefaultRoomWorldType = protocol.NormalizeRoomWorldType(protocol.RoomWorldType(defaultWorld))
	if cfg.DefaultRoomWorldType == protocol.WorldTypeUSD {
		cfg.DefaultRoomWorldType = protocol.WorldTypeDefault
	}
	cfg.EnableLANDiscovery = true
	if normHost := protocol.NormalizeUUID(hostUUID); normHost != "" {
		cfg.AdminUUIDs = []string{normHost}
	}
	cfg.Normalize()

	coreSrv := core.NewServer(cfg)
	subID, evCh := coreSrv.SubscribeEvents()
	gw := transport.NewServer(coreSrv)

	ctx, cancel := context.WithCancel(context.Background())
	if err := gw.Start(ctx); err != nil {
		cancel()
		coreSrv.UnsubscribeEvents(subID)
		return err
	}

	e.mu.Lock()
	e.coreSrv = coreSrv
	e.gw = gw
	e.cancel = cancel
	e.subID = subID
	e.running = true
	e.mu.Unlock()
	setActiveEmbeddedServer(e)

	go func() {
		for ev := range evCh {
			e.mu.Lock()
			l := e.listener
			e.mu.Unlock()
			if l != nil {
				l.OnLog(string(ev.Level), ev.Category, ev.Message)
			}
		}
	}()
	return nil
}

// Stop gracefully shuts down the embedded server.
func (e *EmbeddedServer) Stop() error {
	e.mu.Lock()
	if !e.running {
		e.mu.Unlock()
		return nil
	}
	gw := e.gw
	coreSrv := e.coreSrv
	subID := e.subID
	cancel := e.cancel
	e.running = false
	e.gw = nil
	e.coreSrv = nil
	e.cancel = nil
	e.mu.Unlock()
	clearActiveEmbeddedServer(e)

	if cancel != nil {
		cancel()
	}
	var err error
	if gw != nil {
		ctx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
		err = gw.Stop(ctx)
		stopCancel()
	}
	if coreSrv != nil {
		coreSrv.UnsubscribeEvents(subID)
	}
	return err
}

func (e *EmbeddedServer) IsRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

func (e *EmbeddedServer) BoundAddr() string {
	e.mu.Lock()
	gw := e.gw
	e.mu.Unlock()
	if gw == nil {
		return ""
	}
	return gw.Addr()
}

// SetPlayerAdmin grants or revokes admin permission on the embedded server for uuid.
func (e *EmbeddedServer) SetPlayerAdmin(uuid string, isAdmin bool) bool {
	e.mu.Lock()
	coreSrv := e.coreSrv
	e.mu.Unlock()
	if coreSrv == nil {
		return false
	}
	return coreSrv.SetAdmin(uuid, isAdmin)
}

// RegisterDemoWorldRoom creates a persistent built-in USD world room (idempotent by name + WorldTypeUSD).
func (e *EmbeddedServer) RegisterDemoWorldRoom(
	name string,
	usdzPath string,
	glbPath string,
	coverPath string,
	maxPlayers int,
	layoutType int,
) error {
	e.mu.Lock()
	coreSrv := e.coreSrv
	running := e.running
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return errors.New("server is not running")
	}

	roomName := strings.TrimSpace(name)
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

	_, err := coreSrv.CreatePersistentRoom(core.PersistentRoomConfig{
		Name:          roomName,
		MaxPlayers:    maxPlayers,
		LayoutType:    protocol.NormalizeRoomLayout(protocol.RoomLayoutType(layoutType)),
		WorldType:     protocol.WorldTypeUSD,
		USDZPath:      strings.TrimSpace(usdzPath),
		GLBPath:       strings.TrimSpace(glbPath),
		CoverPath:     strings.TrimSpace(coverPath),
		IsBuiltInDemo: true,
	})
	return err
}

type localEmbeddedRoomCreateReq struct {
	Name             string                  `json:"name"`
	MaxPlayers       int                     `json:"maxPlayers,omitempty"`
	LayoutType       protocol.RoomLayoutType `json:"layoutType"`
	RoundRadius      float32                 `json:"roundRadius,omitempty"`
	WorldType        protocol.RoomWorldType  `json:"worldType"`
	Persistent       bool                    `json:"persistent,omitempty"`
	USDZPath         string                  `json:"usdzPath,omitempty"`
	WorldAssetHash   string                  `json:"worldAssetHash,omitempty"`
	GLBPath          string                  `json:"glbPath,omitempty"`
	WorldGlbHash     string                  `json:"worldGlbHash,omitempty"`
	ClearGLB         bool                    `json:"clearGlb,omitempty"`
	CoverPath        string                  `json:"coverPath,omitempty"`
	CoverHash        string                  `json:"coverHash,omitempty"`
	WorldRotationDeg [3]float32              `json:"worldRotationDeg,omitempty"`
}

// CreateLocalRoomJSON creates a room directly on the in-process embedded server (supporting USDZ/GLB
// world models, room cover images, world rotation, round radius, and persistent rooms) and returns
// the created protocol.RoomInfo serialized as JSON.
func (e *EmbeddedServer) CreateLocalRoomJSON(reqJSON string) (string, error) {
	e.mu.Lock()
	coreSrv := e.coreSrv
	running := e.running
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return "", errors.New("本地内置服务器未启动")
	}

	var req localEmbeddedRoomCreateReq
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "", err
	}
	wt := protocol.NormalizeRoomWorldType(req.WorldType)
	lay := protocol.NormalizeRoomLayout(req.LayoutType)

	var created protocol.RoomInfo
	var err error
	if wt == protocol.WorldTypeUSD || req.Persistent || strings.TrimSpace(req.CoverPath) != "" {
		created, err = coreSrv.CreatePersistentRoom(core.PersistentRoomConfig{
			Name:             strings.TrimSpace(req.Name),
			MaxPlayers:       req.MaxPlayers,
			LayoutType:       lay,
			RoundRadius:      req.RoundRadius,
			WorldType:        wt,
			USDZPath:         strings.TrimSpace(req.USDZPath),
			WorldAssetHash:   strings.TrimSpace(req.WorldAssetHash),
			GLBPath:          strings.TrimSpace(req.GLBPath),
			WorldGlbHash:     strings.TrimSpace(req.WorldGlbHash),
			CoverPath:        strings.TrimSpace(req.CoverPath),
			CoverHash:        strings.TrimSpace(req.CoverHash),
			WorldRotationDeg: req.WorldRotationDeg,
		})
	} else {
		var rPtr *float32
		if req.RoundRadius > 0 {
			r := req.RoundRadius
			rPtr = &r
		}
		created, err = coreSrv.CreateRoomWithOptions(
			strings.TrimSpace(req.Name),
			req.MaxPlayers,
			&lay,
			&wt,
			rPtr,
		)
	}
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(created)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// GetLocalRoomJSON returns the full core.RoomSnapshot (including file paths, hashes, and rotation) for roomID.
func (e *EmbeddedServer) GetLocalRoomJSON(roomID int) (string, error) {
	e.mu.Lock()
	coreSrv := e.coreSrv
	running := e.running
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return "", errors.New("本地内置服务器未启动")
	}
	if roomID < 0 {
		return "", core.ErrRoomNotFound
	}
	snap, ok := coreSrv.GetRoomSnapshot(uint32(roomID))
	if !ok {
		return "", core.ErrRoomNotFound
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type localEmbeddedRoomUpdateReq struct {
	Name           string                   `json:"name"`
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

// UpdateLocalRoomJSON updates an existing non-USD local embedded server room live (including Lobby #0 or custom rooms,
// plus optional room cover set/replace/clear with CoverStore GC) and returns the updated protocol.RoomInfo serialized as JSON.
// Strictly rejects USD rooms and switching to WorldTypeUSD.
func (e *EmbeddedServer) UpdateLocalRoomJSON(roomID int, reqJSON string) (string, error) {
	e.mu.Lock()
	coreSrv := e.coreSrv
	running := e.running
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return "", errors.New("本地内置服务器未启动")
	}
	if roomID < 0 {
		return "", core.ErrRoomNotFound
	}
	var req localEmbeddedRoomUpdateReq
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		return "", err
	}
	if (req.WorldType != nil && protocol.NormalizeRoomWorldType(*req.WorldType) == protocol.WorldTypeUSD) ||
		strings.TrimSpace(req.USDZPath) != "" ||
		strings.TrimSpace(req.GLBPath) != "" ||
		strings.TrimSpace(req.WorldAssetHash) != "" ||
		strings.TrimSpace(req.WorldGlbHash) != "" {
		return "", core.ErrUSDWorldLocked
	}
	updateCover := req.CoverPath != nil || req.CoverHash != nil
	var coverPath, coverHash string
	if req.CoverPath != nil {
		coverPath = strings.TrimSpace(*req.CoverPath)
	}
	if req.CoverHash != nil {
		coverHash = strings.TrimSpace(*req.CoverHash)
	}
	updated, err := coreSrv.UpdateLocalClientRoom(
		protocol.RoomUpdateRequest{
			RoomID:      uint32(roomID),
			Name:        strings.TrimSpace(req.Name),
			MaxPlayers:  req.MaxPlayers,
			LayoutType:  req.LayoutType,
			RoundRadius: req.RoundRadius,
			WorldType:   req.WorldType,
		},
		updateCover,
		coverPath,
		coverHash,
	)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(updated)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// DeleteLocalRoom removes custom roomID (#1+) from the local embedded server.
func (e *EmbeddedServer) DeleteLocalRoom(roomID int) error {
	e.mu.Lock()
	coreSrv := e.coreSrv
	running := e.running
	e.mu.Unlock()
	if !running || coreSrv == nil {
		return errors.New("本地内置服务器未启动")
	}
	if roomID <= 0 {
		return errors.New("默认公共大厅不可删除")
	}
	return coreSrv.DeleteClientRoom(uint32(roomID))
}

// LocalIPv4 returns the preferred non-loopback LAN "ip:port" address for display, or loopback fallback.
func (e *EmbeddedServer) LocalIPv4() string {
	bound := e.BoundAddr()
	if bound == "" {
		return ""
	}
	addrs := detectEmbeddedLANAddresses(bound)
	if len(addrs) > 0 {
		return addrs[0]
	}
	return bound
}

// LocalIPv4ListJSON returns detected LAN "ip:port" addresses serialized as a JSON string array.
func (e *EmbeddedServer) LocalIPv4ListJSON() string {
	bound := e.BoundAddr()
	if bound == "" {
		return "[]"
	}
	addrs := detectEmbeddedLANAddresses(bound)
	if len(addrs) == 0 {
		return "[]"
	}
	b, err := json.Marshal(addrs)
	if err != nil {
		return "[]"
	}
	return string(b)
}

type embeddedServerStatusJSON struct {
	Running   bool               `json:"running"`
	BoundAddr string             `json:"boundAddr"`
	LocalAddr string             `json:"localAddr"`
	Status    core.ServerStatus  `json:"status"`
	Rooms     []core.RoomSnapshot `json:"rooms"`
}

// GetStatusJSON returns the running flag, addresses, server metrics, and rooms snapshot as JSON.
func (e *EmbeddedServer) GetStatusJSON() (string, error) {
	e.mu.Lock()
	coreSrv := e.coreSrv
	gw := e.gw
	running := e.running
	e.mu.Unlock()
	if !running || coreSrv == nil || gw == nil {
		return "", errors.New("server is not running")
	}
	bound := gw.Addr()
	local := e.LocalIPv4()
	b, err := json.Marshal(embeddedServerStatusJSON{
		Running:   true,
		BoundAddr: bound,
		LocalAddr: local,
		Status:    coreSrv.GetStatus(),
		Rooms:     coreSrv.ListRooms(),
	})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func detectEmbeddedLANAddresses(boundAddr string) []string {
	_, port, err := net.SplitHostPort(boundAddr)
	if err != nil || port == "" {
		port = "25545"
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var privateOut []string
	var otherOut []string
	seen := make(map[string]struct{})
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			hostPort := net.JoinHostPort(ip4.String(), port)
			if _, dup := seen[hostPort]; dup {
				continue
			}
			seen[hostPort] = struct{}{}
			if ip4.IsPrivate() {
				privateOut = append(privateOut, hostPort)
			} else {
				otherOut = append(otherOut, hostPort)
			}
		}
	}
	return append(privateOut, otherOut...)
}
