package main

import (
	"context"
	"fmt"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net"
	"os"
	"path/filepath"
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
	"vrmlanserver/src/shared/protocol"
)

var (
	colBg       = ui.Hex("#0d1117")
	colCard     = ui.Hex("#161b22")
	colCardAlt  = ui.Hex("#1c2330")
	colBorder   = ui.Hex("#30363d")
	colText     = ui.Hex("#e6edf3")
	colMuted    = ui.Hex("#8b949e")
	colAccent   = ui.Hex("#4f8cff")
	colGreen    = ui.Hex("#3fb950")
	colGreenBg  = ui.Hex("#163222")
	colRed      = ui.Hex("#f85149")
	colRedBg    = ui.Hex("#3a1b1d")
	colAmber    = ui.Hex("#d29922")
	colInfoLog  = ui.Hex("#79c0ff")
)

type cachedBitmap struct {
	bmp    *ui.Bitmap
	failed bool
}

// ServerApp holds the state for the MyGo Native UI server management window.
type ServerApp struct {
	ctrl  *ServerController
	theme *ui.Theme

	activeTab int // 0 = 房间与玩家, 1 = 服务器配置, 2 = 调试与日志
	logFilter int // 0 = 全部, 1 = Info, 2 = Warn, 3 = Error, 4 = Debug

	// Editable config form fields (string-bound for crisp native TextInput editing)
	cfgServerName      string
	cfgListenHost      string
	cfgListenPort      string
	cfgMaxPlayers      string
	cfgDefaultLayout   int // 0 = Round, 1 = Side by side
	cfgDefaultRoundRad string
	cfgRoomPassword    string
	cfgAvatarCacheDir  string
	cfgMaxAvatarMB     string
	cfgMaxCacheMB      string
	cfgAvatarTTLDays   string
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

	// Room creation / editing state (standalone persistent rooms + USDZ worlds + cover images)
	roomEditorOpen   bool
	roomEditing      bool   // true = editing existing roomID, false = creating new room
	roomEditID       uint32 // target RoomID when roomEditing == true
	roomName         string
	roomMaxPlayers   string
	roomLayout       int // 0 = Round, 1 = Side by side
	roomRoundRadius  string
	roomWorldType    int // 0 = Default, 1 = XR, 2 = USD
	roomUSDZPath     string
	roomGLBPath      string
	roomWorldHash    string
	roomGlbHash      string
	roomRotX         string
	roomRotY         string
	roomRotZ         string
	roomCoverPath    string
	roomCoverHash    string
	presetUSDZPaths  []string

	roomMu                  sync.Mutex
	roomSaving              bool
	roomFeedback            string
	roomFeedbackErr         bool
	coverBitmaps            map[string]cachedBitmap
	spatialBundleCLI        string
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
		ctrl:             ctrl,
		theme:            theme,
		coverBitmaps:     make(map[string]cachedBitmap),
		presetUSDZPaths:  detectSampleUSDZPaths(),
		spatialBundleCLI: core.FindSpatialBundleCLI(),
	}
	app.syncFormFromConfig(ctrl.Snapshot().Config)
	return app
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

func (a *ServerApp) openCreateRoomEditor(cfg core.Config) {
	a.roomEditorOpen = true
	a.roomEditing = false
	a.roomEditID = 0
	a.roomName = ""
	a.roomMaxPlayers = strconv.Itoa(cfg.MaxPlayers)
	a.roomLayout = int(protocol.NormalizeRoomLayout(cfg.DefaultRoomLayout))
	a.roomRoundRadius = strconv.FormatFloat(float64(protocol.NormalizeRoundRadius(cfg.DefaultRoundRadius)), 'f', -1, 32)
	a.roomWorldType = int(protocol.WorldTypeUSD)
	a.roomUSDZPath = ""
	if len(a.presetUSDZPaths) > 0 {
		a.roomUSDZPath = a.presetUSDZPaths[0]
	}
	a.roomGLBPath = core.FindExistingCompanionGLB(a.roomUSDZPath)
	a.roomWorldHash = ""
	a.roomGlbHash = ""
	a.roomRotX = "0"
	a.roomRotY = "0"
	a.roomRotZ = "0"
	a.roomCoverPath = ""
	a.roomCoverHash = ""
	a.setRoomFeedback("", false)
	a.refreshShaderGraphHintAsync(a.roomUSDZPath)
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

func (a *ServerApp) compileRoomUSDZToBundleAsync() {
	srcPath := strings.TrimSpace(a.roomUSDZPath)
	if srcPath == "" {
		a.setRoomFeedback("请先选择一个本地 .usdz 文件", true)
		return
	}
	a.roomMu.Lock()
	if a.roomSaving {
		a.roomMu.Unlock()
		return
	}
	a.roomSaving = true
	a.roomFeedback = "正在调用 spatialbundle 编译 PICO AssetBundle（约 1 分钟）..."
	a.roomFeedbackErr = false
	a.roomMu.Unlock()
	a.ctrl.notify()

	go func(inPath string) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		outBundle, sceneName, err := core.CompileUSDZToBundle(ctx, inPath, "")
		a.roomMu.Lock()
		a.roomSaving = false
		if err != nil {
			a.roomFeedback = err.Error()
			a.roomFeedbackErr = true
			a.roomMu.Unlock()
			a.ctrl.notify()
			return
		}
		a.roomUSDZPath = outBundle
		a.roomWorldHash = ""
		a.checkedShaderGraphPath = outBundle
		a.checkedShaderGraphCount = 0
		a.presetUSDZPaths = detectSampleUSDZPaths()
		a.roomFeedback = fmt.Sprintf("编译完成，已切换为 %s（场景 %q，点击保存即可生效）", filepath.Base(outBundle), sceneName)
		a.roomFeedbackErr = false
		a.roomMu.Unlock()
		a.ctrl.notify()
	}(srcPath)
}

func (a *ServerApp) convertRoomUSDZToGLBAsync() {
	srcPath := strings.TrimSpace(a.roomUSDZPath)
	if srcPath == "" {
		a.setRoomFeedback("请先选择一个本地 .usdz 模型文件", true)
		return
	}
	a.roomMu.Lock()
	if a.roomSaving {
		a.roomMu.Unlock()
		return
	}
	a.roomSaving = true
	a.roomFeedback = "正在调用 usdz_to_glb.py 生成 Godot .glb，请稍候..."
	a.roomFeedbackErr = false
	a.roomMu.Unlock()
	a.ctrl.notify()

	go func(inPath string) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		outGLB, err := core.EnsureGLBFromUSDZ(ctx, inPath, "")
		a.roomMu.Lock()
		a.roomSaving = false
		if err != nil {
			a.roomFeedback = err.Error()
			a.roomFeedbackErr = true
			a.roomMu.Unlock()
			a.ctrl.notify()
			return
		}
		a.roomGLBPath = outGLB
		a.roomGlbHash = ""
		a.roomFeedback = fmt.Sprintf("Godot .glb 生成完成: %s（点击保存即可生效）", filepath.Base(outGLB))
		a.roomFeedbackErr = false
		a.roomMu.Unlock()
		a.ctrl.notify()
	}(srcPath)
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
	usdzPath := strings.TrimSpace(a.roomUSDZPath)
	var rot [3]float32
	if wt == protocol.WorldTypeUSD {
		if usdzPath == "" && strings.TrimSpace(a.roomWorldHash) == "" {
			return core.PersistentRoomConfig{}, fmt.Errorf("USD 世界房间必须选择一个本地 .usdz 或 .bundle 模型文件")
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
	return core.PersistentRoomConfig{
		RoomID:           a.roomEditID,
		Name:             strings.TrimSpace(a.roomName),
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
	a.cfgAvatarCacheDir = cfg.AvatarCacheDir
	a.cfgMaxAvatarMB = strconv.FormatInt(cfg.MaxAvatarBytes/(1024*1024), 10)
	a.cfgMaxCacheMB = strconv.FormatInt(cfg.MaxCacheBytes/(1024*1024), 10)
	a.cfgAvatarTTLDays = strconv.Itoa(cfg.AvatarCacheTTLDays)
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
	prev := a.ctrl.Snapshot().Config
	cfg := core.Config{
		ServerName:          strings.TrimSpace(a.cfgServerName),
		ListenAddr:          listen,
		MaxPlayers:          maxPlayers,
		DefaultRoomLayout:   protocol.NormalizeRoomLayout(protocol.RoomLayoutType(a.cfgDefaultLayout)),
		DefaultRoundRadius:  float32(defaultRoundRadius),
		RoomPassword:        a.cfgRoomPassword,
		AvatarCacheDir:      strings.TrimSpace(a.cfgAvatarCacheDir),
		MaxAvatarBytes:      maxAvatarMB * 1024 * 1024,
		MaxCacheBytes:       maxCacheMB * 1024 * 1024,
		AvatarCacheTTLDays:  ttlDays,
		HeartbeatTimeoutSec: hbSec,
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
			ui.Row(c).FillWidth().Padding(10, 14).Radius(8).Background(colRedBg).Border(1, colRed).Children(func() {
				ui.Text(c, "错误："+snap.LastError).FontSize(13).TextColor(colRed)
			})
		}

		ui.Tabs(c, &a.activeTab, "房间与玩家", "服务器配置", "调试与日志")

		switch a.activeTab {
		case 0:
			a.renderRoomsTab(c, snap)
		case 1:
			a.renderConfigTab(c, snap)
		case 2:
			a.renderLogsTab(c, snap)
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
		a.metricCard(
			c,
			"实时带宽",
			fmt.Sprintf("↓%.1f / ↑%.1f KB/s", snap.RxKBPerSec, snap.TxKBPerSec),
			fmt.Sprintf("丢弃实时帧: %d", snap.Status.DroppedFrames),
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

	ui.Scroll(c).FillWidth().Grow(1).Children(func() {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			// Room management toolbar
			ui.Row(c).FillWidth().Padding(10, 14).Radius(10).Background(colCard).Border(1, colBorder).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, "房间与 USD 世界管理").FontSize(14).Bold().TextColor(colText)
				ui.Text(c, "持久化文件："+filepath.Base(snap.RoomsConfigPath)).FontSize(11).TextColor(colMuted)
				ui.Spacer(c)
				if feedback != "" && !a.roomEditorOpen {
					fbCol := colGreen
					if feedbackErr {
						fbCol = colRed
					}
					ui.Text(c, feedback).FontSize(12).TextColor(fbCol)
				}
				if a.roomEditorOpen {
					if ui.Button(c, "收起编辑器").Disabled(saving).Clicked() {
						a.roomEditorOpen = false
					}
				} else {
					if ui.PrimaryButton(c, "+ 新建房间").Disabled(saving).Clicked() {
						a.openCreateRoomEditor(snap.Config)
					}
				}
			})

			if a.roomEditorOpen {
				a.renderRoomEditor(c, saving, feedback, feedbackErr)
			}

			if !snap.Running {
				ui.Box(c).FillWidth().Padding(14).Radius(10).Background(colCardAlt).Border(1, colBorder).Children(func() {
					ui.Text(c, "服务器当前未运行。下方展示已持久化的房间配置，启动服务器后将自动加载并对外提供 USD 世界与封面。").FontSize(12).TextColor(colMuted)
				})
			}

			for _, room := range snap.Rooms {
				rm := room
				ui.Column(c).FillWidth().Padding(14, 16).Radius(10).Background(colCard).Border(1, colBorder).Gap(10).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
						if bmp := a.loadCachedCoverBitmap(rm.CoverHash, ""); bmp != nil {
							ui.Image(c, bmp).Width(72).Height(48).Radius(6)
						}
						ui.Column(c).Grow(1).Gap(4).Children(func() {
							ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
								ui.Text(c, fmt.Sprintf("房间 #%d · %s", rm.RoomID, rm.Name)).FontSize(15).Bold().TextColor(colText)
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
									ui.Badge(c, "持久化")
								}
								ui.Badge(c, fmt.Sprintf("%d / %d 人", len(rm.Players), rm.MaxPlayers))
							})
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
								}
								glbTag := ""
								if rm.WorldGlbHash != "" || rm.GLBPath != "" {
									glbTag = " · Godot GLB ✓"
								}
								ui.Text(c, fmt.Sprintf("%s：%s%s%s%s%s", kindLabel, assetDesc, sizeInfo, glbTag, rotInfo, hashInfo)).FontSize(12).TextColor(colInfoLog)
							}
						})

						if ui.Button(c, "编辑").Disabled(saving).Clicked() {
							a.openEditRoomEditor(rm)
						}
						if rm.RoomID != protocol.LobbyRoomID {
							targetID := rm.RoomID
							if ui.Button(c, "删除").Disabled(saving).Clicked() {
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
				ui.Column(c).FillWidth().Padding(14, 16).Radius(10).Background(colCard).Border(1, colBorder).Gap(10).Children(func() {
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
}

func (a *ServerApp) renderRoomEditor(c *ui.Context, saving bool, feedback string, feedbackErr bool) {
	title := "新建持久化房间"
	if a.roomEditing {
		title = fmt.Sprintf("编辑房间 #%d", a.roomEditID)
	}
	ui.Column(c).FillWidth().Padding(14, 16).Radius(10).Background(colCardAlt).Border(1, colAccent).Gap(10).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, title).FontSize(15).Bold().TextColor(colText)
			ui.Spacer(c)
			ui.Text(c, "独立服务端专属：自动加密缓存 USDZ 并持久化至 rooms.json").FontSize(11).TextColor(colMuted)
		})

		ui.Row(c).FillWidth().Gap(12).Children(func() {
			ui.Column(c).Grow(1).Gap(8).Children(func() {
				ui.Field(c, "房间名称", func() {
					ui.TextInput(c, &a.roomName).FillWidth().Placeholder("例如：教室空间 / 办公室")
				})
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					ui.Column(c).Grow(1).Children(func() {
						ui.Field(c, "最大人数", func() {
							ui.TextInput(c, &a.roomMaxPlayers).FillWidth().Placeholder("7")
						})
					})
					ui.Column(c).Grow(1).Children(func() {
						ui.Field(c, "环形半径 (米)", func() {
							ui.TextInput(c, &a.roomRoundRadius).FillWidth().Placeholder("1.125")
						})
					})
				})
				ui.Field(c, "座位布局", func() {
					ui.Segmented(c, &a.roomLayout, "0: Round (圆环)", "1: Side by side (平行)")
				})
				ui.Field(c, "世界类型", func() {
					ui.Segmented(c, &a.roomWorldType, "0: Default 默认", "1: XR 空间", "2: USD 模型")
				})
			})

			ui.Column(c).Grow(1).Gap(8).Children(func() {
				if protocol.RoomWorldType(a.roomWorldType) == protocol.WorldTypeUSD {
					ui.Field(c, "世界模型路径 (.usdz / .usd / .bundle)", func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &a.roomUSDZPath).Grow(1).Placeholder("选择本地 .usdz 或 .bundle 文件路径")
							if ui.Button(c, "选择模型...").Disabled(saving).Clicked() && !a.disableDialogs {
								go a.pickUSDZFile()
							}
							if a.spatialBundleCLI != "" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(a.roomUSDZPath)), ".usdz") {
								if ui.Button(c, "编译为 .bundle").Disabled(saving).Clicked() {
									a.compileRoomUSDZToBundleAsync()
								}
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
						ui.Text(c, fmt.Sprintf("检测到 %d 个 Spatial Editor ShaderGraph 材质，直接加载 .usdz 在 PICO 端会丢失材质，建议编译为 .bundle", sgCount)).FontSize(11).TextColor(colAmber)
					}
					ui.Field(c, "Godot 配套模型 (.glb，可选，留空自动匹配同名 .glb)", func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &a.roomGLBPath).Grow(1).Placeholder("可选：本地 .glb 文件路径（用于 Godot 桌面端）")
							if ui.Button(c, "选择 .glb...").Disabled(saving).Clicked() && !a.disableDialogs {
								go a.pickGLBFile()
							}
							if srcLow := strings.ToLower(strings.TrimSpace(a.roomUSDZPath)); strings.HasSuffix(srcLow, ".usdz") || strings.HasSuffix(srcLow, ".usd") || strings.HasSuffix(srcLow, ".usdc") || strings.HasSuffix(srcLow, ".usda") {
								if ui.Button(c, "生成 Godot .glb").Disabled(saving).Clicked() {
									a.convertRoomUSDZToGLBAsync()
								}
							}
						})
					})
					ui.Field(c, "绕世界原点旋转矫正 (度 °)", func() {
						ui.Column(c).FillWidth().Gap(6).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "X").FontSize(12).TextColor(colMuted)
								ui.TextInput(c, &a.roomRotX).Grow(1).Placeholder("0")
								ui.Text(c, "Y").FontSize(12).TextColor(colMuted)
								ui.TextInput(c, &a.roomRotY).Grow(1).Placeholder("0")
								ui.Text(c, "Z").FontSize(12).TextColor(colMuted)
								ui.TextInput(c, &a.roomRotZ).Grow(1).Placeholder("0")
							})
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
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
							})
						})
					})
				}

				ui.Field(c, "房间封面图片（可选，PNG / JPEG / WebP）", func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &a.roomCoverPath).Grow(1).Placeholder("留空表示无封面")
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
				})

				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
					if bmp := a.loadCachedCoverBitmap(a.roomCoverHash, a.roomCoverPath); bmp != nil {
						ui.Image(c, bmp).Width(96).Height(64).Radius(6)
						ui.Text(c, "封面预览已就绪").FontSize(11).TextColor(colGreen)
					} else {
						ui.Box(c).Width(96).Height(64).Radius(6).Background(colCard).Border(1, colBorder).Center().Children(func() {
							ui.Text(c, "无封面").FontSize(11).TextColor(colMuted)
						})
						ui.Text(c, "支持 PNG / JPG / WebP，保存时自动拷贝至服务端缓存").FontSize(11).TextColor(colMuted)
					}
				})
			})
		})

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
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
				a.roomEditorOpen = false
			}
			if feedback != "" {
				fbCol := colGreen
				if feedbackErr {
					fbCol = colRed
				} else if saving {
					fbCol = colInfoLog
				}
				ui.Text(c, feedback).FontSize(12).TextColor(fbCol)
			}
		})
	})
}

func (a *ServerApp) pickUSDZFile() {
	defaultPath := ""
	if len(a.presetUSDZPaths) > 0 {
		defaultPath = filepath.Dir(a.presetUSDZPaths[0])
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择世界模型 (.usdz / .bundle)",
		DefaultPath: defaultPath,
		Filters: []mygo.FileFilter{
			{Name: "USDZ / PICO AssetBundle 世界模型", Extensions: []string{"bundle", "usdz", "usd", "usdc", "usda"}},
		},
	})
	if err != nil || len(paths) == 0 {
		return
	}
	chosen := paths[0]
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
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title:       "选择 Godot 世界模型 (.glb / .gltf)",
		DefaultPath: defaultPath,
		Filters: []mygo.FileFilter{
			{Name: "glTF 二进制世界模型 (.glb / .gltf)", Extensions: []string{"glb", "gltf"}},
		},
	})
	if err != nil || len(paths) == 0 {
		return
	}
	chosen := paths[0]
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
	ui.Scroll(c).FillWidth().Grow(1).Children(func() {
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
					ui.Field(c, "可选 TLS 证书路径 (cert.pem，留空走零证书模式)", func() {
						ui.TextInput(c, &a.cfgTLSCertFile).FillWidth().Placeholder("留空即可")
					})
					ui.Field(c, "可选 TLS 私钥路径 (key.pem)", func() {
						ui.TextInput(c, &a.cfgTLSKeyFile).FillWidth().Placeholder("留空即可")
					})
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
					ui.Field(c, "语音最大传播距离 (米，0 = 房间内不限制)", func() {
						ui.TextInput(c, &a.cfgVoiceMaxDist).FillWidth().Placeholder("0")
					})
					ui.Field(c, "心跳超时时间 (秒)", func() {
						ui.TextInput(c, &a.cfgHeartbeatSec).FillWidth().Placeholder("15")
					})
				})
			})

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
						a.configFeedback = "配置已保存（重启服务后生效）"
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
	ui.Column(c).FillWidth().Grow(1).Padding(14).Radius(10).Background(colCard).Border(1, colBorder).Gap(10).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Segmented(c, &a.logFilter, "全部", "Info", "Warn", "Error", "Debug")
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("共 %d 条（上限 %d）", len(snap.Logs), maxLogEntries)).FontSize(12).TextColor(colMuted)
			if ui.Button(c, "清空日志").Clicked() {
				a.ctrl.ClearLogs()
			}
		})

		ui.Divider(c)

		ui.Scroll(c).FillWidth().Grow(1).Children(func() {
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
