# VRM 联机服务端与客户端 — 系统架构设计（v5.0）

> 本文档描述当前已落地的系统分层、模块职责、技术选型与目录结构。
> 配合文档：[项目说明 (README)](../README.md) | [Godot 客户端说明](../../VRMLanGodot/README.md) | [PICO 客户端说明](../../VRMLanPICO/README.md) | [通信协议规范](protocol.md) | [Godot 开发计划](godot-dev-plan.md) | [PICO XR 归档计划](archive/dev-plan-pico.md) | [Web/WebXR 归档计划](archive/web-dev-plan.md) | [XR 世界扫描计划归档](archive/xr-world-scan-sync-plan.md) | [第三阶段归档计划 (v3.0)](archive/dev-plan-v3.md)
> 架构核心：**服务端与客户端核心均以纯 Go 核心库驱动（`CGO_ENABLED=0`）**，全平台统一 **单端口 `HTTP + WebSocket`（默认 `:25545`）**；当前活跃桌面与 AI Bot 客户端为 **Godot 4.7.2（`VRMLanGodot`）+ `vrm-bridge` Go Sidecar**，原 MyGo WebUI + Three.js 桌面端已标记为 **已归档**。

---

## 1. 设计目标与核心特性

1. **轻量、纯 Go、零 CGO（服务端与客户端核心）**
   * 服务端核心（`src/server/core`）与客户端核心（`src/client/core`）均不依赖 UI 框架与 C 库（`CGO_ENABLED=0`）。
   * 服务端与客户端均通过 `gomobile bind` 提供嵌入式/移动端外观包：`src/server/mobile`（独立服务端外观包）与 `src/client/mobile`（同时导出 `MobileClient` 与嵌入式服务端 `EmbeddedServer`，经 `scripts/build-android.ps1` 编译为 `bin/android/vrmclient.aar` 供 Android / PICO 复用）。Godot Quest 端单独使用 `src/client/questbridge` 生成的 `bin/android/questbridge.aar`，每个 APK 只打包一个含 `libgojni.so` 的 AAR。
   * 客户端核心（`src/client/core`）被 **`vrm-bridge` Go Sidecar（服务于 Godot `VRMLanGodot` 桌面端与 AI Bot 模式）**、**Quest 进程内桥接（`client/questbridge`）**、**Android / PICO 客户端 SDK（`client/mobile`）** 以及已归档的旧 MyGo WebUI 桌面/Bot 入口共同复用，只维护一套网络、加密、缓存、配置与局域网发现代码。
2. **多形态服务端宿主与目录隔离**
   * 输出严格拆分为 **`bin/server/`** 与 **`bin/client/`**，防止独立服务端与客户端在同一目录下混用配置和缓存目录。
   * **桌面管理端（`bin/server/vrm-server-ui.exe`）**：基于 MyGo Native UI（`-H=windowsgui` 无控制台黑框），GPU 原生渲染，提供启停/重启、可视化配置编辑（含 `defaultRoomLayout` 与 `adminUuids`）、房间玩家监控与 **一键设为/取消管理员**、实时包速率/带宽指标、日志过滤与一键清理闲置缓存。
   * **客户端内置服务端（`src/client/desktop/embedded_server.go`）**：桌面客户端进程内复用 `server/core` + `server/transport`，一键启动本地/局域网房间，自动授予房主管理员权限，并通过 `LocalPlainAvatarProvider` 零重复复用房主本地明文 VRM 模型库。
3. **类 Minecraft 开服体验（单端口、零证书加密）**
   * 单端口（默认 TCP/UDP `:25545`）统一承载 HTTP REST、WebSocket、UDP 局域网发现与可选 TLS。
   * 默认启用 **零证书应用层加密（X25519 ECDH + 可选房间密码 HMAC 校验 + AES-256-GCM）** 与 **v2 收敛加密 VRM 模型分发**，服务端磁盘只存密文且 100% 命中 `HEAD` 秒传。
4. **当前桌面与 AI Bot 客户端架构（`VRMLanGodot` Godot 4.7.2 + `vrm-bridge` Go Sidecar）**
   * **无头 Go Sidecar（`src/client/cmd/bridge` + `sidecar.go` + `bridge.go` + `bot_*.go`）**：以纯 Go `CGO_ENABLED=0` 编译为 `bin/client/vrm-bridge.exe`（`-tags headless_bridge`），提供回环 HTTP + WS 桥接（`X-Bridge-Token` 鉴权 + `stdin` EOF 1 秒内防僵尸优雅退出）、内置服务端启停、`client_config.json`（档案、模型库、收藏服、内置服、`cameraMode`），以及独立鉴权的 AI Bot REST/WS 网关、14 工具 Streamable HTTP MCP Server（`POST /mcp`）、无声卡 PCM 语音与本机 Sherpa-ONNX 流式 ASR。
   * **Godot 4.7.2 原生前端（`E:\github\VRMLanGodot`：`Forward Plus` + `Jolt Physics 3D` + `godot-vrm`）**：
     * 采用 `GoSidecarTransport` + `BridgeClient` 自动托管 Sidecar（多线程 1MB 分块 HTTP 下载避免大模型阻塞），通过原生 `Control` UI 呈现类 Minecraft 暗黑大厅（HiDPI 自适应）、隐藏式房内 HUD 与 ESC 独立 **「视频设置」** 面板（`user://video_settings.cfg`）。
     * **三层 VRM/VMC 动作与 FILMIC 渲染**：通过 `VrmLoader` 动态加载 VRM 0.x/1.0 字节流（`TONE_MAPPER_FILMIC` 抗亮部过曝、多网格形态键修复、SpringBone），结合 `.vrma` 播放器与 JSON 驱动 `CharacterAnimator`、`upper_body`/`full` 外部 VMC 融合及表情/口型/自动眨眼，以 25 Hz 收发标准 OSC 1.0 VMC；3D 空间语音采用 `AudioEffectCapture` + `AudioStreamPlayer3D`。
     * **统一 AI Bot 模式（`-- --bot`）**：与普通桌面模式复用同一 Godot 引擎（配置隔离 `user://bot_client_config.json` / `user://bot_config.json`），集成 `BotPathfinder`（2.5D A* + Jolt 物理射线）、`BotController`、`VisionCapture`（离屏 `SubViewport` JPEG + 视锥包围盒）、顶部人工接管条与右下角流式 ASR 监视器。
   * *说明：原内置 MyGo WebUI + Three.js 桌面端（`src/client/cmd/desktop`、`src/client/cmd/bot`、`app.go`、`src/client/desktop/frontend/`）已标记为 **已归档（Legacy）**。*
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
        SIDECAR["Go 无头 Sidecar (vrm-bridge.exe)\nsrc/client/cmd/bridge (sidecar.go + bridge.go + bot_*.go)\n(Token 鉴权 · stdin EOF 退出 · Bot REST/WS · 14 工具 MCP · 流式 ASR)"]
        GODOT["Godot 4.7.2 原生客户端 (VRMLanGodot · 活跃)\nDesktop (Type 2) & --bot AI Agent (Type 0)\n(Jolt 碰撞 · godot-vrm/FILMIC · VRMA · 3D 语音 · 视频设置 · VisionCapture)"]
        DSH["DSH 外部智能体桥接\nvrm-bot-bridge (@local/vrm-bot-bridge)\n(WS 聊天/ASR 注入 + MCP 调用)"]
        MOBILE_SDK["移动端统一 JNI AAR\nsrc/client/mobile (bin/android/vrmclient.aar · MobileClient + EmbeddedServer)"]
        XR["XR 客户端 (Type 1 — PICO VRMLanPICO)\n内置开服 · Miraru 腕上大厅/房内 UI · 10s 消息 HUD · 原生空间音频 · XR Mesh 可靠增量同步"]
        LEGACY["[已归档] 原 MyGo WebUI + Three.js\nsrc/client/cmd/{desktop,bot} + frontend/"]
    end

    SUI --> ServerCore
    SCLI --> ServerCore
    SEMB --> ServerCore
    CEMB --> ServerCore
    ServerCore <--> Gateway

    Gateway <-->|"单端口 HTTP + WS + UDP (:25545)"| ClientCore
    SIDECAR --> ClientCore
    SIDECAR ---|"共享明文索引"| CEMB
    GODOT <-->|"127.0.0.1 HTTP + WS (/bridge/*)"| SIDECAR
    DSH <-->|"127.0.0.1 REST/WS + POST /mcp"| SIDECAR
    LEGACY -.->|"已归档 (不再活跃迭代)"| ClientCore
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

## 4. 客户端共享核心与桌面端架构

### 4.1 共享 Go 客户端核心（`src/client/core`）
* **配置商店（`ClientProfileStore` -> `client_config.json`）**：
  * `profiles[]` + `activeUuid`（多角色档案）。
  * `models[]`（独立 VRM 模型库，记录 `sourcePath` 原路径引用，列表移除绝不删盘）。
  * `servers[]`（收藏服务器列表）与 `embeddedServer`（内置服设置）。
  * `cameraMode`（`"third"` / `"first"` 视角偏好持久化）。
* **本地明文缓存与外链解析（`avatar_cache.go`）**：按 `plainHash` 在 `cache/client_avatars/` 去重存明文，并与模型库 `sourcePath` 共用索引，支持收敛加解密上传与零下载本地命中。

### 4.2 当前桌面端与 AI Bot 端：`VRMLanGodot`（Godot 4.7.2）+ `vrm-bridge` Go Sidecar（活跃）
> 当前活跃桌面客户端与 AI Bot 客户端已由原 MyGo WebUI + Three.js 迁移至独立工程 **`E:\github\VRMLanGodot`**，通过本机回环 Sidecar **`bin/client/vrm-bridge.exe`** 复用本仓库全部 Go 核心、内置服务端与 Bot/MCP/ASR 后端。

* **Go 无头 Sidecar 与 Bridge（`src/client/cmd/bridge` + `sidecar.go` + `bridge.go`）**：
  * 编译标志 `-tags headless_bridge`、`CGO_ENABLED=0`，剔除 `mygo` 窗口与系统文件框依赖（`FilePicker` 接口改由 Godot 原生 `FileDialog` 经 `POST /bridge/models/add` 与 `POST /bridge/models/{id}/relocate` 接入）。
  * 启动后输出单行握手 JSON `{"addr":"...","token":"...","pid":...}` 至 `stdout`，全部 `/bridge/*` 请求校验 `X-Bridge-Token`（WS 支持 `?token=`），通过监听 `os.Stdin` EOF 实现父进程退出/崩溃时 1 秒内防僵尸自清退出。
  * 承载档案 CRUD、视角偏好、模型库、收藏服务器并发测速、内置服务端启停、Bot 模式切换与前端 RPC（11 项控制接口）、XR 世界控制与订阅路由（`bridgeWS.textCh` 扩容至 `512` 并在 `sendText` 启用最长 2 秒背压等待防止高密网格丢包），以及连接/房间/座位/聊天/VRM 透传。
* **Sidecar AI Bot 网关与 MCP / 流式 ASR（`bot_api.go` + `bot_mcp.go` + `bot_audio.go` + `bot_asr.go` + `bot_vmc.go` + `bot_world.go` + `bot_photo.go`）**：
  * 支持窗口内切换或通过 `-- --bot` 独立 CLI 启动（`Headless (0)` 身份，默认隔离读写 `user://bot_client_config.json` 与 `user://bot_config.json`，回环 `Bearer` 鉴权默认 `127.0.0.1:25600`）。
  * **HTTP REST + 流式 WebSocket + 内置 MCP（`/api/v1/bot/*`, `/mcp`）**：提供会话/座位/换装/寻路/动作/定时表情/VRMA/聊天/离屏视觉/XR 语义与照片查询；`bot_mcp.go` 提供无状态 Streamable HTTP JSON-RPC 2.0 MCP Server，共 **14 个** `vrm_bot_*` 工具（含 `vrm_bot_get_world_semantics` 与 `vrm_bot_get_photos`）。
  * **无声卡语音、离线流式 ASR 与 UDP VMC 透传**：`bot_audio.go` 与 `bot_asr*.go` 从 Go 层解密 `MsgVoice` 并输出分轨 `voice_pcm`、有界 VAD 分句（25s 硬切、上限 20 条/10 MB）与 `sherpa-onnx-online-websocket-server` 实时流式转写事件 `voice_asr`，按 20ms 切片发声联动本地 `aa` 口型；`bot_vmc.go` 监听回环 UDP VMC 仅做报头校验并透传前端。
* **Godot 4.7.2 客户端核心模块（`E:\github\VRMLanGodot/src/`）**：
  * **传输与状态层（`autoload/`, `net/`）**：`BridgeTransport` / `GoSidecarTransport` / `BridgeClient` / `AppState`，采用多线程 `HTTPRequest` 与 1MB `download_chunk_size` 避免低帧率下大 VRM 下载阻塞 RPC。
  * **VRM、动画与 VMC 融合（`avatar/`）**：`VrmLoader` 基于 `godot-vrm`（`VRMDocumentExtension`）从字节流加载 VRM 0.x/1.0 并采用 `TONE_MAPPER_FILMIC` 修复 MToon 亮部过曝（附多网格表情修复、`VRMC_node_constraint` 与 SpringBone 重置）；`CharacterAnimator` 读取 `characterAnimations.json` 驱动 10 态循环与 4 套手型 Smoothstep 过渡；`VrmaPlayer` 支持 `.vrma` 播控与进度拖动；`VrmAvatarController` 实现三层混合（Layer 0 基础动画/VRMA · Layer 1 `upper_body`/`full` 外部 VMC + `BotExpressionMixer` · Layer 2 表情/口型/自动眨眼）；`OscVmcCodec` 按 25 Hz 收发 OSC 1.0 `#bundle` 与 40B `TRANSFORM`。
  * **XR 空间网格与 Jolt 物理（`world/`）**：`XrMeshCodec` + `XrMeshWorld` 解压 `xr_world_sync` 并构建 25 类低饱和度语义着色网格、`WINDOW`/`DOOR` 半透明材质与分级语义聚类 3D 尺寸标签；调用 `mesh.create_trimesh_shape()`（`ConcavePolygonShape3D`）交由 **Jolt Physics 3D + `CharacterBody3D`** 自动处理地面碰撞、滑移与自动登阶。
  * **3D 空间语音（`audio/VoiceEngine.gd`）**：`AudioEffectCapture` 采集并线性重采样为 16kHz Mono PCM16 20ms，支持 VAD / `V` 键 PTT / 静音 / 自听回环，远端通过头部挂载 `AudioStreamPlayer3D`（`AudioStreamGenerator` + 抖动缓冲）空间播放并驱动 `aa` 口型。
  * **UI 与视频设置（`ui/`）**：HiDPI 自适应暗黑主题 `Control` UI、类 Minecraft 大厅（`LobbyView`、`BotSettingsModal`）、隐藏式 `InWorldHud`（`ESC`/`Tab`/`T`/`F5`、Bot 人工接管顶栏、可折叠流式 ASR 监视器）与独立 **「视频设置」** 面板（`VideoSettings` + `VideoSettingsPanel`：渲染缩放 `50%~200%`、抗锯齿、各向异性过滤、独占全屏/无边窗口/自由窗口、全屏分辨率，持久化至 `user://video_settings.cfg`）。
  * **Bot 寻路与离屏视觉（`bot/`）**：`BotPathfinder`（2.5D A* + Jolt 物理射线）、`BotController`（`move_to` / `follow` 远距瞬移 / `look_at` / `joystick`）与 `VisionCapture`（离屏 `SubViewport` 异步抓拍纯净 JPEG + 视锥可见玩家清单）。

### 4.3 【已归档（Legacy）】原 MyGo WebUI + Three.js 桌面端（`src/client/cmd/{desktop,bot}`、`app.go`、`frontend/`）
> **状态：已归档，不再作为活跃桌面与 Bot 前端迭代**，相关历史设计参见 [v3.0 Bot 归档计划](archive/dev-plan-v3.md) 与 [Web/WebXR 归档计划](archive/web-dev-plan.md)。
* `src/client/cmd/desktop`（`vrm-client-desktop.exe`）、`src/client/cmd/bot`（`vrm-bot.exe`）、`src/client/desktop/app.go` 与 `src/client/desktop/frontend/`（MyGo Native Window + WebView2 + Three.js + `@pixiv/three-vrm@3.6.0` + `AudioWorklet` + 自研 XZ 空间哈希 `XRWorldPhysics.ts`）保留在仓库供对照参考。
* `src/client/desktop/` 下其余文件（`bridge.go`、`embedded_server.go`、`sidecar.go`、`bot_*.go`）已解耦为无 GUI Sidecar 包，继续由活跃的 `vrm-bridge.exe` 编译使用。

### 4.4 移动端 SDK 与 PICO XR 客户端协作架构（`src/client/mobile` + `VRMLanPICO`）
* **Go -> Android 单 AAR 边界（`src/client/mobile/client.go` + `embedded_server.go`, `scripts/build-android.ps1`）**：通过 `gomobile bind` 编译产出唯一 `bin/android/vrmclient.aar`（避免双 `libgojni.so` 冲突），统一暴露客户端 `MobileClient`（房间/座位/布局/权限/聊天/语音 PCM16、`UpdateRoomWorld`、`SendXRWorldSyncJSON`、`SendPoseCompact`、`PollRemoteStates`、`EnsurePlainAvatarFile`）与嵌入式服务端 `EmbeddedServer`（`StartWithHost` 自动授房主管理员、`SetPlayerAdmin`、`LocalIPv4`）。
* **PICO 端交互、音频与纯 Mesh 管线（`E:\github\VRMLanPICO`，原迁移自 `PICOArchive/SpatialPlaneDemo`，详细接入与分层设计见该目录 `README.md`）**：
  * **Miraru 腕上 UI 与嵌入式开服**：`WatchUISystem` / `WatchUIView` 提供手腕跟随（55° / 9cm 防误触）与 `底部/左侧` 标签栏切换；未连房展示大厅页（服务器探测/收藏、嵌入式一键开服与局域网 IP、档案/语音/手部设置），入房切换为 `440×440.dp` 方形三页控制台（**世界**集成 XR 接管/微调/校准/房间列表/直接建房卡片，**语音**提供自由麦/按键说话与 3D 音频模式，**座位**提供换座/布局/管理员管理），顶部集成即时聊天输入栏与快捷闭麦/消息 HUD/断开控制。
  * **透明气泡消息 HUD 与头顶状态**：`ChatHudSystem` / `ChatHudView` 在视野左下方提供纯透明背景、桌面端对齐格式（`[系统]` 与 `HH:mm:ss 发送者: 正文`）且 10 秒自动隐藏的消息气泡 HUD（腕上消息按钮支持手动常驻/未读红点）；`PeerSyncSystem` + `PeerChatBubbleView` + `DebugStickmanVisualizer` 提供玩家头顶多行聊天气泡（`ChatBubbleLayout`）与语音声纹圈/状态指示。
  * **PICO 原生空间音频（`lan/audio/*`）**：`VoiceCaptureEngine`（Android `AudioRecord` + 回声消除 + 重采样 16kHz 单声道 20ms + 独立 VAD `VoiceVadEngine`）配合 `SpatialVoicePlaybackEngine`（每玩家独立 `PeerVoiceJitterBuffer` + `AudioComponent` + `AudioSource.fromStream` 实时 SpatialAudio PCM 推流，绑定远端头像/头部实体 3D 坐标，支持闲置回收）。
  * **扫描预览与精简高级调试窗**：`MeshScanManager` 默认以 **`SpatialPreviewStyle.NONE`**（关闭本地预览）启动并等待 `MeshTrackingManager.RUNNING` 拉取全部初始锚点、兜底补齐 `rawMeshes`；`UnifiedDebugWindow` + `LanDebugPanelView` 精简保留 **空间网格预览切换/图例**、**联机与世界只读遥测**、**显示地面座位开关** 与 **发送测试骨骼动画开关**。
  * **可靠增量同步与带宽控制（`XRWorldSyncManager` + `XRWorldModels`）**：采用 zlib 压缩、`5 mm` 量化、`20 mm` 形变阈值、`16384 / 98304` 单块上下限与 `256 KB` 分批编码；通过 `500 ms` 节拍、`3.5 s` 单块冷却、`128 KB` 单 tick 增量预算（新块按 ID 排序、更新块按最久未发公平调度）以及 **逐批发送确认提交（仅 `sendXRWorldSyncJSON` 成功后才写入 `lastSentMeshes`，失败批次在下轮自动重试，即便锁定扫描亦完成待重试队列）**，保证大型场景非活跃更新区零缺块。

---

### 4.5 Godot Quest 一体机（`src/client/questbridge`）

* 在 Go 仓库根目录运行 `.\scripts\build-android.ps1 -Quest -TestBridge` 或 `./scripts/build-android.sh --quest --test-bridge`。脚本先运行 Quest 与桌面客户端的联机测试，再用 `headless_bridge` 构建 ARM64 的 `bin/android/questbridge.aar`。省略测试选项可只构建 AAR。无 Quest 选项时仍构建 PICO 的 `vrmclient.aar`。
* Godot 的 `scripts/build-quest.ps1` 会调用上述 PowerShell 入口并复制 AAR。Kotlin 调用 `Start` 和 `Stop` 管理进程内桥接，复用桌面端的回环 HTTP / WebSocket 接口。Quest 使用应用私有目录保存配置和缓存，以 XR 身份加入房间。

## 5. 实际仓库目录结构

```text
VRMLanServer/
├── .gitignore                          # 忽略 assets/、bin/、cache/、config.json、client_config.json、bot_config.json 等
├── README.md                           # 项目简介、快速开始与使用指南
├── go.mod / go.sum                     # 统一根 Go Module（CGO_ENABLED=0）
├── bin/                                # 编译产物输出目录（不入库）
│   ├── server/                         # vrm-server-ui.exe, vrm-server.exe
│   ├── client/
│   │   ├── vrm-bridge.exe              # [活跃] Godot 客户端无头 Go Sidecar
│   │   ├── vrm-client-desktop.exe      # [已归档] 原 MyGo WebUI 桌面客户端
│   │   └── vrm-bot.exe                 # [已归档] 原独立 AI Bot 客户端
│   └── android/vrmclient.aar           # Android / PICO gomobile 统一 AAR
├── scripts/
│   ├── build-bridge.ps1                # [活跃] 构建并同步 bin/client/vrm-bridge.exe 至 VRMLanGodot
│   ├── build-android.ps1               # 默认构建 PICO vrmclient.aar，使用 -Quest 构建 questbridge.aar
│   └── build.ps1                       # [已归档/Legacy] 构建旧版 WebUI 前端及桌面产物至 bin/
├── examples/
│   └── bot_agent_demo.py               # 零外部依赖 Python Bot 示例（状态、视觉抓图、聊天跟随、语音发声）
├── vrm-bot-bridge/                     # DSH (DeepSeek Harness) 定制桥接插件 (@local/vrm-bot-bridge：WS 聊天/ASR 转发 + MCP 注册)
├── docs/
│   ├── architecture.md                 # 系统架构设计（本文档，v5.0）
│   ├── godot-dev-plan.md               # Godot 4 跨平台客户端架构与开发计划（VRMLanGodot）
│   ├── protocol.md                     # 通信协议规范（v3.0 — 含 XR 纯 Mesh 同步与二进制块）
│   └── archive/
│       ├── dev-plan-pico.md            # 第四阶段开发计划归档（v4.0 — PICO 端完整联机与原生空间音频）
│       ├── web-dev-plan.md             # 第五阶段开发计划归档（v5.0 — Web / WebXR 方案归档）
│       ├── dev-plan.md                 # 第一阶段开发计划归档（v1.0）
│       ├── dev-plan-v2.md              # 第二阶段开发计划归档（v2.0）
│       ├── dev-plan-v3.md              # 第三阶段开发计划归档（v3.0 — 原桌面端 Bot / AI Agent + MCP）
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
        ├── questbridge/                # Godot Quest 进程内桥接及跨端测试（Start + Stop -> questbridge.aar）
        ├── cmd/
        │   ├── bridge/                 # [活跃] Godot 无头 Go Sidecar 编译入口（vrm-bridge.exe）
        │   ├── desktop/                # [已归档] 原 MyGo WebUI 桌面端编译入口（vrm-client-desktop.exe）
        │   └── bot/                    # [已归档] 原独立 AI Bot 编译入口（vrm-bot.exe）
        └── desktop/                    # Sidecar Bridge / Bot 网关共享后端包（注：app.go 与 frontend/ 已归档）
            ├── bridge.go               # [活跃] 本机回环 HTTP + WS Bridge、双向 RPC 与 XR 控制路由
            ├── sidecar.go              # [活跃] 无头 Sidecar 生命周期、Token 鉴权与 stdin EOF 监控（-tags headless_bridge）
            ├── bot_api.go              # [活跃] 回环鉴权 Bot REST + WS + 离屏视觉网关
            ├── bot_mcp.go              # [活跃] 内置 Streamable HTTP JSON-RPC 2.0 MCP Server（POST /mcp，14 工具）
            ├── bot_audio.go            # [活跃] Go 无声卡语音管线（分轨 PCM、25s/20条 VAD、20ms TTS 打断）
            ├── bot_asr.go              # [活跃] Go 端离线流式 ASR 语音识别管线（Windows / Unix 适配）
            ├── bot_vmc.go              # [活跃] 回环 UDP VMC 报文校验透传
            ├── bot_world.go            # [活跃] XR 房间语义摘要查询接口（/api/v1/bot/world/semantics）
            ├── bot_photo.go            # [活跃] XR 房间照片元数据与 JPEG 查询接口（/api/v1/bot/photos）
            ├── embedded_server.go      # [活跃] 客户端内嵌服务端宿主与零重复明文索引提供方
            ├── app.go                  # [已归档] 原 MyGo 窗口初始化与 desktop.Run(LaunchOptions)
            └── frontend/               # [已归档] 原 Vite + TypeScript + Three.js + @pixiv/three-vrm 前端

# 平级独立仓库：
# - 桌面端与 AI Bot 前端：E:\github\VRMLanGodot（详见 ../VRMLanGodot/README.md）
# - PICO OS 6 XR 客户端：E:\github\VRMLanPICO（详见 ../VRMLanPICO/README.md）
```
