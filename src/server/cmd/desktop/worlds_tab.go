package main

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"vrmlanserver/src/server/core"
	"vrmlanserver/src/shared/protocol"
)

type worldCardKey struct {
	worldID string
}

func (a *ServerApp) closeWorldEditor() {
	a.worldEditorOpen = false
	a.worldEditing = false
	a.worldEditID = ""
	a.lastWorldEditorAddedHeight = 0
	a.setWorldFeedback("", false)
}

func (a *ServerApp) onWorldUSDZPathEdited() {
	trimmed := strings.TrimSpace(a.worldUSDZPath)
	if trimmed != "" && strings.TrimSpace(a.worldGLBPath) == "" {
		a.worldGLBPath = core.FindExistingCompanionGLB(trimmed)
	}
	a.refreshShaderGraphHintAsync(trimmed)
}

func (a *ServerApp) openCreateWorldEditor(cfg core.Config) {
	a.worldEditorOpen = true
	a.worldEditing = false
	a.worldEditID = ""
	a.lastWorldEditorAddedHeight = 0
	a.worldsScroll.Y = 0
	a.worldName = ""
	a.worldDescription = ""
	a.worldAutoRoom = true
	a.worldMaxPlayers = strconv.Itoa(cfg.MaxPlayers)
	a.worldLayout = int(protocol.NormalizeRoomLayout(cfg.DefaultRoomLayout))
	a.worldRoundRadius = strconv.FormatFloat(float64(protocol.NormalizeRoundRadius(cfg.DefaultRoundRadius)), 'f', -1, 32)
	a.worldUSDZPath = ""
	if len(a.presetUSDZPaths) > 0 {
		a.worldUSDZPath = a.presetUSDZPaths[0]
	}
	a.worldGLBPath = core.FindExistingCompanionGLB(a.worldUSDZPath)
	a.worldAssetHash = ""
	a.worldGlbHash = ""
	a.worldClearGlb = false
	a.worldRotX = "0"
	a.worldRotY = "0"
	a.worldRotZ = "0"
	a.worldCoverPath = ""
	a.worldCoverHash = ""
	a.worldClearCover = false
	a.setWorldFeedback("", false)
	a.refreshShaderGraphHintAsync(a.worldUSDZPath)
}

func (a *ServerApp) openEditWorldEditor(w core.WorldSnapshot) {
	a.worldEditorOpen = true
	a.worldEditing = true
	a.worldEditID = w.WorldID
	a.worldName = w.Name
	a.worldDescription = w.Description
	a.worldAutoRoom = w.AutoCreatePersistentRoom
	a.worldMaxPlayers = strconv.Itoa(maxInt(1, w.DefaultMaxPlayers))
	a.worldLayout = int(protocol.NormalizeRoomLayout(w.DefaultLayoutType))
	a.worldRoundRadius = strconv.FormatFloat(float64(protocol.NormalizeRoundRadius(w.DefaultRoundRadius)), 'f', -1, 32)
	a.worldUSDZPath = w.USDZPath
	a.worldGLBPath = w.GLBPath
	if a.worldGLBPath == "" && w.WorldGlbHash == "" {
		a.worldGLBPath = core.FindExistingCompanionGLB(w.USDZPath)
	}
	a.worldAssetHash = w.WorldAssetHash
	a.worldGlbHash = w.WorldGlbHash
	a.worldClearGlb = false
	rot := core.NormalizeWorldRotationDeg(w.WorldRotationDeg)
	a.worldRotX = formatRotDeg(rot[0])
	a.worldRotY = formatRotDeg(rot[1])
	a.worldRotZ = formatRotDeg(rot[2])
	a.worldCoverPath = w.CoverPath
	a.worldCoverHash = w.CoverHash
	a.worldClearCover = false
	a.setWorldFeedback("", false)
	a.refreshShaderGraphHintAsync(a.worldUSDZPath)
}

func (a *ServerApp) switchInlineWorldEditor(w core.WorldSnapshot, worldIdx int, worlds []core.WorldSnapshot, cardBounds, scrollBounds ui.Rect) {
	if a.worldEditorOpen && a.lastWorldEditorAddedHeight > 0 {
		prevAbove := false
		if !a.worldEditing {
			prevAbove = true
		} else if a.worldEditID != w.WorldID {
			for i := range worlds {
				if worlds[i].WorldID == a.worldEditID {
					prevAbove = i < worldIdx
					break
				}
			}
		}
		if prevAbove {
			nextY := a.worldsScroll.Y - a.lastWorldEditorAddedHeight
			if nextY < 0 {
				nextY = 0
			}
			a.worldsScroll.Y = nextY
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
			nextY := a.worldsScroll.Y + screenOffset - 8
			if nextY < 0 {
				nextY = 0
			}
			a.worldsScroll.Y = nextY
		} else if availBelow < minVisibleBelow && screenOffset > 16 {
			nudge := minVisibleBelow - availBelow
			if maxNudge := screenOffset - 16; nudge > maxNudge {
				nudge = maxNudge
			}
			if nudge > 0 {
				a.worldsScroll.Y += nudge
			}
		}
	}

	a.openEditWorldEditor(w)
}

func (a *ServerApp) bumpWorldRot(axis int, delta float32) {
	fields := []*string{&a.worldRotX, &a.worldRotY, &a.worldRotZ}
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

func (a *ServerApp) setWorldFeedback(msg string, isErr bool) {
	a.worldMu.Lock()
	a.worldFeedback = msg
	a.worldFeedbackErr = isErr
	a.worldMu.Unlock()
}

func (a *ServerApp) worldStatus() (saving bool, feedback string, isErr bool) {
	a.worldMu.Lock()
	defer a.worldMu.Unlock()
	return a.worldSaving, a.worldFeedback, a.worldFeedbackErr
}

func (a *ServerApp) parseWorldForm() (core.WorldConfig, error) {
	maxPlayers, err := strconv.Atoi(strings.TrimSpace(a.worldMaxPlayers))
	if err != nil || maxPlayers <= 0 || maxPlayers > 1000 {
		return core.WorldConfig{}, fmt.Errorf("默认最大人数必须为 1~1000 的整数")
	}
	radius, err := strconv.ParseFloat(strings.TrimSpace(a.worldRoundRadius), 32)
	if err != nil || float32(radius) < protocol.MinRoundRadius || float32(radius) > protocol.MaxRoundRadius {
		return core.WorldConfig{}, fmt.Errorf("环形座位半径必须为 %.1f~%.1f 米", protocol.MinRoundRadius, protocol.MaxRoundRadius)
	}
	usdzPath := strings.TrimSpace(a.worldUSDZPath)
	if usdzPath == "" && strings.TrimSpace(a.worldAssetHash) == "" {
		return core.WorldConfig{}, fmt.Errorf("自定义 3D 世界必须选择一个本地 .bundle / .usdz / .glb 模型文件")
	}
	var rot [3]float32
	if rot[0], err = parseRotDegField(a.worldRotX, "X"); err != nil {
		return core.WorldConfig{}, err
	}
	if rot[1], err = parseRotDegField(a.worldRotY, "Y"); err != nil {
		return core.WorldConfig{}, err
	}
	if rot[2], err = parseRotDegField(a.worldRotZ, "Z"); err != nil {
		return core.WorldConfig{}, err
	}
	return core.WorldConfig{
		WorldID:                  a.worldEditID,
		Name:                     strings.TrimSpace(a.worldName),
		Description:              strings.TrimSpace(a.worldDescription),
		WorldType:                protocol.WorldTypeUSD,
		AutoCreatePersistentRoom: a.worldAutoRoom,
		DefaultMaxPlayers:        maxPlayers,
		DefaultLayoutType:        protocol.NormalizeRoomLayout(protocol.RoomLayoutType(a.worldLayout)),
		DefaultRoundRadius:       float32(radius),
		USDZPath:                 usdzPath,
		GLBPath:                  strings.TrimSpace(a.worldGLBPath),
		WorldAssetHash:           strings.TrimSpace(a.worldAssetHash),
		WorldGlbHash:             strings.TrimSpace(a.worldGlbHash),
		WorldRotationDeg:         rot,
		CoverPath:                strings.TrimSpace(a.worldCoverPath),
		CoverHash:                strings.TrimSpace(a.worldCoverHash),
		ClearWorldGlb:            a.worldClearGlb,
		ClearCover:               a.worldClearCover,
	}, nil
}

func (a *ServerApp) submitWorldFormAsync() {
	wc, err := a.parseWorldForm()
	if err != nil {
		a.setWorldFeedback(err.Error(), true)
		return
	}
	editing := a.worldEditing
	a.worldMu.Lock()
	if a.worldSaving {
		a.worldMu.Unlock()
		return
	}
	a.worldSaving = true
	a.worldFeedback = "正在加密并索引世界模型资产，请稍候..."
	a.worldFeedbackErr = false
	a.worldMu.Unlock()
	a.ctrl.notify()

	go func() {
		var snap core.WorldSnapshot
		var opErr error
		if editing {
			snap, opErr = a.ctrl.UpdateWorld(wc)
		} else {
			snap, opErr = a.ctrl.CreateWorld(wc)
		}

		a.worldMu.Lock()
		a.worldSaving = false
		if opErr != nil {
			a.worldFeedback = "保存失败：" + opErr.Error()
			a.worldFeedbackErr = true
		} else {
			if editing {
				a.worldFeedback = fmt.Sprintf("已更新世界 %s（已同步生效并持久化）", snap.Name)
			} else {
				a.worldFeedback = fmt.Sprintf("已新增世界 %s（已保存至 worlds.json）", snap.Name)
			}
			a.worldFeedbackErr = false
			a.worldEditorOpen = false
			a.worldEditing = false
			a.worldEditID = ""
			a.lastWorldEditorAddedHeight = 0
		}
		a.worldMu.Unlock()
		a.ctrl.notify()
	}()
}

func (a *ServerApp) describeWorldEditorModelBadge() (string, string, ui.Color) {
	usdz := strings.TrimSpace(a.worldUSDZPath)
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
	case strings.TrimSpace(a.worldAssetHash) != "":
		h := strings.TrimSpace(a.worldAssetHash)
		if len(h) > 12 {
			h = h[:12] + "..."
		}
		return "已缓存世界资产", "SHA256 " + h, colGreen
	default:
		return "待选择模型", "请选择本地 .bundle / .usdz / .glb 文件", colAmber
	}
}

func (a *ServerApp) describeWorldEditorGLBStatus() (string, ui.Color) {
	usdz := strings.TrimSpace(a.worldUSDZPath)
	glb := strings.TrimSpace(a.worldGLBPath)
	switch {
	case core.IsGLBFile(usdz):
		return "主模型即为 .glb（仅 Godot 桌面端渲染；如需支持 PICO 请用 world-toolkit 生成 .bundle/.usdz）", colAmber
	case glb != "":
		return "已就绪：" + filepath.Base(glb) + "（支持 Godot 桌面端）", colGreen
	case strings.TrimSpace(a.worldGlbHash) != "" && !a.worldClearGlb:
		return "已缓存配套 GLB ✓（支持 Godot 桌面端）", colGreen
	case usdz != "":
		return "未匹配同名 .glb（仅 PICO 端可渲染；可用 world-toolkit 一键转换）", colMuted
	default:
		return "可选：选择主模型后将自动检测同目录下的同名 .glb", colMuted
	}
}

func (a *ServerApp) renderWorldsTab(c *ui.Context, snap DashboardSnapshot) {
	saving, feedback, feedbackErr := a.worldStatus()

	if a.worldEditorOpen && a.worldEditing && !saving {
		stillExists := false
		for i := range snap.Worlds {
			if snap.Worlds[i].WorldID == a.worldEditID {
				stillExists = true
				break
			}
		}
		if !stillExists {
			a.closeWorldEditor()
		}
	}

	ui.Column(c.Key("tab-worlds")).FillWidth().Grow(1).Gap(10).Children(func() {
		ui.Row(c.Key("worlds-toolbar")).FillWidth().Padding(10, 14).Radius(10).Background(colCard).Border(1, colBorder).AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, "世界库管理").FontSize(14).Bold().TextColor(colText)
			ui.Badge(c, fmt.Sprintf("共 %d 个世界", maxInt(1, len(snap.Worlds))))
			if snap.WorldsConfigPath != "" {
				ui.Text(c, "持久化文件："+filepath.Base(snap.WorldsConfigPath)).FontSize(11).TextColor(colMuted)
			}
			ui.Spacer(c)
			if feedback != "" && !a.worldEditorOpen {
				fbCol := colGreen
				if feedbackErr {
					fbCol = colRed
				}
				ui.Text(c, feedback).FontSize(12).TextColor(fbCol)
			}
			if ui.Button(c, "world-toolkit 目录").Disabled(saving).Clicked() && !a.disableDialogs {
				go a.openWorldToolkitDir()
			}
			if a.worldEditorOpen && !a.worldEditing {
				if ui.Button(c, "收起编辑器").Disabled(saving).Clicked() {
					a.closeWorldEditor()
				}
			} else {
				if a.worldEditorOpen && a.worldEditing {
					ui.Box(c).Padding(3, 10).Radius(99).Background(colAccentBg).Border(1, colAccent).Children(func() {
						ui.Text(c, "正在编辑世界").FontSize(11).Bold().TextColor(colInfoLog)
					})
					if ui.Button(c, "收起编辑器").Disabled(saving).Clicked() {
						a.closeWorldEditor()
					}
				}
				if ui.PrimaryButton(c, "+ 新增世界").Disabled(saving).Clicked() {
					a.openCreateWorldEditor(snap.Config)
				}
			}
		})

		scrollEl := ui.Scroll(c.Key("worlds-scroll")).FillWidth().Grow(1).TrackScroll(&a.worldsScroll)
		scrollBounds := scrollEl.Bounds()
		scrollEl.Children(func() {
			ui.Column(c.Key("worlds-scroll-content")).FillWidth().Gap(10).Children(func() {
				if a.worldEditorOpen && !a.worldEditing {
					createPanel := a.renderWorldEditor(c.Key("create-world-editor"), saving, feedback, feedbackErr)
					if h := createPanel.Bounds().H; h > 0 {
						a.lastWorldEditorAddedHeight = h + 10
					}
				}

				if !snap.Running {
					ui.Box(c.Key("worlds-offline-banner")).FillWidth().Padding(12, 14).Radius(10).Background(colCardAlt).Border(1, colBorder).Children(func() {
						ui.Text(c, "服务器当前未运行。下方展示已持久化的世界库配置，启动后自动加载并同步给所有客户端。").FontSize(12).TextColor(colMuted)
					})
				}

				for idx, world := range snap.Worlds {
					wIdx := idx
					w := world
					isEditingThis := a.worldEditorOpen && a.worldEditing && a.worldEditID == w.WorldID

					padY, padX := float32(14), float32(16)
					borderW := float32(1)
					borderCol := colBorder
					if isEditingThis {
						padY, padX = 13, 15
						borderW = 2
						borderCol = colAccent
					}

					cardEl := ui.Column(c.Key(worldCardKey{worldID: w.WorldID})).FillWidth().Padding(padY, padX).Radius(10).Background(colCard).Border(borderW, borderCol).Gap(10)
					cardBounds := cardEl.Bounds()
					cardEl.Children(func() {
						ui.Row(c.Key("world-card-header")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
							if bmp := a.loadCachedCoverBitmap(w.CoverHash, w.CoverPath); bmp != nil {
								ui.Image(c, bmp).Width(76).Height(50).Radius(6)
							} else {
								badgeIcon := "3D"
								if w.BuiltIn {
									badgeIcon = "XR"
								}
								ui.Box(c).Width(76).Height(50).Radius(6).Background(colCardAlt).Border(1, colBorder).Center().Children(func() {
									ui.Text(c, badgeIcon).FontSize(16).Bold().TextColor(colInfoLog)
								})
							}

							ui.Column(c).Grow(1).Gap(4).Children(func() {
								ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
									ui.Text(c, w.Name).FontSize(15).Bold().TextColor(colText)
									if isEditingThis {
										ui.Box(c).Padding(2, 8).Radius(99).Background(colAccentBg).Border(1, colAccent).Children(func() {
											ui.Text(c, "编辑中").FontSize(11).Bold().TextColor(colInfoLog)
										})
									}
									if w.BuiltIn {
										ui.Badge(c, "内置世界 · 默认/XR切换")
									} else {
										ui.Badge(c, "3D 世界")
									}
									if w.IsBuiltInDemo {
										ui.Badge(c, "演示世界")
									}
									if w.AutoCreatePersistentRoom {
										ui.Badge(c, "启动自动建常驻公开房")
									}
									roomSummary := fmt.Sprintf("%d 房", w.TotalRoomCount)
									if w.PrivateRoomCount > 0 {
										roomSummary = fmt.Sprintf("%d 房 (私密 %d)", w.TotalRoomCount, w.PrivateRoomCount)
									}
									ui.Badge(c, roomSummary)
									ui.Badge(c, fmt.Sprintf("%d 人在线", w.OnlinePlayerCount))
								})

								if w.Description != "" {
									ui.Text(c, w.Description).FontSize(12).TextColor(colMuted)
								}
								if !w.BuiltIn {
									assetDesc := w.WorldAssetName
									if assetDesc == "" && w.USDZPath != "" {
										assetDesc = filepath.Base(w.USDZPath)
									}
									sizeInfo := ""
									if w.WorldAssetPlainSize > 0 {
										sizeInfo = fmt.Sprintf(" · %.1f MB", float64(w.WorldAssetPlainSize)/(1024*1024))
									}
									glbTag := ""
									if w.WorldGlbHash != "" || w.GLBPath != "" {
										glbTag = " · Godot GLB ✓"
									}
									rotInfo := ""
									rot := core.NormalizeWorldRotationDeg(w.WorldRotationDeg)
									if rot[0] != 0 || rot[1] != 0 || rot[2] != 0 {
										rotInfo = fmt.Sprintf(" · 旋转(%s°, %s°, %s°)", formatRotDeg(rot[0]), formatRotDeg(rot[1]), formatRotDeg(rot[2]))
									}
									ui.Text(c, fmt.Sprintf("ID: %s · 模型: %s%s%s%s", w.WorldID, assetDesc, sizeInfo, glbTag, rotInfo)).FontSize(12).TextColor(colInfoLog)
								}
							})

							if ui.Button(c, "查看房间").Label("查看世界房间 "+w.WorldID).Clicked() {
								a.roomWorldFilter = w.WorldID
								a.activeTab = 1
							}
							if ui.PrimaryButton(c, "+ 开房").Label("在该世界开房 "+w.WorldID).Disabled(saving).Clicked() {
								a.roomWorldFilter = w.WorldID
								a.activeTab = 1
								a.openCreateRoomEditorForWorld(snap.Config, w)
							}
							if !w.BuiltIn {
								if isEditingThis {
									if ui.Button(c, "收起编辑").Label("收起编辑世界 "+w.WorldID).Disabled(saving).Clicked() {
										a.closeWorldEditor()
									}
								} else {
									if ui.Button(c, "编辑").Label("编辑世界 "+w.WorldID).Disabled(saving).Clicked() {
										a.switchInlineWorldEditor(w, wIdx, snap.Worlds, cardBounds, scrollBounds)
									}
								}
								if !w.IsBuiltInDemo {
									targetWID := w.WorldID
									targetName := w.Name
									if ui.Button(c, "删除").Label("删除世界 "+w.WorldID).Disabled(saving).Clicked() {
										if a.worldEditing && a.worldEditID == targetWID {
											a.closeWorldEditor()
										}
										go func(wid, wname string) {
											if err := a.ctrl.DeleteWorld(wid); err != nil {
												a.setWorldFeedback("删除失败："+err.Error(), true)
											} else {
												a.setWorldFeedback(fmt.Sprintf("已删除世界 %s（关联房间与缓存已清理）", wname), false)
											}
											a.ctrl.notify()
										}(targetWID, targetName)
									}
								}
							}
						})

						if isEditingThis {
							inlineWrap := ui.Column(c.Key("inline-world-editor")).FillWidth().Gap(10)
							inlineWrap.Children(func() {
								ui.Divider(c)
								a.renderWorldEditor(c, saving, feedback, feedbackErr)
							})
							if h := inlineWrap.Bounds().H; h > 0 {
								a.lastWorldEditorAddedHeight = h + 10
							}
						}
					})
				}
			})
		})
	})
}

func (a *ServerApp) renderWorldEditor(c *ui.Context, saving bool, feedback string, feedbackErr bool) ui.Element {
	title := "新增 3D 世界"
	subtitle := "添加到 worlds.json 后，所有客户端均可在此世界下创建公开或私密房间"
	borderW := float32(1.5)
	borderCol := colAccent
	if a.worldEditing {
		title = fmt.Sprintf("编辑世界 · %s", a.worldEditID)
		subtitle = "修改模型、封面或旋转角度将实时同步至该世界下所有在线房间并清理旧缓存"
		borderW = 1
		borderCol = colBorder
	}

	panel := ui.Column(c).FillWidth().Padding(14, 16).Radius(10).Background(colCardAlt).Border(borderW, borderCol).Gap(10)
	panel.Children(func() {
		ui.Row(c.Key("world-editor-header")).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, title).FontSize(15).Bold().TextColor(colText)
			ui.Badge(c, "世界模板")
			ui.Spacer(c)
			ui.Text(c, subtitle).FontSize(11).TextColor(colMuted)
		})

		ui.Row(c.Key("world-editor-top-grid")).FillWidth().AlignItems(ui.Stretch).Gap(10).Children(func() {
			ui.Column(c.Key("world-editor-left")).Grow(1).Gap(8).Children(func() {
				renderEditorSection(c, "wsec-basic", "世界基础信息", "名称、简介与默认人数上限", nil, func() {
					ui.Row(c).FillWidth().Gap(8).Children(func() {
						ui.Column(c).Grow(3).Children(func() {
							ui.Field(c, "世界名称", func() {
								ui.TextInput(c, &a.worldName).FillWidth().Placeholder("例如：春季教室 / 咖啡馆")
							})
						})
						ui.Column(c).Grow(1).MinWidth(92).Children(func() {
							ui.Field(c, "默认最大人数", func() {
								ui.TextInput(c, &a.worldMaxPlayers).FillWidth().Placeholder("7")
							})
						})
					})
					ui.Field(c, "世界简介（可选）", func() {
						ui.TextInput(c, &a.worldDescription).FillWidth().Placeholder("简要描述该世界的主题或玩法")
					})
				})

				renderEditorSection(c, "wsec-cover", "世界封面预览与选择", "可选 · PNG / JPG / WebP", nil, func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
						if !a.worldClearCover {
							if bmp := a.loadCachedCoverBitmap(a.worldCoverHash, a.worldCoverPath); bmp != nil {
								ui.Image(c, bmp).Width(72).Height(46).Radius(6)
							} else {
								ui.Box(c).Width(72).Height(46).Radius(6).Background(colCard).Border(1, colBorder).Center().Children(func() {
									ui.Text(c, "无封面").FontSize(11).TextColor(colMuted)
								})
							}
						} else {
							ui.Box(c).Width(72).Height(46).Radius(6).Background(colCard).Border(1, colBorder).Center().Children(func() {
								ui.Text(c, "无封面").FontSize(11).TextColor(colMuted)
							})
						}
						ui.Column(c).Grow(1).Gap(4).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.TextInput(c, &a.worldCoverPath).Grow(1).Placeholder("留空表示无封面").OnChange(func() {
									if strings.TrimSpace(a.worldCoverPath) != "" {
										a.worldClearCover = false
									}
								})
								if ui.Button(c, "选择封面...").Disabled(saving).Clicked() && !a.disableDialogs {
									go a.pickWorldCoverFile()
								}
								if a.worldCoverPath != "" || (a.worldCoverHash != "" && !a.worldClearCover) {
									if ui.Button(c, "清除").Disabled(saving).Clicked() {
										a.worldCoverPath = ""
										a.worldCoverHash = ""
										a.worldClearCover = true
									}
								}
							})
							ui.Text(c, "该世界新建的所有房间默认使用此封面").FontSize(11).TextColor(colMuted)
						})
					})
				})
			})

			renderEditorSection(c, "wsec-space", "默认房间排布与兼容选项", "新建房间时的默认参数", nil, func() {
				ui.Field(c, "默认座位排布", func() {
					ui.Segmented(c, &a.worldLayout, "0: Round (圆环)", "1: Side by side (平行)")
				})
				ui.Field(c, "默认圆桌半径 (米，0.5 ~ 10.0)", func() {
					ui.TextInput(c, &a.worldRoundRadius).FillWidth().Placeholder("1.125")
				})
				ui.Checkbox(c, &a.worldAutoRoom, "启动时自动创建一个常驻公开房间（兼容模式）")
			})
		})

		badgeTxt, badgeSub, badgeCol := a.describeWorldEditorModelBadge()
		renderEditorSection(c, "wsec-usd", "3D 世界模型资源", "", func() {
			ui.Box(c).Padding(2, 8).Radius(99).Background(colCardAlt).Border(1, badgeCol).Children(func() {
				ui.Text(c, badgeTxt+" · "+badgeSub).FontSize(11).TextColor(badgeCol)
			})
			if ui.Button(c, "打开 world-toolkit 目录").Disabled(saving).Clicked() && !a.disableDialogs {
				go a.openWorldToolkitDir()
			}
		}, func() {
			ui.Field(c, "USDZ / Bundle 主模型路径 (.bundle / .usdz / .usd / .glb)", func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c, &a.worldUSDZPath).Grow(1).Placeholder("选择本地 .bundle / .usdz / .glb 文件路径").OnChange(func() {
						a.onWorldUSDZPathEdited()
					})
					if ui.Button(c, "选择模型...").Disabled(saving).Clicked() && !a.disableDialogs {
						go a.pickWorldUSDZFile()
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
							a.worldUSDZPath = presetPath
							a.worldGLBPath = core.FindExistingCompanionGLB(presetPath)
							a.worldGlbHash = ""
							a.worldClearGlb = false
							a.refreshShaderGraphHintAsync(presetPath)
							if strings.TrimSpace(a.worldName) == "" {
								a.worldName = strings.TrimSuffix(label, filepath.Ext(label))
							}
						}
					}
				})
			}

			if sgCount := a.shaderGraphHintFor(a.worldUSDZPath); sgCount > 0 {
				ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(colAmberBg).Border(1, colAmber).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf("检测到 %d 个 Spatial Editor ShaderGraph 材质：请使用 world-toolkit 编译为 .bundle", sgCount)).FontSize(11).TextColor(colAmber)
				})
			}

			ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(10).Children(func() {
				glbStatus, glbCol := a.describeWorldEditorGLBStatus()
				ui.Column(c).Grow(3).Gap(4).Children(func() {
					ui.Field(c, "配套 Godot 模型 (.glb，可选，留空自动匹配同名 .glb)", func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &a.worldGLBPath).Grow(1).Placeholder("可选：本地 .glb 文件路径").OnChange(func() {
								if strings.TrimSpace(a.worldGLBPath) != "" {
									a.worldClearGlb = false
								}
							})
							if ui.Button(c, "选择 .glb...").Disabled(saving).Clicked() && !a.disableDialogs {
								go a.pickWorldGLBFile()
							}
							if strings.TrimSpace(a.worldGLBPath) != "" || (strings.TrimSpace(a.worldGlbHash) != "" && !a.worldClearGlb) {
								if ui.Button(c, "清除 GLB").Disabled(saving).Clicked() {
									a.worldGLBPath = ""
									a.worldGlbHash = ""
									a.worldClearGlb = true
								}
							}
						})
					})
					ui.Text(c, glbStatus).FontSize(11).TextColor(glbCol)
				})

				ui.Column(c).Grow(2).Gap(4).Children(func() {
					ui.Field(c, "绕世界原点旋转矫正 (X / Y / Z 度 °)", func() {
						ui.Column(c).FillWidth().Gap(5).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, "X").FontSize(12).Bold().TextColor(colMuted)
								ui.TextInput(c, &a.worldRotX).Grow(1).Placeholder("0")
								ui.Text(c, "Y").FontSize(12).Bold().TextColor(colMuted)
								ui.TextInput(c, &a.worldRotY).Grow(1).Placeholder("0")
								ui.Text(c, "Z").FontSize(12).Bold().TextColor(colMuted)
								ui.TextInput(c, &a.worldRotZ).Grow(1).Placeholder("0")
							})
							ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
								if ui.Button(c, "归零").Disabled(saving).Clicked() {
									a.worldRotX, a.worldRotY, a.worldRotZ = "0", "0", "0"
								}
								if ui.Button(c, "X -90°").Disabled(saving).Clicked() {
									a.bumpWorldRot(0, -90)
								}
								if ui.Button(c, "X +90°").Disabled(saving).Clicked() {
									a.bumpWorldRot(0, 90)
								}
								if ui.Button(c, "Y +90°").Disabled(saving).Clicked() {
									a.bumpWorldRot(1, 90)
								}
								if ui.Button(c, "Y 180°").Disabled(saving).Clicked() {
									a.bumpWorldRot(1, 180)
								}
								if ui.Button(c, "Z +90°").Disabled(saving).Clicked() {
									a.bumpWorldRot(2, 90)
								}
							})
						})
					})
				})
			})
		})

		ui.Row(c.Key("world-editor-actions")).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			saveLabel := "保存并新增世界"
			if a.worldEditing {
				saveLabel = "保存世界修改"
			}
			if saving {
				saveLabel = "处理中..."
			}
			if ui.PrimaryButton(c, saveLabel).Disabled(saving).Clicked() {
				a.submitWorldFormAsync()
			}
			if ui.Button(c, "取消").Disabled(saving).Clicked() {
				a.closeWorldEditor()
			}
			if feedback != "" {
				fbBg, fbBorder, fbCol := colGreenBg, colGreen, colGreen
				if feedbackErr {
					fbBg, fbBorder, fbCol = colRedBg, colRed, colRed
				} else if saving {
					fbBg, fbBorder, fbCol = colAccentBg, colAccent, colInfoLog
				}
				ui.Row(c).Padding(6, 12).Radius(6).Background(fbBg).Border(1, fbBorder).AlignItems(ui.Center).Children(func() {
					ui.Text(c, feedback).FontSize(12).TextColor(fbCol)
				})
			}
		})
	})
	return panel
}

func (a *ServerApp) pickWorldUSDZFile() {
	defaultPath := ""
	if len(a.presetUSDZPaths) > 0 {
		defaultPath = filepath.Dir(a.presetUSDZPaths[0])
	}
	var filters []mygo.FileFilter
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
		a.setWorldFeedback("不支持的世界模型格式，请选择 .bundle / .usdz / .usd / .glb / .gltf 文件", true)
		return
	}
	mygo.RunOnMain(func() {
		a.worldUSDZPath = chosen
		a.worldGLBPath = core.FindExistingCompanionGLB(chosen)
		a.worldGlbHash = ""
		a.worldClearGlb = false
		a.refreshShaderGraphHintAsync(chosen)
		if strings.TrimSpace(a.worldName) == "" {
			base := filepath.Base(chosen)
			a.worldName = strings.TrimSuffix(base, filepath.Ext(base))
		}
		a.ctrl.notify()
	})
}

func (a *ServerApp) pickWorldGLBFile() {
	defaultPath := ""
	if strings.TrimSpace(a.worldUSDZPath) != "" {
		defaultPath = filepath.Dir(strings.TrimSpace(a.worldUSDZPath))
	} else if len(a.presetUSDZPaths) > 0 {
		defaultPath = filepath.Dir(a.presetUSDZPaths[0])
	}
	var filters []mygo.FileFilter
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
		a.setWorldFeedback("不支持的 Godot 模型格式，请选择 .glb 或 .gltf 文件", true)
		return
	}
	mygo.RunOnMain(func() {
		a.worldGLBPath = chosen
		a.worldGlbHash = ""
		a.worldClearGlb = false
		a.ctrl.notify()
	})
}

func (a *ServerApp) pickWorldCoverFile() {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Title: "选择世界封面图片",
		Filters: []mygo.FileFilter{
			{Name: "图片文件", Extensions: []string{"png", "jpg", "jpeg", "webp"}},
		},
	})
	if err != nil || len(paths) == 0 {
		return
	}
	chosen := paths[0]
	mygo.RunOnMain(func() {
		a.worldCoverPath = chosen
		a.worldClearCover = false
		a.ctrl.notify()
	})
}
