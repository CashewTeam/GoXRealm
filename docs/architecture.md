# VRM 联机服务端与客户端 — 系统架构设计（v3.0）

> 本文档描述当前已落地的系统分层、模块职责、技术选型与目录结构。
> 配合文档：[项目说明 (README)](../README.md) | [通信协议规范](protocol.md) | [第三阶段计划 (v3.0)](dev-plan.md) | [第二阶段归档计划](archive/dev-plan-v2.md) | [第一阶段归档计划](archive/dev-plan.md)
> 架构核心：**服务端与客户端均以纯 Go 核心库驱动（`CGO_ENABLED=0`）**，全平台统一 **单端口 `HTTP + WebSocket`（默认 `:25545`）**，支持独立开服与客户端进程内零重复缓存开房。

---

## 1. 设计目标与核心特性

1. **轻量、纯 Go、零 CGO（服务端与客户端核心）**
   * 服务端核心（`src/server/core`）与客户端核心（`src/client/core`）均不依赖 UI 框架与 C 库（`CGO_ENABLED=0`）。
   * 服务端提供符合 `gomobile bind` 约束的嵌入式外观包（`src/server/mobile`），支持 Android / PICO XR 端内开房。
   * 客户端核心（`src/client/core`）被 **Desktop 客户端（MyGo WebUI）** 与 **Headless 机器人（AI / 压测）** 直接复用，只维护一套网络、加密、缓存、配置与局域网发现代码。
2. **多形态服务端宿主与目录隔离**
   * 输出严格拆分为 **`bin/server/`** 与 **`bin/client/`**，防止独立服务端与客户端在同一目录下混用配置和缓存目录。
   * **桌面管理端（`bin/server/vrm-server-ui.exe`）**：基于 MyGo Native UI（`-H=windowsgui` 无控制台黑框），GPU 原生渲染，提供启停/重启、可视化配置编辑（含 `defaultRoomLayout` 与 `adminUuids`）、房间玩家监控与 **一键设为/取消管理员**、实时包速率/带宽指标、日志过滤与一键清理闲置缓存。
   * **客户端内置服务端（`src/client/desktop/embedded_server.go`）**：桌面客户端进程内复用 `server/core` + `server/transport`，一键启动本地/局域网房间，自动授予房主管理员权限，并通过 `LocalPlainAvatarProvider` 零重复复用房主本地明文 VRM 模型库。
3. **类 Minecraft 开服体验（单端口、零证书加密）**
   * 单端口（默认 TCP/UDP `:25545`）统一承载 HTTP REST、WebSocket、UDP 局域网发现与可选 TLS。
   * 默认启用 **零证书应用层加密（X25519 ECDH + 可选房间密码 HMAC 校验 + AES-256-GCM）** 与 **v2 收敛加密 VRM 模型分发**，服务端磁盘只存密文且 100% 命中 `HEAD` 秒传。
4. **桌面客户端架构（MyGo WebUI + `client/core` + Three.js）**
   * **Go 壳与回环 Bridge（`src/client/desktop/main.go` + `bridge.go`）**：以本机回环 HTTP + WS 桥接连接 Go 网络核心、原生 `.vrm` 多选文件框、多服务器并发 ping、内置服务端启停与 `client_config.json`（档案、模型库、服务器收藏、内置服配置、视角偏好 `cameraMode`）。
   * **WebView 前端（Three.js + `@pixiv/three-vrm@3.6.0` + `@pixiv/three-vrm-animation@3.6.0`）**：
     * 经典 macOS 暗黑材质 UI（零 `backdrop-filter`），启动进入 Minecraft 风格大厅主页，局内采用隐藏式 ESC 菜单 + Tab 玩家列表 HUD 与平滑位移动画。
     * 独立数据驱动角色动画引擎（`frontend/src/vrm/animations/`）：从 `characterAnimations.json` 加载全部姿态、4 套手型指节曲线与跨状态过渡参数，驱动待机/走/跑/跳/蹲/趴及平滑混切；叠加 60 Hz 固定步长 SpringBone 物理、25 Hz VMC/OSC 同步与 3D 空间语音。
5. **标准化座位空间与持久化 UUID 身份模型**
   * 共享协议 `src/shared/protocol/seating.go` 与前端 `scene/seating.ts` 共用确定性几何算法，支持 **`Round`（直径 3.75 m，12 点位屏占 + `#1~#7` 围坐面朝圆心）** 与 **`Side by side`（间距 0.96 m 平行面向 `-Z`）**。
   * 玩家以持久化 **UUIDv4** 跨会话识别，入房分配最小空座与权威初始位，支持空座点选、管理员切换全员布局与 `R` 键回座重置。

---

## 2. 总体系统架构

```mermaid
flowchart TD
    subgraph ServerHost["服务端宿主层"]
        SUI["MyGo Native UI\n(src/server/cmd/desktop)"]
        SCLI["Headless CLI\n(src/server/cmd/headless)"]
        SEMB["Android / PICO 嵌入层\n(src/server/mobile)"]
        CEMB["桌面客户端内置服务端\n(embedded_server.go · 房主自动管理员)"]
    end

    subgraph ServerCore["服务端核心 (src/server/core — Pure Go)"]
        RM["RoomManager (大厅 0 + 座位/布局 + Admin)"]
        SYNC["Realtime Router (Transform / VMC 广播)"]
        VOICE["Voice Relay (密文转发 + 距离裁剪)"]
        AVATAR["AvatarStore (密文缓存 + LocalPlainProvider 零重复)"]
        SEC["Crypto & Auth (X25519 / 房间密码)"]
    end

    subgraph Gateway["统一接入层 (单端口 :25545)"]
        HTTP["HTTP API (/api/v1/...)"]
        WS["WebSocket (/ws: Text 信令 + Binary 实时流)"]
        UDP["UDP LAN 发现 (:25545)"]
    end

    subgraph ClientCore["客户端 Go 核心库 (src/client/core — Pure Go)"]
        CC_NET["WS / HTTP 客户端 & 心跳"]
        CC_SEC["X25519 + AES-256-GCM + 收敛加解密"]
        CC_CACHE["本地明文 VRM 缓存 (plainHash / 外链直读)"]
        CC_CFG["ClientProfileStore (档案 / 模型库 / 服务器 / 视角偏好)"]
        CC_DISC["局域网 UDP 扫描"]
    end

    subgraph ClientApps["客户端应用层"]
        DESKTOP["Desktop 客户端 (Type 2)\nsrc/client/cmd/desktop (vrm-client-desktop.exe)\n(MC大厅 · 数据驱动动画 · 60Hz 动态骨 · 3D语音)"]
        HEADLESS["独立 AI Bot 客户端 (Type 0)\nsrc/client/cmd/bot (vrm-bot.exe)\n(独立配置文件 · 离屏视觉 · 无声卡语音 · HTTP/WS · MCP)"]
        XR["XR 客户端 (Type 1 — 协议兼容)\nAndroid / PICO"]
    end

    SUI --> ServerCore
    SCLI --> ServerCore
    SEMB --> ServerCore
    CEMB --> ServerCore
    ServerCore <--> Gateway

    Gateway <-->|"单端口 HTTP + WS + UDP (:25545)"| ClientCore
    Gateway <-->|"同协议 HTTP + WS (:25545)"| XR

    DESKTOP <-->|"本机回环 HTTP + WS Bridge"| ClientCore
    DESKTOP ---|"共享明文索引"| CEMB
    HEADLESS --> ClientCore
```

---

## 3. 服务端核心模块设计

### 3.1 生命周期、房间与管理员控制（`src/server/core`）
* `NewServer(cfg Config) *Server` / `StartWithHost(ctx, hostUUID)` / `Stop() error`。
* **默认公共大厅与自定义房间**：不可销毁的 `RoomID = 0`（默认 `MaxPlayers = 7`、`LayoutType = Round`），每房持有独立 32 字节 AES-256 `roomKey` 与座位占用表；支持 `SelectSeat` 调整空座与 `UpdateRoomLayout` 切换布局。
* **管理员权限与持久化**：配置字段 `adminUuids` 与运行时 `SetPlayerAdmin(uuid, isAdmin)` 统一控制权限；仅管理员允许执行 `room_layout_update`（非管理员返回 `FORBIDDEN`），权限变更通过 `player_role_updated` 实时广播到房间。

### 3.2 实时转发与慢客户端保护
* **零解码转发**：覆写二进制包头 `PlayerID` 后广播至同房其余成员；支持 `VoiceMaxDistance` 空间语音距离裁剪。
* **双队列隔离**：每个连接分离可靠信令通道与可丢弃实时帧缓冲，防止慢客户端拖慢房间广播。

### 3.3 VRM 模型缓存服务与零重复索引（`AvatarStore`）
* 支持可选 `LocalPlainAvatarProvider`：内置服务端在 `HEAD`/`GET` 查询时直接索引房主本地明文/外链 `.vrm` 并内存流式收敛加密写出，不在内置服务缓存目录重复落盘密文。
* 远端上传的模型统一按 `./cache/avatars/<blobHash>.vrm` 密文持久化，受单文件上限（100 MB）、总容量 LRU（2 GB）、TTL 过期（7 天）与 UI「清理闲置缓存」协同治理。

### 3.4 MyGo Native UI 管理端（`src/server/cmd/desktop`）
纯 Go GPU 渲染管理台包含顶部控制区 + 3 个标签页：
1. **顶部控制栏与指标卡**：启停/重启、局域网地址复制、在线人数、包速率（pkt/s）、带宽（KB/s）、丢帧数、磁盘缓存体积。
2. **房间与玩家页**：实时查看房间布局（`Round` / `Side by side`）、成员座位 `#N`、管理员标识、UUID、客户端类型、VRM Hash，支持一键 **设为管理员 / 取消管理员**。
3. **服务器配置与日志页**：配置名称、纯数字端口、上限人数、默认布局、管理员 UUID、房间密码、TLS、LAN 发现、缓存参数与实时分级日志筛选。

---

## 4. 客户端共享核心与 Desktop 端架构

### 4.1 共享 Go 客户端核心（`src/client/core`）
* **配置商店（`ClientProfileStore` -> `client_config.json`）**：
  * `profiles[]` + `activeUuid`（多角色档案）。
  * `models[]`（独立 VRM 模型库，记录 `sourcePath` 原路径引用，列表移除绝不删盘）。
  * `servers[]`（收藏服务器列表）与 `embeddedServer`（内置服设置）。
  * `cameraMode`（`"third"` / `"first"` 视角偏好持久化）。
* **本地明文缓存与外链解析（`avatar_cache.go`）**：按 `plainHash` 在 `cache/client_avatars/` 去重存明文，并与模型库 `sourcePath` 共用索引，支持收敛加解密上传与零下载本地命中。

### 4.2 Desktop 客户端（`src/client/desktop` — MyGo WebUI + Three.js）
* **本机回环 Bridge（`bridge.go`）**：
  * 承载档案 CRUD（`/bridge/profiles*`）、视角偏好（`PUT /bridge/preferences`）、模型库管理与原生多选弹窗（`/bridge/models*`）、服务器收藏与并发测速（`/bridge/servers*`）、内置服务端控制（`/bridge/embedded-server*`）、窗口级 Bot 模式切换与 Go<->WebView 双向 RPC（`/bridge/bot/*`）以及连接/房间/座位/聊天/VRM 透传。
* **独立 AI Bot 客户端层（`src/client/cmd/bot` + `bot_api.go` + `bot_audio.go` + `bot_vmc.go` + `client/core/bot_config.go`）**：
  * **独立入口与配置隔离**：`bin/client/vrm-bot.exe` 独立编译自 `src/client/cmd/bot`，默认隔离读写 `bot_client_config.json` 与 `bot_config.json`，始终以 `Headless (0)` 进房并启动仅回环 `Bearer` 鉴权网关（默认 `127.0.0.1:25600`）；`bin/client/vrm-client-desktop.exe`（`src/client/cmd/desktop`）保持纯粹 `Desktop (2)` 人类客户端。
  * **HTTP REST + 流式 WebSocket + 内置 MCP（`/api/v1/bot/*`, `/mcp`）**：提供会话/座位/换装/寻路/动作/定时表情/VRMA/聊天/离屏视觉控制、订阅实时事件的 `/api/v1/bot/ws`，以及 `bot_mcp.go` 无状态 Streamable HTTP JSON-RPC 2.0 MCP Server（12 个高内聚 `vrm_bot_*` 工具，带 Annotations 与多模态视觉返回）。
  * **无声卡语音与 UDP VMC 透传**：`bot_audio.go` 直接从 Go 层解密 `MsgVoice` 并输出分轨 `voice_pcm` 与有界 VAD 分句（25s 硬切、上限 20 条/10 MB），按 20ms 精确切片发声且回推 RMS 驱动口型；`bot_vmc.go` 监听回环 UDP VMC 仅做报头校验并透传前端。
* **WebView 前端核心模块（`frontend/src/`）**：
  * **数据驱动动画引擎（`vrm/animations/`）**：`characterAnimations.json` 定义 10 种状态（`idle` / `walk` / `run` / `jumpStart` / `jumpAir` / `land` / `crouchIdle` / `crouchWalk` / `proneIdle` / `proneCrawl`）、4 套全 30 骨骼指节手型（`relaxed` / `fist` / `open` / `flat`）及跨状态过渡耗时表，`CharacterAnimator.ts` 负责状态决策、步态相位连续保持与 Smoothstep 四元数交叉渐变。
  * **VRM 与三层 VMC 引擎（`vrm/VrmAvatar.ts`, `vrm/oscVmc.ts`, `vrm/ExternalVmcBlender.ts`）**：兼容 VRM 0.x/1.0 与标准 Unity VMC 坐标系转换、形态键修复、60 Hz SpringBone 固定步长插值、VRMA 播控，以及三层混合（Layer 0 基础动画 · Layer 1 `upper_body`/`full` 外部 VMC 含 400ms 平滑回退 · Layer 2 表情/口型/自动眨眼）。
  * **Bot 导航与离屏视觉（`bot/BotController.ts`, `bot/VisionCapture.ts`）**：支持 `move_to` / `follow` / `look_at` / 连续摇杆与 25 Hz 后台保底驱动；复用单份 `WebGLRenderTarget` 异步导出纯净无 HUD 3D JPEG（支持 `first_person` / `look_at` / `overview`）及视锥体可见玩家清单。
  * **3D 场景与 0ms 视角操控（`scene/World.ts`, `scene/seating.ts`）**：
    * 在地面直接绘制圆环、`#1~#7` 方向对齐贴花与 12 点「屏占 Screen」焦点标记，支持 `R` 键回座、点选空座、`C` 蹲下、`Z` 趴下与 `F5` 第一/三人称切换（第一人称蹲/趴隐藏本地身体、疾跑平滑前移相机至 `0.28m`）。
    * 使用 `operationActive` 零延迟操作态结合延后 `keyup` 申请硬件 Pointer Lock，消除 WebView2 约 1.25 秒 ESC 解锁冷却延迟及连续点击 UI 后的重复触发问题。
  * **语音与调试系统（`audio/VoiceManager.ts`）**：内联 `AudioWorklet`（16kHz 20ms PCM16）、VAD/PTT（`V`）/静音/耳返、3D HRTF `PositionalAudio`、声控 `aa` 口型与调试面板；支持 Bot 模式下 `setOutputMuted(true)` 静音扬声器但保留远端嘴型动画。

---

## 5. 实际仓库目录结构

```text
VRMLanServer/
├── .gitignore                          # 忽略 assets/、bin/、cache/、config.json、client_config.json、bot_config.json 等
├── README.md                           # 项目简介、快速开始与使用指南
├── go.mod / go.sum                     # 统一根 Go Module（CGO_ENABLED=0）
├── scripts/
│   └── build.ps1                       # 一键构建前端并分别输出至 bin/server/ 与 bin/client/
├── examples/
│   └── bot_agent_demo.py               # 零外部依赖 Python Bot 示例（状态、视觉抓图、聊天跟随、语音发声）
├── vrm-bot-bridge/                     # DSH (DeepSeek Harness) 定制桥接插件 (@local/vrm-bot-bridge：WS 聊天转发 + MCP 注册)
├── docs/
│   ├── architecture.md                 # 系统架构设计（本文档）
│   ├── dev-plan.md                     # 第三阶段开发计划（v3.0 — 桌面端 Bot / AI Agent + MCP）
│   ├── protocol.md                     # 通信协议规范
│   └── archive/
│       ├── dev-plan.md                 # 第一阶段开发计划归档（v1.0）
│       └── dev-plan-v2.md              # 第二阶段开发计划归档（v2.0）
└── src/
    ├── shared/
    │   ├── protocol/                   # 共享协议定义（信令、12B 二进制帧、UUID、seating.go 几何）
    │   └── crypto/                     # 纯 Go 加密库（X25519、HMAC、AES-256-GCM、收敛加密与文件流哈希）
    ├── server/
    │   ├── core/                       # 纯 Go 服务端核心（Config、Server、Room、Player、AvatarStore、Admin）
    │   ├── transport/                  # 单端口 HTTP + WebSocket 网关与同端口 UDP 局域网发现
    │   ├── mobile/                     # Android / PICO gomobile 嵌入式服务端封装
    │   └── cmd/
    │       ├── desktop/                # MyGo Native UI 桌面服务端（vrm-server-ui.exe）
    │       └── headless/               # 命令行无头服务端（vrm-server.exe）
    └── client/
        ├── core/                       # 纯 Go 客户端共享 SDK（连接、收敛缓存、多档案/模型/服务器、bot_config.go、LAN 发现）
        ├── cmd/
        │   ├── desktop/                # 普通桌面端独立编译入口（vrm-client-desktop.exe）
        │   └── bot/                    # 独立 AI Bot 编译入口（vrm-bot.exe）
        └── desktop/                    # 共享 MyGo WebUI + Bridge + Three.js 引擎包（package desktop）
            ├── app.go                  # MyGo 窗口初始化与共享启动函数 desktop.Run(LaunchOptions)
            ├── bridge.go               # 本机回环 HTTP + WS Bridge、双向 RPC 与原生文件选择
            ├── bot_api.go              # 回环鉴权 Bot REST + WS + 离屏视觉网关
            ├── bot_mcp.go              # 内置 Streamable HTTP JSON-RPC 2.0 MCP Server（POST /mcp）
            ├── bot_audio.go            # Go 无声卡语音管线（分轨 PCM、25s/20条 VAD、20ms TTS 打断）
            ├── bot_vmc.go              # 回环 UDP VMC 报文校验透传
            ├── embedded_server.go      # 客户端内嵌服务端宿主与零重复明文索引提供方
            └── frontend/               # Vite + TypeScript + Three.js + @pixiv/three-vrm
                └── src/
                    ├── main.ts         # MC 风格主页大厅、Bot 设置与托管 HUD、弹窗联动
                    ├── style.css       # 经典 macOS 暗黑材质与滑入动画（零 backdrop-filter）
                    ├── bridge/         # BridgeClient 与协议类型/编解码
                    ├── bot/            # BotController.ts（寻路/跟随/注视/表达式混音）、VisionCapture.ts（离屏视觉）
                    ├── vrm/
                    │   ├── VrmAvatar.ts          # VRM 加载、形态键修复、60Hz SpringBone、3 层融合与 OSC 采样
                    │   ├── oscVmc.ts             # 标准 Unity OSC 1.0 #bundle / VMC 编解码与坐标转换
                    │   ├── ExternalVmcBlender.ts # Layer 1 外部 VMC upper_body/full 融合与 400ms 平滑退回
                    │   └── animations/           # characterAnimations.json、types.ts、CharacterAnimator.ts
                    ├── audio/          # VoiceManager（AudioWorklet/VAD/PTT/3D 音频/扬声器静音保口型）
                    └── scene/          # World.ts（0ms 操控/蹲趴跳/相机/后台 25Hz）与 seating.ts（座位几何）
```
