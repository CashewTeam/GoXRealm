package main

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"vrmlanserver/src/server/core"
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
	cfgMaxPlayers        string
	cfgDefaultLayout     int // 0 = Round, 1 = Side by side
	cfgDefaultRoundRad   string
	cfgRoomPassword      string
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
		ctrl:  ctrl,
		theme: theme,
	}
	app.syncFormFromConfig(ctrl.Snapshot().Config)
	return app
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
		AdminUUIDs:          append([]string(nil), a.ctrl.Snapshot().Config.AdminUUIDs...),
		TLSCertFile:         strings.TrimSpace(a.cfgTLSCertFile),
		TLSKeyFile:          strings.TrimSpace(a.cfgTLSKeyFile),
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
			fmt.Sprintf("房间内 %d · 社交在线 %d · 房间 %d", snap.Status.InRoomPlayers, snap.Status.SocialPlayers, maxInt(1, snap.Status.RoomCount)),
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
			"VRM 模型缓存",
			fmt.Sprintf("%d 个模型", snap.AvatarCount),
			fmt.Sprintf("%.2f MB / %d MB", float64(snap.AvatarBytes)/(1024*1024), snap.Config.MaxCacheBytes/(1024*1024)),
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
	ui.Scroll(c).FillWidth().Grow(1).Children(func() {
		ui.Column(c).FillWidth().Gap(10).Children(func() {
			if !snap.Running {
				ui.Box(c).FillWidth().Padding(24).Radius(10).Background(colCard).Border(1, colBorder).Children(func() {
					ui.Text(c, "服务器当前未运行。点击顶部「启动」按钮开启公共大厅 #0。").FontSize(13).TextColor(colMuted)
				})
				return
			}

			for _, room := range snap.Rooms {
				ui.Column(c).FillWidth().Padding(14, 16).Radius(10).Background(colCard).Border(1, colBorder).Gap(10).Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, fmt.Sprintf("房间 #%d · %s", room.RoomID, room.Name)).FontSize(15).Bold().TextColor(colText)
						ui.Badge(c, room.LayoutType.String())
						if room.WorldType == protocol.WorldTypeXR {
							ui.Badge(c, "XR 空间")
						} else if room.WorldType == protocol.WorldTypeUSD {
							ui.Badge(c, "USD 预留")
						}
						ui.Badge(c, fmt.Sprintf("%d / %d 人", len(room.Players), room.MaxPlayers))
					})

					ui.Divider(c)

					if len(room.Players) == 0 {
						addr := "127.0.0.1:25545"
						if len(snap.LANAddresses) > 0 {
							addr = snap.LANAddresses[0]
						}
						ui.Text(c, fmt.Sprintf("当前房间暂无在房玩家。请在客户端输入 %s 加入联机。", addr)).FontSize(13).TextColor(colMuted)
						return
					}

					a.renderPlayerTable(c, room.Players, true)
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
						ui.TextInput(c, &a.cfgServerName).FillWidth().Placeholder("VRMLanServer")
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
