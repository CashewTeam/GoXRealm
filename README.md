# GoXRealm (VRMLanServer)

轻量级、纯 Go 驱动的局域网 / 自托管 VRM 多人联机服务端、SDK 与客户端生态（类 Minecraft 单端口开服与联机体验）。

仅需开放 **1 个端口（默认 `25545`）**，无需域名与 SSL 证书，开箱支持 **VRM 0.x / 1.0 模型资产库与收敛加密缓存、VRMA & 数据驱动全身动画、标准 VMC/OSC 姿态同步、3D 空间语音与口型同步、XR 空间网格碰撞、多房间座位与管理员系统、局域网自动发现**。

> **客户端架构演进说明**：当前活跃桌面端与 AI Bot 客户端已全面迁移至 **Godot 4.7.2 原生客户端（`VRMLanGodot` + 本仓库 `vrm-bridge` Go Sidecar）**；原内置的 MyGo WebUI + Three.js 桌面端（`vrm-client-desktop.exe` / `vrm-bot.exe`）现已标记为 **已归档（Archived）**，其 Go 网络核心、内置服务端与 AI Bot 网关（`src/client/core`、`bridge.go`、`embedded_server.go`、`bot_*.go`）已无头抽离并持续复用于 `vrm-bridge.exe`。

---

## 核心功能

### 服务端（纯 Go、`CGO_ENABLED=0`）
- **单端口统一网关（默认 `:25545`）**：HTTP REST + WebSocket 复用同一 TCP 端口，支持同端口 UDP 局域网自动发现与可选 TLS（`HTTPS/WSS`）。
- **多种运行形态**：
  - **桌面管理端 (`bin/server/vrm-server-ui.exe`)**：基于 MyGo Native UI 的原生 GPU 渲染管理台（无控制台黑框），支持一键启停/重启、局域网地址快捷复制、房间与在线玩家监控、**一键设为/取消玩家管理员**、默认房间布局与配置编辑、实时包速率/带宽监控、分级日志过滤与一键清理闲置缓存。
  - **无头命令行端 (`bin/server/vrm-server.exe`)**：适合 Linux/Windows 服务器后台常驻部署。
  - **移动端嵌入包 (`src/server/mobile`)**：纯 Go 零 CGO，符合 `gomobile bind` 约束，可供 Android / PICO 客户端内嵌开房。
- **零证书端到端加密**：内置 X25519 ECDH 密钥交换 + 可选房间密码 HMAC 认证 + AES-256-GCM，自动保护聊天、3D 语音与 VRM 模型；服务端硬盘仅保存密文。
- **高效 VRM 缓存治理**：基于收敛加密实现跨重连、跨房间、跨服务端重启 100% 命中 `HEAD` 秒传；支持单文件上限、总容量 LRU 自动淘汰、TTL 过期自动清理（默认 7 天）与 UI 一键清理闲置缓存。
- **多房间、座位布局与管理员权限**：内置常驻公共大厅 `#0` 与自定义房间创建/切换（默认上限 7 人），支持 **`Round`（3.75m 直径圆环围坐）** 与 **`Side by side`（0.96m 平行并排）** 布局；进房自动分配空座并下发权威出生坐标，仅管理员可修改房间座位排列。

### 桌面客户端（当前活跃：`VRMLanGodot` Godot 4.7.2 + `vrm-bridge` Go Sidecar）
> **状态说明**：原基于 MyGo WebUI + Three.js 的旧桌面端（`src/client/cmd/desktop`、`src/client/desktop/frontend/`）**已归档**，当前桌面端与 AI Bot 端已统一采用独立工程 **`VRMLanGodot`**（`E:\github\VRMLanGodot`）配合本仓库无头 Sidecar **`bin/client/vrm-bridge.exe`**。完整桌面端说明见 [`VRMLanGodot/README.md`](../VRMLanGodot/README.md)。

- **类 Minecraft 多人游戏大厅（Godot Control UI，支持 HiDPI 缩放）**：
  - 主页整合 **收藏服务器列表**（实时并发 Ping 测速、人数、延迟、密码标识）、**局域网世界自动发现**、**顶部玩家档案快切**、独立 **「角色配置」**、**「模型库」** 与 **「Bot / MCP / ASR 设置」** 弹窗，以及进程内一键启停 **内置服务端**（`启动内置服` / `加入本机`）。
  - **模型库与零重复缓存**：添加本机 `.vrm` 仅保存原路径引用与别名（列表移除绝不删磁盘原文件）；开启内置服务端时直接索引客户端明文模型，磁盘不生成多余密文副本，且房主自动获得管理员权限。
- **VRM 0.x / 1.0 渲染、FILMIC 抗过曝与三层动作系统**：
  - 基于 `godot-vrm` 与 `Godot-MToon-Shader`（采用 `TONE_MAPPER_FILMIC` 防止 MToon 亮部过曝），自动适配 VRM 0.x / 1.0 骨骼朝向，修复多子网格形态键绑定并支持 `VRMC_node_constraint` 与 SpringBone 动态骨重置；无模型期间由轻量 `StickmanAvatar` 占位。
  - 支持导入播放 `.vrma` 骨骼动画（播放/暂停/停止/循环/变速/进度拖动）；未播放 VRMA 时启用 JSON 驱动 **`CharacterAnimator`**（10 种站走跑跳蹲趴状态 + 4 套手型 Smoothstep 过渡），叠加外部 UDP VMC（`upper_body` / `full`）与表情/口型三层融合，并以 25 Hz 收发标准 **OSC 1.0 VMC** 全身骨骼与表情。
- **隐藏式游戏 HUD、独立视频设置与 Jolt 物理漫游**：
  - 进房默认隐藏菜单，左上保留坐标与在线/Ping 卡片，左下显示透明聊天流；按 **`Tab`** 弹出在线玩家表，按 **`T`** 快捷聊天，按 **`F5`** 切换一/三人称（持久化至 `cameraMode`）。
  - 按 **`ESC`** 展开管理菜单（房间/座位/XR 世界/VRM/VRMA/语音/表情调试），支持打开独立 **「视频设置」** 面板（渲染分辨率缩放 `50%~200%`、抗锯齿、各向异性过滤、全屏/无边窗口化/自由窗口化、全屏分辨率预设，持久化至 `user://video_settings.cfg`）。
  - 收到 `xr_world_sync` 空间网格后通过 **Jolt Physics 3D** 生成 `ConcavePolygonShape3D` 碰撞体与 25 类语义着色/聚类 3D 标签，可直接在 XR 扫描房间内行走与登阶。
- **3D 空间语音与口型同步**：
  - 支持自由麦（VAD 可调阈值）/ 按键说话（`V`）/ 静音 / 自听回环；16kHz 单声道 PCM16 语音经远端头部 `AudioStreamPlayer3D` 空间渲染并实时驱动 `aa` 口型与头顶绿点说话标识。

---

## 组件一览

| 产物 / 目录 | 状态 | 说明 |
| :--- | :---: | :--- |
| `bin/server/vrm-server-ui.exe` (`src/server/cmd/desktop`) | 活跃 | 服务端桌面管理端（MyGo Native UI，无黑框） |
| `bin/server/vrm-server.exe` (`src/server/cmd/headless`) | 活跃 | 服务端无头命令行版 |
| `bin/client/vrm-bridge.exe` (`src/client/cmd/bridge`) | 活跃 | **Godot 客户端无头 Go Sidecar 后端**（纯 Go `CGO_ENABLED=0`，承载网络/加密/内置服/Bot 网关/14 工具 MCP/流式 ASR） |
| `VRMLanGodot`（独立工程 `E:\github\VRMLanGodot`） | 活跃 | **当前桌面端与 AI Bot 客户端**（Godot 4.7.2 + Jolt Physics + `godot-vrm` + MToon + VisionCapture，支持普通模式与 `-- --bot` 托管模式） |
| `vrm-bot-bridge/` (`@local/vrm-bot-bridge`) | 活跃 | DSH（DeepSeek Harness）定制插件：通过 WebSocket 推送房间文本聊天与流式语音 ASR 上下文并挂载 `vrm-bot` MCP 工具 |
| `src/server/mobile` / `src/client/mobile` | 活跃 | Android / PICO `gomobile` 服务端与统一客户端 AAR（`bin/android/vrmclient.aar`） |
| `bin/client/vrm-client-desktop.exe` (`src/client/cmd/desktop`) | **已归档** | 原 MyGo WebUI + Three.js 桌面客户端（前后端 UI 已由 `VRMLanGodot` 取代；其 `bridge.go` / `bot_*.go` 后端逻辑已抽离至 `vrm-bridge.exe`） |
| `bin/client/vrm-bot.exe` (`src/client/cmd/bot`) | **已归档** | 原独立 MyGo WebUI AI Bot 客户端（功能已完整迁移至 `VRMLanGodot -- --bot` + `vrm-bridge.exe`） |

---

## 快速开始

### 环境要求
- **Go** `1.24+`（纯 Go `CGO_ENABLED=0` 构建，无需安装 C 编译器）
- **Godot 4.7.2-stable**（运行当前桌面与 AI Bot 客户端 `VRMLanGodot`）
- **Bun** `1.x` & **Windows WebView2 Runtime**（*仅构建已归档的旧版 MyGo WebUI 前端时需要*）

### 1. 构建服务端与 Godot Go Sidecar（Windows PowerShell）

```powershell
# 1) 构建独立服务端（vrm-server-ui.exe / vrm-server.exe）
$env:CGO_ENABLED = "0"
go build -ldflags="-H=windowsgui" -o bin\server\vrm-server-ui.exe .\src\server\cmd\desktop
go build -o bin\server\vrm-server.exe .\src\server\cmd\headless

# 2) 构建并自动同步无头 Sidecar 至 VRMLanGodot/bin/vrm-bridge.exe
.\scripts\build-bridge.ps1
```

### 2. 启动服务端与 Godot 客户端
1. **启动服务端**（也可直接在客户端主页点击「启动内置服」一键开房）：双击 `bin\server\vrm-server-ui.exe`（或运行 `.\bin\server\vrm-server.exe`），默认监听 `:25545`，首次启动自动生成 `config.json`。
2. **启动 Godot 桌面客户端**（支持与 Bot 端同机双开）：
   ```powershell
   & "D:\Program Files\Godot_v4.7.2-stable_win64\Godot_v4.7.2-stable_win64.exe" --path "E:\github\VRMLanGodot"
   ```
   在主页顶部配置玩家档案与 VRM 模型库，从「局域网世界」或「收藏服务器」加入房间（或点击「启动内置服 / 加入本机」直连）。
3. **启动 Godot AI Bot 模式**：
   ```powershell
   & "D:\Program Files\Godot_v4.7.2-stable_win64\Godot_v4.7.2-stable_win64.exe" --path "E:\github\VRMLanGodot" -- --bot --server 127.0.0.1:25545
   ```

### 归档：原 MyGo WebUI 桌面端构建方式（Legacy）
> 以下仅针对已归档的旧版 `vrm-client-desktop.exe` 与 `vrm-bot.exe`：
> ```powershell
> Push-Location src\client\desktop\frontend && bun install && Pop-Location
> .\scripts\build.ps1
> ```

---

## 客户端快捷键与操作

| 按键 / 操作 | 功能 |
| :--- | :--- |
| `W` `A` `S` `D` / 方向键 | 移动 |
| `Shift` | 疾跑（站姿时） |
| `Space` | 跳跃（趴姿时先平滑起身） |
| `C` | 切换蹲下 / 站立 |
| `Z` | 切换趴下 / 站立 |
| `R` | 重置回到当前分配的座位坐标与正面视角 |
| `T` | 打开聊天输入框并释放鼠标（按 `Enter` 发送，`ESC` 取消） |
| 左键点击 3D 画面 | 立即进入视角操控状态并锁定鼠标 |
| `ESC` | 在操控态与菜单态间切换（释放指针并滑出房间/设置菜单，再按直接回到操控态） |
| 按住 `Tab` | 查看当前房间在线玩家列表（座位、身份标识、UUID） |
| `F5` | 切换第三人称 / 第一人称视角（自动持久化保存） |
| 右键拖拽 / 滚轮 | 未锁定鼠标时旋转视角 / 第三人称缩放视距 |
| 按住 `V` | 按键说话模式（PTT）下发言 |

---

## 配置文件说明

### 服务端 `config.json`（首次启动自动生成）
| 字段 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `serverName` | `"VRMLanServer"` | 服务器显示名称 |
| `listenAddr` | `":25545"` | 单端口监听地址 |
| `maxPlayers` | `7` | 单房间默认最大在线人数 |
| `defaultRoomLayout` | `0` | 默认房间座位布局（`0` = Round 圆环，`1` = Side by side 平行并排） |
| `adminUuids` | `[]` | 管理员玩家 UUID 列表（仅管理员可调整房间座位排布；可通过服务端 UI 一键设置） |
| `roomPassword` | `""` | 可选房间密码（留空不校验密码，仍自动启用 ECDH 加密） |
| `avatarCacheDir` | `"./cache/avatars"` | VRM 密文缓存目录 |
| `maxAvatarBytes` | `104857600` (100 MB) | 单个 VRM 文件大小上限 |
| `maxCacheBytes` | `2147483648` (2 GB) | 服务端总缓存上限（超限自动 LRU 淘汰） |
| `avatarCacheTtlDays` | `7` | 闲置缓存自动过期天数（`0` 表示不过期） |
| `voiceMaxDistance` | `0` | 语音最大传播距离（米，`0` 表示房间内不限制） |
| `heartbeatTimeoutSec` | `15` | 心跳超时时间（秒） |
| `enableLanDiscovery` | `true` | 是否开启同端口 UDP 局域网自动发现 |
| `tlsCertFile` / `tlsKeyFile` | `""` | 可选外部 TLS 证书与私钥路径 |

### 客户端 `client_config.json`（首次启动自动生成）与视频设置
- 保存当前激活档案 `activeUuid` 与多玩家档案 `profiles[]`（`uuid`、`name`、`lastServerAddr`、`avatarModelId` / `avatarPlainHash` / `avatarFileName`）。
- 保存 VRM 模型库 `models[]`（外部路径直读，不复制大文件）、收藏服务器 `servers[]`、内置服务端配置 `embeddedServer` 及相机视角偏好 `cameraMode`（`"third"` / `"first"`）。
- 明文模型缓存按 `plainHash` 去重存放于 `./cache/client_avatars/`。
- `VRMLanGodot` 的画质与窗口模式（渲染缩放、抗锯齿、各向异性过滤、全屏/无边窗口/自由窗口、全屏分辨率）独立持久化于 `user://video_settings.cfg`。

---

## AI Bot / Agent 模式（已迁移至 Godot 端 + `vrm-bridge`）

AI Bot 能力已完整迁移至 **`VRMLanGodot` + `vrm-bridge` Sidecar**（原 `bin/client/vrm-bot.exe` 已归档）。在 `VRMLanGodot` 主页弹窗打开 Bot 模式或通过 CLI 启动 `Godot -- --bot` 时，客户端自动切换至 AI 托管状态：默认隔离读写 `user://bot_client_config.json`（档案与 UUID 隔离）和 `user://bot_config.json`，以 `Headless (0)` 身份进房（可与桌面客户端同机双开运行，局内顶部支持一键 **「人工接管」**、右下角内置可折叠流式 ASR 语音监视器、右上角支持返回主页）。

- **独立配置 `bot_config.json`**（支持 `--bot-config` 隔离路径，首次自动生成 32 位 `authToken`）：
  - `listenAddr`（默认 `"127.0.0.1:25600"`，强制仅监听回环地址且无宽松 CORS）
  - `authToken`（`Authorization: Bearer <token>` 强制鉴权）
  - `vmcUdpEnabled` / `vmcUdpAddr`（默认 `false` / `"127.0.0.1:39539"`，透传标准 Unity VMC 动捕）
  - `vmcBlendMode`（`"upper_body"` 上半身叠加 / `"full"` 全身接管，断流 400ms 后平滑退回待机）
  - `muteOutputAudio`（默认 `true`，仅静音本地扬声器而不阻断嘴型口型动画）
  - `lowPowerRender`（默认 `true`，运行时非破坏性关闭阴影/降采样/低帧率节能渲染并维持 25 Hz 驱动）
- **自动化接口与内置 MCP Server（`POST /mcp`）**：
  - **HTTP REST**：`/api/v1/bot/{state,events,session,seat,avatar,motion/move,motion/action,expression,vrma,chat,voice/*,vision,world/semantics,photos}`（`events` 支持 `sinceSeq`、`topics`、`excludeSelf=true` 增量过滤）
  - **流式 WebSocket**：`GET /api/v1/bot/ws?topics=chat,players,state,voice_pcm,voice_utterance,voice_asr,lifecycle`（支持 `sinceSeq` 断线无间隙补发、`excludeSelf=true` 屏蔽 Bot 自身广播，并附带 `hello` / `lagged` 生命周期帧）
  - **内置 MCP Server（`POST /mcp`）**：同端口挂载无状态 Streamable HTTP JSON-RPC 2.0 端点，零外部依赖提供 **14 个高内聚工具**（`vrm_bot_get_state`、`vrm_bot_get_world_semantics`、`vrm_bot_get_vision`、`vrm_bot_get_photos`、`vrm_bot_poll_events`、`vrm_bot_session`、`vrm_bot_seat`、`vrm_bot_set_avatar`、`vrm_bot_move`、`vrm_bot_action`、`vrm_bot_expression`、`vrm_bot_vrma`、`vrm_bot_send_chat`、`vrm_bot_voice`），主页 Bot 设置弹窗支持「一键复制 MCP 配置 JSON」。
  - **无声卡语音与本地流式 ASR（`bot_audio.go` + `bot_asr.go`）**：Go 层直收远端 PCM 与 25s 强切有界 VAD 分句（最多 20 条 / 10 MB），支持 RMS 音量阈值与最短有效语音门控防误触，并按 20ms 切片发声联动本地 `aa` 口型；内置零 CGO 托管本机 `sherpa-onnx-online-websocket-server.exe` + 双语 Zipformer 流式小模型（自动向上探测 `assets/asr/`），支持多人并发实时流式转写、`recentTranscripts` 后台上下文记录，以及 `voice_asr`（`voice_partial` / `voice_transcript`）事件推送。DSH 插件 `vrm-bot-bridge` 开启 `enableVoiceAsr: true` 后会在后台持续缓存并按静默窗口合并投递（Agent 忙碌时不排队积压），唤醒后优先结合上下文回复最新发言。
  - **2.5D 寻路与离屏纯净视觉（`BotPathfinder.gd` + `VisionCapture.gd`）**：Godot 端结合 Jolt 物理射线实现 2.5D A* 寻路、随行与远距自动瞬移，并通过独立 `SubViewport` 导出无 HUD 纯 3D JPEG（支持 `first_person` / `look_at` / `overview`）及视锥体可见玩家清单。
- **零依赖 Python 示例**（无需 `pip install` 第三方包）：
  ```powershell
  # 启动 Godot Bot 模式并进房后运行：
  python examples/bot_agent_demo.py
  ```
- **DSH（DeepSeek Harness）定制插件（`vrm-bot-bridge/`，`@local/vrm-bot-bridge`）**：
  - 通过 WebSocket（`/api/v1/bot/ws?topics=chat&excludeSelf=true&sinceSeq=<lastSeq>`）实时接收 VRMLanServer 房间聊天消息，并自动防抖注入目标 DSH 会话作为新回合上下文；同时内置注册 `vrm-bot` Streamable HTTP MCP 连接（`POST http://127.0.0.1:25600/mcp`），支持直接在设置页绑定会话并托管 Bot Bearer Token。
  - **本机安装方式**（将仓库 `vrm-bot-bridge/` 软链接或复制到 DSH Profile 插件目录，以 `desktop` Profile 为例）：
    ```powershell
    $pluginDst = "$env:USERPROFILE\.dsh\profiles\desktop\node_modules\@local\vrm-bot-bridge"
    New-Item -ItemType Directory -Force (Split-Path $pluginDst) | Out-Null
    New-Item -ItemType SymbolicLink -Path $pluginDst -Target (Resolve-Path .\vrm-bot-bridge)
    ```
  - **启用配置**：启动 Godot Bot 模式（`-- --bot`）并进房后，在 DSH 打开 **设置 → VRM Bridge**，选择需要接收消息的目标会话；在 **MCP 连接** 填入端点 `http://127.0.0.1:25600/mcp` 与 `bot_config.json` 中的 `authToken` 后点击 **保存** 即可。

---

## 运行测试

```powershell
# Go 全量单元测试与端到端联机集成测试（含 vrm-bridge Sidecar、Bot 网关/MCP/ASR）
$env:CGO_ENABLED = "0"
go test -count=1 ./...

# Godot 4.7.2 无头客户端测试套件详见 ../VRMLanGodot/README.md（共 12 个 test_*.gd）

# 归档前端 TypeScript 检查与单元测试（Legacy MyGo WebUI 前端）
Push-Location src\client\desktop\frontend
bunx tsc --noEmit && bun test
Pop-Location
```

---

## 相关文档

- [Godot 客户端说明 (VRMLanGodot/README.md)](../VRMLanGodot/README.md)
- [PICO XR 客户端说明 (VRMLanPICO/README.md)](../VRMLanPICO/README.md)
- [Windows 开发环境说明 (docs/Windows开发环境.md)](docs/Windows开发环境.md)
- [系统架构设计 (docs/architecture.md)](docs/architecture.md)
- [通信协议规范 (docs/protocol.md)](docs/protocol.md)
- [Godot 4 跨平台客户端架构与开发计划 (docs/godot-dev-plan.md)](docs/godot-dev-plan.md)
- [DSH Bot 桥接插件详细说明 (vrm-bot-bridge/docs/DETAIL.zh.md)](vrm-bot-bridge/docs/DETAIL.zh.md)
- [PICO XR 客户端开发计划归档 (docs/archive/dev-plan-pico.md)](docs/archive/dev-plan-pico.md)
- [Web/WebXR 客户端开发计划归档 (docs/archive/web-dev-plan.md)](docs/archive/web-dev-plan.md)
- [XR 世界扫描与跨端同步计划归档 (docs/archive/xr-world-scan-sync-plan.md)](docs/archive/xr-world-scan-sync-plan.md)
- [第三阶段开发计划归档 v3.0 — 原桌面端 Bot / AI Agent 托管模式 (docs/archive/dev-plan-v3.md)](docs/archive/dev-plan-v3.md)
- [第二阶段开发计划归档 v2.0 (docs/archive/dev-plan-v2.md)](docs/archive/dev-plan-v2.md)
- [第一阶段开发计划归档 v1.0 (docs/archive/dev-plan.md)](docs/archive/dev-plan.md)
