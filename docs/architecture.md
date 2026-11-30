# VRM 联机服务端与客户端 — 系统架构设计（v4.0）

> 本文档描述当前已落地的系统分层、模块职责、技术选型与目录结构。
> 配合文档：[项目说明 (README)](../README.md) | [通信协议规范](protocol.md) | [第四阶段开发计划 (v4.0)](dev-plan.md) | [XR 世界扫描计划归档](archive/xr-world-scan-sync-plan.md) | [第三阶段归档计划 (v3.0)](archive/dev-plan-v3.md) | [第二阶段归档计划 (v2.0)](archive/dev-plan-v2.md) | [第一阶段归档计划 (v1.0)](archive/dev-plan.md)
> 架构核心：**服务端与客户端均以纯 Go 核心库驱动（`CGO_ENABLED=0`）**，全平台统一 **单端口 `HTTP + WebSocket`（默认 `:25545`）**，支持独立开服、桌面端 AI Bot / XR 物理碰撞与 PICO XR 空间网格实时同步。

---

## 1. 设计目标与核心特性

1. **轻量、纯 Go、零 CGO（服务端与客户端核心）**
   * 服务端核心（`src/server/core`）与客户端核心（`src/client/core`）均不依赖 UI 框架与 C 库（`CGO_ENABLED=0`）。
   * 服务端与客户端均通过 `gomobile bind` 提供嵌入式/移动端外观包：`src/server/mobile`（独立服务端外观包）与 `src/client/mobile`（同时导出 `MobileClient` 与嵌入式服务端 `EmbeddedServer`，经 `scripts/build-android.ps1` 编译为唯一 `bin/android/vrmclient.aar` 供 Android / PICO 复用，避免同进程双 `libgojni.so` 冲突）。
   * 客户端核心（`src/client/core`）被 **Desktop 客户端（MyGo WebUI）**、**Headless AI Bot** 与 **Android / PICO 客户端 SDK（`client/mobile`）** 直接复用，只维护一套网络、加密、缓存、配置与局域网发现代码。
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
6. **XR 空间网格（Spatial Mesh）跨端同步与交互体系（纯 Mesh 模式）**
   * 全面移除早期平面模式（Plane Mode），统一使用带 zlib 压缩与 25 类逐顶点语义 ID 的紧凑二进制 Mesh 分块（`payloadB64`）传输实景扫描空间。
   * 桌面端内置低饱和度语义着色、分级语义聚类 3D 标签与基于 XZ 空间哈希网格的三维三角网格物理碰撞（支持胶囊体滑移、自动登阶与楼梯净高通行）；PICO 端支持 **无 / 透明 / 线框** 三态本地预览、Stage 临时转盘坐标校准及多级带宽控制。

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
        RM["RoomManager (大厅 0 + 座位/布局 + Admin + XR Mesh 快照与订阅过滤)"]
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
        DESKTOP["Desktop 客户端 (Type 2)\nsrc/client/cmd/desktop (vrm-client-desktop.exe)\n(MC大厅 · 数据驱动动画 · 60Hz 动态骨 · 3D语音 · XR Mesh 渲染与物理碰撞)"]
        HEADLESS["独立 AI Bot 客户端 (Type 0)\nsrc/client/cmd/bot (vrm-bot.exe)\n(独立配置文件 · 离屏视觉 · 无声卡语音/ASR · HTTP/WS · MCP)"]
        MOBILE_SDK["移动端统一 JNI AAR\nsrc/client/mobile (bin/android/vrmclient.aar · MobileClient + EmbeddedServer)"]
        XR["XR 客户端 (Type 1 — PICO SpatialPlaneDemo)\n内置开服 · Miraru 腕上大厅/房内 UI · 10s 消息 HUD · 原生空间音频 · XR Mesh 可靠增量同步"]
    end

    SUI --> ServerCore
    SCLI --> ServerCore
    SEMB --> ServerCore
    CEMB --> ServerCore
    ServerCore <--> Gateway

    Gateway <-->|"单端口 HTTP + WS + UDP (:25545)"| ClientCore
    DESKTOP <-->|"本机回环 HTTP + WS Bridge"| ClientCore
    DESKTOP ---|"共享明文索引"| CEMB
    HEADLESS --> ClientCore
    MOBILE_SDK --> ClientCore
    XR <-->|"gomobile AAR 接口"| MOBILE_SDK
```

---

## 3. 服务端核心模块设计

### 3.1 生命周期、房间、世界状态与管理员控制（`src/server/core`）
* `NewServer(cfg Config) *Server` / `StartWithHost(ctx, hostUUID)` / `Stop() error`。
* **默认公共大厅与自定义房间**：不可销毁的 `RoomID = 0`（默认 `MaxPlayers = 7`、`LayoutType = Round`、`WorldType = Default`），每房持有独立 32 字节 AES-256 `roomKey` 与座位占用表；支持普通成员创房（可选初始 `worldType`）、`SelectSeat` 调整空座与 `UpdateRoomLayout` 切换布局。
* **XR 空间网格世界状态（`room.go` + `server.go`）**：维护 `WorldType`（`0=Default` / `1=XR` / `2=USD`）、`worldOwnerPlayerID` 与最多 **`2048`** 块 XR Mesh 快照缓存（单块上限 `16384` 顶点 / `98304` 索引）；XR 管理员通过 `takeover` 接管上传，`reset_origin` 重算全员座位并广播新基准；接管者断线、切房或被撤管理员时自动释放 `worldOwnerPlayerID` 并在存活房间保留最后一份网格快照。房间级 **`worldSyncMu`** 将 `ApplyXRWorldSyncWithStats` 增量写库/广播与 `world_subscribe(true)` 的 `<= 256 KB` 多批次快照回放严格串行化（WebSocket 读上限 `4 MiB`、发送队列 `256` 条），并对无效/超容量丢块打告警日志，避免高密扫描下后加入端乱序丢批。
* **管理员权限与持久化**：配置字段 `adminUuids` 与运行时 `SetPlayerAdmin(uuid, isAdmin)` 统一控制权限；支持管理员互授 `player_role_update` 与房间布局/世界切换校验（非管理员返回 `FORBIDDEN`），权限变更通过 `player_role_updated` 实时广播到房间。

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
  * 承载档案 CRUD（`/bridge/profiles*`）、视角偏好（`PUT /bridge/preferences`）、模型库管理与原生多选弹窗（`/bridge/models*`）、服务器收藏与并发测速（`/bridge/servers*`）、内置服务端控制（`/bridge/embedded-server*`）、窗口级 Bot 模式切换与 Go<->WebView 双向 RPC（`/bridge/bot/*`）、XR 世界控制与订阅路由（`POST /bridge/rooms/world`、`POST /bridge/world/subscribe`），以及连接/房间/座位/聊天/VRM 透传；回环 `bridgeWS.textCh` 扩容至 `512` 并在 `sendText` 启用最长 2 秒背压等待，防止多批次 XR 网格快照在突发下发时被静默丢弃。
* **独立 AI Bot 客户端层（`src/client/cmd/bot` + `bot_api.go` + `bot_audio.go` + `bot_asr.go` + `bot_vmc.go` + `client/core/bot_config.go`）**：
  * **独立入口与配置隔离**：`bin/client/vrm-bot.exe` 独立编译自 `src/client/cmd/bot`，默认隔离读写 `bot_client_config.json` 与 `bot_config.json`，始终以 `Headless (0)` 进房并启动仅回环 `Bearer` 鉴权网关（默认 `127.0.0.1:25600`）；`bin/client/vrm-client-desktop.exe`（`src/client/cmd/desktop`）保持纯粹 `Desktop (2)` 人类客户端。
  * **HTTP REST + 流式 WebSocket + 内置 MCP（`/api/v1/bot/*`, `/mcp`）**：提供会话/座位/换装/寻路/动作/定时表情/VRMA/聊天/离屏视觉控制、订阅实时事件的 `/api/v1/bot/ws`，以及 `bot_mcp.go` 无状态 Streamable HTTP JSON-RPC 2.0 MCP Server（12 个高内聚 `vrm_bot_*` 工具，带 Annotations 与多模态视觉返回）。
  * **无声卡语音、离线 ASR 与 UDP VMC 透传**：`bot_audio.go` 与 `bot_asr*.go` 直接从 Go 层解密 `MsgVoice` 并输出分轨 `voice_pcm`、有界 VAD 分句（25s 硬切、上限 20 条/10 MB）与语音转写文本，按 20ms 精确切片发声且回推 RMS 驱动口型；`bot_vmc.go` 监听回环 UDP VMC 仅做报头校验并透传前端。
* **WebView 前端核心模块（`frontend/src/`）**：
  * **数据驱动动画引擎（`vrm/animations/`）**：`characterAnimations.json` 定义 10 种状态（`idle` / `walk` / `run` / `jumpStart` / `jumpAir` / `land` / `crouchIdle` / `crouchWalk` / `proneIdle` / `proneCrawl`）、4 套全 30 骨骼指节手型（`relaxed` / `fist` / `open` / `flat`）及跨状态过渡耗时表，`CharacterAnimator.ts` 负责状态决策、步态相位连续保持与 Smoothstep 四元数交叉渐变。
  * **VRM、火柴人替身与三层 VMC 引擎（`vrm/VrmAvatar.ts`, `vrm/StickmanAvatar.ts`, `vrm/oscVmc.ts`, `vrm/ExternalVmcBlender.ts`）**：兼容 VRM 0.x/1.0 与标准 Unity VMC 坐标系转换、形态键修复、60 Hz SpringBone 固定步长插值、VRMA 播控与无模型时的 `StickmanAvatar` 骨骼替身，以及三层混合（Layer 0 基础动画 · Layer 1 `upper_body`/`full` 外部 VMC 含 400ms 平滑回退 · Layer 2 表情/口型/自动眨眼）。
  * **XR 空间网格解码与语义渲染（`scene/XRMeshCodec.ts`, `scene/XRWorldRenderer.ts`）**：
    * 解析 7B 二进制头并经 `fflate`（`unzlibSync`）解压网格分块（`verticesMm` / `indices` / `semantics`），按 25 类语义 ID 执行低饱和度逐三角形顶点着色，并将 `WINDOW` 与 `DOOR` 分离渲染为半透明交互材质。
    * 按语义规则执行分级空间聚类（`SCREEN` 面积 `>= 0.08 m²` / 间距 `0.08 m`、`WALL_ART >= 0.10 m²`、`CHAIR >= 0.15 m²`、通用默认 `0.25 m²`），生成贴面倾斜角度自适应的 Billboard / 贴地语义尺寸胶囊标签。
  * **XR 三维三角网格物理碰撞（`scene/XRWorldPhysics.ts`）**：
    * 超过 `24` 个三角形时自动构建 **`0.5 m` XZ 空间哈希网格索引**；实现 `0.26 m` 半径胶囊体水平碰撞滑移、最高 `0.38 m` 自动登阶、按站/蹲/趴切换 `1.65 / 1.05 / 0.48 m` 头顶净高检测，允许穿透 `DOOR` 门洞并支持 `STAIRWAY` 楼梯坡面（`normalY >= 0.35`，净高 `2.2 m`）。
  * **Bot 导航与离屏视觉（`bot/BotController.ts`, `bot/VisionCapture.ts`）**：支持 `move_to` / `follow` / `look_at` / 连续摇杆与 25 Hz 后台保底驱动；复用单份 `WebGLRenderTarget` 异步导出纯净无 HUD 3D JPEG（支持 `first_person` / `look_at` / `overview`）及视锥体可见玩家清单。
  * **3D 场景与 0ms 视角操控（`scene/World.ts`, `scene/seating.ts`）**：
    * 在地面直接绘制圆环、`#1~#7` 方向对齐贴花与 12 点「屏占 Screen」焦点标记，支持 `R` 键回座、点选空座、`C` 蹲下、`Z` 趴下与 `F5` 第一/三人称切换（第一人称蹲/趴隐藏本地身体、疾跑平滑前移相机至 `0.28m`）；`XR` 模式下自动挂载 `XRWorldRenderer` 与 `XRWorldPhysics` 替代虚拟围栏。
    * 使用 `operationActive` 零延迟操作态结合延后 `keyup` 申请硬件 Pointer Lock，消除 WebView2 约 1.25 秒 ESC 解锁冷却延迟及连续点击 UI 后的重复触发问题。
  * **语音与调试系统（`audio/VoiceManager.ts`）**：内联 `AudioWorklet`（16kHz 20ms PCM16）、VAD/PTT（`V`）/静音/耳返、3D HRTF `PositionalAudio`、声控 `aa` 口型与调试面板；支持 Bot 模式下 `setOutputMuted(true)` 静音扬声器但保留远端嘴型动画。

### 4.3 移动端 SDK 与 PICO XR 客户端协作架构（`src/client/mobile` + `SpatialPlaneDemo`）
* **Go -> Android 单 AAR 边界（`src/client/mobile/client.go` + `embedded_server.go`, `scripts/build-android.ps1`）**：通过 `gomobile bind` 编译产出唯一 `bin/android/vrmclient.aar`（避免双 `libgojni.so` 冲突），统一暴露客户端 `MobileClient`（房间/座位/布局/权限/聊天/语音 PCM16、`UpdateRoomWorld`、`SendXRWorldSyncJSON`、`SendPoseCompact`、`PollRemoteStates`、`EnsurePlainAvatarFile`）与嵌入式服务端 `EmbeddedServer`（`StartWithHost` 自动授房主管理员、`SetPlayerAdmin`、`LocalIPv4`）。
* **PICO 端交互、音频与纯 Mesh 管线（`E:\github\PICOArchive\SpatialPlaneDemo`，详细接入与分层设计见该目录 `README.md`）**：
  * **Miraru 腕上 UI 与嵌入式开服**：`WatchUISystem` / `WatchUIView` 提供手腕跟随（55° / 9cm 防误触）与 `底部/左侧` 标签栏切换；未连房展示大厅页（服务器探测/收藏、嵌入式一键开服与局域网 IP、档案/语音/手部设置），入房切换为 `440×440.dp` 方形三页控制台（**世界**集成 XR 接管/微调/校准/房间列表/直接建房卡片，**语音**提供自由麦/按键说话与 3D 音频模式，**座位**提供换座/布局/管理员管理），顶部集成即时聊天输入栏与快捷闭麦/消息 HUD/断开控制。
  * **透明气泡消息 HUD 与头顶状态**：`ChatHudSystem` / `ChatHudView` 在视野左下方提供纯透明背景、桌面端对齐格式（`[系统]` 与 `HH:mm:ss 发送者: 正文`）且 10 秒自动隐藏的消息气泡 HUD（腕上消息按钮支持手动常驻/未读红点）；`PeerSyncSystem` + `PeerChatBubbleView` + `DebugStickmanVisualizer` 提供玩家头顶多行聊天气泡（`ChatBubbleLayout`）与语音声纹圈/状态指示。
  * **PICO 原生空间音频（`lan/audio/*`）**：`VoiceCaptureEngine`（Android `AudioRecord` + 回声消除 + 重采样 16kHz 单声道 20ms + 独立 VAD `VoiceVadEngine`）配合 `SpatialVoicePlaybackEngine`（每玩家独立 `PeerVoiceJitterBuffer` + `AudioComponent` + `AudioSource.fromStream` 实时 SpatialAudio PCM 推流，绑定远端头像/头部实体 3D 坐标，支持闲置回收）。
  * **扫描预览与精简高级调试窗**：`MeshScanManager` 默认以 **`SpatialPreviewStyle.NONE`**（关闭本地预览）启动并等待 `MeshTrackingManager.RUNNING` 拉取全部初始锚点、兜底补齐 `rawMeshes`；`UnifiedDebugWindow` + `LanDebugPanelView` 精简保留 **空间网格预览切换/图例**、**联机与世界只读遥测**、**显示地面座位开关** 与 **发送测试骨骼动画开关**。
  * **可靠增量同步与带宽控制（`XRWorldSyncManager` + `XRWorldModels`）**：采用 zlib 压缩、`5 mm` 量化、`20 mm` 形变阈值、`16384 / 98304` 单块上下限与 `256 KB` 分批编码；通过 `500 ms` 节拍、`3.5 s` 单块冷却、`128 KB` 单 tick 增量预算（新块按 ID 排序、更新块按最久未发公平调度）以及 **逐批发送确认提交（仅 `sendXRWorldSyncJSON` 成功后才写入 `lastSentMeshes`，失败批次在下轮自动重试，即便锁定扫描亦完成待重试队列）**，保证大型场景非活跃更新区零缺块。

---

## 5. 实际仓库目录结构

```text
VRMLanServer/
├── .gitignore                          # 忽略 assets/、bin/、cache/、config.json、client_config.json、bot_config.json 等
├── README.md                           # 项目简介、快速开始与使用指南
├── go.mod / go.sum                     # 统一根 Go Module（CGO_ENABLED=0）
├── scripts/
│   ├── build.ps1                       # 一键构建前端并分别输出至 bin/server/ 与 bin/client/
│   └── build-android.ps1               # 使用 gomobile 构建 Android / PICO SDK (bin/android/vrmclient.aar)
├── examples/
│   └── bot_agent_demo.py               # 零外部依赖 Python Bot 示例（状态、视觉抓图、聊天跟随、语音发声）
├── vrm-bot-bridge/                     # DSH (DeepSeek Harness) 定制桥接插件 (@local/vrm-bot-bridge：WS 聊天转发 + MCP 注册)
├── docs/
│   ├── architecture.md                 # 系统架构设计（本文档，v4.0）
│   ├── dev-plan.md                     # 第四阶段开发计划（v4.0 — 已完成 PICO 本地开服 / 腕上 UI / 10s 消息 HUD / 原生空间音频）
│   ├── protocol.md                     # 通信协议规范（v3.0 — 含 XR 纯 Mesh 同步与二进制块）
│   └── archive/
│       ├── dev-plan.md                 # 第一阶段开发计划归档（v1.0）
│       ├── dev-plan-v2.md              # 第二阶段开发计划归档（v2.0）
│       ├── dev-plan-v3.md              # 第三阶段开发计划归档（v3.0 — 桌面端 Bot / AI Agent + MCP）
│       └── xr-world-scan-sync-plan.md  # XR 世界扫描同步实现计划归档
└── src/
    ├── shared/
    │   ├── netutil/                    # 跨平台 socket 选项封装
    │   ├── protocol/                   # 共享协议定义（信令、12B 二进制帧、UUID、seating.go、world.go XR Mesh 编解码）
    │   └── crypto/                     # 纯 Go 加密库（X25519、HMAC、AES-256-GCM、收敛加密与文件流哈希）
    ├── server/
    │   ├── core/                       # 纯 Go 服务端核心（Config、Server、Room、Player、AvatarStore、Admin、XR World）
    │   ├── transport/                  # 单端口 HTTP + WebSocket 网关与同端口 UDP 局域网发现
    │   ├── mobile/                     # Android / PICO gomobile 嵌入式服务端封装
    │   └── cmd/
    │       ├── desktop/                # MyGo Native UI 桌面服务端（vrm-server-ui.exe）
    │       └── headless/               # 命令行无头服务端（vrm-server.exe）
    └── client/
        ├── core/                       # 纯 Go 客户端共享 SDK（连接、收敛缓存、多档案/模型/服务器、bot_config.go、LAN 发现）
        ├── mobile/                     # Android / PICO gomobile 统一客户端与内嵌服 SDK（MobileClient + EmbeddedServer -> vrmclient.aar）
        ├── cmd/
        │   ├── desktop/                # 普通桌面端独立编译入口（vrm-client-desktop.exe）
        │   └── bot/                    # 独立 AI Bot 编译入口（vrm-bot.exe）
        └── desktop/                    # 共享 MyGo WebUI + Bridge + Three.js 引擎包（package desktop）
            ├── app.go                  # MyGo 窗口初始化与共享启动函数 desktop.Run(LaunchOptions)
            ├── bridge.go               # 本机回环 HTTP + WS Bridge、双向 RPC、XR 控制路由与原生文件选择
            ├── bot_api.go              # 回环鉴权 Bot REST + WS + 离屏视觉网关
            ├── bot_mcp.go              # 内置 Streamable HTTP JSON-RPC 2.0 MCP Server（POST /mcp）
            ├── bot_audio.go            # Go 无声卡语音管线（分轨 PCM、25s/20条 VAD、20ms TTS 打断）
            ├── bot_asr.go              # Go 端离线 ASR 语音识别管线（Windows / Unix 适配）
            ├── bot_vmc.go              # 回环 UDP VMC 报文校验透传
            ├── embedded_server.go      # 客户端内嵌服务端宿主与零重复明文索引提供方
            └── frontend/               # Vite + TypeScript + Three.js + @pixiv/three-vrm
                └── src/
                    ├── main.ts         # MC 风格主页大厅、Bot 设置与托管 HUD、XR 世界控制卡片
                    ├── style.css       # 经典 macOS 暗黑材质与滑入动画（零 backdrop-filter）
                    ├── bridge/         # BridgeClient 与协议类型/编解码
                    ├── bot/            # BotController.ts（寻路/跟随/注视/表达式混音）、VisionCapture.ts（离屏视觉）
                    ├── vrm/
                    │   ├── VrmAvatar.ts          # VRM 加载、形态键修复、60Hz SpringBone、3 层融合与 OSC 采样
                    │   ├── StickmanAvatar.ts     # 无 VRM 时的轻量骨骼替身可视化
                    │   ├── oscVmc.ts             # 标准 Unity OSC 1.0 #bundle / VMC 编解码与坐标转换
                    │   ├── ExternalVmcBlender.ts # Layer 1 外部 VMC upper_body/full 融合与 400ms 平滑退回
                    │   └── animations/           # characterAnimations.json、types.ts、CharacterAnimator.ts
                    ├── audio/          # VoiceManager（AudioWorklet/VAD/PTT/3D 音频/扬声器静音保口型）
                    └── scene/          # World.ts、seating.ts、chatBubble.ts、XRMeshCodec.ts、XRWorldRenderer.ts、XRWorldPhysics.ts
```
