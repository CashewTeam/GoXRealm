# VRMLanServer

轻量级、纯 Go 驱动的局域网 / 自托管 VRM 多人联机服务端与桌面客户端（类 Minecraft 单端口开服与联机体验）。

仅需开放 **1 个端口（默认 `25545`）**，无需域名与 SSL 证书，开箱支持 **VRM 0.x / 1.0 模型资产库与收敛加密缓存、VRMA & 数据驱动全身动画、标准 VMC/OSC 姿态同步、3D 空间语音与口型同步、多房间座位与管理员系统、局域网自动发现**。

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

### 桌面客户端（MyGo WebUI + Three.js + `@pixiv/three-vrm`）
- **类 Minecraft 多人游戏大厅（经典 macOS 暗黑材质，零 `backdrop-filter`）**：
  - 主页整合 **收藏服务器列表**（实时并发 Ping 测速、人数、延迟、密码标识）、**局域网世界自动发现**、**顶部玩家档案快切**、独立 **「角色配置」** 与 **「模型库」** 管理弹窗，以及进程内一键启停 **内置服务端**。
  - **模型库与零重复缓存**：添加本机 `.vrm` 仅保存原路径引用与别名（列表移除绝不删磁盘原文件）；开启内置服务端时直接共享索引客户端明文模型，磁盘不生成多余密文副本，且客户端房主自动获得管理员权限。
- **VRM 0.x / 1.0 渲染与数据驱动角色动画**：
  - 自动适配 VRM 0.x / 1.0 骨骼朝向，并修复多子网格/空绑定 VRM 形态键失效问题；采用 **固定 60 Hz SpringBone 动态骨物理**（带渲染帧四元数插值）。
  - 支持导入 `.vrma` 骨骼动画（播放/暂停/停止）；无 `.vrma` 时启用独立 JSON 驱动的 **`CharacterAnimator`**：包含自然微曲手指、精细走/跑循环、起跳/滞空/落地缓冲、蹲下（`C`）/趴下（`Z`）姿态及全状态 Smoothstep 自动平滑过渡，并以 25 Hz 打包标准 **OSC 1.0 VMC** 实时同步全身骨骼（含手指）与表情。
- **隐藏式游戏 HUD 与 0ms 视角操控**：
  - 进房默认隐藏菜单，左上角保留简洁灰字双行坐标与在线/Ping 卡片，左下显示聊天流；按 **`Tab`** 呼出房间玩家列表，按 **`ESC`** 展开管理菜单（顶部居中房间名 + 返回主页，右侧房间/座位/VRM/语音面板与右下角操作指引，左下角聊天输入栏）带平滑位移动画。
  - 支持左键点击或按 `ESC` **0ms 立即进入视角操控**（规避 WebView2 Pointer Lock 冷却停顿）；`F5` 切换第一/第三人称并自动保存偏好至 `client_config.json`；第一人称蹲/趴自动隐藏本地身体防遮挡，疾跑时第一人称相机平滑前移。
- **3D 空间语音、口型与表情调试**：
  - 支持麦克风设备选择与热切换、自由麦（VAD 可调阈值）/ 按键说话（`V`）/ 静音 / 耳返自测；远端 3D HRTF `PositionalAudio` 语音实时驱动 `aa` 口型与说话标识。
  - 内置「表情组 / 口型调试」面板，可实时观测音频 RMS/VAD 状态并手动微调角色全部预设/自定义表情。

---

## 组件一览

| 产物 / 目录 | 说明 |
| :--- | :--- |
| `bin/server/vrm-server-ui.exe` (`src/server/cmd/desktop`) | 服务端桌面管理端（MyGo Native UI，无黑框） |
| `bin/server/vrm-server.exe` (`src/server/cmd/headless`) | 服务端无头命令行版 |
| `bin/client/vrm-client-desktop.exe` (`src/client/cmd/desktop`) | 桌面 3D 联机客户端（MyGo WebUI + Three.js，含内置服务端，无黑框） |
| `bin/client/vrm-bot.exe` (`src/client/cmd/bot`) | 独立 AI Bot / Agent 托管客户端（MyGo WebUI + 3D 视觉 / 语音 / VMC / HTTP+WS / 内置 MCP，无黑框） |
| `vrm-bot-bridge/` (`@local/vrm-bot-bridge`) | DSH（DeepSeek Harness）定制插件：通过 WebSocket 将 VRM 房间文本聊天推入 DSH 会话上下文并挂载 `vrm-bot` MCP 工具 |
| `src/server/mobile` | Android / PICO `gomobile` 嵌入式服务端外观包 |

---

## 快速开始

### 环境要求
- **Go** `1.22+`（纯 Go `CGO_ENABLED=0` 构建，无需安装 C 编译器）
- **Bun** `1.x`（或 Node.js `20+`，用于构建客户端前端）
- **Windows WebView2 Runtime**（Windows 10/11 通常已预装，供桌面客户端运行）

### 1. 安装前端依赖并一键构建全部可执行文件（Windows PowerShell）

```powershell
# 首次构建需安装前端依赖
Push-Location src\client\desktop\frontend
bun install
Pop-Location

# 一键构建前端与全部 4 个 Go 可执行文件（分目录输出至 bin/server/ 与 bin/client/）
.\scripts\build.ps1
```

### 2. 启动服务端与客户端
1. **启动服务端**（也可直接在客户端主页点击「启动内置服」一键开房）：双击 `bin\server\vrm-server-ui.exe`（或运行 `.\bin\server\vrm-server.exe`），默认监听 `:25545`，首次启动自动生成 `config.json`。
2. **启动客户端**：双击 `bin\client\vrm-client-desktop.exe`（支持本地多开测试），在主页顶部配置或切换玩家档案与 VRM 模型库，从「局域网世界」或「收藏服务器」加入房间（或点击「加入本机」直接进入内置服务端）。
3. **启动独立 AI Bot 客户端**：
   ```powershell
   .\bin\client\vrm-bot.exe -server 127.0.0.1:25545
   ```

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

### 客户端 `client_config.json`（首次启动自动生成）
- 保存当前激活档案 `activeUuid` 与多玩家档案 `profiles[]`（`uuid`、`name`、`lastServerAddr`、`avatarModelId` / `avatarPlainHash` / `avatarFileName`）。
- 保存 VRM 模型库 `models[]`（外部路径直读，不复制大文件）、收藏服务器 `servers[]`、内置服务端配置 `embeddedServer` 及相机视角偏好 `cameraMode`（`"third"` / `"first"`）。
- 明文模型缓存按 `plainHash` 去重存放于 `./cache/client_avatars/`。

---

## AI Bot / Agent 独立客户端（v3.0）

AI Bot 已拆分为独立编译入口 **`bin/client/vrm-bot.exe`**（`src/client/cmd/bot`，复用 `src/client/desktop` 共享 3D WebUI 引擎），与普通桌面端 `bin/client/vrm-client-desktop.exe`（`Desktop (2)` 身份，读取 `client_config.json`）彻底隔离。启动 `vrm-bot.exe` 时自动进入 AI 托管状态并默认使用 `bot_client_config.json`（档案与 UUID 隔离）和 `bot_config.json`，以 `Headless (0)` 身份进房（可与桌面客户端同机双开运行，局内顶部支持一键「人工接管」及右上角「返回主页」）。

- **独立配置 `bot_config.json`**（支持 `-bot-config` 隔离路径，首次自动生成 32 位 `authToken`）：
  - `listenAddr`（默认 `"127.0.0.1:25600"`，强制仅监听回环地址且无宽松 CORS）
  - `authToken`（`Authorization: Bearer <token>` 强制鉴权）
  - `vmcUdpEnabled` / `vmcUdpAddr`（默认 `false` / `"127.0.0.1:39539"`，透传标准 Unity VMC 动捕）
  - `vmcBlendMode`（`"upper_body"` 上半身叠加 / `"full"` 全身接管，断流 400ms 后 0.25s 平滑退回待机）
  - `muteOutputAudio`（默认 `true`，仅静音本地扬声器而不阻断嘴型口型动画）
  - `lowPowerRender`（默认 `true`，关闭阴影降采样式省电渲染并启用后台 25 Hz 保底驱动）
- **自动化接口与内置 MCP Server（`POST /mcp`）**：
  - **HTTP REST**：`/api/v1/bot/{state,events,session,seat,avatar,motion/move,motion/action,expression,vrma,chat,voice/*,vision}`（`events` 支持 `sinceSeq`、`topics`、`excludeSelf=true` 增量过滤）
  - **流式 WebSocket**：`GET /api/v1/bot/ws?topics=chat,players,state,voice_pcm,voice_utterance,lifecycle`（支持 `sinceSeq` 断线无间隙补发、`excludeSelf=true` 屏蔽 Bot 自身广播，并附带 `hello` / `lagged` 生命周期帧）
  - **内置 MCP Server（`POST /mcp`）**：同端口挂载无状态 Streamable HTTP JSON-RPC 2.0 端点，零外部依赖提供 12 个高内聚工具（`vrm_bot_get_state`、`vrm_bot_get_vision`、`vrm_bot_poll_events`、`vrm_bot_session`、`vrm_bot_seat`、`vrm_bot_set_avatar`、`vrm_bot_move`、`vrm_bot_action`、`vrm_bot_expression`、`vrm_bot_vrma`、`vrm_bot_send_chat`、`vrm_bot_voice`），主页 Bot 设置弹窗支持「一键复制 MCP 配置 JSON」。
  - **无声卡语音与本地流式 ASR（`bot_audio.go` + `bot_asr.go`）**：Go 层直收远端 PCM 与 25s 强切有界 VAD 分句（最多 20 条 / 10 MB），支持 RMS 音量阈值与最短有效语音门控防误触，并按 20ms 切片发声联动本地 `aa` 口型；内置零 CGO 托管本机 `sherpa-onnx-online-websocket-server.exe` + 双语 Zipformer 100MB 流式小模型（默认路径 `assets/asr/sherpa-onnx-online-websocket-server.exe` 与 `assets/asr/streaming-zipformer-zh-en/`），支持多人并发实时流式转写、`recentTranscripts` 后台上下文记录，以及 `voice_asr`（`voice_partial` / `voice_transcript`）事件推送。DSH 插件 `vrm-bot-bridge` 开启 `enableVoiceAsr: true` 后会在后台持续缓存并按静默窗口合并投递（Agent 忙碌时不排队积压），唤醒后优先结合上下文回复最新发言。
  - **离屏纯净视觉**：`GET /api/v1/bot/vision?mode=first_person|look_at|overview`（及 MCP `vrm_bot_get_vision` 多模态图像块）导出无 HUD 纯 3D JPEG 与视锥体内玩家归一化坐标包围盒。
- **零依赖 Python 示例**（无需 `pip install` 第三方包）：
  ```powershell
  # 启动独立 Bot 端并进房后运行：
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
  - **启用配置**：启动 `.\bin\client\vrm-bot.exe` 并进房后，在 DSH 打开 **设置 → VRM Bridge**，选择需要接收消息的目标会话；在 **MCP 连接** 填入端点 `http://127.0.0.1:25600/mcp` 与 `bot_config.json` 中的 `authToken` 后点击 **保存** 即可。

---

## 运行测试

```powershell
# Go 全量单元测试与端到端联机集成测试
$env:CGO_ENABLED = "0"
go test -count=1 ./...

# 前端 TypeScript 检查与单元测试（Voice PCM16、Seating 几何、OSC/VMC、CharacterAnimator）
Push-Location src\client\desktop\frontend
bunx tsc --noEmit && bun test
Pop-Location
```

---

## 相关文档

- [系统架构设计 (docs/architecture.md)](docs/architecture.md)
- [通信协议规范 (docs/protocol.md)](docs/protocol.md)
- [第四阶段开发计划 v4.0 — PICO 端完整联机与原生空间音频 (docs/dev-plan.md)](docs/dev-plan.md)
- [XR 世界扫描与跨端同步计划归档 (docs/archive/xr-world-scan-sync-plan.md)](docs/archive/xr-world-scan-sync-plan.md)
- [第三阶段开发计划归档 v3.0 — 桌面端 Bot / AI Agent 托管模式 (docs/archive/dev-plan-v3.md)](docs/archive/dev-plan-v3.md)
- [第二阶段开发计划归档 v2.0 (docs/archive/dev-plan-v2.md)](docs/archive/dev-plan-v2.md)
- [第一阶段开发计划归档 v1.0 (docs/archive/dev-plan.md)](docs/archive/dev-plan.md)
- PICO XR 客户端完整开发与接入说明已迁移至 `PICOArchive/SpatialPlaneDemo/README.md`
