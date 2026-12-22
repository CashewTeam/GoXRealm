package main

import (
	"fmt"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/apppath"
	"vrmlanserver/src/shared/moderation"
	"vrmlanserver/src/shared/protocol"
)

var (
	colBg        = ui.Hex("#0d1117")
	colCard      = ui.Hex("#161b22")
	colCardAlt   = ui.Hex("#1c2330")
	colSectionBg = ui.Hex("#121720")
	colAccentBg  = ui.Hex("#16233a")
	colAmberBg   = ui.Hex("#2e2212")
	colBorder    = ui.Hex("#30363d")
	colText      = ui.Hex("#e6edf3")
	colMuted     = ui.Hex("#8b949e")
	colAccent    = ui.Hex("#4f8cff")
	colGreen     = ui.Hex("#3fb950")
	colGreenBg   = ui.Hex("#163222")
	colRed       = ui.Hex("#f85149")
	colRedBg     = ui.Hex("#3a1b1d")
	colAmber     = ui.Hex("#d29922")
	colInfoLog   = ui.Hex("#79c0ff")
)

type roomCardKey struct {
	roomID uint32
}

type cachedBitmap struct {
	bmp    *ui.Bitmap
	failed bool
}

// ServerApp holds the state for the MyGo Native UI server management window.
type ServerApp struct {
	ctrl  *ServerController
	theme *ui.Theme

	activeTab                              int // 0 = 世界管理, 1 = 房间与玩家, 2 = 服务器配置, 3 = 调试与日志, 4 = 名称审核
	policyLoaded                           bool
	policyDeny, policyAllow, policyMessage string
	policyOriginal                         string
	logFilter                              int // 0 = 全部, 1 = Info, 2 = Warn, 3 = Error, 4 = Debug

	// Persistent scroll states per tab so conditional expand/collapse and tab switches preserve scroll offset
	worldsScroll ui.ScrollState
	roomsScroll  ui.ScrollState
	configScroll ui.ScrollState
	logsScroll   ui.ScrollState

	// Height (including parent gap) added by the currently open inline editor block in the previous frame
	lastWorldEditorAddedHeight float32
	lastEditorAddedHeight      float32

	// World management filter on Rooms tab ("" = all worlds)
	roomWorldFilter string

	// World creation / editing state
	worldEditorOpen  bool
	worldEditing     bool
	worldEditID      string
	worldName        string
	worldDescription string
	worldAutoRoom    bool
	worldMaxPlayers  string
	worldLayout      int
	worldRoundRadius string
	worldUSDZPath    string
	worldGLBPath     string
	worldAssetHash   string
	worldGlbHash     string
	worldClearGlb    bool
	worldRotX        string
	worldRotY        string
	worldRotZ        string
	worldCoverPath   string
	worldCoverHash   string
	worldClearCover  bool
	worldMu          sync.Mutex
	worldSaving      bool
	worldFeedback    string
	worldFeedbackErr bool

	// Editable config form fields (string-bound for crisp native TextInput editing)
	cfgAnnouncement    protocol.Announcement
	cfgBrowserMode     int
	cfgBrowserAllow    string
	cfgBrowserDeny     string
	cfgServerName      string
	cfgListenHost      string
	cfgListenPort      string
	cfgMaxPlayers      string
	cfgDefaultLayout   int // 0 = Round, 1 = Side by side
	cfgDefaultRoundRad string
	cfgRoomPassword    string
	cfgAdminPassword   string
	cfgAvatarCacheDir  string
	cfgMaxAvatarMB     string
	cfgMaxCacheMB      string
	cfgAvatarTTLDays   string
	cfgUplinkMbps      string
	cfgVoiceMaxDist    string
	cfgHeartbeatSec    string
	cfgEnableDiscovery bool
	cfgTLSCertFile     string
	cfgTLSKeyFile      string
	configFeedback     string
	configFeedbackErr  bool
	copyFeedbackUntil  time.Time
	copyFeedbackText   string
	disableClipboard   bool
	disableDialogs     bool

	// Room creation / editing state (standalone persistent rooms + world binding + visibility)
	roomEditorOpen  bool
	roomEditing     bool   // true = editing existing roomID, false = creating new room
	roomEditID      uint32 // target RoomID when roomEditing == true
	roomWorldID     string // target WorldID ("xr_default" or custom worldId)
	roomVisibility  int    // 0 = public, 1 = private
	roomPersistent  bool
	roomName        string
	roomMaxPlayers  string
	roomLayout      int // 0 = Round, 1 = Side by side
	roomRoundRadius string
	roomWorldType   int // 0 = Default, 1 = XR, 2 = USD
	roomUSDZPath    string
	roomGLBPath     string
	roomWorldHash   string
	roomGlbHash     string
	roomRotX        string
	roomRotY        string
	roomRotZ        string
	roomCoverPath   string
	roomCoverHash   string
	presetUSDZPaths []string

	roomMu                  sync.Mutex
	roomSaving              bool
	roomFeedback            string
	roomFeedbackErr         bool
	coverBitmaps            map[string]cachedBitmap
	worldToolkitDir         string
	checkedShaderGraphPath  string
	checkedShaderGraphCount int
}

func NewServerApp(ctrl *ServerController) *ServerApp {
	theme := ui.DarkTheme().WithAccent(colAccent)
	theme.Background = colBg
	theme.Surface = colCard
	theme.Border = colBorder
	theme.Text = colText
	theme.TextMuted = colMuted
	theme.Radius = 8

	app := &ServerApp{
		ctrl:            ctrl,
		theme:           theme,
		coverBitmaps:    make(map[string]cachedBitmap),
		presetUSDZPaths: detectSampleUSDZPaths(),
		worldToolkitDir: resolveWorldToolkitDir(),
	}
	app.syncFormFromConfig(ctrl.Snapshot().Config)
	return app
}

func resolveWorldToolkitDir() string {
	var candidates []string
	if resDir := apppath.BundleResourcesDir(); resDir != "" {
		candidates = append(candidates, filepath.Join(resDir, "world-toolkit"))
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "world-toolkit"),
			filepath.Join(exeDir, "..", "Resources", "world-toolkit"),
			filepath.Join(exeDir, "..", "..", "tools", "world-toolkit"),
		)
	}
	if wd, err := os.Getwd(); err == nil && wd != "" && (runtime.GOOS != "darwin" || wd != "/") {
		dir := wd
		for i := 0; i < 6; i++ {
			candidates = append(candidates,
				filepath.Join(dir, "world-toolkit"),
				filepath.Join(dir, "tools", "world-toolkit"),
				filepath.Join(dir, "bin", "server", "world-toolkit"),
			)
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return filepath.Clean(cand)
		}
	}
	return ""
}

func openDirectoryInOS(dir string) error {
	clean := filepath.Clean(strings.TrimSpace(dir))
	if clean == "" {
		return fmt.Errorf("未找到 world-toolkit 目录")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", clean)
	case "darwin":
		cmd = exec.Command("open", clean)
	default:
		cmd = exec.Command("xdg-open", clean)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func detectSampleUSDZPaths() []string {
	var found []string
	seen := make(map[string]struct{})
	addFile := func(p string) {
		clean := filepath.Clean(p)
		if _, dup := seen[clean]; dup {
			return
		}
		if info, err := os.Stat(clean); err == nil && !info.IsDir() {
			seen[clean] = struct{}{}
			found = append(found, clean)
		}
	}

	if usdDir, err := apppath.ResolveAssetPath(filepath.Join("assets", "USD")); err == nil {
		if entries, rErr := os.ReadDir(usdDir); rErr == nil {
			for _, ent := range entries {
				if ent.IsDir() {
					continue
				}
				ext := strings.ToLower(filepath.Ext(ent.Name()))
				if ext == ".bundle" || ext == ".usdz" {
					addFile(filepath.Join(usdDir, ent.Name()))
				}
			}
		}
	}
	for _, rel := range []string{
		filepath.Join("assets", "USD", "Classroom.bundle"),
		filepath.Join("assets", "USD", "Classroom.usdz"),
		filepath.Join("assets", "USD", "Office.usdz"),
	} {
		if resolved, err := apppath.ResolveAssetPath(rel); err == nil {
			addFile(resolved)
		}
	}
	sort.Strings(found)
	return found
}

func (a *ServerApp) closeRoomEditor() {
	a.roomEditorOpen = false
	a.roomEditing = false
	a.lastEditorAddedHeight = 0
	a.setRoomFeedback("", false)
}

func (a *ServerApp) onUSDZPathEdited() {
	trimmed := strings.TrimSpace(a.roomUSDZPath)
	if trimmed != "" && strings.TrimSpace(a.roomGLBPath) == "" {
		a.roomGLBPath = core.FindExistingCompanionGLB(trimmed)
	}
	a.refreshShaderGraphHintAsync(trimmed)
}

func (a *ServerApp) openCreateRoomEditor(cfg core.Config) {
	a.roomEditorOpen = true
	a.roomEditing = false
	a.roomEditID = 0
	a.roomWorldID = protocol.BuiltInXRWorldID
	a.roomVisibility = 0
	a.roomPersistent = true
	a.lastEditorAddedHeight = 0
	a.roomsScroll.Y = 0
	a.roomName = ""
	a.roomMaxPlayers = strconv.Itoa(cfg.MaxPlayers)
	a.roomLayout = int(protocol.NormalizeRoomLayout(cfg.DefaultRoomLayout))
	a.roomRoundRadius = strconv.FormatFloat(float64(protocol.NormalizeRoundRadius(cfg.DefaultRoundRadius)), 'f', -1, 32)
	a.roomWorldType = int(protocol.WorldTypeDefault)
	a.roomUSDZPath = ""
	a.roomGLBPath = ""
	a.roomWorldHash = ""
	a.roomGlbHash = ""
	a.roomRotX = "0"
	a.roomRotY = "0"
	a.roomRotZ = "0"
	a.roomCoverPath = ""
	a.roomCoverHash = ""
	a.setRoomFeedback("", false)
}

func (a *ServerApp) openCreateRoomEditorForWorld(cfg core.Config, w core.WorldSnapshot) {
	a.openCreateRoomEditor(cfg)
	a.roomWorldID = w.WorldID
	if w.DefaultMaxPlayers > 0 {
		a.roomMaxPlayers = strconv.Itoa(w.DefaultMaxPlayers)
	}
	a.roomLayout = int(protocol.NormalizeRoomLayout(w.DefaultLayoutType))
	if w.DefaultRoundRadius > 0 {
		a.roomRoundRadius = strconv.FormatFloat(float64(protocol.NormalizeRoundRadius(w.DefaultRoundRadius)), 'f', -1, 32)
	}
	if w.WorldType == protocol.WorldTypeUSD {
		a.roomWorldType = int(protocol.WorldTypeUSD)
		a.roomUSDZPath = w.USDZPath
		a.roomGLBPath = w.GLBPath
		a.roomWorldHash = w.WorldAssetHash
		a.roomGlbHash = w.WorldGlbHash
		a.roomCoverPath = w.CoverPath
		a.roomCoverHash = w.CoverHash
		rot := core.NormalizeWorldRotationDeg(w.WorldRotationDeg)
		a.roomRotX = formatRotDeg(rot[0])
		a.roomRotY = formatRotDeg(rot[1])
		a.roomRotZ = formatRotDeg(rot[2])
	} else {
		a.roomWorldType = int(protocol.WorldTypeDefault)
	}
}

func formatRotDeg(v float32) string {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v == 0 {
		return "0"
	}
	return strconv.FormatFloat(float64(v), 'f', -1, 32)
}

func (a *ServerApp) openEditRoomEditor(room core.RoomSnapshot) {
	a.roomEditorOpen = true
	a.roomEditing = true
	a.roomEditID = room.RoomID
	a.roomWorldID = room.WorldID
	if a.roomWorldID == "" && room.WorldType != protocol.WorldTypeUSD {
		a.roomWorldID = protocol.BuiltInXRWorldID
	}
	if room.Visibility.IsPrivate() {
		a.roomVisibility = 1
	} else {
		a.roomVisibility = 0
	}
	a.roomPersistent = room.Persistent || room.RoomID == protocol.LobbyRoomID
	a.roomName = room.Name
	a.roomMaxPlayers = strconv.Itoa(room.MaxPlayers)
	a.roomLayout = int(protocol.NormalizeRoomLayout(room.LayoutType))
	a.roomRoundRadius = strconv.FormatFloat(float64(protocol.NormalizeRoundRadius(room.RoundRadius)), 'f', -1, 32)
	a.roomWorldType = int(protocol.NormalizeRoomWorldType(room.WorldType))
	a.roomUSDZPath = room.USDZPath
	a.roomGLBPath = room.GLBPath
	if a.roomGLBPath == "" {
		a.roomGLBPath = core.FindExistingCompanionGLB(room.USDZPath)
	}
	a.roomWorldHash = room.WorldAssetHash
	a.roomGlbHash = room.WorldGlbHash
	rot := core.NormalizeWorldRotationDeg(room.WorldRotationDeg)
	a.roomRotX = formatRotDeg(rot[0])
	a.roomRotY = formatRotDeg(rot[1])
	a.roomRotZ = formatRotDeg(rot[2])
	a.roomCoverPath = room.CoverPath
	a.roomCoverHash = room.CoverHash
	a.setRoomFeedback("", false)
	a.refreshShaderGraphHintAsync(a.roomUSDZPath)
}

// switchInlineRoomEditor opens inline editing on room while keeping the scroll view anchored on
// that card (compensating if an earlier editor above it collapses, and gently nudging down only if
// the card was right against the bottom edge of the viewport).
func (a *ServerApp) switchInlineRoomEditor(room core.RoomSnapshot, roomIdx int, rooms []core.RoomSnapshot, cardBounds, scrollBounds ui.Rect) {
	if a.roomEditorOpen && a.lastEditorAddedHeight > 0 {
		prevAbove := false
		if !a.roomEditing {
			// Create-room panel sits at the top of the scroll list, above all room cards.
			prevAbove = true
		} else if a.roomEditID != room.RoomID {
			for i := range rooms {
				if rooms[i].RoomID == a.roomEditID {
					prevAbove = i < roomIdx
					break
				}
			}
		}
		if prevAbove {
			nextY := a.roomsScroll.Y - a.lastEditorAddedHeight
			if nextY < 0 {
				nextY = 0
			}
			a.roomsScroll.Y = nextY
		}
	}

	if scrollBounds.H > 0 && cardBounds.H > 0 {
		screenOffset := cardBounds.Y - scrollBounds.Y
		minVisibleBelow := float32(260)
		if capH := scrollBounds.H * 0.72; capH < minVisibleBelow {
			minVisibleBelow = capH
		}
		availBelow := scrollBounds.H - screenOffset
		if screenOffset < 0 {
			nextY := a.roomsScroll.Y + screenOffset - 8
			if nextY < 0 {
				nextY = 0
			}
			a.roomsScroll.Y = nextY
		} else if availBelow < minVisibleBelow && screenOffset > 16 {
			nudge := minVisibleBelow - availBelow
			if maxNudge := screenOffset - 16; nudge > maxNudge {
				nudge = maxNudge
			}
			if nudge > 0 {
				a.roomsScroll.Y += nudge
			}
		}
	}

	a.openEditRoomEditor(room)
}

func parseRotDegField(raw, axis string) (float32, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(trimmed, 32)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < -360 || v > 360 {
		return 0, fmt.Errorf("世界旋转角度 %s 必须为 -360 ~ 360 的数值", axis)
	}
	if v == 0 {
		return 0, nil
	}
	return float32(v), nil
}

func (a *ServerApp) bumpRoomRot(axis int, delta float32) {
	fields := []*string{&a.roomRotX, &a.roomRotY, &a.roomRotZ}
	if axis < 0 || axis >= len(fields) {
		return
	}
	cur, err := parseRotDegField(*fields[axis], "")
	if err != nil {
		cur = 0
	}
	next := cur + delta
	if next > 180 {
		next -= 360
	} else if next <= -180 {
		next += 360
	}
	*fields[axis] = formatRotDeg(next)
}

func (a *ServerApp) setRoomFeedback(msg string, isErr bool) {
	a.roomMu.Lock()
	a.roomFeedback = msg
	a.roomFeedbackErr = isErr
	a.roomMu.Unlock()
}

func (a *ServerApp) roomStatus() (saving bool, feedback string, isErr bool) {
	a.roomMu.Lock()
	defer a.roomMu.Unlock()
	return a.roomSaving, a.roomFeedback, a.roomFeedbackErr
}

func (a *ServerApp) shaderGraphHintFor(path string) int {
	trimmed := strings.TrimSpace(path)
	a.roomMu.Lock()
	same := a.checkedShaderGraphPath == trimmed
	cnt := a.checkedShaderGraphCount
	a.roomMu.Unlock()
	if !same {
		a.refreshShaderGraphHintAsync(trimmed)
		return 0
	}
	return cnt
}

func (a *ServerApp) refreshShaderGraphHintAsync(path string) {
	trimmed := strings.TrimSpace(path)
	a.roomMu.Lock()
	if a.checkedShaderGraphPath == trimmed {
		a.roomMu.Unlock()
		return
	}
	a.checkedShaderGraphPath = trimmed
	a.checkedShaderGraphCount = 0
	a.roomMu.Unlock()

	if trimmed == "" || !strings.HasSuffix(strings.ToLower(trimmed), ".usdz") {
		return
	}
	go func(target string) {
		_, count := core.DetectUSDZShaderGraph(target)
		a.roomMu.Lock()
		if a.checkedShaderGraphPath == target {
			a.checkedShaderGraphCount = count
		}
		a.roomMu.Unlock()
		a.ctrl.notify()
	}(trimmed)
}

func (a *ServerApp) openWorldToolkitDir() {
	dir := strings.TrimSpace(a.worldToolkitDir)
	if dir == "" {
		dir = resolveWorldToolkitDir()
		a.worldToolkitDir = dir
	}
	if dir == "" {
		a.setRoomFeedback("未找到 world-toolkit 目录（请检查服务端同级目录或 tools/world-toolkit）", true)
		return
	}
	if err := openDirectoryInOS(dir); err != nil {
		a.setRoomFeedback(fmt.Sprintf("打开 world-toolkit 目录失败: %v", err), true)
		return
	}
	a.setRoomFeedback(fmt.Sprintf("已打开地图工具包目录: %s", dir), false)
}

func (a *ServerApp) parseRoomForm() (core.PersistentRoomConfig, error) {
	maxPlayers, err := strconv.Atoi(strings.TrimSpace(a.roomMaxPlayers))
	if err != nil || maxPlayers <= 0 || maxPlayers > 1000 {
		return core.PersistentRoomConfig{}, fmt.Errorf("房间最大人数必须为 1~1000 的整数")
	}
	radius, err := strconv.ParseFloat(strings.TrimSpace(a.roomRoundRadius), 32)
	if err != nil || float32(radius) < protocol.MinRoundRadius || float32(radius) > protocol.MaxRoundRadius {
		return core.PersistentRoomConfig{}, fmt.Errorf("环形座位半径必须为 %.1f~%.1f 米", protocol.MinRoundRadius, protocol.MaxRoundRadius)
	}
	wt := protocol.NormalizeRoomWorldType(protocol.RoomWorldType(a.roomWorldType))
	wid := strings.TrimSpace(a.roomWorldID)
	boundRegisteredWorld := false
	if wid != "" && wid != protocol.BuiltInXRWorldID {
		for _, w := range a.ctrl.Snapshot().Worlds {
			if w.WorldID == wid {
				boundRegisteredWorld = true
				wt = w.WorldType
				break
			}
		}
	}
	usdzPath := strings.TrimSpace(a.roomUSDZPath)
	var rot [3]float32
	if wt == protocol.WorldTypeUSD {
		if !boundRegisteredWorld && usdzPath == "" && strings.TrimSpace(a.roomWorldHash) == "" {
			return core.PersistentRoomConfig{}, fmt.Errorf("自定义 3D 世界房间必须选择一个世界或本地 .bundle / .usdz / .glb 模型文件")
		}
		var rErr error
		if rot[0], rErr = parseRotDegField(a.roomRotX, "X"); rErr != nil {
			return core.PersistentRoomConfig{}, rErr
		}
		if rot[1], rErr = parseRotDegField(a.roomRotY, "Y"); rErr != nil {
			return core.PersistentRoomConfig{}, rErr
		}
		if rot[2], rErr = parseRotDegField(a.roomRotZ, "Z"); rErr != nil {
			return core.PersistentRoomConfig{}, rErr
		}
	}
	vis := protocol.RoomVisibilityPublic
	if a.roomVisibility == 1 && (!a.roomEditing || a.roomEditID != protocol.LobbyRoomID) {
		vis = protocol.RoomVisibilityPrivate
	}
	reqWorldID := ""
	if wid == protocol.BuiltInXRWorldID || boundRegisteredWorld {
		reqWorldID = wid
	}
	return core.PersistentRoomConfig{
		RoomID:           a.roomEditID,
		WorldID:          reqWorldID,
		Name:             strings.TrimSpace(a.roomName),
		Visibility:       vis,
		MaxPlayers:       maxPlayers,
		LayoutType:       protocol.NormalizeRoomLayout(protocol.RoomLayoutType(a.roomLayout)),
		RoundRadius:      float32(radius),
		WorldType:        wt,
		USDZPath:         usdzPath,
		GLBPath:          strings.TrimSpace(a.roomGLBPath),
		WorldAssetHash:   strings.TrimSpace(a.roomWorldHash),
		WorldGlbHash:     strings.TrimSpace(a.roomGlbHash),
		WorldRotationDeg: rot,
		CoverPath:        strings.TrimSpace(a.roomCoverPath),
		CoverHash:        strings.TrimSpace(a.roomCoverHash),
		NonPersistent:    !a.roomPersistent && (!a.roomEditing || a.roomEditID != protocol.LobbyRoomID),
	}, nil
}

func (a *ServerApp) submitRoomFormAsync() {
	req, err := a.parseRoomForm()
	if err != nil {
		a.setRoomFeedback(err.Error(), true)
		return
	}
	editing := a.roomEditing
	a.roomMu.Lock()
	if a.roomSaving {
		a.roomMu.Unlock()
		return
	}
	a.roomSaving = true
	if req.WorldType == protocol.WorldTypeUSD {
		a.roomFeedback = "正在加密并索引世界模型资产，请稍候..."
	} else {
		a.roomFeedback = "正在保存房间配置..."
	}
	a.roomFeedbackErr = false
	a.roomMu.Unlock()
	a.ctrl.notify()

	go func() {
		var info protocol.RoomInfo
		var opErr error
		if editing {
			info, opErr = a.ctrl.UpdateRoom(req)
		} else {
			info, opErr = a.ctrl.CreateRoom(req)
		}

		a.roomMu.Lock()
		a.roomSaving = false
		if opErr != nil {
			a.roomFeedback = "保存失败：" + opErr.Error()
			a.roomFeedbackErr = true
		} else {
			if editing {
				a.roomFeedback = fmt.Sprintf("已更新房间 #%d · %s（已持久化）", info.RoomID, info.Name)
			} else {
				a.roomFeedback = fmt.Sprintf("已创建房间 #%d · %s（重启后自动保留）", info.RoomID, info.Name)
			}
			a.roomFeedbackErr = false
			a.roomEditorOpen = false
			a.roomEditing = false
			a.lastEditorAddedHeight = 0
		}
		a.roomMu.Unlock()
		a.ctrl.notify()
	}()
}

func (a *ServerApp) loadCachedCoverBitmap(coverHash, coverPath string) *ui.Bitmap {
	var key string
	var diskPath string

	if p := strings.TrimSpace(coverPath); p != "" {
		key = "path:" + p
		diskPath = p
	} else if h := strings.ToLower(strings.TrimSpace(coverHash)); core.IsValidSHA256(h) {
		key = "hash:" + h
	} else {
		return nil
	}

	if cached, ok := a.coverBitmaps[key]; ok {
		if cached.failed {
			return nil
		}
		return cached.bmp
	}

	if diskPath == "" && coverHash != "" {
		if resolved, ok := a.ctrl.CoverFilePath(coverHash); ok {
			diskPath = resolved
		}
	}
	if diskPath == "" {
		a.coverBitmaps[key] = cachedBitmap{failed: true}
		return nil
	}
	data, err := os.ReadFile(diskPath)
	if err != nil {
		a.coverBitmaps[key] = cachedBitmap{failed: true}
		return nil
	}
	bmp, err := ui.DecodeBitmapScaled(data, 160)
	if err != nil {
		a.coverBitmaps[key] = cachedBitmap{failed: true}
		return nil
	}
	a.coverBitmaps[key] = cachedBitmap{bmp: bmp}
	return bmp
}

func (a *ServerApp) syncFormFromConfig(cfg core.Config) {
	a.cfgAnnouncement = cfg.Announcement
	a.cfgBrowserMode = 0
	switch cfg.BrowserAccess.Mode {
	case core.BrowserBlacklist:
		a.cfgBrowserMode = 1
	case core.BrowserOff:
		a.cfgBrowserMode = 2
	}
	a.cfgBrowserAllow = strings.Join(cfg.BrowserAccess.Whitelist, "\n")
	a.cfgBrowserDeny = strings.Join(cfg.BrowserAccess.Blacklist, "\n")
	a.cfgServerName = cfg.ServerName
	host, port, err := net.SplitHostPort(strings.TrimSpace(cfg.ListenAddr))
	if err == nil && port != "" {
		a.cfgListenHost = host
		a.cfgListenPort = port
	} else {
		a.cfgListenHost = ""
		a.cfgListenPort = strings.TrimPrefix(strings.TrimSpace(cfg.ListenAddr), ":")
		if a.cfgListenPort == "" {
			a.cfgListenPort = strconv.Itoa(core.DefaultPort)
		}
	}
	a.cfgMaxPlayers = strconv.Itoa(cfg.MaxPlayers)
	a.cfgDefaultLayout = int(protocol.NormalizeRoomLayout(cfg.DefaultRoomLayout))
	a.cfgDefaultRoundRad = strconv.FormatFloat(float64(protocol.NormalizeRoundRadius(cfg.DefaultRoundRadius)), 'f', -1, 32)
	a.cfgRoomPassword = cfg.RoomPassword
	a.cfgAdminPassword = cfg.AdminPassword
	a.cfgAvatarCacheDir = cfg.AvatarCacheDir
	a.cfgMaxAvatarMB = strconv.FormatInt(cfg.MaxAvatarBytes/(1024*1024), 10)
	a.cfgMaxCacheMB = strconv.FormatInt(cfg.MaxCacheBytes/(1024*1024), 10)
	a.cfgAvatarTTLDays = strconv.Itoa(cfg.AvatarCacheTTLDays)
	a.cfgUplinkMbps = strconv.Itoa(cfg.UplinkMbps)
	a.cfgVoiceMaxDist = strconv.FormatFloat(float64(cfg.VoiceMaxDistance), 'f', -1, 32)
	a.cfgHeartbeatSec = strconv.Itoa(cfg.HeartbeatTimeoutSec)
	a.cfgEnableDiscovery = cfg.EnableLANDiscovery
	a.cfgTLSCertFile = cfg.TLSCertFile
	a.cfgTLSKeyFile = cfg.TLSKeyFile
}

func (a *ServerApp) parseFormConfig() (core.Config, error) {
	maxPlayers, err := strconv.Atoi(strings.TrimSpace(a.cfgMaxPlayers))
	if err != nil || maxPlayers <= 0 || maxPlayers > 1000 {
		return core.Config{}, fmt.Errorf("最大玩家数必须为 1~1000 的整数")
	}
	maxAvatarMB, err := strconv.ParseInt(strings.TrimSpace(a.cfgMaxAvatarMB), 10, 64)
	if err != nil || maxAvatarMB <= 0 {
		return core.Config{}, fmt.Errorf("单模型上限 (MB) 必须大于 0")
	}
	maxCacheMB, err := strconv.ParseInt(strings.TrimSpace(a.cfgMaxCacheMB), 10, 64)
	if err != nil || maxCacheMB < maxAvatarMB {
		return core.Config{}, fmt.Errorf("总缓存上限 (MB) 不能小于单模型上限")
	}
	ttlDays, err := strconv.Atoi(strings.TrimSpace(a.cfgAvatarTTLDays))
	if err != nil || ttlDays < 0 || ttlDays > 3650 {
		return core.Config{}, fmt.Errorf("缓存过期天数必须为 0~3650 的整数（0 表示不过期）")
	}
	uplink, err := strconv.Atoi(strings.TrimSpace(a.cfgUplinkMbps))
	if err != nil || uplink < 0 || uplink > 10000 {
		return core.Config{}, fmt.Errorf("上行带宽必须为 0~10000 的整数（0 表示不限速）")
	}
	voiceDist, err := strconv.ParseFloat(strings.TrimSpace(a.cfgVoiceMaxDist), 32)
	if err != nil || voiceDist < 0 {
		return core.Config{}, fmt.Errorf("语音最大距离必须 >= 0（0 表示不限制）")
	}
	hbSec, err := strconv.Atoi(strings.TrimSpace(a.cfgHeartbeatSec))
	if err != nil || hbSec < 5 {
		return core.Config{}, fmt.Errorf("心跳超时不能小于 5 秒")
	}
	rawPort := strings.TrimSpace(a.cfgListenPort)
	if rawPort == "" {
		return core.Config{}, fmt.Errorf("监听端口不能为空（例如 25545）")
	}
	listenHost := a.cfgListenHost
	portStr := rawPort
	if strings.Contains(rawPort, ":") {
		if h, p, err := net.SplitHostPort(rawPort); err == nil {
			listenHost = h
			portStr = p
		} else {
			portStr = strings.TrimPrefix(rawPort, ":")
		}
	}
	portNum, err := strconv.Atoi(strings.TrimSpace(portStr))
	if err != nil || portNum < 1 || portNum > 65535 {
		return core.Config{}, fmt.Errorf("监听端口必须为 1~65535 的整数（例如 25545）")
	}
	defaultRoundRadius, err := strconv.ParseFloat(strings.TrimSpace(a.cfgDefaultRoundRad), 32)
	if err != nil || float32(defaultRoundRadius) < protocol.MinRoundRadius || float32(defaultRoundRadius) > protocol.MaxRoundRadius {
		return core.Config{}, fmt.Errorf("默认环形座位半径必须为 %.1f~%.1f 米", protocol.MinRoundRadius, protocol.MaxRoundRadius)
	}
	listen := net.JoinHostPort(listenHost, strconv.Itoa(portNum))
	if a.cfgAnnouncement.Enabled && strings.TrimSpace(a.cfgAnnouncement.Title) == "" {
		return core.Config{}, fmt.Errorf("启用公告时请填写标题")
	}
	prev := a.ctrl.Snapshot().Config
	cfg := core.Config{
		Announcement: a.cfgAnnouncement,
		BrowserAccess: core.BrowserAccess{
			Mode:      []string{core.BrowserWhitelist, core.BrowserBlacklist, core.BrowserOff}[a.cfgBrowserMode],
			Whitelist: policyLines(a.cfgBrowserAllow),
			Blacklist: policyLines(a.cfgBrowserDeny),
		},
		ServerName:          strings.TrimSpace(a.cfgServerName),
		ListenAddr:          listen,
		MaxPlayers:          maxPlayers,
		DefaultRoomLayout:   protocol.NormalizeRoomLayout(protocol.RoomLayoutType(a.cfgDefaultLayout)),
		DefaultRoundRadius:  float32(defaultRoundRadius),
		RoomPassword:        a.cfgRoomPassword,
		AdminPassword:       a.cfgAdminPassword,
		AvatarCacheDir:      strings.TrimSpace(a.cfgAvatarCacheDir),
		MaxAvatarBytes:      maxAvatarMB * 1024 * 1024,
		MaxCacheBytes:       maxCacheMB * 1024 * 1024,
		AvatarCacheTTLDays:  ttlDays,
		HeartbeatTimeoutSec: hbSec,
		UplinkMbps:          uplink,
		VoiceMaxDistance:    float32(voiceDist),
		EnableLANDiscovery:  a.cfgEnableDiscovery,
		AdminUUIDs:          append([]string(nil), prev.AdminUUIDs...),
		TLSCertFile:         strings.TrimSpace(a.cfgTLSCertFile),
		TLSKeyFile:          strings.TrimSpace(a.cfgTLSKeyFile),
		EnableUSDWorlds:     true,
		WorldCacheDir:       prev.WorldCacheDir,
		CoverCacheDir:       prev.CoverCacheDir,
		MaxWorldBytes:       prev.MaxWorldBytes,
		RoomsConfigPath:     prev.RoomsConfigPath,
		WorldsConfigPath:    prev.WorldsConfigPath,
	}
	cfg.Normalize()
	return cfg, nil
}

func (a *ServerApp) View(c *ui.Context) {
	c.SetTheme(a.theme)
	snap := a.ctrl.Snapshot()

	ui.Column(c).Fill().Background(colBg).Padding(16).Gap(12).Children(func() {
		a.renderHeader(c, snap)
		a.renderMetricsStrip(c, snap)

		if snap.LastError != "" {
			ui.Row(c.Key("last-error-banner")).FillWidth().Padding(10, 14).Radius(8).Background(colRedBg).Border(1, colRed).Children(func() {
				ui.Text(c, "错误："+snap.LastError).FontSize(13).TextColor(colRed)
			})
		}

		ui.Tabs(c.Key("main-tabs"), &a.activeTab, "世界管理", "房间与玩家", "服务器配置", "调试与日志", "名称审核")

		switch a.activeTab {
		case 0:
			a.renderWorldsTab(c, snap)
		case 1:
			a.renderRoomsTab(c, snap)
		case 2:
			a.renderConfigTab(c, snap)
		case 3:
			a.renderLogsTab(c, snap)
		case 4:
			a.renderModeration(c, snap)
		}
	})
}

func (a *ServerApp) renderHeader(c *ui.Context, snap DashboardSnapshot) {
	ui.Column(c).FillWidth().Padding(14, 16).Radius(10).Background(colCard).Border(1, colBorder).Gap(10).Children(func() {
		// Row 1: Title, Status Pill, Start / Stop / Restart controls
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, snap.Config.ServerName).FontSize(20).Bold().TextColor(colText)
			ui.Badge(c, "v"+core.ServerVersion)
			ui.Badge(c, "USDZ 独立服")

			statusBg := colRedBg
			statusCol := colRed
			statusTxt := "● 已停止"
			if snap.Running {
				statusBg = colGreenBg
				statusCol = colGreen
				uptime := time.Since(snap.Status.StartedAt).Truncate(time.Second)
				statusTxt = fmt.Sprintf("● 运行中 · %s", uptime)
			}
			ui.Box(c).Padding(4, 10).Radius(99).Background(statusBg).Border(1, statusCol).Children(func() {
				ui.Text(c, statusTxt).FontSize(12).Bold().TextColor(statusCol)
			})

			ui.Spacer(c)

			if ui.PrimaryButton(c, "启动").Disabled(snap.Running).Clicked() {
				go func() { _ = a.ctrl.Start() }()
			}
			if ui.Button(c, "停止").Disabled(!snap.Running).Clicked() {
				go func() { _ = a.ctrl.Stop() }()
			}
			if ui.Button(c, "重启").Clicked() {
				go func() { _ = a.ctrl.Restart(nil) }()
			}
		})

		// Row 2: Copyable LAN / local address bar
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			primaryAddr := "127.0.0.1:25545"
			if len(snap.LANAddresses) > 0 {
				primaryAddr = snap.LANAddresses[0]
			}
			addrSummary := strings.Join(snap.LANAddresses, "  |  ")
			ui.Text(c, "联机地址 (HTTP+WS):").FontSize(12).TextColor(colMuted)
			ui.Text(c, addrSummary).FontSize(12).Bold().TextColor(colInfoLog)

			ui.Spacer(c)

			if time.Now().Before(a.copyFeedbackUntil) && a.copyFeedbackText != "" {
				ui.Text(c, a.copyFeedbackText).FontSize(12).TextColor(colGreen)
			}
			if ui.Button(c, "复制地址").Clicked() {
				if !a.disableClipboard {
					mygo.Clipboard.WriteText(primaryAddr)
				}
				a.copyFeedbackText = "已复制 " + primaryAddr
				a.copyFeedbackUntil = time.Now().Add(2 * time.Second)
			}
		})
	})
}

func (a *ServerApp) renderMetricsStrip(c *ui.Context, snap DashboardSnapshot) {
	ui.Row(c).FillWidth().Gap(10).Children(func() {
		a.metricCard(
			c,
			"在线玩家",
			fmt.Sprintf("%d / %d", snap.Status.OnlinePlayers, snap.Config.MaxPlayers),
			fmt.Sprintf("房间内 %d · 社交在线 %d · 房间 %d", snap.Status.InRoomPlayers, snap.Status.SocialPlayers, maxInt(1, len(snap.Rooms))),
		)
		a.metricCard(
			c,
			"实时包速率",
			fmt.Sprintf("↓%.0f / ↑%.0f pkt/s", snap.RxPktsPerSec, snap.TxPktsPerSec),
			fmt.Sprintf("累计 ↓%d / ↑%d 包", snap.Status.RxPackets, snap.Status.TxPackets),
		)
		bandwidthDetail := fmt.Sprintf("丢帧 %d", snap.Status.DroppedFrames)
		if snap.Running {
			if snap.DownloadMbps > 0 {
				bandwidthDetail += fmt.Sprintf(" · 下载上限 %.2f Mbps", snap.DownloadMbps)
			} else if snap.Config.UplinkMbps > 0 {
				bandwidthDetail += " · 下载暂停，优先保障实时通信"
			} else {
				bandwidthDetail += " · 下载不限速"
			}
		}
		a.metricCard(
			c,
			"实时带宽",
			fmt.Sprintf("↓%.1f / ↑%.1f KB/s", snap.RxKBPerSec, snap.TxKBPerSec),
			bandwidthDetail,
		)
		a.metricCard(
			c,
			"模型与世界缓存",
			fmt.Sprintf("VRM %d · USD %d", snap.AvatarCount, snap.WorldCount),
			fmt.Sprintf("VRM %.1f MB · USD %.1f MB", float64(snap.AvatarBytes)/(1024*1024), float64(snap.WorldBytes)/(1024*1024)),
		)
	})
}

func (a *ServerApp) metricCard(c *ui.Context, title, value, sub string) {
	ui.Column(c).Grow(1).Padding(12, 14).Radius(10).Background(colCard).Border(1, colBorder).Gap(4).Children(func() {
		ui.Text(c, title).FontSize(12).TextColor(colMuted)
		ui.Text(c, value).FontSize(17).Bold().TextColor(colText)
		ui.Text(c, sub).FontSize(11).TextColor(colMuted)
	})
}

func (a *ServerApp) renderRoomsTab(c *ui.Context, snap DashboardSnapshot) {
	saving, feedback, feedbackErr := a.roomStatus()

	if a.roomEditorOpen && a.roomEditing && !saving {
		stillExists := false
		for i := range snap.Rooms {
			if snap.Rooms[i].RoomID == a.roomEditID {
				stillExists = true
				break
			}
		}
		if !stillExists {
			a.roomEditorOpen = false
			a.roomEditing = false
			a.lastEditorAddedHeight = 0
		}
	}

	privateRoomCount := 0
	for _, r := range snap.Rooms {
		if r.Visibility.IsPrivate() {
			privateRoomCount++
		}
	}

	filteredRooms := make([]core.RoomSnapshot, 0, len(snap.Rooms))
	for _, r := range snap.Rooms {
		if a.roomWorldFilter != "" {
			wid := r.WorldID
			if wid == "" {
				wid = protocol.BuiltInXRWorldID
			}
			if wid != a.roomWorldFilter {
				continue
			}
		}
		filteredRooms = append(filteredRooms, r)
	}

	ui.Column(c.Key("tab-rooms")).FillWidth().Grow(1).Gap(10).Children(func() {
		// Pinned room management toolbar (stays visible regardless of scroll depth)
		ui.Row(c.Key("rooms-toolbar")).FillWidth().Padding(10, 14).Radius(10).Background(colCard).Border(1, colBorder).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, "房间与玩家").FontSize(14).Bold().TextColor(colText)
			ui.Badge(c, fmt.Sprintf("共 %d 个房间", maxInt(1, len(snap.Rooms))))
			if privateRoomCount > 0 {
				ui.Box(c).Padding(2, 8).Radius(99).Background(colAmberBg).Border(1, colAmber).Children(func() {
					ui.Text(c, fmt.Sprintf("🔒 私密 %d", privateRoomCount)).FontSize(11).Bold().TextColor(colAmber)
				})
			}
			ui.Text(c, "持久化文件："+filepath.Base(snap.RoomsConfigPath)).FontSize(11).TextColor(colMuted)
			ui.Spacer(c)
			if feedback != "" && !a.roomEditorOpen {
				fbCol := colGreen
				if feedbackErr {
					fbCol = colRed
				}
				ui.Text(c, feedback).FontSize(12).TextColor(fbCol)
			}
			if a.roomEditorOpen && !a.roomEditing {
				if ui.Button(c, "收起编辑器").Disabled(saving).Clicked() {
					a.closeRoomEditor()
				}
			} else {
				if a.roomEditorOpen && a.roomEditing {
					ui.Box(c).Padding(3, 10).Radius(99).Background(colAccentBg).Border(1, colAccent).Children(func() {
						ui.Text(c, fmt.Sprintf("正在编辑房间 #%d", a.roomEditID)).FontSize(11).Bold().TextColor(colInfoLog)
					})
					if ui.Button(c, "收起编辑器").Disabled(saving).Clicked() {
						a.closeRoomEditor()
					}
				}
				if ui.PrimaryButton(c, "+ 新建房间").Disabled(saving).Clicked() {
					if a.roomWorldFilter != "" {
						var matched *core.WorldSnapshot
						for i := range snap.Worlds {
							if snap.Worlds[i].WorldID == a.roomWorldFilter {
								matched = &snap.Worlds[i]
								break
							}
						}
						if matched != nil {
							a.openCreateRoomEditorForWorld(snap.Config, *matched)
						} else {
							a.openCreateRoomEditor(snap.Config)
						}
					} else {
						a.openCreateRoomEditor(snap.Config)
					}
				}
			}
		})

		// World filter bar
		if len(snap.Worlds) > 0 {
			ui.Row(c.Key("rooms-world-filter")).FillWidth().Padding(6, 10).Radius(8).Background(colSectionBg).Border(1, colBorder).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, "按世界筛选:").FontSize(12).TextColor(colMuted)
				if a.roomWorldFilter == "" {
					ui.PrimaryButton(c, fmt.Sprintf("全部 (%d)", len(snap.Rooms))).Clicked()
				} else if ui.Button(c, fmt.Sprintf("全部 (%d)", len(snap.Rooms))).Clicked() {
					a.roomWorldFilter = ""
				}
				for _, w := range snap.Worlds {
					wItem := w
					label := fmt.Sprintf("%s (%d)", wItem.Name, wItem.TotalRoomCount)
					if a.roomWorldFilter == wItem.WorldID {
						ui.PrimaryButton(c, label).Clicked()
					} else if ui.Button(c, label).Clicked() {
						a.roomWorldFilter = wItem.WorldID
					}
				}
			})
		}

		scrollEl := ui.Scroll(c.Key("rooms-scroll")).FillWidth().Grow(1).TrackScroll(&a.roomsScroll)
		scrollBounds := scrollEl.Bounds()
		scrollEl.Children(func() {
			ui.Column(c.Key("rooms-scroll-content")).FillWidth().Gap(10).Children(func() {
				// Creating a new room renders right under the top toolbar
				if a.roomEditorOpen && !a.roomEditing {
					createPanel := a.renderRoomEditor(c.Key("create-room-editor"), snap, saving, feedback, feedbackErr)
					if h := createPanel.Bounds().H; h > 0 {
						a.lastEditorAddedHeight = h + 10
					}
				}

				if !snap.Running {
					ui.Box(c.Key("offline-banner")).FillWidth().Padding(14).Radius(10).Background(colCardAlt).Border(1, colBorder).Children(func() {
						ui.Text(c, "服务器当前未运行。下方展示已持久化的房间配置，启动服务器后将自动加载并对外提供世界与房间服务。").FontSize(12).TextColor(colMuted)
					})
				}

				if len(filteredRooms) == 0 {
					ui.Box(c.Key("empty-filter-rooms")).FillWidth().Padding(16).Radius(10).Background(colCard).Border(1, colBorder).Children(func() {
						ui.Text(c, "当前筛选的世界下暂无运行中的房间，可点击右上角「+ 新建房间」快速开房。").FontSize(13).TextColor(colMuted)
					})
				}

				for idx, room := range filteredRooms {
					roomIdx := idx
					rm := room
					isEditingThis := a.roomEditorOpen && a.roomEditing && a.roomEditID == rm.RoomID

					padY, padX := float32(14), float32(16)
					borderW := float32(1)
					borderCol := colBorder
					if isEditingThis {
						// Compensate 1px extra border so inner card content stays pixel-aligned
						padY, padX = 13, 15
						borderW = 2
						borderCol = colAccent
					} else if rm.Visibility.IsPrivate() {
						borderCol = colAmber
					}

					cardEl := ui.Column(c.Key(roomCardKey{roomID: rm.RoomID})).FillWidth().Padding(padY, padX).Radius(10).Background(colCard).Border(borderW, borderCol).Gap(10)
					cardBounds := cardEl.Bounds()
					cardEl.Children(func() {
						ui.Row(c.Key("card-header")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
							if bmp := a.loadCachedCoverBitmap(rm.CoverHash, ""); bmp != nil {
								ui.Image(c, bmp).Width(72).Height(48).Radius(6)
							}
							ui.Column(c).Grow(1).Gap(4).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Text(c, fmt.Sprintf("房间 #%d · %s", rm.RoomID, rm.Name)).FontSize(15).Bold().TextColor(colText)
									if isEditingThis {
										ui.Box(c).Padding(2, 8).Radius(99).Background(colAccentBg).Border(1, colAccent).Children(func() {
											ui.Text(c, "编辑中").FontSize(11).Bold().TextColor(colInfoLog)
										})
									}
									if rm.Visibility.IsPrivate() {
										ui.Box(c).Padding(2, 8).Radius(99).Background(colAmberBg).Border(1, colAmber).Children(func() {
											ui.Text(c, "🔒 私密房间").FontSize(11).Bold().TextColor(colAmber)
										})
									}
									wLabel := rm.WorldName
									if wLabel == "" {
										if rm.WorldID == protocol.BuiltInXRWorldID || rm.WorldType != protocol.WorldTypeUSD {
											wLabel = protocol.BuiltInXRWorldName
										} else {
											wLabel = "3D 世界"
										}
									}
									ui.Badge(c, "世界: "+wLabel)
									ui.Badge(c, rm.LayoutType.String())
									switch rm.WorldType {
									case protocol.WorldTypeXR:
										ui.Badge(c, "XR 空间")
									case protocol.WorldTypeUSD:
										ui.Badge(c, "USD 世界")
									default:
										ui.Badge(c, "默认空间")
									}
									if rm.Persistent {
										ui.Badge(c, "常驻")
									}
									ui.Badge(c, fmt.Sprintf("%d / %d 人", len(rm.Players), rm.MaxPlayers))
								})
								if rm.Visibility.IsPrivate() {
									ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
										codeVal := rm.InviteCode
										if codeVal == "" {
											codeVal = "------"
										}
										ui.Box(c).Padding(3, 10).Radius(6).Background(colAmberBg).Border(1, colAmber).Children(func() {
											ui.Text(c, "联机码: "+codeVal).FontSize(12).Bold().TextColor(colAmber)
										})
										if rm.InviteCode != "" {
											codeToCopy := rm.InviteCode
											if ui.Button(c, "复制联机码").Label(fmt.Sprintf("复制房间 #%d 联机码", rm.RoomID)).Clicked() {
												if !a.disableClipboard {
													mygo.Clipboard.WriteText(codeToCopy)
												}
												a.copyFeedbackText = "已复制联机码 " + codeToCopy
												a.copyFeedbackUntil = time.Now().Add(3 * time.Second)
												a.setRoomFeedback("已复制私密房间联机码："+codeToCopy, false)
											}
										}
										if rm.CreatorName != "" {
											ui.Text(c, "创建者："+rm.CreatorName).FontSize(11).TextColor(colMuted)
										}
										ui.Text(c, "仅双向好友可见，非好友凭联机码加入").FontSize(11).TextColor(colMuted)
									})
								}
								if rm.WorldType == protocol.WorldTypeUSD {
									assetDesc := rm.WorldAssetName
									if assetDesc == "" && rm.USDZPath != "" {
										assetDesc = filepath.Base(rm.USDZPath)
									}
									sizeInfo := ""
									if rm.WorldAssetPlainSize > 0 {
										sizeInfo = fmt.Sprintf(" · %.1f MB", float64(rm.WorldAssetPlainSize)/(1024*1024))
									}
									hashInfo := ""
									if len(rm.WorldAssetHash) >= 12 {
										hashInfo = fmt.Sprintf(" · SHA256 %s...", rm.WorldAssetHash[:12])
									}
									rotInfo := ""
									rot := core.NormalizeWorldRotationDeg(rm.WorldRotationDeg)
									if rot[0] != 0 || rot[1] != 0 || rot[2] != 0 {
										rotInfo = fmt.Sprintf(" · 旋转(%s°, %s°, %s°)", formatRotDeg(rot[0]), formatRotDeg(rot[1]), formatRotDeg(rot[2]))
									}
									kindLabel := "USDZ 模型"
									if rm.WorldAssetKind == core.WorldAssetKindBundle || strings.HasSuffix(strings.ToLower(assetDesc), ".bundle") {
										if rm.WorldAssetScene != "" {
											kindLabel = fmt.Sprintf("PICO AssetBundle (场景 %s)", rm.WorldAssetScene)
										} else {
											kindLabel = "PICO AssetBundle"
										}
									} else if rm.WorldAssetKind == core.WorldAssetKindGLB || core.IsGLBFile(assetDesc) {
										kindLabel = "Godot GLB 模型"
									}
									glbTag := ""
									if rm.WorldGlbHash != "" || rm.GLBPath != "" {
										glbTag = " · Godot GLB ✓"
									}
									ui.Text(c, fmt.Sprintf("%s：%s%s%s%s%s", kindLabel, assetDesc, sizeInfo, glbTag, rotInfo, hashInfo)).FontSize(12).TextColor(colInfoLog)
								}
							})

							if isEditingThis {
								if ui.Button(c, "收起编辑").Label(fmt.Sprintf("收起编辑房间 #%d", rm.RoomID)).Disabled(saving).Clicked() {
									a.closeRoomEditor()
								}
							} else {
								if ui.Button(c, "编辑").Label(fmt.Sprintf("编辑房间 #%d", rm.RoomID)).Disabled(saving).Clicked() {
									a.switchInlineRoomEditor(rm, roomIdx, filteredRooms, cardBounds, scrollBounds)
								}
							}
							if rm.RoomID != protocol.LobbyRoomID {
								targetID := rm.RoomID
								if ui.Button(c, "删除").Label(fmt.Sprintf("删除房间 #%d", rm.RoomID)).Disabled(saving).Clicked() {
									if a.roomEditing && a.roomEditID == targetID {
										a.closeRoomEditor()
									}
									go func(id uint32) {
										if err := a.ctrl.DeleteRoom(id); err != nil {
											a.setRoomFeedback("删除失败："+err.Error(), true)
										} else {
											a.setRoomFeedback(fmt.Sprintf("已删除房间 #%d", id), false)
										}
										a.ctrl.notify()
									}(targetID)
								}
							}
						})

						// Inline editing: expand directly within the clicked room's card!
						if isEditingThis {
							inlineWrap := ui.Column(c.Key("inline-room-editor")).FillWidth().Gap(10)
							inlineWrap.Children(func() {
								ui.Divider(c)
								a.renderRoomEditor(c, snap, saving, feedback, feedbackErr)
							})
							if h := inlineWrap.Bounds().H; h > 0 {
								a.lastEditorAddedHeight = h + 10
							}
						}

						if snap.Running {
							ui.Divider(c)
							if len(rm.Players) == 0 {
								addr := "127.0.0.1:25545"
								if len(snap.LANAddresses) > 0 {
									addr = snap.LANAddresses[0]
								}
								ui.Text(c, fmt.Sprintf("当前房间暂无在房玩家。请在客户端输入 %s 加入联机。", addr)).FontSize(13).TextColor(colMuted)
							} else {
								a.renderPlayerTable(c, rm.Players, true)
							}
						}
					})
				}

				if len(snap.SocialPlayers) > 0 {
					ui.Column(c.Key("social-players-card")).FillWidth().Padding(14, 16).Radius(10).Background(colCard).Border(1, colBorder).Gap(10).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, "在线大厅 / 社交连接（未进房）").FontSize(15).Bold().TextColor(colText)
							ui.Badge(c, fmt.Sprintf("%d 人在线", len(snap.SocialPlayers)))
						})
						ui.Divider(c)
						a.renderPlayerTable(c, snap.SocialPlayers, false)
					})
				}
			})
		})
	})
}

func renderEditorSection(c *ui.Context, key, title, hint string, headerExtra func(), body func()) ui.Element {
	sec := ui.Column(c.Key(key)).Grow(1).FillWidth().Padding(10, 12).Radius(8).Background(colSectionBg).Border(1, colBorder).Gap(8)
	sec.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, title).FontSize(12).Bold().TextColor(colInfoLog)
			if hint != "" {
				ui.Text(c, hint).FontSize(11).TextColor(colMuted)
			}
			if headerExtra != nil {
				ui.Spacer(c)
				headerExtra()
			}
		})
		body()
	})
	return sec
}

func (a *ServerApp) describeUSDModelBadge() (string, string, ui.Color) {
	usdz := strings.TrimSpace(a.roomUSDZPath)
	switch {
	case usdz != "":
		switch {
		case core.IsSpatialBundleFile(usdz):
			return "PICO Bundle", filepath.Base(usdz), colGreen
		case core.IsGLBFile(usdz):
			return "仅 Godot GLB", filepath.Base(usdz), colAmber
		default:
			return "USDZ 模型", filepath.Base(usdz), colInfoLog
		}
	case strings.TrimSpace(a.roomWorldHash) != "":
		h := strings.TrimSpace(a.roomWorldHash)
		if len(h) > 12 {
			h = h[:12] + "..."
		}
		return "已缓存世界资产", "SHA256 " + h, colGreen
	default:
		return "待选择模型", "请选择本地 .bundle / .usdz / .glb 文件", colAmber
	}
}

func (a *ServerApp) describeCompanionGLBStatus() (string, ui.Color) {
	usdz := strings.TrimSpace(a.roomUSDZPath)
	glb := strings.TrimSpace(a.roomGLBPath)
	switch {
	case core.IsGLBFile(usdz):
		return "主模型即为 .glb（仅 Godot 桌面端渲染；如需支持 PICO 请用 world-toolkit 生成 .bundle/.usdz）", colAmber
	case glb != "":
		return "已就绪：" + filepath.Base(glb) + "（支持 Godot 桌面端）", colGreen
	case strings.TrimSpace(a.roomGlbHash) != "":
		return "已缓存配套 GLB ✓（支持 Godot 桌面端）", colGreen
	case usdz != "":
		return "未匹配同名 .glb（仅 PICO 端可渲染；可用 world-toolkit 一键转换）", colMuted
	default:
		return "可选：选择主模型后将自动检测同目录下的同名 .glb", colMuted
	}
}

func (a *ServerApp) renderRoomEditor(c *ui.Context, snap DashboardSnapshot, saving bool, feedback string, feedbackErr bool) ui.Element {
	title := "新建持久化房间"
	subtitle := "选择所属世界并配置公开/私密可见性；私密房间会自动生成 6 位联机码"
	borderW := float32(1.5)
	borderCol := colAccent
	if a.roomEditing {
		title = fmt.Sprintf("编辑房间 #%d", a.roomEditID)
		if a.roomEditID == protocol.LobbyRoomID {
			subtitle = "公共大厅 #0（默认入场房间，不可删除，修改后自动持久化至 rooms.json）"
		} else {
			subtitle = "修改将实时同步给所有在线客户端，并持久化至 rooms.json"
		}
		borderW = 1
		borderCol = colBorder
	}

	var boundWorld *core.WorldSnapshot
	for i := range snap.Worlds {
		if snap.Worlds[i].WorldID == a.roomWorldID {
			boundWorld = &snap.Worlds[i]
			break
		}
	}
	boundCustomUSD := boundWorld != nil && !boundWorld.BuiltIn && boundWorld.WorldType == protocol.WorldTypeUSD

	panel := ui.Column(c).FillWidth().Padding(14, 16).Radius(10).Background(colCardAlt).Border(borderW, borderCol).Gap(10)
	panel.Children(func() {
		// Editor header bar
		ui.Row(c.Key("editor-header")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, title).FontSize(15).Bold().TextColor(colText)
			if a.roomEditing && a.roomEditID == protocol.LobbyRoomID {
				ui.Badge(c, "公共大厅")
			} else if a.roomVisibility == 1 {
				ui.Box(c).Padding(2, 8).Radius(99).Background(colAmberBg).Border(1, colAmber).Children(func() {
					ui.Text(c, "🔒 私密房间").FontSize(11).Bold().TextColor(colAmber)
				})
			} else {
				ui.Badge(c, "公开房间")
			}
			ui.Spacer(c)
			ui.Text(c, subtitle).FontSize(11).TextColor(colMuted)
		})

		// World selection bar (bind room to XR 世界 or any registered 3D world)
		if len(snap.Worlds) > 0 && (!a.roomEditing || a.roomEditID != protocol.LobbyRoomID) {
			renderEditorSection(c, "sec-world-select", "所属世界", "从世界库中选择地图模板（如需添加新世界请前往「世界管理」标签页）", nil, func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					for _, w := range snap.Worlds {
						wItem := w
						if a.roomWorldID == wItem.WorldID {
							ui.PrimaryButton(c, wItem.Name).Disabled(saving).Clicked()
						} else if ui.Button(c, wItem.Name).Disabled(saving).Clicked() {
							a.roomWorldID = wItem.WorldID
							if wItem.WorldType == protocol.WorldTypeUSD {
								a.roomWorldType = int(protocol.WorldTypeUSD)
								a.roomUSDZPath = wItem.USDZPath
								a.roomGLBPath = wItem.GLBPath
								a.roomWorldHash = wItem.WorldAssetHash
								a.roomGlbHash = wItem.WorldGlbHash
								a.roomCoverPath = wItem.CoverPath
								a.roomCoverHash = wItem.CoverHash
								rot := core.NormalizeWorldRotationDeg(wItem.WorldRotationDeg)
								a.roomRotX, a.roomRotY, a.roomRotZ = formatRotDeg(rot[0]), formatRotDeg(rot[1]), formatRotDeg(rot[2])
							} else {
								a.roomWorldType = int(protocol.WorldTypeDefault)
							}
						}
					}
				})
			})
		}

		// Row 1: Left = (基础信息 + 房间封面预览与选择), Right = (空间与排布)
		ui.Row(c.Key("editor-top-grid")).FillWidth().AlignItems(ui.Stretch).Gap(10).Children(func() {
			ui.Column(c.Key("editor-left-col")).Grow(1).Gap(8).Children(func() {
				renderEditorSection(c, "sec-basic", "基础信息", "名称、人数上限与可见性", nil, func() {
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						ui.Column(c).Grow(3).Children(func() {
							ui.Field(c, "房间名称", func() {
								ui.TextInput(c, &a.roomName).FillWidth().Placeholder("例如：教室空间 / 好友私密局")
							})
						})
						ui.Column(c).Grow(1).MinWidth(92).Children(func() {
							ui.Field(c, "最大人数", func() {
								ui.TextInput(c, &a.roomMaxPlayers).FillWidth().Placeholder("7")
							})
						})
					})
					if !a.roomEditing || a.roomEditID != protocol.LobbyRoomID {
						ui.Field(c, "房间可见性", func() {
							ui.Segmented(c, &a.roomVisibility, "公开房间", "🔒 私密房间（好友可见/联机码加入）")
						})
						ui.Checkbox(c, &a.roomPersistent, "常驻房间（重启保留，3D 世界常驻房不会无人销毁）")
					}
				})

				renderEditorSection(c, "sec-cover", "房间封面预览与选择", "可选 · PNG / JPG / WebP", nil, func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
						if bmp := a.loadCachedCoverBitmap(a.roomCoverHash, a.roomCoverPath); bmp != nil {
							ui.Image(c, bmp).Width(72).Height(46).Radius(6)
						} else {
							ui.Box(c).Width(72).Height(46).Radius(6).Background(colCard).Border(1, colBorder).Center().Children(func() {
								ui.Text(c, "无封面").FontSize(11).TextColor(colMuted)
							})
						}

						ui.Column(c).Grow(1).Gap(4).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.TextInput(c, &a.roomCoverPath).Grow(1).Placeholder("留空将继承所属世界封面")
								if ui.Button(c, "选择封面...").Disabled(saving).Clicked() && !a.disableDialogs {
									go a.pickCoverFile()
								}
								if a.roomCoverPath != "" || a.roomCoverHash != "" {
									if ui.Button(c, "清除").Disabled(saving).Clicked() {
										a.roomCoverPath = ""
										a.roomCoverHash = ""
									}
								}
							})
							if a.loadCachedCoverBitmap(a.roomCoverHash, a.roomCoverPath) != nil {
								ui.Text(c, "封面预览已就绪（保存时自动同步缓存）").FontSize(11).TextColor(colGreen)
							} else if strings.TrimSpace(a.roomCoverPath) != "" {
								ui.Text(c, "待保存封面："+filepath.Base(strings.TrimSpace(a.roomCoverPath))).FontSize(11).TextColor(colAmber)
							} else {
								ui.Text(c, "留空时默认继承所属世界封面").FontSize(11).TextColor(colMuted)
							}
						})
					})
				})
			})

			renderEditorSection(c, "sec-space", "空间与排布", "世界类型、座位排布与圆桌半径", nil, func() {
				if boundCustomUSD {
					ui.Box(c).FillWidth().Padding(8, 10).Radius(6).Background(colAccentBg).Border(1, colAccent).Children(func() {
						ui.Text(c, fmt.Sprintf("已绑定 3D 世界「%s」，将自动继承其模型、GLB 与旋转设置", boundWorld.Name)).FontSize(12).TextColor(colInfoLog)
					})
				} else {
					ui.Field(c, "世界类型", func() {
						ui.Segmented(c, &a.roomWorldType, "0: Default 默认", "1: XR 空间", "2: USD 模型")
					})
				}
				ui.Field(c, "座位排布", func() {
					ui.Segmented(c, &a.roomLayout, "0: Round (圆环)", "1: Side by side (平行)")
				})
				radLabel := "圆桌半径 (米，0.5 ~ 10.0)"
				if protocol.RoomLayoutType(a.roomLayout) == protocol.RoomLayoutSideBySide {
					radLabel = "圆桌半径 (米，当前并排布局下不生效)"
				}
				ui.Field(c, radLabel, func() {
					ui.TextInput(c, &a.roomRoundRadius).FillWidth().Placeholder("1.125")
				})
			})
		})

		// Row 2 (conditional): legacy unbound USD 世界资源
		if !boundCustomUSD && protocol.RoomWorldType(a.roomWorldType) == protocol.WorldTypeUSD {
			badgeTxt, badgeSub, badgeCol := a.describeUSDModelBadge()
			renderEditorSection(c, "sec-usd", "USD 世界资源", "", func() {
				ui.Box(c).Padding(2, 8).Radius(99).Background(colCardAlt).Border(1, badgeCol).Children(func() {
					ui.Text(c, badgeTxt+" · "+badgeSub).FontSize(11).TextColor(badgeCol)
				})
				if ui.Button(c, "打开 world-toolkit 目录").Disabled(saving).Clicked() && !a.disableDialogs {
					go a.openWorldToolkitDir()
				}
			}, func() {
				ui.Field(c, "USDZ / Bundle 主模型路径 (.bundle / .usdz / .usd / .glb)", func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &a.roomUSDZPath).Grow(1).Placeholder("选择本地 .bundle / .usdz / .glb 文件路径").OnChange(func() {
							a.onUSDZPathEdited()
						})
						if ui.Button(c, "选择模型...").Disabled(saving).Clicked() && !a.disableDialogs {
							go a.pickUSDZFile()
						}
					})
				})

				if len(a.presetUSDZPaths) > 0 {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "内置测试模型:").FontSize(11).TextColor(colMuted)
						for _, p := range a.presetUSDZPaths {
							presetPath := p
							label := filepath.Base(presetPath)
							if ui.Button(c, label).Disabled(saving).Clicked() {
								a.roomUSDZPath = presetPath
								a.roomGLBPath = core.FindExistingCompanionGLB(presetPath)
								a.roomGlbHash = ""
								a.refreshShaderGraphHintAsync(presetPath)
								if strings.TrimSpace(a.roomName) == "" {
									a.roomName = strings.TrimSuffix(label, filepath.Ext(label))
								}
							}
						}
					})
				}

				if sgCount := a.shaderGraphHintFor(a.roomUSDZPath); sgCount > 0 {
					ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(colAmberBg).Border(1, colAmber).AlignItems(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprintf("检测到 %d 个 Spatial Editor ShaderGraph 材质：直接加载 .usdz 在 PICO 端会丢失材质，请使用 world-toolkit 编译为 .bundle", sgCount)).FontSize(11).TextColor(colAmber)
					})
				}

				ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(10).Children(func() {
					// Left sub-panel: Companion GLB status & path
					glbStatus, glbCol := a.describeCompanionGLBStatus()
					ui.Column(c).Grow(3).Gap(4).Children(func() {
						ui.Field(c, "配套 Godot 模型 (.glb，可选，留空自动匹配同名 .glb)", func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.TextInput(c, &a.roomGLBPath).Grow(1).Placeholder("可选：本地 .glb 文件路径（用于 Godot 桌面端渲染）")
								if ui.Button(c, "选择 .glb...").Disabled(saving).Clicked() && !a.disableDialogs {
									go a.pickGLBFile()
								}
								if strings.TrimSpace(a.roomGLBPath) != "" || strings.TrimSpace(a.roomGlbHash) != "" {
									if ui.Button(c, "清除 GLB").Disabled(saving).Clicked() {
										a.roomGLBPath = ""
										a.roomGlbHash = ""
									}
								}
							})
						})
						ui.Text(c, glbStatus).FontSize(11).TextColor(glbCol)
					})

					// Right sub-panel: X / Y / Z rotation & quick step buttons
					ui.Column(c).Grow(2).Gap(4).Children(func() {
						ui.Field(c, "绕世界原点旋转矫正 (X / Y / Z 度 °)", func() {
							ui.Column(c).FillWidth().Gap(5).Children(func() {
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, "X").FontSize(12).Bold().TextColor(colMuted)
									ui.TextInput(c, &a.roomRotX).Grow(1).Placeholder("0")
									ui.Text(c, "Y").FontSize(12).Bold().TextColor(colMuted)
									ui.TextInput(c, &a.roomRotY).Grow(1).Placeholder("0")
									ui.Text(c, "Z").FontSize(12).Bold().TextColor(colMuted)
									ui.TextInput(c, &a.roomRotZ).Grow(1).Placeholder("0")
								})
								ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
									if ui.Button(c, "归零").Disabled(saving).Clicked() {
										a.roomRotX = "0"
										a.roomRotY = "0"
										a.roomRotZ = "0"
									}
									if ui.Button(c, "X -90°").Disabled(saving).Clicked() {
										a.bumpRoomRot(0, -90)
									}
									if ui.Button(c, "X +90°").Disabled(saving).Clicked() {
										a.bumpRoomRot(0, 90)
									}
									if ui.Button(c, "Y +90°").Disabled(saving).Clicked() {
										a.bumpRoomRot(1, 90)
									}
									if ui.Button(c, "Y 180°").Disabled(saving).Clicked() {
										a.bumpRoomRot(1, 180)
									}
									if ui.Button(c, "Z +90°").Disabled(saving).Clicked() {
										a.bumpRoomRot(2, 90)
									}
								})
							})
						})
					})
				})
			})
		}

		// Row 3: Inline Action Bar + Immediate Feedback next to Save / Cancel
		ui.Row(c.Key("editor-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			saveLabel := "保存并创建房间"
			if a.roomEditing {
				saveLabel = "保存修改"
			}
			if saving {
				saveLabel = "处理中..."
			}
			if ui.PrimaryButton(c, saveLabel).Disabled(saving).Clicked() {
				a.submitRoomFormAsync()
			}
			if ui.Button(c, "取消").Disabled(saving).Clicked() {
				a.closeRoomEditor()
			}
			if feedback != "" {
				fbBg := colGreenBg
				fbBorder := colGreen
				fbCol := colGreen
				if feedbackErr {
					fbBg = colRedBg
					fbBorder = colRed
					fbCol = colRed
				} else if saving {
					fbBg = colAccentBg
					fbBorder = colAccent
					fbCol = colInfoLog
				}
				ui.Row(c).Padding(6, 12).Radius(6).Background(fbBg).Border(1, fbBorder).AlignItems(ui.Center).Children(func() {
					ui.Text(c, feedback).FontSize(12).TextColor(fbCol)
				})
			}
		})
	})
	return panel
}

func (a *ServerApp) pickUSDZFile() {
	defaultPath := ""
	if len(a.presetUSDZPaths) > 0 {
		defaultPath = filepath.Dir(a.presetUSDZPaths[0])
	}
	var filters []mygo.FileFilter
	// On macOS, `.bundle` maps to the built-in package UTI (`com.apple.bundle`),
	// which can gray out flat ZIP `.bundle` files in NSOpenPanel when strict content-type
	// filters are applied; allow picking any file on darwin and validate extension below.
	if runtime.GOOS != "darwin" {
		filters = []mygo.FileFilter{
			{Name: "3D 世界模型 (.bundle / .usdz / .usd / .glb)", Extensions: []string{"bundle", "usdz", "usd", "usdc", "usda", "glb", "gltf"}},
		}
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择世界模型 (.bundle / .usdz / .glb)",
		DefaultPath: defaultPath,
		Filters:     filters,
	})
	if err != nil || len(paths) == 0 {
		return
	}
	chosen := paths[0]
	if !core.IsAllowedWorldExtension(chosen) {
		a.setRoomFeedback("不支持的世界模型格式，请选择 .bundle / .usdz / .usd / .glb / .gltf 文件", true)
		return
	}
	mygo.RunOnMain(func() {
		a.roomUSDZPath = chosen
		a.roomGLBPath = core.FindExistingCompanionGLB(chosen)
		a.roomGlbHash = ""
		a.refreshShaderGraphHintAsync(chosen)
		if strings.TrimSpace(a.roomName) == "" {
			base := filepath.Base(chosen)
			a.roomName = strings.TrimSuffix(base, filepath.Ext(base))
		}
		a.ctrl.notify()
	})
}

func (a *ServerApp) pickGLBFile() {
	defaultPath := ""
	if strings.TrimSpace(a.roomUSDZPath) != "" {
		defaultPath = filepath.Dir(strings.TrimSpace(a.roomUSDZPath))
	} else if len(a.presetUSDZPaths) > 0 {
		defaultPath = filepath.Dir(a.presetUSDZPaths[0])
	}
	var filters []mygo.FileFilter
	// Avoid dynamic/unregistered `.glb`/`.gltf` UTI filtering quirks in NSOpenPanel on macOS.
	if runtime.GOOS != "darwin" {
		filters = []mygo.FileFilter{
			{Name: "glTF 二进制世界模型 (.glb / .gltf)", Extensions: []string{"glb", "gltf"}},
		}
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择 Godot 世界模型 (.glb / .gltf)",
		DefaultPath: defaultPath,
		Filters:     filters,
	})
	if err != nil || len(paths) == 0 {
		return
	}
	chosen := paths[0]
	if !core.IsGLBFile(chosen) {
		a.setRoomFeedback("不支持的 Godot 模型格式，请选择 .glb 或 .gltf 文件", true)
		return
	}
	mygo.RunOnMain(func() {
		a.roomGLBPath = chosen
		a.roomGlbHash = ""
		a.ctrl.notify()
	})
}

func (a *ServerApp) pickCoverFile() {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: "选择房间封面图片",
		Filters: []mygo.FileFilter{
			{Name: "图片文件", Extensions: []string{"png", "jpg", "jpeg", "webp"}},
		},
	})
	if err != nil || len(paths) == 0 {
		return
	}
	chosen := paths[0]
	mygo.RunOnMain(func() {
		a.roomCoverPath = chosen
		a.ctrl.notify()
	})
}

func (a *ServerApp) renderPlayerTable(c *ui.Context, players []core.PlayerSnapshot, inRoom bool) {
	ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(colCardAlt).Gap(8).Children(func() {
		if inRoom {
			ui.Text(c, "座位").Width(52).FontSize(12).Bold().TextColor(colMuted)
		} else {
			ui.Text(c, "状态").Width(52).FontSize(12).Bold().TextColor(colMuted)
		}
		ui.Text(c, "UUID").Width(105).FontSize(12).Bold().TextColor(colMuted)
		ui.Text(c, "昵称").Grow(1).FontSize(12).Bold().TextColor(colMuted)
		ui.Text(c, "类型").Width(72).FontSize(12).Bold().TextColor(colMuted)
		if inRoom {
			ui.Text(c, "VRM Hash").Width(110).FontSize(12).Bold().TextColor(colMuted)
		}
		ui.Text(c, "上线时间").Width(70).FontSize(12).Bold().TextColor(colMuted)
		ui.Text(c, "权限管理").Width(112).FontSize(12).Bold().TextColor(colMuted)
	})

	for _, p := range players {
		hashLabel := "默认占位体"
		if len(p.AvatarHash) >= 12 {
			hashLabel = p.AvatarHash[:12] + "..."
		}
		uuidLabel := p.UUID
		if len(uuidLabel) > 12 {
			uuidLabel = uuidLabel[:12] + "..."
		}
		leadLabel := "社交"
		leadColor := colInfoLog
		if inRoom {
			leadLabel = fmt.Sprintf("#%d", p.SeatIndex)
			leadColor = colAmber
		}
		nameLabel := fmt.Sprintf("%s (#%d)", p.Name, p.PlayerID)
		if p.IsAdmin {
			nameLabel += " [管理员]"
		}
		ui.Row(c).FillWidth().Padding(7, 10).Radius(6).Border(1, colBorder).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, leadLabel).Width(52).FontSize(12).Bold().TextColor(leadColor)
			ui.Text(c, uuidLabel).Width(105).FontSize(12).Bold().TextColor(colInfoLog)
			ui.Text(c, nameLabel).Grow(1).FontSize(13).TextColor(colText)
			ui.Text(c, p.ClientType.String()).Width(72).FontSize(12).TextColor(colGreen)
			if inRoom {
				ui.Text(c, hashLabel).Width(110).FontSize(12).TextColor(colMuted)
			}
			ui.Text(c, p.JoinedAt.Format("15:04:05")).Width(70).FontSize(12).TextColor(colMuted)
			ui.Row(c).Width(112).AlignItems(ui.Center).Children(func() {
				playerUUID := p.UUID
				if p.IsAdmin {
					if ui.Button(c, "取消管理员").Clicked() {
						go func(u string) { _ = a.ctrl.SetPlayerAdmin(u, false) }(playerUUID)
					}
				} else {
					if ui.Button(c, "设为管理员").Clicked() {
						go func(u string) { _ = a.ctrl.SetPlayerAdmin(u, true) }(playerUUID)
					}
				}
			})
		})
	}
}

func (a *ServerApp) renderConfigTab(c *ui.Context, snap DashboardSnapshot) {
	ui.Scroll(c.Key("config-scroll")).FillWidth().Grow(1).TrackScroll(&a.configScroll).Children(func() {
		ui.Column(c).FillWidth().Padding(16).Radius(10).Background(colCard).Border(1, colBorder).Gap(12).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "配置文件："+snap.ConfigPath).FontSize(13).TextColor(colMuted)
				ui.Spacer(c)
				if ui.Button(c, "还原当前配置").Clicked() {
					a.syncFormFromConfig(snap.Config)
					a.configFeedback = "已还原为当前生效配置"
					a.configFeedbackErr = false
				}
			})

			ui.Row(c).FillWidth().Gap(12).Children(func() {
				ui.Column(c).Grow(1).Gap(10).Children(func() {
					ui.Field(c, "服务器名称", func() {
						ui.TextInput(c, &a.cfgServerName).FillWidth().Placeholder("GoXRealm Server")
					})
					ui.Field(c, "监听端口 (HTTP + WebSocket)", func() {
						ui.TextInput(c, &a.cfgListenPort).FillWidth().Placeholder("25545")
					})
					ui.Field(c, "最大在线玩家数", func() {
						ui.TextInput(c, &a.cfgMaxPlayers).FillWidth().Placeholder("7")
					})
					ui.Field(c, "默认房间座位布局", func() {
						ui.Segmented(c, &a.cfgDefaultLayout, "0: Round (圆环)", "1: Side by side (平行)")
					})
					ui.Field(c, "默认环形座位半径 (米，默认 1.125)", func() {
						ui.TextInput(c, &a.cfgDefaultRoundRad).FillWidth().Placeholder("1.125")
					})
					ui.Field(c, "房间密码（可选，启用后校验密码并混入会话加密）", func() {
						ui.TextInput(c, &a.cfgRoomPassword).FillWidth().Placeholder("留空表示无密码（仍自动 ECDH 加密）")
					})
					ui.Field(c, "管理密码（可选，远端客户端管理世界时需要输入验证）", func() {
						ui.TextInput(c, &a.cfgAdminPassword).FillWidth().Placeholder("留空不启用密码验证（仅管理员 UUID 可管理远端世界）")
					})
					ui.Field(c, "可选 TLS 证书路径 (cert.pem，留空走零证书模式)", func() {
						ui.TextInput(c, &a.cfgTLSCertFile).FillWidth().Placeholder("留空即可")
					})
					ui.Field(c, "可选 TLS 私钥路径 (key.pem)", func() {
						ui.TextInput(c, &a.cfgTLSKeyFile).FillWidth().Placeholder("留空即可")
					})
					ui.Checkbox(c, &a.cfgAnnouncement.Enabled, "启用服务器公告（保存后即时生效）")
					ui.TextInput(c, &a.cfgAnnouncement.Title).FillWidth().Placeholder("公告标题")
					ui.TextArea(c, &a.cfgAnnouncement.Content).FillWidth().Height(96).Placeholder("公告正文")
					ui.Checkbox(c, &a.cfgEnableDiscovery, "开启同端口局域网 UDP 自动发现")
				})

				ui.Column(c).Grow(1).Gap(10).Children(func() {
					ui.Field(c, "VRM 磁盘缓存目录", func() {
						ui.TextInput(c, &a.cfgAvatarCacheDir).FillWidth().Placeholder("./cache/avatars")
					})
					ui.Field(c, "单 VRM 文件上限 (MB)", func() {
						ui.TextInput(c, &a.cfgMaxAvatarMB).FillWidth().Placeholder("100")
					})
					ui.Field(c, "VRM 总缓存上限 (MB，超限自动 LRU 淘汰)", func() {
						ui.TextInput(c, &a.cfgMaxCacheMB).FillWidth().Placeholder("2048")
					})
					ui.Field(c, "缓存自动过期天数 (天，0 = 不过期)", func() {
						ui.TextInput(c, &a.cfgAvatarTTLDays).FillWidth().Placeholder("7")
					})
					ui.Field(c, "上行带宽 (Mbps，0 = 不限制资源下载)", func() {
						ui.TextInput(c, &a.cfgUplinkMbps).FillWidth().Placeholder("10")
					})
					ui.Field(c, "语音最大传播距离 (米，0 = 房间内不限制)", func() {
						ui.TextInput(c, &a.cfgVoiceMaxDist).FillWidth().Placeholder("0")
					})
					ui.Field(c, "心跳超时时间 (秒)", func() {
						ui.TextInput(c, &a.cfgHeartbeatSec).FillWidth().Placeholder("15")
					})
				})
			})

			ui.Divider(c)
			ui.Text(c, "公开房间浏览器访问（重启服务后生效）").FontSize(16)
			ui.Segmented(c, &a.cfgBrowserMode, "白名单", "黑名单", "关闭限制")
			switch a.cfgBrowserMode {
			case 0:
				ui.Text(c, "只允许列表中的域名。每行一个，*.example.com 仅匹配子域名。空列表禁止全部。").FontSize(13).TextColor(colMuted)
				ui.TextArea(c.Key("browser-allow"), &a.cfgBrowserAllow).FillWidth().Height(168).Placeholder("www.bilibili.com")
				if ui.Button(c, "恢复默认视频站白名单").Clicked() {
					a.cfgBrowserAllow = strings.Join(core.DefaultBrowserWhitelist(), "\n")
				}
			case 1:
				ui.Text(c, "拦截列表中的域名及其子域名。每行一个，不带协议、端口或路径。").FontSize(13).TextColor(colMuted)
				ui.TextArea(c.Key("browser-deny"), &a.cfgBrowserDeny).FillWidth().Height(168).Placeholder("example.com")
			case 2:
				ui.Text(c, "公开房间可同步任意 HTTP 或 HTTPS 网址。").FontSize(13).TextColor(colMuted)
			}

			ui.Divider(c)

			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				if ui.Button(c, "仅保存配置").Clicked() {
					cfg, err := a.parseFormConfig()
					if err != nil {
						a.configFeedback = err.Error()
						a.configFeedbackErr = true
					} else if err := a.ctrl.SaveConfig(cfg); err != nil {
						a.configFeedback = "保存失败：" + err.Error()
						a.configFeedbackErr = true
					} else {
						a.configFeedback = "配置已保存（公告和上行带宽立即生效，其他设置重启生效）"
						a.configFeedbackErr = false
					}
				}
				if ui.PrimaryButton(c, "保存并重启服务").Clicked() {
					cfg, err := a.parseFormConfig()
					if err != nil {
						a.configFeedback = err.Error()
						a.configFeedbackErr = true
					} else {
						a.configFeedback = "正在应用配置并重启服务..."
						a.configFeedbackErr = false
						go func(next core.Config) {
							_ = a.ctrl.Restart(&next)
						}(cfg)
					}
				}
				if ui.Button(c, "清理闲置缓存").Clicked() {
					removed, freed, err := a.ctrl.PurgeUnusedAvatarCache()
					if err != nil {
						a.configFeedback = "清理失败：" + err.Error()
						a.configFeedbackErr = true
					} else if removed == 0 {
						a.configFeedback = "当前没有可清理的闲置缓存"
						a.configFeedbackErr = false
					} else {
						a.configFeedback = fmt.Sprintf("已清理 %d 个闲置缓存，释放 %.2f MB", removed, float64(freed)/(1024*1024))
						a.configFeedbackErr = false
					}
				}

				if a.configFeedback != "" {
					fbColor := colGreen
					if a.configFeedbackErr {
						fbColor = colRed
					}
					ui.Text(c, a.configFeedback).FontSize(12).TextColor(fbColor)
				}
			})
		})
	})
}

func (a *ServerApp) renderLogsTab(c *ui.Context, snap DashboardSnapshot) {
	ui.Column(c.Key("tab-logs")).FillWidth().Grow(1).Padding(14).Radius(10).Background(colCard).Border(1, colBorder).Gap(10).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Segmented(c, &a.logFilter, "全部", "Info", "Warn", "Error", "Debug")
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("共 %d 条（上限 %d）", len(snap.Logs), maxLogEntries)).FontSize(12).TextColor(colMuted)
			if ui.Button(c, "清空日志").Clicked() {
				a.ctrl.ClearLogs()
			}
		})

		ui.Divider(c)

		ui.Scroll(c.Key("logs-scroll")).FillWidth().Grow(1).TrackScroll(&a.logsScroll).Children(func() {
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				shown := 0
				// Show newest logs first so live events are immediately visible at the top.
				for i := len(snap.Logs) - 1; i >= 0; i-- {
					ev := snap.Logs[i]
					if !a.matchesLogFilter(ev.Level) {
						continue
					}
					shown++
					lvlCol := colInfoLog
					switch ev.Level {
					case core.LevelWarn:
						lvlCol = colAmber
					case core.LevelError:
						lvlCol = colRed
					case core.LevelDebug:
						lvlCol = colMuted
					}
					line := fmt.Sprintf("[%s] [%s] [%s] %s",
						ev.Timestamp.Format("15:04:05"),
						strings.ToUpper(string(ev.Level)),
						ev.Category,
						ev.Message,
					)
					ui.Text(c, line).FontSize(12).TextColor(lvlCol)
				}
				if shown == 0 {
					ui.Text(c, "暂无符合当前筛选条件的日志。").FontSize(12).TextColor(colMuted)
				}
			})
		})
	})
}

func (a *ServerApp) matchesLogFilter(lvl core.EventLevel) bool {
	switch a.logFilter {
	case 1:
		return lvl == core.LevelInfo
	case 2:
		return lvl == core.LevelWarn
	case 3:
		return lvl == core.LevelError
	case 4:
		return lvl == core.LevelDebug
	default:
		return true
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func policyLines(text string) []string {
	lines := []string{}
	for _, line := range strings.Split(text, "\n") {
		if word := strings.TrimSpace(line); word != "" {
			lines = append(lines, word)
		}
	}
	return lines
}

func (a *ServerApp) renderModeration(c *ui.Context, snap DashboardSnapshot) {
	path := filepath.Join(filepath.Dir(snap.ConfigPath), "moderation.json")
	load := func() {
		a.policyLoaded = true
		data, err := core.ReadNamePolicy(path)
		if err != nil {
			a.policyMessage = err.Error()
			return
		}
		var lists moderation.Lists
		if data != nil {
			if lists, err = core.DecodeNamePolicy(data); err != nil {
				a.policyMessage = err.Error()
				return
			}
		}
		a.policyOriginal = string(data)
		a.policyDeny = strings.Join(lists.Blacklist, "\n")
		a.policyAllow = strings.Join(lists.Whitelist, "\n")
		a.policyMessage = ""
	}
	if !a.policyLoaded {
		load()
	}
	ui.Column(c.Key("name-policy")).FillWidth().Grow(1).Padding(16).Radius(10).Background(colCard).Gap(10).Children(func() {
		ui.Text(c, "昵称、房间名与世界名称").FontSize(17)
		ui.Text(c, "每行一项。白名单只豁免自定义黑名单，不豁免内置审核和身份保护。").FontSize(13).TextColor(colMuted)
		ui.Row(c).FillWidth().Gap(16).Children(func() {
			ui.Column(c).Grow(1).Gap(6).Children(func() {
				ui.Text(c, "黑名单 · 包含匹配")
				ui.TextArea(c, &a.policyDeny).FillWidth().Height(210).Placeholder("输入要拦截的词语")
			})
			ui.Column(c).Grow(1).Gap(6).Children(func() {
				ui.Text(c, "白名单 · 完整名称")
				ui.TextArea(c, &a.policyAllow).FillWidth().Height(210).Placeholder("输入允许的完整名称")
			})
		})
		ui.Text(c, path).FontSize(12).TextColor(colMuted)
		ui.Row(c).Gap(12).Children(func() {
			if ui.Button(c, "重新读取").Clicked() {
				load()
			}
			if ui.PrimaryButton(c, "保存词库").Clicked() {
				current, err := core.ReadNamePolicy(path)
				if err != nil {
					a.policyMessage = err.Error()
					return
				}
				if string(current) != a.policyOriginal {
					a.policyMessage = "文件已在外部修改，请先重新读取"
					return
				}
				lists := moderation.Lists{Blacklist: policyLines(a.policyDeny), Whitelist: policyLines(a.policyAllow)}
				if err := core.SaveNamePolicy(path, lists); err != nil {
					a.policyMessage = err.Error()
					return
				}
				load()
				if a.policyMessage == "" {
					a.policyMessage = "已保存，运行中的服务每 2 秒检查更新"
				}
			}
		})
		if a.policyMessage != "" {
			ui.Text(c, a.policyMessage).FontSize(13)
		}
	})
}
